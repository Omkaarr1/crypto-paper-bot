package firm

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"cryptofirm/internal/market"
	"cryptofirm/internal/model"
	"cryptofirm/internal/strategy"
)

// The Trend Desk runs the rules in internal/strategy every cycle, exactly as
// cmd/backtest replays them: it ratchets its trailing stops, closes trends that
// broke, and opens new positions in the market regime's direction (longs when
// BTC is risk-on, paper perpetual shorts when it is risk-off). Its mandate is
// pre-approved, so its orders skip the committee chain but not the hard
// limits: drawdown kill-switch, daily loss limit, positions, exposure, cash,
// book VaR and the BTC stress test.

// trendHistHours is the hourly history kept per coin: enough for the 30-day
// EMA to forget its seed and for 14-day ATRs and returns.
const trendHistHours = 2000

type trendCache struct {
	mu     sync.Mutex
	hist   map[string][]market.Candle
	ser    map[string]*strategy.Series
	at     time.Time // close time of the last bar used
	regime string
}

// deskSignal is one coin's reading at the latest closed bar.
type deskSignal struct {
	Coin  string  `json:"coin"`
	Side  string  `json:"side"` // long, short or none
	Score float64 `json:"score"`
	Why   string  `json:"why"`
}

type deskState struct {
	CycleID    int64           `json:"cycle_id"`
	At         time.Time       `json:"at"`
	BarClose   time.Time       `json:"bar_close"`
	Regime     string          `json:"regime"` // risk_on, risk_off, neutral
	RegimeText string          `json:"regime_text"`
	Params     strategy.Params `json:"params"`
	Shorts     bool            `json:"shorts_enabled"`
	Signals    []deskSignal    `json:"signals"`
	Actions    []string        `json:"actions"`
	Skipped    []string        `json:"skipped,omitempty"`
	BTC        *btcRegimeView  `json:"btc_regime,omitempty"`
	Check      *eventCheckView `json:"event_check,omitempty"`
	Score      *vetoScore      `json:"veto_scorecard,omitempty"`
	Settled    []*shadowTrade  `json:"shadows_settled,omitempty"`
}

func (f *Firm) trendParams() strategy.Params {
	p := strategy.Defaults()
	p.ATRMult = f.cfg.TrendATRMult
	p.RiskPct = f.cfg.TrendRiskPct
	p.MaxPos = f.cfg.TrendMaxPositions
	p.MaxWeight = f.cfg.TrendMaxWeightPct / 100
	return p
}

// closedBars drops the candle that is still forming.
func closedBars(cs []market.Candle, now time.Time) []market.Candle {
	for len(cs) > 0 && cs[len(cs)-1].OpenTime.Add(time.Hour).After(now) {
		cs = cs[:len(cs)-1]
	}
	return cs
}

// mergeCandles appends newer candles to the cached history by open time.
func mergeCandles(old, fresh []market.Candle) []market.Candle {
	if len(old) == 0 {
		return fresh
	}
	last := old[len(old)-1].OpenTime
	out := old
	for _, c := range fresh {
		switch {
		case c.OpenTime.After(last):
			out = append(out, c)
			last = c.OpenTime
		case c.OpenTime.Equal(last):
			out[len(out)-1] = c // a bar that was still forming last time
		}
	}
	if len(out) > trendHistHours {
		out = out[len(out)-trendHistHours:]
	}
	return out
}

// trendHistory refreshes the hourly history of every coin and recomputes the
// strategy series. The first call loads ~83 days per coin; later calls fetch
// only the latest bars.
func (f *Firm) trendHistory(ctx context.Context, coins []string) (map[string]*strategy.Series, map[string][]market.Candle, error) {
	tc := &f.trend
	tc.mu.Lock()
	if tc.hist == nil {
		tc.hist = map[string][]market.Candle{}
	}
	cached := map[string][]market.Candle{}
	for c, h := range tc.hist {
		cached[c] = h
	}
	tc.mu.Unlock()

	now := time.Now()
	var mu sync.Mutex
	var wg sync.WaitGroup
	var errs []string
	fresh := map[string][]market.Candle{}
	sem := make(chan struct{}, 6)
	for _, coin := range coins {
		wg.Add(1)
		go func(coin string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			sym := f.mkt.Symbol(coin)
			h := cached[coin]
			var err error
			if len(h) >= trendHistHours/2 && now.Sub(h[len(h)-1].OpenTime) < 150*time.Hour {
				var cs []market.Candle
				if cs, err = f.mkt.Klines(ctx, sym, "1h", 200); err == nil {
					h = mergeCandles(h, cs)
				}
			} else {
				h = nil
				from := now.Add(-trendHistHours * time.Hour)
				for page := 0; page < 3 && err == nil; page++ {
					var cs []market.Candle
					if cs, err = f.mkt.KlinesFrom(ctx, sym, "1h", from, 1000); err != nil || len(cs) == 0 {
						break
					}
					h = mergeCandles(h, cs)
					from = cs[len(cs)-1].OpenTime.Add(time.Hour)
					if len(cs) < 1000 {
						break
					}
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, coin+": "+err.Error())
				if len(cached[coin]) > 0 {
					fresh[coin] = cached[coin]
				}
				return
			}
			fresh[coin] = h
		}(coin)
	}
	wg.Wait()

	p := f.trendParams()
	ser := map[string]*strategy.Series{}
	closed := map[string][]market.Candle{}
	for coin, h := range fresh {
		cs := closedBars(h, now)
		if len(cs) == 0 {
			continue
		}
		closed[coin] = cs
		ser[coin] = strategy.Compute(cs, p)
	}
	tc.mu.Lock()
	for c, h := range fresh {
		tc.hist[c] = h
	}
	tc.ser = ser
	if b := closed["BTC"]; len(b) > 0 {
		tc.at = b[len(b)-1].OpenTime.Add(time.Hour)
		bs := ser["BTC"]
		tc.regime = regimeOf(bs, bs.Last())
	}
	tc.mu.Unlock()
	if ser["BTC"] == nil {
		return ser, closed, fmt.Errorf("no BTC history (%s)", strings.Join(errs, "; "))
	}
	if len(errs) > 0 {
		f.log("warn", "system", "trend_trader", 0, fmt.Sprintf("Trend Desk history: %d coin(s) not refreshed: %s", len(errs), truncate(strings.Join(errs, "; "), 300)), nil)
	}
	return ser, closed, nil
}

