package firm

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"cryptofirm/internal/market"
	"cryptofirm/internal/model"
)

// monitor is the Position Monitor's loop: mark the book to market, enforce
// the stop-loss and take-profit levels approved at entry, and record equity.
func (f *Firm) monitor(ctx context.Context) {
	tick := time.NewTicker(f.cfg.MonitorInterval)
	defer tick.Stop()
	lastEquity, lastPrune := time.Time{}, time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		f.ledgerMu.Lock()
		if f.ledger.rollDay() {
			f.saveLedgerLocked()
		}
		f.ledgerMu.Unlock()
		f.refreshMarks(ctx)
		f.accrueFunding(ctx)
		f.checkExits(ctx)
		l := f.book()
		f.recordTick(l)
		if time.Since(lastEquity) >= time.Minute {
			f.recordEquity(l)
			lastEquity = time.Now()
		}
		if time.Since(lastPrune) >= time.Hour {
			f.store.PruneLive(time.Now().Add(-24 * time.Hour))
			lastPrune = time.Now()
		}
		f.mu.Lock()
		f.status.MonitorAt = time.Now()
		f.mu.Unlock()
		f.bus.Publish("portfolio", f.PortfolioView())
	}
}

// refreshMarks fetches live prices for held coins and revalues the book.
func (f *Firm) refreshMarks(ctx context.Context) {
	held := f.markCoins()
	if len(held) == 0 {
		return
	}
	syms := make([]string, len(held))
	for i, c := range held {
		syms[i] = f.mkt.Symbol(c)
	}
	px, err := f.mkt.Prices(ctx, syms)
	if err != nil {
		return
	}
	rate := f.mkt.USDTINR(ctx)
	prices := map[string]float64{}
	for _, c := range held {
		prices[c] = px[f.mkt.Symbol(c)]
	}
	f.ledgerMu.Lock()
	f.ledger.mark(prices, rate)
	f.saveLedgerLocked()
	f.ledgerMu.Unlock()
}

func (f *Firm) markBook(snap *market.Snapshot) {
	prices := map[string]float64{}
	for c, d := range snap.Coins {
		prices[c] = d.PriceUSDT
	}
	f.ledgerMu.Lock()
	f.ledger.mark(prices, snap.USDTINR)
	f.saveLedgerLocked()
	f.ledgerMu.Unlock()
}

