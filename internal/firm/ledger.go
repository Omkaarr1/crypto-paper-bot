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

// Ledger is the firm's paper book, kept in INR.
type Ledger struct {
	StartingCapital float64                    `json:"starting_capital"`
	Cash            float64                    `json:"cash"`
	Positions       map[string]*model.Position `json:"positions"`
	RealizedINR     float64                    `json:"realized_inr"`
	FeesINR         float64                    `json:"fees_inr"`
	PeakEquity      float64                    `json:"peak_equity"`
	Day             string                     `json:"day"`
	DayStartEquity  float64                    `json:"day_start_equity"`
	TradesToday     int                        `json:"trades_today"`
	LastStopOut     map[string]time.Time       `json:"last_stop_out"`
	USDTINR         float64                    `json:"usdt_inr"`
	CreatedAt       time.Time                  `json:"created_at"`
	MarkedAt        time.Time                  `json:"marked_at"`
}

var ist = time.FixedZone("IST", 5*3600+1800)

func newLedger(capital float64) *Ledger {
	now := time.Now()
	return &Ledger{StartingCapital: capital, Cash: capital, Positions: map[string]*model.Position{},
		PeakEquity: capital, DayStartEquity: capital, Day: now.In(ist).Format("2006-01-02"),
		LastStopOut: map[string]time.Time{}, CreatedAt: now}
}

func (l *Ledger) invested() float64 {
	v := 0.0
	for _, p := range l.Positions {
		v += p.ValueINR
	}
	return v
}

func (l *Ledger) Equity() float64 { return l.Cash + l.invested() }

func (l *Ledger) unrealized() float64 {
	u := 0.0
	for _, p := range l.Positions {
		u += p.UnrealizedINR
	}
	return u
}

func (l *Ledger) drawdownPct() float64 {
	if l.PeakEquity <= 0 {
		return 0
	}
	return math.Max(0, (l.PeakEquity-l.Equity())/l.PeakEquity*100)
}

func (l *Ledger) dailyPnLPct() float64 {
	if l.DayStartEquity <= 0 {
		return 0
	}
	return (l.Equity() - l.DayStartEquity) / l.DayStartEquity * 100
}

// rollDay resets daily counters at midnight IST.
func (l *Ledger) rollDay() bool {
	today := time.Now().In(ist).Format("2006-01-02")
	if l.Day == today {
		return false
	}
	l.Day, l.DayStartEquity, l.TradesToday = today, l.Equity(), 0
	return true
}

// mark revalues positions with USDT prices and the USDT/INR rate.
func (l *Ledger) mark(prices map[string]float64, rate float64) {
	if rate > 0 {
		l.USDTINR = rate
	}
	for coin, p := range l.Positions {
		if px, ok := prices[coin]; ok && px > 0 {
			p.LastUSDT = px
		}
		p.LastINR = p.LastUSDT * l.USDTINR
		p.ValueINR = p.Qty * p.LastINR
		p.UnrealizedINR = p.ValueINR - p.CostBasisINR
		if p.CostBasisINR > 0 {
			p.UnrealizedPct = p.UnrealizedINR / p.CostBasisINR * 100
		}
	}
	if eq := l.Equity(); eq > l.PeakEquity {
		l.PeakEquity = eq
	}
	l.MarkedAt = time.Now()
}

func (l *Ledger) clone() *Ledger {
	c := *l
	c.Positions = map[string]*model.Position{}
	for k, v := range l.Positions {
		p := *v
		c.Positions[k] = &p
	}
	c.LastStopOut = map[string]time.Time{}
	for k, v := range l.LastStopOut {
		c.LastStopOut[k] = v
	}
	return &c
}

func (l *Ledger) sortedPositions() []model.Position {
	out := make([]model.Position, 0, len(l.Positions))
	for _, p := range l.Positions {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ValueINR > out[j].ValueINR })
	return out
}

// ---------- execution ----------

type execRequest struct {
	Coin           string
	Side           string // BUY or SELL
	SpendINR       float64
	SellFraction   float64
	MaxSlippageBps float64
	Source         string
	Style          string
	Note           string
	ProposalID     int64
	CycleID        int64
	StopUSDT       float64
	TargetUSDT     float64
	DecisionUSDT   float64 // price when the decision was made (PM entry)
	TimeStopHours  int     // exit at this horizon if neither stop nor target trades
	PMWinProb      float64
	MechWinProb    float64
}