func regimeOf(btc *strategy.Series, t int) string {
	switch {
	case strategy.RiskOn(btc, t):
		return "risk_on"
	case strategy.RiskOff(btc, t):
		return "risk_off"
	}
	return "neutral"
}

func regimeLine(btc *strategy.Series, t int) string {
	r := regimeOf(btc, t)
	if btc == nil || t < 0 || btc.Slow[t] <= 0 {
		return "BTC history unavailable"
	}
	return fmt.Sprintf("%s: BTC %.6g, 10d EMA %.6g, 30d EMA %.6g (%+.1f%% from the 30d EMA)", strings.ReplaceAll(r, "_", "-"),
		btc.Close[t], btc.Fast[t], btc.Slow[t], (btc.Close[t]/btc.Slow[t]-1)*100)
}

// trendGate is the committee's trend filter for a new long in coin: the BTC
// regime must not be risk-off and the coin must trade above its 30-day EMA.
// With no trend data (desk disabled or history missing) it passes.
func (f *Firm) trendGate(coin string) (bool, string) {
	f.trend.mu.Lock()
	ser := f.trend.ser
	f.trend.mu.Unlock()
	btc, se := ser["BTC"], ser[coin]
	if btc == nil || se == nil || btc.Last() < 0 || se.Last() < 0 {
		return true, "no trend data for " + coin + " yet; filter not applied"
	}
	t, bt := se.Last(), btc.Last()
	if strategy.RiskOff(btc, bt) {
		return false, "BTC regime is risk-off (" + regimeLine(btc, bt) + "): committee longs are paused while BTC trends down; the Trend Desk trades the downtrend"
	}
	if se.Slow[t] > 0 && se.Close[t] < se.Slow[t] {
		return false, fmt.Sprintf("%s %.6g is below its 30d EMA %.6g (%+.1f%%): buying a coin in its own downtrend lost money in the firm's record and in the backtest",
			coin, se.Close[t], se.Slow[t], (se.Close[t]/se.Slow[t]-1)*100)
	}
	return true, fmt.Sprintf("%s %.6g above its 30d EMA %.6g (%+.1f%%); %s", coin, se.Close[t], se.Slow[t], (se.Close[t]/se.Slow[t]-1)*100, regimeLine(btc, bt))
}

// deskSummary is the Trend Desk's book for agents' briefings.
func (f *Firm) deskSummary(l *Ledger) map[string]any {
	var pos []map[string]any
	for _, p := range l.Desk {
		side := "long"
		if p.Side == "short" {
			side = "short"
		}
		pos = append(pos, map[string]any{"coin": p.Coin, "side": side, "value_inr": round2(p.Qty * p.LastINR), "unrealized_inr": round2(p.UnrealizedINR),
			"entry_usdt": p.AvgEntryUSDT, "last_usdt": p.LastUSDT, "trailing_stop_usdt": p.StopUSDT})
	}
	f.trend.mu.Lock()
	regime := f.trend.regime
	f.trend.mu.Unlock()
	return map[string]any{"regime": regime, "positions": pos, "gross_exposure_inr": round2(l.deskGross()),
		"note":        "The rules book (trend following with trailing stops, longs in risk-on, perpetual shorts in risk-off; BTC regime sleeve), decided by the Trend Rules under a pre-approved mandate and event-checked by the Event Risk Officer. Its coins are off-limits to committee proposals.",
		"event_check": f.vetoSummary()}
}