func (f *Firm) checkExits(ctx context.Context) {
	l := f.book()
	for _, p := range l.Positions {
		var source, why string
		switch {
		case p.StopUSDT > 0 && p.LastUSDT > 0 && p.LastUSDT <= p.StopUSDT:
			source, why = "stop_loss", fmt.Sprintf("price %.6g ≤ stop %.6g", p.LastUSDT, p.StopUSDT)
		case p.TargetUSDT > 0 && p.LastUSDT >= p.TargetUSDT:
			source, why = "take_profit", fmt.Sprintf("price %.6g ≥ target %.6g", p.LastUSDT, p.TargetUSDT)
		case !p.TimeStopAt.IsZero() && time.Now().After(p.TimeStopAt):
			source, why = "time_exit", fmt.Sprintf("holding period ended at %s with neither stop nor target hit (price %.6g)", p.TimeStopAt.In(ist).Format("02 Jan 15:04"), p.LastUSDT)
		default:
			continue
		}
		coin := p.Coin
		f.log("warn", "risk", "position_monitor", 0, fmt.Sprintf("%s triggered on %s: %s (pre-approved at entry by the CIO)", source, coin, why), nil)
		var o *model.Order
		var tr *model.Trade
		f.sysWork("position_monitor", 0, "Exit "+coin+" ("+source+")", func() (string, string, error) {
			var err error
			o, tr, err = f.execute(ctx, execRequest{Coin: coin, Side: "SELL", SellFraction: 1, Source: source, Style: "aggressive",
				MaxSlippageBps: f.cfg.MaxSlippageBps, Note: why, ProposalID: p.ProposalID})
			if err != nil {
				return "", "", err
			}
			return orderLine(o), orderEvidence(o), nil
		})
		if o != nil && o.Status != "rejected" {
			f.announceFill(o, tr)
			f.memo(0, "position_monitor", "cro", "alert", fmt.Sprintf("%s executed on %s", source, coin), orderLine(o), coin, fmt.Sprintf("order:%d", o.ID))
		}
	}
	// The Trend Desk's trailing stops: below a long, above a short.
	for _, p := range l.Desk {
		short := p.Side == "short"
		if p.StopUSDT <= 0 || p.LastUSDT <= 0 || (!short && p.LastUSDT > p.StopUSDT) || (short && p.LastUSDT < p.StopUSDT) {
			continue
		}
		coin, side, what := p.Coin, "SELL", "long"
		if short {
			side, what = "COVER", "short"
		}
		why := fmt.Sprintf("price %.6g crossed the trailing stop %.6g on the desk's %s (initial stop %.6g)", p.LastUSDT, p.StopUSDT, what, p.InitStopUSDT)
		f.log("warn", "risk", "position_monitor", 0, fmt.Sprintf("trail_stop triggered on %s: %s", coin, why), nil)
		var o *model.Order
		var tr *model.Trade
		f.sysWork("position_monitor", 0, "Exit "+coin+" (trailing stop)", func() (string, string, error) {
			var err error
			o, tr, err = f.execute(ctx, execRequest{Coin: coin, Side: side, SellFraction: 1, Source: "trail_stop", Style: "aggressive",
				MaxSlippageBps: f.cfg.MaxSlippageBps, Note: why, ProposalID: p.ProposalID, Book: "desk"})
			if err != nil {
				return "", "", err
			}
			return orderLine(o), orderEvidence(o), nil
		})
		if o != nil && o.Status != "rejected" {
			f.announceFill(o, tr)
			f.memo(0, "position_monitor", "cro", "alert", fmt.Sprintf("Trailing stop executed on the desk's %s %s", coin, what), orderLine(o), coin, fmt.Sprintf("order:%d", o.ID))
		}
	}
}

// accrueFunding settles perpetual funding on the Trend Desk's shorts from
// Binance's own funding records: every settlement after the position's last
// booked one, at its rate and mark price and on the contract's own schedule
// (8 hours for most, 4 or 1 for some). A positive rate means longs pay
// shorts. It runs once an hour, a minute past the hour; a short on a coin
// with no perpetual pays the 0.01% baseline every 8 hours, the conservative
// side. The first settlement of a position booked before this rule replaces
// that rule's estimate with the funding actually settled since entry.
func (f *Firm) accrueFunding(ctx context.Context) {
	hour := time.Now().UTC().Add(-time.Minute).Truncate(time.Hour)
	type short struct {
		coin          string
		opened, since time.Time
	}
	f.ledgerMu.Lock()
	l := f.ledger
	if !hour.After(l.LastFundingAt) {
		f.ledgerMu.Unlock()
		return
	}
	var shorts []short
	for c, p := range l.Desk {
		if p.Side == "short" {
			since := p.FundingAt
			if since.IsZero() {
				since = p.OpenedAt
			}
			shorts = append(shorts, short{c, p.OpenedAt, since})
		}
	}
	l.LastFundingAt = hour
	f.saveLedgerLocked()
	f.ledgerMu.Unlock()

	// Fetch outside the ledger lock; a coin whose fetch fails is retried next hour.
	evs := map[string][]market.FundingEvent{}
	for _, s := range shorts {
		e, hasPerp, err := f.fundingFeed(ctx, s.coin, s.since)
		switch {
		case err != nil:
			f.warnLimited("funding:"+s.coin, "risk", "trend_trader", fmt.Sprintf("Funding on the %s short not settled this hour (Binance funding history): %v", s.coin, err))
			continue
		case !hasPerp:
			for t := s.since.UTC().Truncate(8 * time.Hour).Add(8 * time.Hour); !t.After(time.Now()); t = t.Add(8 * time.Hour) {
				e = append(e, market.FundingEvent{Time: t, RatePct: -0.01})
			}
		}
		evs[s.coin] = e
	}
	if len(evs) == 0 {
		return
	}
	f.ledgerMu.Lock()
	defer f.ledgerMu.Unlock()
	l = f.ledger
	now := time.Now()
	for _, s := range shorts {
		e, ok := evs[s.coin]
		p := l.Desk[s.coin]
		if !ok || p == nil || p.Side != "short" || !p.OpenedAt.Equal(s.opened) {
			continue // closed or replaced while the history was fetched
		}
		amt, last := 0.0, s.since
		for _, ev := range e {
			if !ev.Time.After(s.since) || ev.Time.After(now) {
				continue
			}
			mark := ev.MarkUSDT
			if mark <= 0 {
				mark = p.LastUSDT
			}
			amt += p.Qty * mark * l.USDTINR * ev.RatePct / 100
			if ev.Time.After(last) {
				last = ev.Time
			}
		}
		if p.FundingAt.IsZero() {
			amt -= p.FundingINR // replace the old estimate with what was actually settled
		}
		p.FundingAt = last
		p.FundingINR += amt
		l.Cash += amt
		l.FundingINR += amt
		l.RealizedINR += amt
	}
	f.saveLedgerLocked()
}

