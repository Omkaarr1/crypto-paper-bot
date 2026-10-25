package firm

import (
	"context"
	"os"
	"testing"
	"time"

	"cryptofirm/internal/market"
	"cryptofirm/internal/model"
	"cryptofirm/internal/strategy"
)

// A desk short: collateral posted, gain when the price falls, the books
// reconcile and the P&L identity holds through funding and the cover.
func TestDeskShortCashFlowsAndReconciliation(t *testing.T) {
	f := newTestFirm(t)
	const rate = 90.0
	short, _, err := f.fill(execRequest{Coin: "SOL", Side: "SHORT", SpendINR: 9000, Source: "trend_desk", StopUSDT: 110, DecisionUSDT: 100, MaxSlippageBps: 50, Book: "desk"}, book(100, 0.2), rate)
	if err != nil || short.Status != "filled" {
		t.Fatalf("short: %v %+v", err, short)
	}
	pos := f.ledger.Desk["SOL"]
	if pos == nil || pos.Side != "short" || len(f.ledger.Positions) != 0 {
		t.Fatalf("the short must sit in the desk book only: %+v", f.ledger)
	}
	near(t, "cash posts notional + fee", f.ledger.Cash, 100000-short.NotionalINR-short.FeeINR, 1e-6)
	near(t, "sold at the bid: slippage cost", short.SlipCostINR, 0.1*short.FilledQty*rate, 1e-6)
	if ok, note := f.confirm(short); !ok {
		t.Errorf("short confirmation failed: %s", note)
	}

	// Price falls 10%: the short gains about 10% of its notional.
	f.ledger.mark(map[string]float64{"SOL": 90}, rate)
	gain := (pos.AvgEntryUSDT - 90) * pos.Qty * rate
	near(t, "unrealised = gain − entry fee", pos.UnrealizedINR, gain-short.FeeINR, 1e-6)
	if chk := f.pnlCheck(); chk["breaks"].(int) != 0 {
		t.Errorf("P&L check breaks with an open short: %v", chk["details"])
	}

	// Funding: Binance's settlements after entry (here a 4-hour schedule),
	// each at its own rate and mark; a positive rate pays the short.
	ctx := context.Background()
	pos.OpenedAt = time.Now().Add(-9 * time.Hour)
	settled := []market.FundingEvent{{Time: pos.OpenedAt.Add(time.Hour), RatePct: 0.01, MarkUSDT: 92}, {Time: pos.OpenedAt.Add(5 * time.Hour), RatePct: -0.005, MarkUSDT: 90}}
	f.fundingFeed = func(_ context.Context, coin string, since time.Time) ([]market.FundingEvent, bool, error) {
		var out []market.FundingEvent
		for _, e := range settled {
			if coin == "SOL" && e.Time.After(since) {
				out = append(out, e)
			}
		}
		return out, true, nil
	}
	// What the previous rule (one rate per 8 hours) had booked is replaced.
	const old = 1.23
	pos.FundingINR, f.ledger.FundingINR = old, old
	f.ledger.Cash, f.ledger.RealizedINR = f.ledger.Cash+old, f.ledger.RealizedINR+old
	f.accrueFunding(ctx)
	wantFunding := pos.Qty*92*rate*0.01/100 + pos.Qty*90*rate*-0.005/100
	near(t, "funding = the settlements since entry", f.ledger.Desk["SOL"].FundingINR, wantFunding, 1e-6)
	near(t, "the firm's funding", f.ledger.FundingINR, wantFunding, 1e-6)
	if chk := f.pnlCheck(); chk["breaks"].(int) != 0 {
		t.Errorf("P&L check breaks after funding: %v", chk["details"])
	}
	f.accrueFunding(ctx) // same hour: not run again
	f.ledger.LastFundingAt = time.Time{}
	f.accrueFunding(ctx) // a later hour with no new settlement
	near(t, "each settlement booked once", f.ledger.FundingINR, wantFunding, 1e-9)

	cover, tr, err := f.fill(execRequest{Coin: "SOL", Side: "COVER", SellFraction: 1, Source: "trail_stop", DecisionUSDT: 90, MaxSlippageBps: 50, Book: "desk"}, book(90, 0.2), rate)
	if err != nil || cover.Status != "filled" || tr == nil {
		t.Fatalf("cover: %v %+v", err, cover)
	}
	if len(f.ledger.Desk) != 0 {
		t.Fatalf("the short must be closed")
	}
	if tr.Side != "short" || tr.Book != "desk" || !tr.Reviewed {
		t.Errorf("trade must be tagged as a reviewed desk short: %+v", tr)
	}
	near(t, "attribution: market − execution − fees + funding = P&L", tr.MarketPnLINR-tr.ExecCostINR-tr.FeesINR+tr.FundingINR, tr.PnLINR, 1e-6)
	if tr.PnLINR <= 0 {
		t.Errorf("a short covered 10%% lower must make money: %+v", tr)
	}
	near(t, "equity identity", f.ledger.Equity()-100000, f.ledger.RealizedINR, 1e-6)
	if ok, note := f.confirm(cover); !ok {
		t.Errorf("cover confirmation failed: %s", note)
	}
	if rec := f.reconcile(); rec["breaks"].(int) != 0 {
		t.Errorf("reconciliation breaks: %v", rec["details"])
	}
	if chk := f.pnlCheck(); chk["breaks"].(int) != 0 {
		t.Errorf("P&L check breaks after the cover: %v", chk["details"])
	}
}