// trendDesk is the cycle stage.
func (r *cycleRun) trendDesk(st *model.StageRecord) (string, any, error) {
	f := r.f
	if !f.cfg.TrendDesk {
		return "", nil, skip("the Trend Desk is switched off (TREND_DESK=false)")
	}
	var out *deskState
	var summary string
	f.sysWork("trend_trader", r.c.ID, "Trend Desk", func() (string, string, error) {
		out = r.runTrendDesk()
		r.countRulesTrades()
		if len(out.Actions) == 0 {
			summary = fmt.Sprintf("%s; no trades", out.RegimeText)
		} else {
			summary = fmt.Sprintf("%s; %s", out.RegimeText, strings.Join(out.Actions, "; "))
		}
		if out.Check != nil && f.cfg.NewsVeto {
			summary += " · event check: " + out.Check.Summary
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Regime: %s\n\nRules: long when BTC is risk-on and the coin's close > 10d EMA > 30d EMA with a positive 14d return; short (paper perpetual) when BTC is risk-off and the mirror holds; chandelier stop %.1f daily ATRs from the best close since entry; exit when the close crosses the 30d EMA; %.1f%% of equity at risk per position; at most %d positions.\n\n",
			out.RegimeText, out.Params.ATRMult, out.Params.RiskPct, out.Params.MaxPos)
		for _, a := range out.Actions {
			fmt.Fprintf(&b, "- %s\n", a)
		}
		for _, s := range out.Skipped {
			fmt.Fprintf(&b, "- skipped: %s\n", s)
		}
		if c := out.Check; c != nil {
			fmt.Fprintf(&b, "\n## Event check\n\n%s\n\n", c.Summary)
			if c.Error != "" {
				fmt.Fprintf(&b, "Check failed (rules trades went ahead): %s\n\n", c.Error)
			}
			if len(c.Results) > 0 {
				b.WriteString("| Coin | Kind | Side | Ruling | By | Reason |\n|---|---|---|---|---|---|\n")
				for _, x := range c.Results {
					why := x.Reason
					if x.blocks() {
						why = strings.ReplaceAll(x.Category, "_", " ") + ": " + strings.Join(x.Evidence, " | ")
					}
					if x.Voided != "" {
						why += " — " + x.Voided
					}
					fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n", x.Coin, x.Kind, x.Side, x.Decision, x.By, strings.ReplaceAll(why, "|", "/"))
				}
			}
		}
		if out.Score != nil {
			fmt.Fprintf(&b, "\nVeto scorecard: %s.\n", out.Score.Verdict)
		}
		b.WriteString("\n| Coin | Signal | Score | Reading |\n|---|---|---|---|\n")
		for _, s := range out.Signals {
			fmt.Fprintf(&b, "| %s | %s | %+.2f | %s |\n", s.Coin, s.Side, s.Score, s.Why)
		}
		return summary, b.String(), nil
	})
	if out == nil {
		return "", nil, skip("Trend Desk did not run")
	}
	return summary, out, nil
}

// countRulesTrades records how many rules-book orders filled in this cycle.
func (r *cycleRun) countRulesTrades() {
	orders, _ := r.f.store.ListOrders(r.c.ID, 0)
	n := 0
	for _, o := range orders {
		if o.Book == "desk" && o.Status != "rejected" {
			n++
		}
	}
	r.mu.Lock()
	r.c.Stats.RulesTrades = n
	r.mu.Unlock()
}