// walk fills one side of the book until the budget (quote) or quantity (base)
// is used up or the slippage limit is hit.
func walk(levels []market.Level, quoteBudget, baseQty, limitPx float64, buy bool) (qty, notional float64, used int) {
	for _, l := range levels {
		if (buy && l.Price > limitPx) || (!buy && l.Price < limitPx) {
			break
		}
		take := l.Qty
		if buy {
			if rem := quoteBudget - notional; take*l.Price > rem {
				take = rem / l.Price
			}
		} else if rem := baseQty - qty; take > rem {
			take = rem
		}
		if take <= 0 {
			break
		}
		qty += take
		notional += take * l.Price
		used++
		if (buy && notional >= quoteBudget*0.999999) || (!buy && qty >= baseQty*0.999999) {
			break
		}
	}
	return
}

// execute fetches the live order book and fills the order against it.
func (f *Firm) execute(ctx context.Context, r execRequest) (*model.Order, *model.Trade, error) {
	book, err := f.mkt.Depth(ctx, f.mkt.Symbol(r.Coin), 100)
	if err != nil {
		return nil, nil, fmt.Errorf("order book unavailable: %w", err)
	}
	return f.fill(r, book, f.mkt.USDTINR(ctx))
}

// fill simulates the execution against book at the USDT→INR rate, updates
// the ledger and records the order (and the realised trade for sells).
//
// Transaction-cost analysis per order:
//
//	delay cost      = (arrival mid − decision price) × qty      (buy; sign flipped for sells)
//	slippage cost   = (average fill − arrival mid) × qty        (buy; sign flipped for sells)
//	impl. shortfall = delay cost + slippage cost + fees
//
// P&L attribution per realised trade, which holds exactly:
//
//	realised P&L = market P&L (mid to mid) − execution cost (entry + exit slippage) − fees (entry + exit)
func (f *Firm) fill(r execRequest, book market.Book, rate float64) (*model.Order, *model.Trade, error) {
	mid := book.Mid()
	if mid <= 0 {
		return nil, nil, fmt.Errorf("empty order book for %s", r.Coin)
	}
	slip := r.MaxSlippageBps
	if slip <= 0 || slip > f.cfg.MaxSlippageBps {
		slip = f.cfg.MaxSlippageBps
	}
	o := &model.Order{ProposalID: r.ProposalID, CycleID: r.CycleID, TS: time.Now(), Coin: r.Coin, Side: r.Side,
		Source: r.Source, Style: r.Style, MaxSlippageBps: slip, ArrivalUSDT: mid, USDTINR: rate, Note: r.Note, DecisionUSDT: r.DecisionUSDT}
	if o.DecisionUSDT <= 0 {
		o.DecisionUSDT = mid
	}

	f.ledgerMu.Lock()
	defer f.ledgerMu.Unlock()
	l := f.ledger
	fee := f.cfg.FeeRate
	var trade *model.Trade
	reject := func(reason string) (*model.Order, *model.Trade, error) {
		o.Status, o.Reason, o.CashAfter = "rejected", reason, l.Cash
		return o, nil, f.store.CreateOrder(o)
	}

	switch r.Side {
	case "BUY":
		spend := math.Min(r.SpendINR, l.Cash)
		o.RequestedINR = r.SpendINR
		budgetUSDT := spend / (1 + fee) / rate
		qty, notional, used := walk(book.Asks, budgetUSDT, 0, mid*(1+slip/1e4), true)
		o.Levels = used
		if qty <= 0 || notional < budgetUSDT*0.1 {
			return reject("insufficient liquidity inside the slippage limit")
		}
		o.FilledQty = qty
		o.AvgPriceUSDT = notional / qty
		o.AvgPriceINR = o.AvgPriceUSDT * rate
		o.NotionalINR = notional * rate
		o.FeeINR = o.NotionalINR * fee
		o.SlippageBps = (o.AvgPriceUSDT - mid) / mid * 1e4
		o.SlipCostINR = (o.AvgPriceUSDT - mid) * qty * rate
		o.DelayCostINR = (mid - o.DecisionUSDT) * qty * rate
		o.Status = "filled"
		if notional < budgetUSDT*0.99 {
			o.Status = "partial"
		}
		cost := o.NotionalINR + o.FeeINR
		l.Cash -= cost
		l.FeesINR += o.FeeINR
		p := l.Positions[r.Coin]
		if p == nil {
			p = &model.Position{Coin: r.Coin, OpenedAt: time.Now(), ProposalID: r.ProposalID}
			l.Positions[r.Coin] = p
		}
		total := p.Qty + qty
		p.AvgEntryUSDT = (p.AvgEntryUSDT*p.Qty + o.AvgPriceUSDT*qty) / total
		p.AvgEntryINR = (p.AvgEntryINR*p.Qty + o.AvgPriceINR*qty) / total
		p.Qty = total
		p.CostBasisINR += cost
		p.ArrivalINR += mid * qty * rate
		p.SlipINR += o.SlipCostINR
		p.EntryFeesINR += o.FeeINR
		if r.StopUSDT > 0 {
			p.StopUSDT = r.StopUSDT
		}
		if r.TargetUSDT > 0 {
			p.TargetUSDT = r.TargetUSDT
		}
		if r.PMWinProb > 0 {
			p.PMWinProb, p.MechWinProb = r.PMWinProb, r.MechWinProb
		}
		if r.TimeStopHours > 0 {
			p.TimeStopAt = time.Now().Add(time.Duration(r.TimeStopHours) * time.Hour)
		}
		p.ProposalID = r.ProposalID
		p.UpdatedAt = time.Now()
		p.LastUSDT = mid

	case "SELL":
		p := l.Positions[r.Coin]
		if p == nil || p.Qty <= 0 {
			return reject("no position to sell")
		}
		frac := r.SellFraction
		if frac <= 0 || frac > 1 {
			frac = 1
		}
		want := p.Qty * frac
		if frac > 0.98 {
			want = p.Qty
		}
		o.RequestedQty = want
		qty, notional, used := walk(book.Bids, 0, want, mid*(1-slip/1e4), false)
		o.Levels = used
		if qty <= 0 {
			return reject("insufficient bid liquidity inside the slippage limit")
		}
		o.FilledQty = qty
		o.AvgPriceUSDT = notional / qty
		o.AvgPriceINR = o.AvgPriceUSDT * rate
		o.NotionalINR = notional * rate
		o.FeeINR = o.NotionalINR * fee
		o.SlippageBps = (mid - o.AvgPriceUSDT) / mid * 1e4
		o.SlipCostINR = (mid - o.AvgPriceUSDT) * qty * rate
		o.DelayCostINR = (o.DecisionUSDT - mid) * qty * rate
		o.Status = "filled"
		if qty < want*0.99 {
			o.Status = "partial"
		}
		share := qty / p.Qty
		proceeds := o.NotionalINR - o.FeeINR
		basis := p.CostBasisINR * share
		realized := proceeds - basis
		o.RealizedINR = realized
		l.Cash += proceeds
		l.FeesINR += o.FeeINR
		l.RealizedINR += realized
		arrival, entrySlip, entryFees := p.ArrivalINR*share, p.SlipINR*share, p.EntryFeesINR*share
		trade = &model.Trade{Coin: r.Coin, OpenedAt: p.OpenedAt, ClosedAt: time.Now(), Qty: qty,
			EntryINR: p.AvgEntryINR, ExitINR: o.AvgPriceINR, CostBasisINR: basis, ProceedsINR: proceeds,
			PnLINR: realized, PnLPct: realized / basis * 100, ExitReason: r.Source, ProposalID: p.ProposalID,
			MarketPnLINR: mid*qty*rate - arrival, ExecCostINR: entrySlip + o.SlipCostINR, FeesINR: entryFees + o.FeeINR,
			PMWinProb: p.PMWinProb, MechWinProb: p.MechWinProb,
			TargetHit: r.Source == "take_profit" || (p.TargetUSDT > 0 && o.AvgPriceUSDT >= p.TargetUSDT)}
		p.CostBasisINR -= basis
		p.ArrivalINR -= arrival
		p.SlipINR -= entrySlip
		p.EntryFeesINR -= entryFees
		p.Qty -= qty
		p.UpdatedAt = time.Now()
		if p.Qty*mid*rate < 1 { // dust
			delete(l.Positions, r.Coin)
		}
		if r.Source == "stop_loss" {
			l.LastStopOut[r.Coin] = time.Now()
		}
	default:
		return nil, nil, fmt.Errorf("unknown side %q", r.Side)
	}
	o.ImplShortfall = o.DelayCostINR + o.SlipCostINR + o.FeeINR

	l.TradesToday++
	l.mark(map[string]float64{r.Coin: mid}, rate)
	o.CashAfter = l.Cash
	if err := f.store.CreateOrder(o); err != nil {
		return o, nil, err
	}
	if trade != nil {
		trade.OrderID = o.ID
		f.store.CreateTrade(trade)
	}
	f.saveLedgerLocked()
	return o, trade, nil
}

func (f *Firm) saveLedgerLocked() {
	f.store.SetState("ledger", f.ledger)
}

// book returns a consistent copy of the ledger.
func (f *Firm) book() *Ledger {
	f.ledgerMu.Lock()
	defer f.ledgerMu.Unlock()
	return f.ledger.clone()
}