// A desk long and a committee long live in separate books; limits count both.
func TestDeskBookIsSeparateButCountedInLimits(t *testing.T) {
	f := newTestFirm(t)
	const rate = 90.0
	if _, _, err := f.fill(execRequest{Coin: "ETH", Side: "BUY", SpendINR: 20000, Source: "trend_desk", StopUSDT: 90, MaxSlippageBps: 50, Book: "desk"}, book(100, 0.2), rate); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.fill(execRequest{Coin: "SOL", Side: "BUY", SpendINR: 10000, Source: "committee", StopUSDT: 95, TargetUSDT: 110, MaxSlippageBps: 50}, book(100, 0.2), rate); err != nil {
		t.Fatal(err)
	}
	l := f.book()
	if l.Desk["ETH"] == nil || l.Positions["ETH"] != nil || l.Positions["SOL"] == nil {
		t.Fatalf("books mixed up: desk %v main %v", l.Desk, l.Positions)
	}
	if l.openPositions() != 2 || l.grossExposure() < 29000 {
		t.Errorf("limits must count both books: %d positions, gross %.0f", l.openPositions(), l.grossExposure())
	}
	// A committee BUY in the desk's coin is refused.
	p := &model.Proposal{Action: "BUY", Coin: "ETH", EntryUSDT: 100, StopUSDT: 95, TargetUSDT: 110, SizeINR: 5000, RewardRisk: 2}
	snap := testSnapshot()
	if c := snap.Coins["ETH"]; c != nil {
		c.UpdatedAt = time.Now()
	}
	if f.riskEngine(p, snap, l, nil, 0) {
		t.Errorf("the risk engine must refuse a committee buy of a desk coin")
	}
	// A desk SELL of ETH does not touch the committee book.
	if _, _, err := f.fill(execRequest{Coin: "ETH", Side: "SELL", SellFraction: 1, Source: "trend_exit", MaxSlippageBps: 50, Book: "desk"}, book(101, 0.2), rate); err != nil {
		t.Fatal(err)
	}
	if f.ledger.Desk["ETH"] != nil || f.ledger.Positions["SOL"] == nil {
		t.Errorf("desk exit must close only the desk position")
	}
	if rec := f.reconcile(); rec["breaks"].(int) != 0 {
		t.Errorf("reconciliation breaks: %v", rec["details"])
	}
}