func (r *cycleRun) runTrendDesk() *deskState {
	f := r.f
	p := f.trendParams()
	shorts := f.cfg.TrendShorts
	st := &deskState{CycleID: r.c.ID, At: time.Now(), Params: p, Shorts: shorts, Signals: []deskSignal{}, Actions: []string{}}
	defer func() { f.store.SetState("trend_desk", st) }()

	coins := append([]string{}, r.snap.Order...)
	if r.snap.Coins["BTC"] == nil {
		coins = append(coins, "BTC")
	}
	for c := range f.book().Desk {
		if r.snap.Coins[c] == nil {
			coins = append(coins, c)
		}
	}
	ctx, cancel := context.WithTimeout(r.ctx, 3*time.Minute)
	defer cancel()
	ser, closed, err := f.trendHistory(ctx, coins)
	if err != nil {
		st.Regime, st.RegimeText = "unknown", "history unavailable: "+err.Error()
		return st
	}
	var regime *btcRegimeView
	if f.cfg.BTCRegime {
		regime = r.btcRegimeSignal()
		st.BTC = regime
	}
	btc := ser["BTC"]
	bt := btc.Last()
	st.Regime, st.RegimeText = regimeOf(btc, bt), regimeLine(btc, bt)
	if b := closed["BTC"]; len(b) > 0 {
		st.BarClose = b[len(b)-1].OpenTime.Add(time.Hour)
	}
	if !shorts && st.Regime == "risk_off" {
		st.RegimeText += " (shorts disabled: no new trades)"
	}

	// 0. Shadow trades (blocked entries and early exits) follow the rules too.
	shadows := f.loadShadows()
	defer func() {
		f.saveShadows(shadows)
		sc := shadows.score(f.cfg.NewsVeto)
		st.Score = &sc
	}()
	var want *int
	if regime != nil && regime.Signal.Ready {
		w := regime.Signal.Want
		want = &w
	}
	btcPx := 0.0
	if cd := r.snap.Coins["BTC"]; cd != nil {
		btcPx = cd.PriceUSDT
	}
	st.Settled = shadows.update(ser, closed, p, want, btcPx, time.Now())
	for _, s := range st.Settled {
		verb := "saved"
		if s.PnLINR > 0 {
			verb = "cost"
		}
		st.Actions = append(st.Actions, fmt.Sprintf("shadow #%d (%s of %s %s) settled: %s; the rules trade made ₹%+.0f, so the block %s ₹%.0f",
			s.ID, s.Kind, s.Coin, s.Side, s.ExitWhy, s.PnLINR, verb, math.Abs(s.PnLINR)))
	}

	// 1. Manage open positions: ratchet trailing stops, exit broken trends.
	l := f.book()
	for coin, pos := range l.Desk {
		if pos.Strategy == "btc_regime" {
			continue // managed by the BTC regime sleeve
		}
		se, cs := ser[coin], closed[coin]
		if se == nil || len(cs) == 0 {
			st.Skipped = append(st.Skipped, coin+": no fresh history, stop left at "+fmt.Sprintf("%.6g", pos.StopUSDT))
			continue
		}
		t := se.Last()
		short := pos.Side == "short"
		// Best close since the entry hour (the chandelier's anchor).
		ext := pos.ExtremeUSDT
		for i := len(cs) - 1; i >= 0 && !cs[i].OpenTime.Add(time.Hour).Before(pos.OpenedAt); i-- {
			if ext <= 0 || (!short && cs[i].Close > ext) || (short && cs[i].Close < ext) {
				ext = cs[i].Close
			}
		}
		stop := strategy.Trail(se, t, ext, pos.StopUSDT, p)
		broken := strategy.TrendBroken(se, t)
		if short {
			stop = strategy.ShortTrail(se, t, ext, pos.StopUSDT, p)
			broken = strategy.TrendRecovered(se, t)
		}
		if broken {
			side, why := "SELL", fmt.Sprintf("trend broken: close %.6g below the 30d EMA %.6g", se.Close[t], se.Slow[t])
			if short {
				side, why = "COVER", fmt.Sprintf("downtrend over: close %.6g above the 30d EMA %.6g", se.Close[t], se.Slow[t])
			}
			o, tr, err := f.execute(r.ctx, execRequest{Coin: coin, Side: side, SellFraction: 1, Source: "trend_exit", Style: "standard",
				MaxSlippageBps: f.cfg.MaxSlippageBps, Note: why, ProposalID: pos.ProposalID, CycleID: r.c.ID, Book: "desk"})
			switch {
			case err != nil:
				st.Skipped = append(st.Skipped, fmt.Sprintf("%s exit failed: %v", coin, err))
			case o.Status == "rejected":
				st.Skipped = append(st.Skipped, fmt.Sprintf("%s exit rejected: %s", coin, o.Reason))
			default:
				f.announceFill(o, tr)
				pnl := ""
				if tr != nil {
					pnl = fmt.Sprintf(", realised %+.0f INR", tr.PnLINR)
				}
				st.Actions = append(st.Actions, fmt.Sprintf("%s %s (%s%s)", side, coin, why, pnl))
			}
			continue
		}
		if stop != pos.StopUSDT || ext != pos.ExtremeUSDT {
			f.ledgerMu.Lock()
			if lp := f.ledger.Desk[coin]; lp != nil {
				if stop != lp.StopUSDT {
					what := "long"
					if short {
						what = "short"
					}
					st.Actions = append(st.Actions, fmt.Sprintf("trail %s %s stop %.6g → %.6g", what, coin, lp.StopUSDT, stop))
				}
				lp.StopUSDT, lp.ExtremeUSDT, lp.UpdatedAt = stop, ext, time.Now()
				f.saveLedgerLocked()
			}
			f.ledgerMu.Unlock()
		}
	}

	// 2. Read every coin and open positions in the regime's direction.
	side := map[string]string{"risk_on": "long", "risk_off": "short"}[st.Regime]
	if side == "short" && !shorts {
		side = ""
	}
	type cand struct {
		coin  string
		score float64
		why   string
	}
	var cands []cand
	l = f.book()
	for _, coin := range coins {
		se := ser[coin]
		if se == nil {
			continue
		}
		t := se.Last()
		lok, lsc, lwhy := strategy.Entry(se, t, p)
		sok, ssc, swhy := strategy.ShortEntry(se, t, p)
		sig := deskSignal{Coin: coin, Side: "none", Score: round2(lsc), Why: lwhy}
		switch {
		case lok:
			sig.Side = "long"
		case sok:
			sig.Side, sig.Score, sig.Why = "short", round2(-ssc), swhy
		}
		st.Signals = append(st.Signals, sig)
		if side == "" || sig.Side != side || l.held(coin) || (coin == "BTC" && f.cfg.BTCRegime) {
			continue
		}
		sc := lsc
		if side == "short" {
			sc = ssc
		}
		cands = append(cands, cand{coin, sc, sig.Why})
	}
	sort.Slice(st.Signals, func(i, j int) bool { return st.Signals[i].Score > st.Signals[j].Score })
	sort.Slice(cands, func(i, j int) bool { return cands[i].score > cands[j].score })

	// 3. One event check on everything the rules book holds or wants: every
	// open position, the BTC regime sleeve's new position and the entries
	// the rules want (three spares, so a blocked entry's slot can go to the
	// next coin).
	l = f.book()
	var items []checkItem
	for coin, pos := range l.Desk {
		items = append(items, checkItem{Coin: coin, Kind: "position", Side: sideOf(pos), Strategy: strategyOf(pos), SizeINR: round2(pos.Qty * pos.LastINR), PnLINR: round2(pos.UnrealizedINR)})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Coin < items[j].Coin })
	if regime != nil {
		if it, ok := r.btcRegimeEntry(regime, l); ok {
			items = append(items, it)
		}
	}
	entriesOK, stopWhy := f.entriesAllowed(l)
	planned := map[string]bool{}
	if side != "" && entriesOK {
		free := min(p.MaxPos-l.trendPositions(), f.cfg.MaxOpenPositions-l.openPositions())
		for _, c := range cands {
			if free <= 0 || len(planned) >= free+3 {
				break
			}
			d, skipWhy := r.ruleEntry(st, l, ser[c.coin], c.coin, side, c.why, p)
			if skipWhy != "" {
				continue
			}
			planned[c.coin] = true
			items = append(items, checkItem{Coin: c.coin, Kind: "entry", Side: side, Strategy: "trend", SizeINR: round2(d.Size), Why: c.why})
		}
	}
	chk, view := r.eventCheck(items)
	st.Check = view

	// 4. Early exits the check ordered.
	for _, it := range items {
		if res := chk[it.key()]; it.Kind == "position" && res.blocks() {
			r.newsExit(st, res, shadows)
		}
	}

	// 5. The BTC regime sleeve acts on its daily decision.
	if regime != nil {
		r.applyBTCRegime(st, regime, strategy.RegimeDefaults(), chk, shadows)
	}

	// 6. New trend entries, in rank order, skipping blocked ones.
	if side == "" || len(cands) == 0 {
		return st
	}
	if !entriesOK {
		st.Skipped = append(st.Skipped, stopWhy)
		return st
	}
	for _, c := range cands {
		l = f.book()
		if n := l.trendPositions(); n >= p.MaxPos {
			st.Skipped = append(st.Skipped, fmt.Sprintf("%s: the trend sleeve holds %d positions (max %d)", c.coin, n, p.MaxPos))
			break
		}
		if l.openPositions() >= f.cfg.MaxOpenPositions {
			st.Skipped = append(st.Skipped, fmt.Sprintf("%s: the firm holds %d positions (max %d)", c.coin, l.openPositions(), f.cfg.MaxOpenPositions))
			break
		}
		if f.cfg.NewsVeto && !planned[c.coin] {
			st.Skipped = append(st.Skipped, c.coin+": not event-checked this cycle (more entries were blocked or skipped than spares); next cycle")
			continue
		}
		d, skipWhy := r.ruleEntry(st, l, ser[c.coin], c.coin, side, c.why, p)
		if skipWhy != "" {
			st.Skipped = append(st.Skipped, c.coin+": "+skipWhy)
			continue
		}
		if res, ok := chk[c.coin+"|entry"]; ok {
			if res.blocks() {
				r.vetoProposal(d, res)
				shadows.add(&shadowTrade{Kind: "veto", Coin: c.coin, Side: side, Strategy: "trend", Category: res.Category, Evidence: res.Evidence, By: res.By,
					CycleID: r.c.ID, OpenedAt: time.Now(), EntryUSDT: d.Price, StopUSDT: d.Stop, BestUSDT: d.Price, SizeINR: d.Size, CostPct: f.roundTripCostPct()})
				st.Actions = append(st.Actions, "veto "+res.line())
				continue
			}
			d.Event = &res
		}
		r.deskOpen(st, l, d)
	}
	return st
}