func (f *Firm) recordEquity(l *Ledger) {
	f.storeErr("the equity point", f.store.AddEquity(model.EquityPoint{TS: time.Now(), Equity: round2(l.Equity()), Cash: round2(l.Cash), Invested: round2(l.invested() + l.deskValue()),
		Realized: round2(l.RealizedINR), Unrealized: round2(l.unrealized())}))
}

// recordTick stores the book as marked this pass, for the live P&L chart.
func (f *Firm) recordTick(l *Ledger) {
	eq := l.Equity()
	t := model.Tick{TS: time.Now(), Equity: round2(eq), PnL: round2(eq - l.StartingCapital), Realized: round2(l.RealizedINR),
		Unrealized: round2(l.unrealized()), Marks: []model.TickMark{}}
	if l.DayStartEquity > 0 {
		t.DayPnL = round2(eq - l.DayStartEquity)
	}
	add := func(book string, ps map[string]*model.Position) {
		for _, p := range ps {
			side := p.Side
			if side == "" {
				side = "long"
			}
			t.Marks = append(t.Marks, model.TickMark{Coin: p.Coin, Book: book, Side: side, Price: p.LastUSDT, PnL: round2(p.UnrealizedINR), PnLPct: round2(p.UnrealizedPct)})
		}
	}
	add("committee", l.Positions)
	add("desk", l.Desk)
	sort.Slice(t.Marks, func(i, j int) bool { return math.Abs(t.Marks[i].PnL) > math.Abs(t.Marks[j].PnL) })
	f.storeErr("the live P&L tick", f.store.AddTick(t))
}