// The committee trend filter: no longs while BTC is risk-off, none in a coin
// under its 30-day EMA.
func TestTrendGate(t *testing.T) {
	f := newTestFirm(t)
	if ok, _ := f.trendGate("SOL"); !ok {
		t.Fatalf("without trend data the gate passes")
	}
	p := strategy.Defaults()
	up, down := trend(1500, 0.0008, 0.002, 1), trend(1500, -0.0008, 0.002, 2)
	f.trend.ser = map[string]*strategy.Series{"BTC": strategy.Compute(up, p), "SOL": strategy.Compute(up, p), "ADA": strategy.Compute(down, p)}
	if ok, why := f.trendGate("SOL"); !ok {
		t.Errorf("an uptrending coin in a risk-on market passes: %s", why)
	}
	if ok, _ := f.trendGate("ADA"); ok {
		t.Errorf("a coin under its 30d EMA is refused")
	}
	f.trend.ser["BTC"] = strategy.Compute(down, p)
	if ok, _ := f.trendGate("SOL"); ok {
		t.Errorf("no committee longs while BTC is risk-off")
	}
}

// Candle history merges by open time and replaces the bar that was forming.
func TestMergeCandles(t *testing.T) {
	old := trend(10, 0, 0.01, 3)
	upd := trend(12, 0, 0.01, 4)
	for i := range upd {
		upd[i].OpenTime = old[0].OpenTime.Add(time.Duration(i+5) * time.Hour)
	}
	got := mergeCandles(append(old[:0:0], old...), upd)
	if len(got) != 17 {
		t.Fatalf("want 17 bars (10 old + 7 new), got %d", len(got))
	}
	if got[9].Close != upd[4].Close {
		t.Errorf("the bar at the same open time must be replaced by the fresher one")
	}
	for i := 1; i < len(got); i++ {
		if !got[i].OpenTime.After(got[i-1].OpenTime) {
			t.Fatalf("bars out of order at %d", i)
		}
	}
	now := got[len(got)-1].OpenTime.Add(30 * time.Minute)
	if c := closedBars(got, now); len(c) != 16 {
		t.Errorf("the forming bar must be dropped: %d", len(c))
	}
}

// TestDeskLiveRoundTrip drives one desk short through the real pipeline
// against Binance's live order book: sizing, VaR/stress, execution, then a
// desk run that manages it. Opt-in (network): DESK_LIVE=1 go test -run DeskLive
func TestDeskLiveRoundTrip(t *testing.T) {
	if os.Getenv("DESK_LIVE") == "" {
		t.Skip("set DESK_LIVE=1 to run against the live market")
	}
	f := newTestFirm(t)
	f.mkt = market.NewClient("USDT")
	f.cfg.TrendDesk, f.cfg.TrendShorts, f.cfg.TrendFilter = true, true, true
	f.cfg.TrendATRMult, f.cfg.TrendRiskPct, f.cfg.TrendMaxPositions, f.cfg.TrendMaxWeightPct = 4, 1, 10, 20
	f.cfg.MaxOpenPositions = 20
	ctx := context.Background()
	coins := []string{"BTC", "SOL", "ETH"}
	snap, err := f.mkt.BuildSnapshot(ctx, coins)
	if err != nil {
		t.Fatal(err)
	}
	ser, _, err := f.trendHistory(ctx, coins)
	if err != nil {
		t.Fatal(err)
	}
	c := &model.Cycle{StartedAt: time.Now(), Status: "running"}
	f.store.CreateCycle(c)
	r := &cycleRun{f: f, ctx: ctx, c: c, snap: snap}
	st := &deskState{Regime: "forced_short", RegimeText: "test: forced short"}
	d, why := r.ruleEntry(st, f.book(), ser["SOL"], "SOL", "short", "test entry", f.trendParams())
	if why != "" {
		t.Fatalf("no rules order: %s", why)
	}
	r.deskOpen(st, f.book(), d)
	t.Logf("actions %v skipped %v", st.Actions, st.Skipped)
	pos := f.book().Desk["SOL"]
	if pos == nil || pos.Side != "short" {
		t.Fatalf("no desk short opened: %v", st.Skipped)
	}
	props, _ := f.store.ListProposals(c.ID, "", 10)
	if len(props) != 1 || props[0].Status != "executed" || props[0].Action != "SHORT" || props[0].Risk == nil {
		t.Fatalf("proposal record: %+v", props)
	}
	t.Logf("short %.4f SOL at %.4f, stop %.4f, exposure ₹%.0f, VaR after %.2f%%, stress %.2f%%", pos.Qty, pos.AvgEntryUSDT, pos.StopUSDT, pos.Qty*pos.LastINR, props[0].Risk.BookVaRAfterPct, props[0].Risk.StressBTC10Pct)
	risk := (pos.StopUSDT - pos.AvgEntryUSDT) * pos.Qty * pos.LastINR / pos.LastUSDT
	near(t, "loss at the stop ≈ 1% of equity", risk, 1000, 150)

	// A desk run manages the short (trail or cover) and records its state.
	r.snap = snap
	out := r.runTrendDesk()
	t.Logf("desk run: %s | actions %v | skipped %v", out.RegimeText, out.Actions, out.Skipped)
	if rec := f.reconcile(); rec["breaks"].(int) != 0 {
		t.Errorf("reconciliation breaks: %v", rec["details"])
	}
	if chk := f.pnlCheck(); chk["breaks"].(int) != 0 {
		t.Errorf("P&L check breaks: %v", chk["details"])
	}
	if p := f.book().Desk["SOL"]; p != nil && p.StopUSDT > pos.StopUSDT+1e-9 {
		t.Errorf("a short's trailing stop must never rise: %.6g → %.6g", pos.StopUSDT, p.StopUSDT)
	}
}