// entriesAllowed applies the kill switches to new rules entries.
func (f *Firm) entriesAllowed(l *Ledger) (bool, string) {
	if dd := l.drawdownPct(); dd >= f.cfg.MaxDrawdownPct {
		return false, fmt.Sprintf("no entries: drawdown %.2f%% ≥ kill-switch %.1f%%", dd, f.cfg.MaxDrawdownPct)
	}
	if d := l.dailyPnLPct(); d <= -f.cfg.DailyLossLimitPct {
		return false, fmt.Sprintf("no entries: today's P&L %.2f%% breaches −%.1f%%", d, f.cfg.DailyLossLimitPct)
	}
	return true, ""
}

// roundTripCostPct is a shadow trade's round-trip cost: the fee and 5 bps
// of slippage on each side.
func (f *Firm) roundTripCostPct() float64 { return 2 * (f.cfg.FeeRate*100 + 0.05) }

func sideOf(p *model.Position) string {
	if p.Side == "short" {
		return "short"
	}
	return "long"
}

func strategyOf(p *model.Position) string {
	if p.Strategy == "" {
		return "trend"
	}
	return p.Strategy
}

// newsExit closes a rules position the event check ruled out and follows it
// on with the rules as a shadow trade.
func (r *cycleRun) newsExit(st *deskState, res checkResult, sb *shadowBook) {
	f := r.f
	pos := f.book().Desk[res.Coin]
	if pos == nil {
		return
	}
	side := "SELL"
	if pos.Side == "short" {
		side = "COVER"
	}
	o, tr, err := f.execute(r.ctx, execRequest{Coin: res.Coin, Side: side, SellFraction: 1, Source: "news_exit", Style: "standard",
		MaxSlippageBps: f.cfg.MaxSlippageBps, Note: "Event check exit: " + res.line(), ProposalID: pos.ProposalID, CycleID: r.c.ID, Book: "desk"})
	switch {
	case err != nil:
		st.Skipped = append(st.Skipped, fmt.Sprintf("%s early exit failed: %v", res.Coin, err))
		return
	case o.Status == "rejected":
		st.Skipped = append(st.Skipped, fmt.Sprintf("%s early exit rejected: %s", res.Coin, o.Reason))
		return
	}
	f.announceFill(o, tr)
	best := pos.ExtremeUSDT
	if best <= 0 {
		best = o.AvgPriceUSDT
	}
	sb.add(&shadowTrade{Kind: "exit", Coin: res.Coin, Side: sideOf(pos), Strategy: strategyOf(pos), Category: res.Category, Evidence: res.Evidence, By: res.By,
		CycleID: r.c.ID, OpenedAt: time.Now(), EntryUSDT: o.AvgPriceUSDT, StopUSDT: pos.StopUSDT, BestUSDT: best, SizeINR: o.NotionalINR})
	line := fmt.Sprintf("early exit %s %s at %.6g: %s", side, res.Coin, o.AvgPriceUSDT, res.line())
	if tr != nil {
		line += fmt.Sprintf(", realised %+.0f INR", tr.PnLINR)
	}
	st.Actions = append(st.Actions, line)
	f.memo(r.c.ID, "event_risk_officer", "all", "alert", "Event check: "+res.Coin+" closed early", line, res.Coin, "")
}