// reconcile rebuilds cash and positions from every recorded execution and
// compares them with the book.
func (f *Firm) reconcile() map[string]any {
	orders, _ := f.store.ListOrders(0, 100000)
	l := f.book()
	var breaks []string
	cash := l.StartingCapital + l.FundingINR
	qty := map[string]float64{}
	desk := map[string]float64{} // signed: shorts negative
	for _, o := range orders {
		if o.Status == "rejected" {
			continue
		}
		q := qty
		if o.Book == "desk" {
			q = desk
		}
		switch o.Side {
		case "BUY":
			cash -= o.NotionalINR + o.FeeINR
			q[o.Coin] += o.FilledQty
		case "SELL":
			cash += o.NotionalINR - o.FeeINR
			q[o.Coin] -= o.FilledQty
		case "SHORT":
			cash -= o.NotionalINR + o.FeeINR
			q[o.Coin] -= o.FilledQty
		case "COVER":
			cash += o.SettleINR
			q[o.Coin] += o.FilledQty
		}
	}
	for coin, dq := range desk {
		bq := 0.0
		if p := l.Desk[coin]; p != nil {
			bq = p.Qty
			if p.Side == "short" {
				bq = -bq
			}
		}
		if math.Abs(dq-bq) > 1e-9*math.Max(1, math.Abs(dq)) && !(bq == 0 && math.Abs(dq)*priceOr(l, coin) < 1) {
			breaks = append(breaks, fmt.Sprintf("desk %s: rebuilt %.8f vs book %.8f", coin, dq, bq))
		}
	}
	for coin, p := range l.Desk {
		if _, ok := desk[coin]; !ok {
			breaks = append(breaks, fmt.Sprintf("desk %s: book holds %.8f with no executions", coin, p.Qty))
		}
	}
	if math.Abs(cash-l.Cash) > 0.05 {
		breaks = append(breaks, fmt.Sprintf("cash: rebuilt ₹%.2f vs book ₹%.2f", cash, l.Cash))
	}
	for coin, q := range qty {
		bq := 0.0
		if p := l.Positions[coin]; p != nil {
			bq = p.Qty
		}
		if math.Abs(q-bq) > 1e-9*math.Max(1, math.Abs(q)) && !(bq == 0 && math.Abs(q)*priceOr(l, coin) < 1) {
			breaks = append(breaks, fmt.Sprintf("%s: rebuilt %.8f vs book %.8f", coin, q, bq))
		}
	}
	for coin, p := range l.Positions {
		if _, ok := qty[coin]; !ok {
			breaks = append(breaks, fmt.Sprintf("%s: book holds %.8f with no executions", coin, p.Qty))
		}
	}
	// Every open lot is traced to the fill and the approval behind it.
	lots := f.lotTraces()
	for coin, lt := range lots {
		if !lt.Traced {
			breaks = append(breaks, fmt.Sprintf("%s: fills since the position opened sum to %.8f, book holds %.8f", coin, lt.NetQty, lt.BookQty))
		}
	}
	return map[string]any{"executions": len(orders), "rebuilt_cash_inr": round2(cash), "book_cash_inr": round2(l.Cash), "breaks": len(breaks), "details": breaks,
		"lot_trace": lots, "lot_trace_note": "Each holding is traced to every buy fill since it opened (order, approval id, time, quantity, cost) less any partial sales; traced=true means the fills sum exactly to the book quantity."}
}

func priceOr(l *Ledger, coin string) float64 {
	if p := l.Positions[coin]; p != nil {
		return p.LastINR
	}
	if p := l.Desk[coin]; p != nil {
		return p.LastINR
	}
	return 1
}

// lotTrace ties a holding to the fills that built it: every buy since the
// position opened (with the approval behind it) and every partial sale.
type lotTrace struct {
	Lots    []map[string]any `json:"lots"`
	SoldQty float64          `json:"sold_qty"`
	NetQty  float64          `json:"traced_qty"`
	BookQty float64          `json:"book_qty"`
	Traced  bool             `json:"traced"`
}

func (f *Firm) lotTraces() map[string]*lotTrace {
	orders, _ := f.store.ListOrders(0, 100000)
	l := f.book()
	out := map[string]*lotTrace{}
	for coin, pos := range l.Positions {
		lt := &lotTrace{BookQty: pos.Qty}
		for i := len(orders) - 1; i >= 0; i-- { // oldest first
			o := orders[i]
			if o.Coin != coin || o.Book == "desk" || o.Status == "rejected" || o.TS.Before(pos.OpenedAt.Add(-time.Second)) {
				continue
			}
			switch o.Side {
			case "BUY":
				lt.NetQty += o.FilledQty
				lt.Lots = append(lt.Lots, map[string]any{"order": o.ID, "approval": o.ProposalID, "filled": o.TS.In(ist).Format("02 Jan 15:04"),
					"qty": o.FilledQty, "cost_inr": round2(o.NotionalINR + o.FeeINR)})
			case "SELL":
				lt.NetQty -= o.FilledQty
				lt.SoldQty += o.FilledQty
			}
		}
		lt.Traced = math.Abs(lt.NetQty-pos.Qty) <= 1e-9*math.Max(1, pos.Qty)
		out[coin] = lt
	}
	return out
}