// TestBTCRegimeLive runs the regime sleeve against the live market on a test
// book and prints today's decision. Opt-in: DESK_LIVE=1 go test -run BTCRegimeLive -v
func TestBTCRegimeLive(t *testing.T) {
	if os.Getenv("DESK_LIVE") == "" {
		t.Skip("set DESK_LIVE=1 to run against the live market")
	}
	f := newTestFirm(t)
	f.mkt = market.NewClient("USDT")
	f.cfg.BTCRegime, f.cfg.BTCRegimeAllocPct, f.cfg.MaxOpenPositions = true, 50, 20
	ctx := context.Background()
	snap, err := f.mkt.BuildSnapshot(ctx, []string{"BTC", "ETH"})
	if err != nil {
		t.Fatal(err)
	}
	c := &model.Cycle{StartedAt: time.Now(), Status: "running"}
	f.store.CreateCycle(c)
	r := &cycleRun{f: f, ctx: ctx, c: c, snap: snap}
	st := &deskState{}
	v := r.btcRegimeSignal()
	r.applyBTCRegime(st, v, strategy.RegimeDefaults(), nil, &shadowBook{})
	t.Logf("day close %s | %s", v.DayClose.Format(time.RFC3339), v.Why)
	t.Logf("holding %s | sleeve ₹%.0f | action %q | skipped %v", v.Holding, v.SleeveINR, v.Action, st.Skipped)
	pos := f.book().Desk["BTC"]
	switch v.Signal.Want {
	case 0:
		if pos != nil {
			t.Errorf("cash regime must not hold BTC")
		}
	default:
		if pos == nil || pos.Strategy != "btc_regime" || (v.Signal.Want < 0) != (pos.Side == "short") {
			t.Fatalf("regime %d must hold a matching desk position: %+v", v.Signal.Want, pos)
		}
		t.Logf("opened %s ₹%.0f (%.1f%% of equity)", pos.Side, pos.Qty*pos.LastINR, pos.Qty*pos.LastINR/f.book().Equity()*100)
		again := r.btcRegimeSignal()
		r.applyBTCRegime(&deskState{}, again, strategy.RegimeDefaults(), nil, &shadowBook{})
		if again.Action != "" {
			t.Errorf("a second run on the same day must not trade: %s", again.Action)
		}
	}
	if rec := f.reconcile(); rec["breaks"].(int) != 0 {
		t.Errorf("reconciliation breaks: %v", rec["details"])
	}
}