// ruleEntry is the rules' order for a new trend position at the live price,
// or why there is none.
func (r *cycleRun) ruleEntry(st *deskState, l *Ledger, se *strategy.Series, coin, side, why string, p strategy.Params) (deskOrder, string) {
	cd := r.snap.Coins[coin]
	if cd == nil || cd.PriceUSDT <= 0 || se == nil {
		return deskOrder{}, "no live price"
	}
	t := se.Last()
	px := cd.PriceUSDT
	eq := l.Equity()
	var stop, size float64
	action := "BUY"
	if side == "long" {
		stop = strategy.InitialStop(se, t, p)
		size = strategy.Size(eq, px, stop, p)
	} else {
		action = "SHORT"
		stop = strategy.ShortInitialStop(se, t, p)
		size = strategy.ShortSize(eq, px, stop, p)
	}
	if size <= 0 {
		return deskOrder{}, fmt.Sprintf("live price %.6g already beyond the stop %.6g", px, stop)
	}
	stopPct := math.Abs(px-stop) / px * 100
	return deskOrder{Coin: coin, Action: action, Price: px, Stop: stop, Size: size, Why: why, Strategy: "trend", Origin: "trend",
		Horizon: "until the trailing stop or a 30d-EMA cross", MaxWeight: p.MaxWeight,
		Rationale: fmt.Sprintf("Trend rules %s: %s. %s. Initial chandelier stop %.6g (%.1f daily ATRs, %.2f%% away) trails the best close; no profit target. Size risks %.1f%% of equity at the stop, capped at %.0f%% of equity.",
			side, why, st.RegimeText, stop, p.ATRMult, stopPct, p.RiskPct, p.MaxWeight*100),
		Checks: []model.Check{
			{Agent: "trend_trader", Name: "regime", Result: "pass", Detail: st.RegimeText},
			{Agent: "trend_trader", Name: "signal", Result: "pass", Detail: why},
			{Agent: "trend_trader", Name: "risk per position", Result: "pass", Detail: fmt.Sprintf("₹%.0f loses %.1f%% of equity (₹%.0f) at a %.2f%% stop", size, p.RiskPct, eq*p.RiskPct/100, stopPct)},
		}}, ""
}

// deskOrder is a new desk position to open.
type deskOrder struct {
	Coin, Action      string // BUY or SHORT
	Price, Stop, Size float64
	MaxWeight         float64 // the sleeve's own cap as a fraction of equity (0 = the firm's cap only)
	Strategy, Origin  string
	Why, Rationale    string
	Horizon           string
	Checks            []model.Check
	Event             *checkResult // the event check's ruling (nil: not checked)
}

// deskOpen applies the firm's hard limits to a desk order, records it as a
// pre-approved proposal and executes it.
func (r *cycleRun) deskOpen(st *deskState, l *Ledger, d deskOrder) bool {
	f := r.f
	eq := l.Equity()
	prop := &model.Proposal{CycleID: r.c.ID, CreatedAt: time.Now(), Coin: d.Coin, Action: d.Action, Origin: d.Origin, SizeINR: round2(d.Size),
		EntryUSDT: d.Price, StopUSDT: d.Stop, Horizon: d.Horizon, Status: "proposed", Rationale: d.Rationale,
		Checks: append([]model.Check{}, d.Checks...), Approvals: []model.Approval{}, RiskNotes: []string{}}
	add := func(name, result, detail string) {
		prop.Checks = append(prop.Checks, model.Check{Agent: "trend_trader", Name: name, Result: result, Detail: detail})
	}
	reject := func(reason string) bool {
		prop.Status, prop.StatusReason = "rejected", "Trend Desk: "+reason
		f.store.CreateProposal(prop)
		st.Skipped = append(st.Skipped, d.Coin+": "+reason)
		return false
	}
	if dd := l.drawdownPct(); dd >= f.cfg.MaxDrawdownPct {
		add("drawdown kill-switch", "fail", fmt.Sprintf("drawdown %.2f%% ≥ %.1f%%", dd, f.cfg.MaxDrawdownPct))
		return reject(fmt.Sprintf("drawdown %.2f%% ≥ kill-switch %.1f%%", dd, f.cfg.MaxDrawdownPct))
	}
	if dp := l.dailyPnLPct(); dp <= -f.cfg.DailyLossLimitPct {
		add("daily loss limit", "fail", fmt.Sprintf("today %.2f%%", dp))
		return reject(fmt.Sprintf("today's P&L %.2f%% breaches −%.1f%%", dp, f.cfg.DailyLossLimitPct))
	}
	sz := d.Size
	capTo := func(name string, cap float64, detail string) {
		if sz > cap {
			sz = math.Max(0, cap)
			add(name, "adjusted", detail+fmt.Sprintf(" → ₹%.0f", sz))
		} else {
			add(name, "pass", detail)
		}
	}
	posCap := f.cfg.MaxPositionPct / 100
	if d.MaxWeight > 0 {
		posCap = math.Min(posCap, d.MaxWeight)
	}
	capTo("position cap", eq*posCap, fmt.Sprintf("position ≤ %.0f%% of equity", posCap*100))
	capTo("gross exposure", eq*f.cfg.MaxExposurePct/100-l.grossExposure(), fmt.Sprintf("both books ≤ %.0f%% of equity (now %.0f%%)", f.cfg.MaxExposurePct, l.grossExposure()/eq*100))
	capTo("cash available", l.Cash*0.995, fmt.Sprintf("cash ₹%.0f (shorts post their notional as collateral)", l.Cash))
	ri := f.riskImpact(prop, sz, r.snap, l, nil)
	for i := 0; i < 20 && sz >= f.cfg.MinOrderINR && (ri.BookVaRAfterPct > f.cfg.MaxPortfolioVaRPct || ri.StressBTC10Pct > f.cfg.MaxStressLossPct); i++ {
		sz *= 0.85
		ri = f.riskImpact(prop, sz, r.snap, l, nil)
	}
	add("portfolio VaR / stress", "pass", fmt.Sprintf("book VaR95 %.2f%% (limit %.1f%%), BTC −10%% stress %.2f%% (limit %.1f%%)", ri.BookVaRAfterPct, f.cfg.MaxPortfolioVaRPct, ri.StressBTC10Pct, f.cfg.MaxStressLossPct))
	prop.Risk = ri
	if sz < f.cfg.MinOrderINR {
		return reject(fmt.Sprintf("size ₹%.0f below the ₹%.0f minimum after limits", sz, f.cfg.MinOrderINR))
	}
	prop.CurrentINR, prop.FinalINR = round2(sz), round2(sz)
	if d.Stop > 0 {
		prop.RiskINR = round2(sz * math.Abs(d.Price-d.Stop) / d.Price)
	}
	prop.Approvals = append(prop.Approvals, model.Approval{Step: 1, AgentID: "trend_trader", Role: "Trend Rules (pre-approved rules)", Model: "deterministic", Decision: "approve",
		SizeINR: round2(sz), TS: time.Now(), Comment: "Rules entry inside the rules book's mandate; hard limits checked above"})
	if d.Event != nil {
		c, a := eventApproval(*d.Event, sz)
		prop.Checks = append(prop.Checks, c)
		prop.Approvals = append(prop.Approvals, a)
	}
	f.store.CreateProposal(prop)
	o, _, err := f.execute(r.ctx, execRequest{Coin: d.Coin, Side: d.Action, SpendINR: sz, Source: d.Origin, Style: "standard", MaxSlippageBps: f.cfg.MaxSlippageBps,
		Note: prop.Rationale, ProposalID: prop.ID, CycleID: r.c.ID, StopUSDT: d.Stop, DecisionUSDT: d.Price, Book: "desk", EntryReason: d.Why, Strategy: d.Strategy})
	ok := false
	switch {
	case err != nil:
		prop.Status, prop.StatusReason = "failed", "execution failed: "+err.Error()
		st.Skipped = append(st.Skipped, d.Coin+": "+prop.StatusReason)
	case o.Status == "rejected":
		prop.Status, prop.StatusReason = "rejected", "execution rejected: "+o.Reason
		prop.OrderID = o.ID
		st.Skipped = append(st.Skipped, d.Coin+": "+prop.StatusReason)
	default:
		ok = true
		prop.Status, prop.OrderID = "executed", o.ID
		f.announceFill(o, nil)
		line := fmt.Sprintf("%s %s ₹%.0f at %.6g", d.Action, d.Coin, o.NotionalINR, o.AvgPriceUSDT)
		if d.Stop > 0 {
			line += fmt.Sprintf(", stop %.6g (%.1f%%)", d.Stop, math.Abs(d.Price-d.Stop)/d.Price*100)
		}
		st.Actions = append(st.Actions, line)
	}
	f.store.SaveProposal(prop)
	f.bus.Publish("proposal", prop)
	return ok
}

// trendSeries returns the latest series for a coin (nil if unknown).
func (f *Firm) trendSeries(coin string) *strategy.Series {
	f.trend.mu.Lock()
	defer f.trend.mu.Unlock()
	return f.trend.ser[coin]
}