// TestBTCRegimeTransitionsLive forces the sleeve through short → cash → long
// → long (no change) against the live BTC order book. Opt-in: DESK_LIVE=1.
func TestBTCRegimeTransitionsLive(t *testing.T) {
	if os.Getenv("DESK_LIVE") == "" {
		t.Skip("set DESK_LIVE=1 to run against the live market")
	}
	f := newTestFirm(t)
	f.mkt = market.NewClient("USDT")
	f.cfg.BTCRegime, f.cfg.BTCRegimeAllocPct, f.cfg.MaxOpenPositions = true, 50, 20
	ctx := context.Background()
	snap, err := f.mkt.BuildSnapshot(ctx, []string{"BTC", "ETH"})
	if err != nil {
		t.Fatal(err)
	}
	c := &model.Cycle{StartedAt: time.Now(), Status: "running"}
	f.store.CreateCycle(c)
	r := &cycleRun{f: f, ctx: ctx, c: c, snap: snap}
	p := strategy.RegimeDefaults()
	step := func(want int) *btcRegimeView {
		st := &deskState{}
		v := &btcRegimeView{AllocPct: 50, Holding: "cash", Signal: strategy.RegimeSignal{Ready: true, Want: want, Trend: want, Frac: 0.6, Vol: 0.5}}
		r.applyBTCRegime(st, v, p, nil, &shadowBook{})
		t.Logf("want %+d → holding %s | %s | skipped %v", want, v.Holding, v.Action, st.Skipped)
		return v
	}
	if v := step(-1); v.Holding != "short" {
		t.Fatalf("want short, holding %s", v.Holding)
	}
	pos := f.book().Desk["BTC"]
	// 60% of a 50% sleeve = 30% of equity, cut to the firm's 25% position cap.
	near(t, "short exposure ≈ 25% of equity", pos.Qty*pos.LastINR/f.book().Equity(), 0.25, 0.02)
	if v := step(0); v.Holding != "cash" || f.book().Desk["BTC"] != nil {
		t.Fatalf("cash must close the short")
	}
	if v := step(1); v.Holding != "long" {
		t.Fatalf("want long, holding %s", v.Holding)
	}
	if v := step(1); v.Action != "" {
		t.Errorf("an unchanged regime must not trade: %s", v.Action)
	}
	if v := step(-1); v.Holding != "short" || f.book().Desk["BTC"].Side != "short" {
		t.Fatalf("a flip must sell the long and open a short")
	}
	if rec := f.reconcile(); rec["breaks"].(int) != 0 {
		t.Errorf("reconciliation breaks: %v", rec["details"])
	}
	if chk := f.pnlCheck(); chk["breaks"].(int) != 0 {
		t.Errorf("P&L check breaks: %v", chk["details"])
	}
	trades, _ := f.store.ListTrades(10)
	for _, tr := range trades {
		if tr.Book != "desk" || tr.ExitReason != "regime_exit" {
			t.Errorf("regime trades must be desk trades exiting on the regime: %+v", tr)
		}
	}
}

func TestCountRulesTrades(t *testing.T) {
	f := newTestFirm(t)
	c := &model.Cycle{StartedAt: time.Now(), Status: "running"}
	f.store.CreateCycle(c)
	r := &cycleRun{f: f, c: c}
	for _, req := range []execRequest{
		{Coin: "SOL", Side: "SHORT", SpendINR: 9000, Source: "trend_desk", StopUSDT: 110, DecisionUSDT: 100, MaxSlippageBps: 50, Book: "desk", CycleID: c.ID},
		{Coin: "ETH", Side: "BUY", SpendINR: 5000, Source: "committee", StopUSDT: 90, DecisionUSDT: 100, MaxSlippageBps: 50, CycleID: c.ID},
		{Coin: "ADA", Side: "SHORT", SpendINR: 9000, Source: "trend_desk", StopUSDT: 110, DecisionUSDT: 100, MaxSlippageBps: 50, Book: "desk", CycleID: c.ID + 1},
	} {
		if o, _, err := f.fill(req, book(100, 0.2), 90); err != nil || o.Status != "filled" {
			t.Fatalf("%s fill: %v %+v", req.Coin, err, o)
		}
	}
	r.countRulesTrades()
	if got := r.c.Stats.RulesTrades; got != 1 {
		t.Errorf("rules trades = %d, want 1 (the committee buy and another cycle's short do not count)", got)
	}
	if r.c.Stats.Executed != 0 {
		t.Errorf("committee executed count must stay %d", r.c.Stats.Executed)
	}
}