// deskTradeStats summarises the desk's closed trades.
func deskTradeStats(trades []model.Trade) map[string]any {
	var n, wins int
	var pnl, gw, gl, funding float64
	for _, t := range trades {
		if t.Book != "desk" {
			continue
		}
		n++
		pnl += t.PnLINR
		funding += t.FundingINR
		if t.PnLINR > 0 {
			wins++
			gw += t.PnLINR
		} else {
			gl -= t.PnLINR
		}
	}
	out := map[string]any{"closed_trades": n, "wins": wins, "realized_inr": round2(pnl), "funding_inr": round2(funding)}
	if n > 0 {
		out["win_rate_pct"] = round2(float64(wins) / float64(n) * 100)
	}
	if gl > 0 {
		out["profit_factor"] = round2(gw / gl)
	}
	return out
}

// DeskView is the Trend Desk's page data.
func (f *Firm) DeskView() map[string]any {
	l := f.book()
	var st deskState
	f.store.GetState("trend_desk", &st)
	pos := make([]model.Position, 0, len(l.Desk))
	for _, p := range l.Desk {
		pos = append(pos, *p)
	}
	sort.Slice(pos, func(i, j int) bool { return pos[i].Qty*pos[i].LastINR > pos[j].Qty*pos[j].LastINR })
	trades, _ := f.store.ListTrades(10000)
	return map[string]any{"enabled": f.cfg.TrendDesk, "state": st, "positions": pos, "stats": deskTradeStats(trades),
		"gross_exposure_inr": round2(l.deskGross()), "value_inr": round2(l.deskValue()), "funding_inr": round2(l.FundingINR), "council": f.councilView()}
}

// deskNote tells the PM what the Trend Desk holds and how the trend filter
// treats committee buys.
func (f *Firm) deskNote(l *Ledger) string {
	if !f.cfg.TrendDesk && !f.cfg.TrendFilter {
		return ""
	}
	var held []string
	for c, p := range l.Desk {
		side := "long"
		if p.Side == "short" {
			side = "short"
		}
		held = append(held, c+" "+side)
	}
	sort.Strings(held)
	f.trend.mu.Lock()
	regime := f.trend.regime
	f.trend.mu.Unlock()
	note := fmt.Sprintf("\n- The rules book (Trend Rules) holds: %s. Those coins are off-limits to your proposals and are counted in the position slots above.", orNone(held))
	if f.cfg.TrendFilter {
		note += fmt.Sprintf(" Trend filter (hard check in the risk engine): a new BUY needs the coin above its 30-day EMA, and while the BTC regime is risk-off no committee BUY passes. BTC regime now: %s.", strings.ReplaceAll(orNone([]string{regime}), "_", "-"))
	}
	return note
}

// trendPositions counts the alt trend sleeve's positions; the BTC regime
// sleeve's position has its own allocation and does not take one of its slots.
func (l *Ledger) trendPositions() int {
	n := 0
	for _, p := range l.Desk {
		if p.Strategy != "btc_regime" {
			n++
		}
	}
	return n
}

// buyGate is the trend filter's verdict on this cycle's BUY candidates, so the
// PM and the systematic sleeve are not offered buys the risk engine rejects.
type buyGate struct {
	riskOff string            // the BTC regime reason when no committee BUY can pass
	blocked map[string]string // coin → reason
}

func (r *cycleRun) buyGate() buyGate {
	g := buyGate{blocked: map[string]string{}}
	f := r.f
	if !f.cfg.TrendFilter {
		return g
	}
	coins := append([]string{}, r.held...)
	for _, i := range r.ideas {
		coins = append(coins, i.Coin)
	}
	coins = append(coins, r.candidates...)
	for _, c := range coins {
		if _, done := g.blocked[c]; done {
			continue
		}
		ok, why := f.trendGate(c)
		if ok {
			continue
		}
		if strings.HasPrefix(why, "BTC regime is risk-off") {
			g.riskOff = why
		}
		g.blocked[c] = why
	}
	return g
}

func (g buyGate) ok(coin string) bool { _, b := g.blocked[coin]; return !b }

func (g buyGate) coins() []string {
	var cs []string
	for c := range g.blocked {
		cs = append(cs, c)
	}
	sort.Strings(cs)
	return cs
}

func (g buyGate) summary() string {
	if g.riskOff != "" {
		return "BTC regime is risk-off"
	}
	return "below their 30-day EMA: " + strings.Join(g.coins(), ", ")
}

// instruction tells the PM which BUYs the trend filter will reject.
func (g buyGate) instruction() string {
	if g.riskOff != "" {
		return "No BUY can pass this cycle (trend filter, a hard check in the risk engine): " + g.riskOff + ". Propose only SELLs that the position reviews or the Risk Allocator justify, or nothing; do not propose BUYs or adds."
	}
	var parts []string
	for _, c := range g.coins() {
		parts = append(parts, c+" ("+g.blocked[c]+")")
	}
	return "The trend filter (a hard check in the risk engine) rejects a BUY or an add in: " + strings.Join(parts, "; ") + ". Do not propose them; they are left out of the Risk Allocator's plan and the sizing calculator."
}
