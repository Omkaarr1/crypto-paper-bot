package firm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"
	"testing"
	"time"

	"cryptofirm/internal/config"
	"cryptofirm/internal/events"
	"cryptofirm/internal/llm"
	"cryptofirm/internal/market"
	"cryptofirm/internal/model"
	"cryptofirm/internal/store"
)

func testConfig() config.Config {
	return config.Config{
		FirmName: "Test", StartingCapitalINR: 100000, QuoteAsset: "USDT", LLMMode: "mock",
		MaxPositionPct: 25, MaxExposurePct: 80, MaxRiskPerTradePct: 2, MinRewardRisk: 1.0, MaxDrawdownPct: 15,
		DailyLossLimitPct: 5, MaxOpenPositions: 6, MinOrderINR: 1000, MinStopPct: 0.5, MaxStopPct: 15, FeeRate: 0.001,
		MaxSlippageBps: 50, MinVolumeUSDT: 5e6, StopCooldown: 2 * time.Hour, MaxTradesPerDay: 20,
		PositionVolTargetPct: 1, MaxPortfolioVaRPct: 6, MaxStressLossPct: 12, MCPaths: 2000, MCHorizon: 48,
		OrderTTL: 30 * time.Minute, LatencySigmas: 3, MaxDriftOfStop: 0.25, MinLatencyMin: 15, MaxFollowUps: 4,
		DriftShrink: 0.35, TimeStop: true, LLMRetries: 3, LLMRetryBackoff: time.Millisecond, MinTargetProb: 0.20, MaxTimeoutProb: 0.65,
		MaxTargetSigma: 2.5, VaRBudgetMultiple: 1.5, ConsensusMinEV: 0.10, MinConfirmScore: 0.5,
		SystematicSleeve: true, SystematicMinEV: 0.25, SystematicSizeFraction: 0.5, SystematicMaxPerCycle: 2,
	}
}

func newTestFirm(t *testing.T) *Firm {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := testConfig()
	org := newOrg("claude-haiku-5-5", "claude-haiku-5-5", "xhigh", nil)
	return &Firm{cfg: cfg, store: st, bus: events.NewBus(), org: org, gate: newGate(org), ev: newEvidence(t.TempDir(), org),
		ledger: newLedger(cfg.StartingCapitalINR), lastWork: map[string]workNote{}, sem: make(chan struct{}, 1)}
}

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s = %v, want %v (±%v)", name, got, want, tol)
	}
}

// ---------- Portfolio manager: the document's worked examples ----------

// §18.1: entry $100, target $115, stop $95, P(win) 45% → 3:1, EV $4/share, break-even 25%.
func TestDocExampleRiskReward(t *testing.T) {
	p := &model.Proposal{Action: "BUY", EntryUSDT: 100, TargetUSDT: 115, StopUSDT: 95, WinProb: 0.45, SizeINR: 10000}
	computeEconomics(p)
	near(t, "reward-to-risk", p.RewardRisk, 3, 1e-9)
	near(t, "EV % of entry ($4 on $100, after 0.2% fees)", p.EVPct, 4-0.2, 1e-9)
	near(t, "break-even probability incl. fees", p.BreakEvenProb, 0.26, 1e-9)
	near(t, "stop-only break-even incl. fees", p.BreakEvenStopOnly, 0.26, 1e-9)
	near(t, "loss at stop on ₹10,000", p.RiskINR, 500, 1e-9)
}

// §19: risk budget ₹10 lakh ÷ planned loss ₹20 per unit = 50,000 units.
func TestDocExamplePositionSizing(t *testing.T) {
	f := newTestFirm(t)
	equity := 5_00_00_000.0 // 2% of ₹5 crore = ₹10 lakh risk budget
	s := f.sizingRef(equity, 1, 520, 500, 0.05, 2, 0)
	near(t, "risk budget", s.RiskBudgetINR, 10_00_000, 1e-6)
	near(t, "loss per unit", s.LossPerUnitINR, 20, 1e-9)
	near(t, "quantity", s.QtyByRisk, 50_000, 1e-6)
	near(t, "size by risk", s.SizeByRiskINR, 50_000*520, 1e-3)
	if s.RecommendedINR > s.SizeByRiskINR || s.RecommendedINR > s.PositionCapINR {
		t.Errorf("recommended %v exceeds a binding constraint", s.RecommendedINR)
	}
}

// ---------- Trader, operations, finance: fills, TCA, attribution, identities ----------

func book(mid, spread float64) market.Book {
	var b market.Book
	for i := 0; i < 20; i++ {
		b.Bids = append(b.Bids, market.Level{Price: mid - spread/2 - float64(i)*0.01, Qty: 50})
		b.Asks = append(b.Asks, market.Level{Price: mid + spread/2 + float64(i)*0.01, Qty: 50})
	}
	return b
}

func TestWalkVWAPAndSlippageLimit(t *testing.T) {
	asks := []market.Level{{Price: 100, Qty: 1}, {Price: 101, Qty: 1}, {Price: 102, Qty: 5}}
	q, n, used := walk(asks, 201.5, 0, 1e9, true)
	near(t, "notional", n, 201.5, 1e-9)
	near(t, "qty", q, 2+0.5/102, 1e-12)
	if used != 3 {
		t.Errorf("levels used = %d, want 3", used)
	}
	q, n, _ = walk(asks, 1000, 0, 101.5, true) // limit stops before 102
	near(t, "qty within limit", q, 2, 1e-12)
	near(t, "notional within limit", n, 201, 1e-12)
}

func TestFillTCAAttributionAndReconciliation(t *testing.T) {
	f := newTestFirm(t)
	const rate = 90.0
	buy, _, err := f.fill(execRequest{Coin: "SOL", Side: "BUY", SpendINR: 20000, Source: "committee", DecisionUSDT: 99.8, StopUSDT: 95, TargetUSDT: 110,
		PMWinProb: 0.5, MechWinProb: 0.4, MaxSlippageBps: 50}, book(100, 0.2), rate)
	if err != nil || buy.Status != "filled" {
		t.Fatalf("buy: %v %+v", err, buy)
	}
	near(t, "cash after buy", f.ledger.Cash, 100000-20000, 0.01)
	near(t, "notional = qty × price", buy.FilledQty*buy.AvgPriceINR, buy.NotionalINR, 1e-6)
	near(t, "fee = 0.1% × notional", buy.FeeINR, buy.NotionalINR*0.001, 1e-9)
	near(t, "implementation shortfall = delay + slippage + fees", buy.ImplShortfall, buy.DelayCostINR+buy.SlipCostINR+buy.FeeINR, 1e-9)
	near(t, "delay cost", buy.DelayCostINR, (100-99.8)*buy.FilledQty*rate, 1e-6)
	if ok, note := f.confirm(buy); !ok {
		t.Errorf("buy confirmation failed: %s", note)
	}

	// Mark at 104, then check equity − capital = realised + unrealised.
	f.ledger.mark(map[string]float64{"SOL": 104}, rate)
	chk := f.pnlCheck()
	if chk["breaks"].(int) != 0 {
		t.Errorf("P&L check breaks after buy: %v", chk["details"])
	}

	sell, tr, err := f.fill(execRequest{Coin: "SOL", Side: "SELL", SellFraction: 1, Source: "take_profit", MaxSlippageBps: 50}, book(105, 0.2), rate)
	if err != nil || sell.Status != "filled" || tr == nil {
		t.Fatalf("sell: %v %+v", err, sell)
	}
	if len(f.ledger.Positions) != 0 {
		t.Errorf("position should be closed")
	}
	near(t, "attribution: market − execution − fees = P&L", tr.MarketPnLINR-tr.ExecCostINR-tr.FeesINR, tr.PnLINR, 1e-6)
	near(t, "market P&L mid-to-mid", tr.MarketPnLINR, (105-100)*buy.FilledQty*rate, 1e-6)
	near(t, "book realised = trade P&L", f.ledger.RealizedINR, tr.PnLINR, 1e-6)
	near(t, "equity identity", f.ledger.Equity()-100000, f.ledger.RealizedINR, 1e-6)
	if !tr.TargetHit || tr.PMWinProb != 0.5 || tr.MechWinProb != 0.4 {
		t.Errorf("forecast/outcome not carried to the trade: %+v", tr)
	}
	if ok, note := f.confirm(sell); !ok {
		t.Errorf("sell confirmation failed: %s", note)
	}
	if rec := f.reconcile(); rec["breaks"].(int) != 0 {
		t.Errorf("reconciliation breaks: %v", rec["details"])
	}
	if chk := f.pnlCheck(); chk["breaks"].(int) != 0 {
		t.Errorf("P&L check breaks after sell: %v", chk["details"])
	}
	m := f.Metrics()
	near(t, "calibration actual hit rate", m.ActualHitPct, 100, 1e-9)
	near(t, "calibration Brier (PM)", m.BrierPM, 0.25, 1e-9)
}

func TestConfirmationCatchesBadRecords(t *testing.T) {
	f := newTestFirm(t)
	o := &model.Order{Status: "filled", FilledQty: 2, AvgPriceUSDT: 10, AvgPriceINR: 900, USDTINR: 90, NotionalINR: 1900, FeeINR: 1.9, MaxSlippageBps: 50}
	o.ImplShortfall = o.FeeINR
	if ok, note := f.confirm(o); ok || !strings.Contains(note, "notional") {
		t.Errorf("expected a notional break, got ok=%v %q", ok, note)
	}
}

// ---------- Quant: back-tests ----------

func trend(n int, drift, noise float64, seed int64) []market.Candle {
	rng := rand.New(rand.NewSource(seed))
	cs := make([]market.Candle, n)
	p := 100.0
	t0 := time.Now().Add(-time.Duration(n) * time.Hour)
	for i := range cs {
		o := p
		p *= 1 + drift + noise*rng.NormFloat64()
		hi, lo := math.Max(o, p)*(1+noise/2), math.Min(o, p)*(1-noise/2)
		cs[i] = market.Candle{Open: o, High: hi, Low: lo, Close: p, OpenTime: t0.Add(time.Duration(i) * time.Hour)}
	}
	return cs
}

func TestFirstPassageFollowsTrend(t *testing.T) {
	up := trend(800, 0.002, 0.003, 1)
	down := trend(800, -0.002, 0.003, 2)
	tu, su, evu, _ := firstPassage(up, 0.02, 0.02, 48)
	td, sd, evd, _ := firstPassage(down, 0.02, 0.02, 48)
	if evu <= 0 || evd >= 0 {
		t.Errorf("EV should follow the trend: up %.2f%%, down %.2f%%", evu, evd)
	}
	if tu <= su || sd <= td {
		t.Errorf("uptrend target %.2f vs stop %.2f; downtrend target %.2f vs stop %.2f", tu, su, td, sd)
	}
}

func TestSimilarSetupBacktest(t *testing.T) {
	m := &model.MathSheet{}
	setupBacktest(m, trend(800, 0.002, 0.003, 3), 0.02, 0.02, 48)
	if m.SetupSamples < 20 || m.SetupTargetFirst <= m.SetupStopFirst || m.SetupEVPct <= 0 {
		t.Errorf("uptrend similar-setup test should be positive: %+v", m)
	}
}

func TestVaRES(t *testing.T) {
	pnl := make([]float64, 100)
	for i := range pnl {
		pnl[i] = float64(i - 50) // −50 … +49
	}
	v, es := varES(pnl)
	near(t, "VaR95", v, 45, 1e-9) // 6th worst = −45
	near(t, "ES95", es, 48, 1e-9) // mean of −50…−46
}

// ---------- Researcher: target plausibility; profit engine: optimiser ----------

func coinFrom(cs []market.Candle, coin string) *market.CoinData {
	closes := market.Closes(cs)
	last := closes[len(closes)-1]
	return &market.CoinData{Coin: coin, PriceUSDT: last, Candles: cs, Returns: market.Returns(closes), ATRPct: market.ATR(cs, 14) / last * 100,
		EMA50: market.EMA(closes, 50)[len(closes)-1], UpdatedAt: time.Now(), QuoteVol24h: 1e8}
}

func TestOptimizerAndTargetCheck(t *testing.T) {
	f := newTestFirm(t)
	cs := trend(900, 0.0015, 0.004, 4)
	cd := coinFrom(cs, "SOL")
	m := f.optimizeLevels(cd, cs)
	if !m.Optimized || m.GridTested == 0 || len(m.Grid) == 0 {
		t.Fatalf("optimiser did not run: %+v", m)
	}
	for _, g := range m.Grid[1:] {
		if g.Score > m.Grid[0].Score {
			t.Errorf("grid not sorted by score")
		}
	}
	if m.OpportunityScore <= 0 || m.Mechanical != "favorable" {
		t.Errorf("uptrend should yield positive blended EV: score %v, %s (%s)", m.OpportunityScore, m.Mechanical, m.MechanicalReason)
	}
	rng := rand.New(rand.NewSource(1))
	m2 := &model.MathSheet{}
	targetCheck(m2, cs, cd.Returns, cd.PriceUSDT, cd.PriceUSDT*1.01, 24, rng)
	m3 := &model.MathSheet{}
	targetCheck(m3, cs, cd.Returns, cd.PriceUSDT, cd.PriceUSDT*1.30, 24, rng)
	if !(m2.MCProbReachTarget > m3.MCProbReachTarget && m2.TargetSigma < m3.TargetSigma) {
		t.Errorf("a nearer target must be more reachable: +1%% → %.2f (%.1fσ), +30%% → %.2f (%.1fσ)", m2.MCProbReachTarget, m2.TargetSigma, m3.MCProbReachTarget, m3.TargetSigma)
	}
}

// ---------- Risk analyst & risk controls ----------

func testSnapshot() *market.Snapshot {
	btc := coinFrom(trend(300, 0.0005, 0.006, 5), "BTC")
	sol := coinFrom(trend(300, 0.0005, 0.009, 6), "SOL")
	return &market.Snapshot{At: time.Now(), USDTINR: 90, Coins: map[string]*market.CoinData{"BTC": btc, "SOL": sol}}
}

func TestRiskImpactAndLimits(t *testing.T) {
	f := newTestFirm(t)
	snap := testSnapshot()
	price := snap.Coins["SOL"].PriceUSDT
	p := &model.Proposal{Coin: "SOL", Action: "BUY", EntryUSDT: price, StopUSDT: price * 0.95, TargetUSDT: price * 1.10, WinProb: 0.5, SizeINR: 10000, CreatedAt: time.Now()}
	computeEconomics(p)
	ri := f.riskImpact(p, 10000, snap, f.ledger, nil)
	near(t, "loss at stop incl. round-trip fees", ri.LossAtStopINR, 10000*0.05+10000*0.002, 1e-6)
	if ri.BookVaRBeforeINR != 0 || ri.BookVaRAfterINR <= 0 || ri.MarginalVaRINR != ri.BookVaRAfterINR {
		t.Errorf("empty book → marginal VaR equals VaR after: %+v", ri)
	}
	near(t, "stress all −20%", ri.StressCrash20INR, -2000, 1e-6)

	if !f.riskEngine(p, snap, f.ledger, map[string]float64{}, 0) {
		t.Fatalf("expected the trade to pass hard limits: %s", p.StatusReason)
	}
	if p.Risk == nil || p.CurrentINR > 10000 {
		t.Errorf("risk impact missing or size grew: %+v", p)
	}

	// Latency bandwidth: a stop inside 3σ of decision-delay noise is refused.
	tight := &model.Proposal{Coin: "SOL", Action: "BUY", EntryUSDT: price, StopUSDT: price * 0.999, TargetUSDT: price * 1.002, WinProb: 0.9, SizeINR: 5000}
	computeEconomics(tight)
	f.cfg.MinStopPct = 0.05
	if f.riskEngine(tight, snap, f.ledger, map[string]float64{}, 0) {
		t.Errorf("a stop 0.1%% away should fail the stop-distance or latency check")
	}
}

func TestFreshnessGate(t *testing.T) {
	f := newTestFirm(t)
	p := &model.Proposal{Action: "BUY", EntryUSDT: 100, StopUSDT: 96, TargetUSDT: 108, WinProb: 0.5, CreatedAt: time.Now()}
	if ok, why := f.freshnessGate(p, 100.2); !ok {
		t.Errorf("fresh order refused: %s", why)
	}
	cases := map[float64]string{95.9: "in the past", 108.1: "in the past", 101.5: "ran"}
	for px, want := range cases {
		if ok, why := f.freshnessGate(p, px); ok || !strings.Contains(why, want) {
			t.Errorf("price %v: ok=%v %q (want %q)", px, ok, why, want)
		}
	}
	p.CreatedAt = time.Now().Add(-time.Hour)
	if ok, why := f.freshnessGate(p, 100); ok || !strings.Contains(why, "time-to-live") {
		t.Errorf("expired decision accepted: %q", why)
	}
}

// ---------- Organisation: access scopes, evidence folders, tasking ----------

func TestAccessScopesAndEvidence(t *testing.T) {
	f := newTestFirm(t)
	if f.gate.Allowed("technical_analyst_1", ScopeBook) {
		t.Error("a technical analyst must not see the portfolio book")
	}
	if !f.gate.Allowed("cio", ScopeBook) || !f.gate.Allowed("technical_analyst_1", ScopeTradeHistory) {
		t.Error("expected grants missing")
	}
	f.ev.Write("technical_analyst_1", 1, "views", "x")
	if _, err := f.ev.Read("pm", "board/ceo/cio/head_research"); err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Errorf("PM must not open the research folder: %v", err)
	}
	if _, entries, err := f.ev.List("head_research", ""); err != nil || len(entries) == 0 {
		t.Errorf("Head of Research must see their team's evidence: %v", err)
	}
}

func TestTasksFlowOnlyDownward(t *testing.T) {
	f := newTestFirm(t)
	if tk := f.assignTask(1, "head_research", "technical_analyst_1", "check volume", "", "follow_up", ""); tk.Status != "queued" {
		t.Errorf("superior → report should queue, got %s (%s)", tk.Status, tk.Error)
	}
	for _, c := range [][2]string{{"technical_analyst_1", "head_research"}, {"pm", "cro"}, {"cio", "risk_engine"}} {
		if tk := f.assignTask(1, c[0], c[1], "x", "", "follow_up", ""); tk.Status != "denied" {
			t.Errorf("%s → %s should be denied, got %s", c[0], c[1], tk.Status)
		}
	}
}

// Time-outs are valued at the actual return at the horizon, consistently
// across the back-test and the simulation.
func TestTimeStopValuationIsConsistent(t *testing.T) {
	flat := make([]market.Candle, 400)
	for i := range flat {
		flat[i] = market.Candle{Open: 100, High: 100.1, Low: 99.9, Close: 100}
	}
	pT, pS, ev, n := firstPassage(flat, 0.02, 0.04, 48)
	if pT != 0 || pS != 0 || math.Abs(ev) > 1e-9 || n == 0 {
		t.Errorf("flat market: target %.2f stop %.2f EV %.4f%%", pT, pS, ev)
	}
	// A steady 0.1%/h climb never reaches a 10% target in 48h; the time exit
	// must still capture the ~4.9% gain.
	up := make([]market.Candle, 400)
	p := 100.0
	for i := range up {
		p *= 1.001
		up[i] = market.Candle{Open: p, High: p, Low: p, Close: p}
	}
	_, _, ev, _ = firstPassage(up, 0.05, 0.10, 48)
	near(t, "time-exit return", ev, (math.Pow(1.001, 48)-1)*100, 1e-6)
}

func TestDriftShrinkAndKelly(t *testing.T) {
	r := []float64{0.01, 0.03, -0.01, 0.01}
	near(t, "shrunk mean", meanOf(shrinkDrift(r, 0.35)), 0.35*meanOf(r), 1e-12)
	near(t, "driftless mean", meanOf(shrinkDrift(r, 0)), 0, 1e-12)
	rng := rand.New(rand.NewSource(7))
	_, _, _, meanUp, varUp := simulate(rng, []float64{0.004, -0.002}, 0.03, 0.03, 48, 3000)
	_, _, _, meanDn, _ := simulate(rng, []float64{-0.004, 0.002}, 0.03, 0.03, 48, 3000)
	if meanUp <= 0 || meanDn >= 0 || varUp <= 0 {
		t.Errorf("simulated mean should follow drift: up %v down %v var %v", meanUp, meanDn, varUp)
	}
}

func TestBuyCarriesTimeStop(t *testing.T) {
	f := newTestFirm(t)
	_, _, err := f.fill(execRequest{Coin: "SOL", Side: "BUY", SpendINR: 5000, Source: "committee", TimeStopHours: 48, MaxSlippageBps: 50}, book(100, 0.2), 90)
	if err != nil {
		t.Fatal(err)
	}
	ts := f.ledger.Positions["SOL"].TimeStopAt
	if d := time.Until(ts); d < 47*time.Hour || d > 49*time.Hour {
		t.Errorf("time stop should be ~48h ahead, got %s", d)
	}
}

// ---------- Forecast panel: pooling, three-outcome EV, calibration ----------

func TestThreeOutcomeEconomics(t *testing.T) {
	near(t, "two-outcome break-even", breakEven3(15, 5, 0, 1, 0, 0), 0.25, 1e-12)
	near(t, "fees raise break-even", breakEven3(15, 5, 0, 1, 0, 0.2), 5.2/20, 1e-12)
	// Time exits at +1% make the trade cheaper to break even than stops only.
	if be := breakEven3(10, 5, 1, 0.5, 0.5, 0.2); be >= breakEven3(10, 5, 0, 1, 0, 0.2) {
		t.Errorf("time exits at a gain must lower the break-even (%.3f)", be)
	}
	f := newTestFirm(t)
	m := &model.MathSheet{TargetPct: 6, StopPct: 3, EmpProbTarget: 0.3, EmpProbStop: 0.3, MCProbTarget: 0.35, MCProbStop: 0.25,
		EVPctHist: 0.6, EVPctMC: 0.9, SetupSamples: 0}
	m.OpportunityScore = blendEV(m.EVPctHist, 0, 0, m.EVPctMC) - 0.2
	o := f.outcomeProbs(m)
	near(t, "probabilities sum to 1", o.PTarget+o.PStop+o.PTimeout, 1, 1e-3)
	near(t, "EV identity pT·g − pS·l + pN·r − fees = blended EV", o.EVPct, m.OpportunityScore, 0.01)
	if o.TimeoutRet < -m.StopPct || o.TimeoutRet > m.TargetPct {
		t.Errorf("time-exit return %.2f outside the stop/target band", o.TimeoutRet)
	}
}

func TestLogOddsPooling(t *testing.T) {
	near(t, "identical forecasts pool to themselves", sigmoid((logit(0.3)+logit(0.3))/2), 0.3, 1e-9)
	pooled := sigmoid(0.5*logit(0.2) + 0.5*logit(0.4))
	if pooled <= 0.2 || pooled >= 0.4 {
		t.Errorf("pooled %.3f must lie between its inputs", pooled)
	}
	c := calibration{Agents: map[string]calibStat{"good": {N: 10, Brier: 0.05}, "bad": {N: 10, Brier: 0.30}, "new": {N: 2, Brier: 0}}}
	if !(c.weight("good") > c.weight("new") && c.weight("new") > c.weight("bad")) {
		t.Errorf("weights must reward accuracy: good %.2f new %.2f bad %.2f", c.weight("good"), c.weight("new"), c.weight("bad"))
	}
}

func TestResolvePath(t *testing.T) {
	cs := []market.Candle{{High: 101, Low: 99, Close: 100}, {High: 103, Low: 100, Close: 102}, {High: 106, Low: 101, Close: 105}}
	if o, r := resolvePath(cs, 100, 95, 105, 48); o != "target" || math.Abs(r-0.05) > 1e-9 {
		t.Errorf("want target +5%%, got %s %.3f", o, r)
	}
	if o, _ := resolvePath(cs, 100, 99.5, 110, 48); o != "stop" {
		t.Errorf("want stop, got %s", o)
	}
	if o, r := resolvePath(cs, 100, 90, 120, 48); o != "timeout" || math.Abs(r-0.05) > 1e-9 {
		t.Errorf("want timeout at +5%%, got %s %.3f", o, r)
	}
}

// ---------- Realistic geometry and gap-aware sizing ----------

func TestDetrendRemovesDrift(t *testing.T) {
	cs := trend(600, 0.003, 0.002, 9)
	d := detrend(cs, 1)
	var mu float64
	for i := 1; i < len(d); i++ {
		mu += math.Log(d[i].Close / d[i-1].Close)
	}
	near(t, "mean log return after full detrend", mu/float64(len(d)-1), 0, 1e-12)
}

func TestOptimizerRejectsUnrealisticTargets(t *testing.T) {
	f := newTestFirm(t)
	cs := trend(900, 0.004, 0.006, 10) // a parabolic pump
	cd := coinFrom(cs, "PUMP")
	m := f.optimizeLevels(cd, cs)
	r := market.Returns(market.Closes(cs))
	sigmaH := stdOf(r) * 100 * math.Sqrt(float64(f.cfg.MCHorizon))
	if m.Optimized {
		if m.TargetPct > f.cfg.MaxTargetSigma*sigmaH+1e-9 {
			t.Errorf("target %.2f%% exceeds %.1fσ (%.2f%%)", m.TargetPct, f.cfg.MaxTargetSigma, f.cfg.MaxTargetSigma*sigmaH)
		}
		if m.MCProbNeither > f.cfg.MaxTimeoutProb+0.05 {
			t.Errorf("chosen geometry mostly times out (%.2f)", m.MCProbNeither)
		}
	} else if m.Mechanical != "unfavorable" {
		t.Errorf("without a realistic geometry the sheet must be unfavourable, got %s", m.Mechanical)
	}
}

func TestGapAwareSizing(t *testing.T) {
	f := newTestFirm(t)
	calm := f.sizingRef(100000, 1, 100, 95, 0.2, 2, 3)
	wild := f.sizingRef(100000, 1, 100, 95, 0.2, 2, 16)
	if wild.VaRCapINR >= calm.VaRCapINR || wild.RecommendedINR > wild.VaRCapINR {
		t.Errorf("a 16%% daily VaR must cap size harder: calm %v, wild %v (rec %v)", calm.VaRCapINR, wild.VaRCapINR, wild.RecommendedINR)
	}
	near(t, "VaR cap = budget × multiple ÷ VaR", wild.VaRCapINR, 2000*1.5/0.16, 0.01)
}

// ---------- Retries at the agent level ----------

type flakyRunner struct{ calls, plainCalls int }

func (r *flakyRunner) Run(ctx context.Context, req llm.Request) (*llm.Result, error) {
	r.calls++
	if !req.SchemaInPrompt {
		return &llm.Result{CostUSD: 0.001}, errors.New("claude error (error_max_structured_output_retries)")
	}
	r.plainCalls++
	return &llm.Result{Output: []byte(`{"answer":"ok","evidence":[],"confidence":70,"memo_to_manager":{"subject":"s","body":"b"}}`), CostUSD: 0.002}, nil
}

func TestAgentRetriesFallBackToPlainJSON(t *testing.T) {
	f := newTestFirm(t)
	f.cfg.LLMRetries = 3
	fr := &flakyRunner{}
	f.runner = fr
	var out struct {
		Answer string `json:"answer"`
	}
	res, err := f.callAgent(context.Background(), callSpec{Agent: "technical_analyst_1", Stage: "followups", Task: "t", Instructions: "x", Schema: followUpSchema()}, &out)
	if err != nil || out.Answer != "ok" || fr.calls != 3 || fr.plainCalls != 1 {
		t.Fatalf("err=%v answer=%q calls=%d plain=%d", err, out.Answer, fr.calls, fr.plainCalls)
	}
	c, _ := f.store.GetLLMCall(res.CallID)
	if c.Attempts != 3 || math.Abs(c.CostUSD-0.004) > 1e-9 {
		t.Errorf("attempts %d, cost %v (want 3, 0.004 incl. failed attempts)", c.Attempts, c.CostUSD)
	}
}

func TestApproverSizeCutPolicy(t *testing.T) {
	f := newTestFirm(t)
	f.cfg.MaxApproverCutPct = 50
	r := &cycleRun{f: f, c: &model.Cycle{}, chainStart: map[int64]float64{7: 10000}}
	p := &model.Proposal{ID: 7, Action: "BUY", CurrentINR: 10000, Status: "proposed"}
	v := verdict{out: approvalOut{Decisions: []decisionOut{{ProposalID: 7, Decision: "modify", ApprovedSize: 2000, Comment: "too big"}}}}
	r.applyVerdict(reviewers[1], 4, []*model.Proposal{p}, v)
	near(t, "size floored at 50% of the chain's starting size", p.CurrentINR, 5000, 1e-9)
	if !strings.Contains(p.Approvals[0].Comment, "size policy") || p.Status != "proposed" {
		t.Errorf("policy floor not recorded: %+v", p.Approvals[0])
	}
	v = verdict{out: approvalOut{Decisions: []decisionOut{{ProposalID: 7, Decision: "reject", Comment: "unacceptable gap risk"}}}}
	r.applyVerdict(reviewers[2], 5, []*model.Proposal{p}, v)
	if p.Status != "rejected" {
		t.Errorf("a reasoned rejection must still stop the trade")
	}
}

// House rule 1: with zero drift the price is a martingale, so (with the
// continuity correction) the engine's EV before fees is ≈ 0 whatever the
// levels. A "positive driftless EV" gate would reject every trade.
func TestDriftlessEVIsZeroForAnyLevels(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	r := make([]float64, 3000)
	for i := range r {
		r[i] = rng.NormFloat64() * 0.01
	}
	r = shrinkDrift(r, 0)
	for _, lv := range [][2]float64{{0.03, 0.09}, {0.06, 0.18}, {0.04, 0.05}, {0.08, 0.10}, {0.02, 0.06}} {
		_, _, _, mean, _ := simulate(rng, r, lv[0], lv[1], 48, 60000)
		near(t, fmt.Sprintf("driftless EV, stop %.0f%% / target %.0f%%", lv[0]*100, lv[1]*100), mean*100, 0, 0.06)
	}
}

func TestPanelGate(t *testing.T) {
	f := newTestFirm(t)
	st := func(ss ...string) *model.Forecast {
		fc := &model.Forecast{Coin: "SOL"}
		for _, s := range ss {
			fc.Panel = append(fc.Panel, model.ForecastEntry{Stance: s})
		}
		return fc
	}
	if !bearishMajority(st("bearish", "bearish", "bearish", "bearish", "neutral", "neutral")) {
		t.Error("4 of 6 bearish is a majority")
	}
	if bearishMajority(st("bearish", "bearish", "bearish", "neutral", "neutral", "bullish")) {
		t.Error("3 of 6 bearish is not a majority")
	}
	snap := testSnapshot()
	neg := st("bearish", "bearish", "neutral")
	neg.PanelEVPct = -0.05
	p := &model.Proposal{Coin: "SOL", Action: "BUY", Status: "proposed"}
	if f.complianceMonitor(p, snap, f.book(), map[string]string{}, neg) || !strings.Contains(p.StatusReason, "own numbers") {
		t.Errorf("compliance must block a long the panel's own numbers price below zero: %q", p.StatusReason)
	}
	pos := st("bearish", "bearish", "neutral")
	pos.PanelEVPct = 0.4
	p = &model.Proposal{Coin: "SOL", Action: "BUY", Status: "proposed"}
	if !f.complianceMonitor(p, snap, f.book(), map[string]string{}, pos) || !strings.Contains(panelGateText(pos), "halved") {
		t.Errorf("a bearish panel whose own EV is positive trades at half size: %q / %q", p.StatusReason, panelGateText(pos))
	}
}

func TestDirectivesLapse(t *testing.T) {
	f := newTestFirm(t)
	f.cfg.DirectiveTTL = 4
	f.memo(1, "ceo", "all", "directive", "CEO directive", "old: pause all buys", "", "")
	f.memo(4, "ceo", "all", "directive", "CEO directive", "recent: focus on liquid coins", "", "")
	got := fmt.Sprint(f.directivesView(6))
	if strings.Contains(got, "old:") || !strings.Contains(got, "recent:") || !strings.Contains(got, "through cycle 8") {
		t.Errorf("cycle 6 should see only directives from cycle 2 onwards: %s", got)
	}
	if got := fmt.Sprint(f.directivesView(9)); !strings.Contains(got, "No standing directives") {
		t.Errorf("all directives lapse by cycle 9: %s", got)
	}
}

// The risk desk refreshes the proposal coins, which can then be one candle
// ahead of the rest of the snapshot. Series must still be matched hour for
// hour, or correlations and betas collapse towards zero.
func TestCrossCoinSeriesAlignByHour(t *testing.T) {
	cs := trend(300, 0, 0.01, 11)
	last := cs[len(cs)-1]
	ahead := append(append([]market.Candle{}, cs...), market.Candle{Open: last.Close, High: last.Close * 1.02, Low: last.Close, Close: last.Close * 1.01, OpenTime: last.OpenTime.Add(time.Hour)})
	snap := &market.Snapshot{USDTINR: 90, Coins: map[string]*market.CoinData{"BTC": coinFrom(cs, "BTC"), "SOL": coinFrom(ahead, "SOL")}}
	c := market.Correlations(snap, []string{"BTC", "SOL"}, 72)
	near(t, "correlation of one path fetched an hour apart", c["SOL"]["BTC"], 1, 0.01)

	f := newTestFirm(t)
	p := &model.Proposal{Coin: "SOL", Action: "BUY", EntryUSDT: last.Close, StopUSDT: last.Close * 0.95, TargetUSDT: last.Close * 1.1}
	ri := f.riskImpact(p, 10000, snap, f.book(), map[string]float64{"BTC": 10000})
	near(t, "beta to BTC", ri.BetaToBTC, 1, 0.02)
	near(t, "correlation with the book", ri.CorrWithBook, 1, 0.02)
}

// House rule 2: the size and the decision use one yardstick, so half-Kelly
// follows the house EV after costs, not one leg of the simulation.
func TestHalfKellyFollowsHouseEV(t *testing.T) {
	m := &model.MathSheet{TradeSDPct: 10, HalfKelly: -0.1}
	near(t, "half-Kelly at +0.5% EV, 10% σ", houseHalfKelly(m, 0.5), 0.25, 1e-9)
	if houseHalfKelly(m, -0.2) >= 0 {
		t.Error("negative house EV must give a negative Kelly fraction")
	}
	f := newTestFirm(t)
	if s := f.sizingRef(100000, 1, 100, 95, houseHalfKelly(m, 0.5), 2, 3); s.HalfKellyINR != 25000 {
		t.Errorf("calculator half-Kelly ₹%.0f, want ₹25000", s.HalfKellyINR)
	}
}

func TestSystematicSleeveRespectsPositionLimit(t *testing.T) {
	f := newTestFirm(t)
	for _, c := range []string{"A", "B", "C", "D", "E", "F", "G"} {
		f.ledger.Positions[c] = &model.Position{Coin: c, Qty: 1, ValueINR: 1000}
	}
	snap := testSnapshot()
	m := f.mathSheet(snap.Coins["SOL"], nil, snap.Coins["SOL"].PriceUSDT, snap.Coins["SOL"].PriceUSDT*0.95, snap.Coins["SOL"].PriceUSDT*1.1, 0, 0, "test")
	fc := &model.Forecast{Coin: "SOL", Selected: true, Recommend: "buy", Consensus: model.OutcomeProbs{EVPct: 2}, ConfirmScore: 0.9, SizeMultiple: 1,
		EntryUSDT: m.EntryUSDT, StopUSDT: m.StopUSDT, TargetUSDT: m.TargetUSDT, HorizonHours: 48}
	r := &cycleRun{f: f, c: &model.Cycle{ID: 1}, snap: snap, candidates: []string{"SOL"}, forecasts: map[string]*model.Forecast{"SOL": fc},
		sheets: map[string]*model.MathSheet{"SOL": m}}
	r.systematicSleeve(map[string]bool{})
	if len(r.proposals) != 0 {
		t.Fatalf("a full book (7 of max 6) must get no probes, got %d", len(r.proposals))
	}
	r.forecasts = map[string]*model.Forecast{}
	r.systematicSleeve(map[string]bool{}) // no picks and negative free slots must not panic
}

// ---------- Every agent returns real content ----------

type fillerRunner struct{ prompts []string }

func (r *fillerRunner) Run(ctx context.Context, req llm.Request) (*llm.Result, error) {
	r.prompts = append(r.prompts, req.Prompt)
	if len(r.prompts) == 1 {
		return &llm.Result{Output: []byte(`{"answer":"placeholder","evidence":["..."],"confidence":70,"memo_to_manager":{"subject":"placeholder","body":"Placeholder"}}`)}, nil
	}
	return &llm.Result{Output: []byte(`{"answer":"SOL holds its 4h uptrend","evidence":["EMA20 > EMA50"],"confidence":70,"memo_to_manager":{"subject":"SOL view","body":"Trend intact; the placeholder directive is void."}}`)}, nil
}

func TestPlaceholderOutputIsRetriedForAnyAgent(t *testing.T) {
	for _, agent := range []string{"ceo", "technical_analyst_1", "cco"} {
		f := newTestFirm(t)
		fr := &fillerRunner{}
		f.runner = fr
		var out struct {
			Answer string `json:"answer"`
		}
		if _, err := f.callAgent(context.Background(), callSpec{Agent: agent, Stage: "followups", Task: "t", Instructions: "x", Schema: followUpSchema()}, &out); err != nil {
			t.Fatalf("%s: %v", agent, err)
		}
		if len(fr.prompts) != 2 || out.Answer != "SOL holds its 4h uptrend" {
			t.Fatalf("%s: calls %d, answer %q (want a retry and the real answer)", agent, len(fr.prompts), out.Answer)
		}
		if !strings.Contains(fr.prompts[1], fillerRetryNote) || !strings.Contains(fr.prompts[1], "answer, evidence[0], memo_to_manager.body, memo_to_manager.subject") {
			t.Errorf("%s: retry prompt does not name the filler fields", agent)
		}
	}
}

func TestFillerPaths(t *testing.T) {
	got := fillerPaths([]byte(`{"a":"placeholder","b":["ok","TODO"],"c":{"d":"…","e":"[Placeholder]"},"f":"","g":"n/a","h":"The placeholder directive is void","i":3}`))
	want := "a, b[1], c.d, c.e"
	if strings.Join(got, ", ") != want {
		t.Errorf("filler paths %q, want %q", strings.Join(got, ", "), want)
	}
}

// ---------- Position slots ----------

func TestFullExitFreesSlotForPairedBuy(t *testing.T) {
	f := newTestFirm(t)
	for _, c := range []string{"A", "B", "C", "D", "E", "F"} {
		f.ledger.Positions[c] = &model.Position{Coin: c, Qty: 1, ValueINR: 1000}
	}
	snap := testSnapshot()
	price := snap.Coins["SOL"].PriceUSDT
	buy := func() *model.Proposal {
		p := &model.Proposal{Coin: "SOL", Action: "BUY", EntryUSDT: price, StopUSDT: price * 0.95, TargetUSDT: price * 1.10, WinProb: 0.5, SizeINR: 5000, CreatedAt: time.Now()}
		computeEconomics(p)
		return p
	}
	if p := buy(); f.riskEngine(p, snap, f.ledger, map[string]float64{}, 0) || !strings.Contains(p.StatusReason, "6 open positions (max 6)") {
		t.Fatalf("a full book must refuse a new coin: %q", p.StatusReason)
	}
	if p := buy(); !f.riskEngine(p, snap, f.ledger, map[string]float64{}, 1) {
		t.Fatalf("a cleared full exit must free its slot: %q", p.StatusReason)
	}
}

func TestChange60mUsesTheCandleFromAnHourAgo(t *testing.T) {
	now := time.Date(2026, 10, 21, 7, 2, 0, 0, time.UTC)
	var cs []market.Candle
	for i := 0; i < 14; i++ {
		open := now.Truncate(5 * time.Minute).Add(time.Duration(i-13) * 5 * time.Minute)
		cs = append(cs, market.Candle{OpenTime: open, Open: 100 + float64(i), Close: 101 + float64(i)})
	}
	// 06:02 − the candle opening at 06:00 (open 101) is the closest to an hour ago.
	chg, ok := market.Change60m(cs, 111.1, now)
	if !ok {
		t.Fatal("no 60-minute change")
	}
	near(t, "60-minute change", chg, 10, 1e-9)
	if _, ok := market.Change60m(cs[5:], 111.1, now); ok {
		t.Error("candles that do not reach back an hour must fall back")
	}
}

func TestApprovalLogTense(t *testing.T) {
	for in, want := range map[string]string{"approve": "APPROVED", "modify": "MODIFIED", "reject": "REJECTED"} {
		if got := pastTense(in); got != want {
			t.Errorf("pastTense(%q) = %q, want %q", in, got, want)
		}
	}
}

// ---------- Learning from losses ----------

func TestLearnerStaysNeutralWithoutEvidence(t *testing.T) {
	L := trainLearner(nil)
	s := L.score(learnX(0.8, 0.7, 2.2, 1.5, 5, "risk_on", "pm", false, nil), 0.2)
	if s.Multiple != 1 || s.ResidualR != 0 {
		t.Errorf("no history must leave the size alone: %+v", s)
	}
	one := []episode{{X: learnX(0.5, 0.6, 2, 2, 4, "", "pm", false, nil), Residual: -2}}
	if m := trainLearner(one).score(one[0].X, 0.1).Multiple; m < 0.9 {
		t.Errorf("one bad trade must barely move the size, got ×%.2f", m)
	}
}

func TestLearnerLearnsALosingSetup(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	var eps []episode
	for i := 0; i < 60; i++ {
		ext := rng.Float64()*4 - 2 // z vs EMA50
		x := learnX(0.6, 0.6, 2, ext, 4, "neutral", "pm", false, nil)
		eps = append(eps, episode{X: x, Residual: -0.8*x[4] + rng.NormFloat64()*0.3})
	}
	L := trainLearner(eps)
	chase := L.score(learnX(0.6, 0.6, 2, 3, 4, "neutral", "pm", false, nil), 0.15)
	dip := L.score(learnX(0.6, 0.6, 2, -3, 4, "neutral", "pm", false, nil), 0.15)
	if chase.Multiple >= 0.85 || dip.Multiple <= 1.1 {
		t.Errorf("extended entries lost money, so they should be cut and dips kept: chase ×%.2f, dip ×%.2f (weights %v)", chase.Multiple, dip.Multiple, L.Mean)
	}
	if chase.Multiple < learnMinMul || dip.Multiple > learnMaxMul {
		t.Errorf("multiples must stay within %.1f–%.1f", learnMinMul, learnMaxMul)
	}
	if !strings.Contains(strings.Join(chase.Drivers, " "), "extension vs EMA50") {
		t.Errorf("drivers should name the learned feature: %v", chase.Drivers)
	}
}

func TestRecoveryScaleNeverRaisesSizeAfterLosses(t *testing.T) {
	cases := []struct {
		dd, day float64
		streak  int
		want    float64
	}{{0, 0, 0, 1}, {1, 0, 0, 1}, {8, 0, 0, 0.75}, {15, 0, 0, 0.5}, {0, -2, 0, 1}, {0, -5, 0, 0.6}, {0, 0, 4, 0.81}, {0, 0, 9, 0.7}, {15, -5, 9, 0.35}}
	for _, c := range cases {
		got, _ := recoveryScale(c.dd, c.day, c.streak, 15, 5)
		near(t, fmt.Sprintf("scale dd %.0f%% day %.0f%% streak %d", c.dd, c.day, c.streak), got, c.want, 0.006)
		if got > 1 {
			t.Errorf("scale %.2f above 1", got)
		}
	}
}

func TestRiskEngineAppliesDeciderAndCapsAWholePositionAdd(t *testing.T) {
	f := newTestFirm(t)
	snap := testSnapshot()
	price := snap.Coins["SOL"].PriceUSDT
	buy := func(factor float64) *model.Proposal {
		p := &model.Proposal{Coin: "SOL", Action: "BUY", EntryUSDT: price, StopUSDT: price * 0.90, TargetUSDT: price * 1.25, WinProb: 0.5, SizeINR: 24000, CreatedAt: time.Now(),
			Sizing: &model.SizingRef{DeciderFactor: factor, DeciderNote: "test"}}
		computeEconomics(p)
		return p
	}
	// 2% of ₹1,00,000 at a 10% stop allows ₹20,000; a 0.5 decider factor ₹10,000.
	if p := buy(0.5); !f.riskEngine(p, snap, f.ledger, map[string]float64{}, 0) || p.CurrentINR > 10000+1 {
		t.Fatalf("decider factor 0.5 must cap the size at ₹10,000: ₹%.0f %q", p.CurrentINR, p.StatusReason)
	}
	if p := buy(1.3); !f.riskEngine(p, snap, f.ledger, map[string]float64{}, 0) || p.CurrentINR > 20000+1 {
		t.Fatalf("a learned multiple above 1 must not lift the hard risk cap: ₹%.0f", p.CurrentINR)
	}
	f.ledger.Positions["SOL"] = &model.Position{Coin: "SOL", Qty: 1, ValueINR: 15000, LastUSDT: price}
	f.ledger.Cash -= 15000
	if p := buy(1); !f.riskEngine(p, snap, f.ledger, map[string]float64{}, 0) || p.CurrentINR > 5000+1 {
		t.Fatalf("an add must leave the whole position's loss at the new stop within budget (₹5,000 left): ₹%.0f %q", p.CurrentINR, p.StatusReason)
	}
}

func TestLossAuditRunsWhenLossesChange(t *testing.T) {
	trades := []model.Trade{{ID: 5, PnLINR: -80}, {ID: 4, PnLINR: 300}}
	if ok, _ := needAudit(nil, nil, nil, "normal"); ok {
		t.Error("nothing to audit")
	}
	if ok, why := needAudit(nil, trades, nil, "normal"); !ok || why != "first audit" {
		t.Errorf("first audit: %v %q", ok, why)
	}
	prev := &lossAuditState{CycleID: 3, At: time.Now(), ThroughTrade: 4, Losers: []string{"TIA"}, Mode: "recovering", Audit: &lossAuditOut{}}
	if ok, why := needAudit(prev, trades, []string{"TIA"}, "recovering"); !ok || !strings.Contains(why, "1 new losing exit") {
		t.Errorf("a new losing exit must trigger an audit: %v %q", ok, why)
	}
	prev.ThroughTrade = 5
	if ok, _ := needAudit(prev, trades, []string{"TIA"}, "recovering"); ok {
		t.Error("nothing changed: the previous audit stays in force")
	}
	if ok, why := needAudit(prev, trades, []string{"TIA", "ENA"}, "recovering"); !ok || !strings.Contains(why, "ENA") {
		t.Errorf("a new losing position must trigger an audit: %v %q", ok, why)
	}
}

func TestApproverTrackRecordCountsRejectionCounterfactuals(t *testing.T) {
	f := newTestFirm(t)
	fc := &model.Forecast{Coin: "SOL", Resolved: true, Outcome: "target", OutcomeRetPct: 6}
	f.store.CreateForecast(fc)
	f.store.SaveForecast(fc)
	p := &model.Proposal{Coin: "SOL", Action: "BUY", SizeINR: 10000, ForecastID: fc.ID, Status: "rejected",
		Approvals: []model.Approval{{Step: 1, AgentID: "risk_engine", Decision: "pass", SizeINR: 10000}, {Step: 4, AgentID: "cro", Decision: "reject", SizeINR: 10000}}}
	f.store.CreateProposal(p)
	f.store.SaveProposal(p)
	for _, r := range f.approverRecords(nil) {
		if r.Agent == "cro" {
			near(t, "CRO rejection counterfactual", r.RejectedCounterfactualINR, (6-0.2)/100*10000, 0.01)
			if r.Rejected != 1 || r.RejectedTargetHit != 1 {
				t.Errorf("CRO record %+v", r)
			}
		}
	}
}

func TestZeroMeansNoDailyTradeLimit(t *testing.T) {
	f := newTestFirm(t)
	snap := testSnapshot()
	price := snap.Coins["SOL"].PriceUSDT
	f.ledger.TradesToday = 500
	for _, max := range []int{0, 20} {
		f.cfg.MaxTradesPerDay = max
		p := &model.Proposal{Coin: "SOL", Action: "BUY", EntryUSDT: price, StopUSDT: price * 0.95, TargetUSDT: price * 1.10, SizeINR: 5000}
		ok := f.complianceMonitor(p, snap, f.ledger, map[string]string{}, nil)
		if limited := strings.Contains(p.StatusReason, "trades today"); limited != (max > 0) {
			t.Errorf("MAX_TRADES_PER_DAY=%d: ok=%v %q", max, ok, p.StatusReason)
		}
	}
}

func TestVolumeZProjectsTheHourStillForming(t *testing.T) {
	now := time.Date(2026, 10, 21, 14, 30, 0, 0, time.UTC)
	var cs []market.Candle
	for i := 0; i < 50; i++ {
		v := 1000.0 + float64(i%2)*200 // mean 1100, sd 100
		cs = append(cs, market.Candle{OpenTime: now.Truncate(time.Hour).Add(time.Duration(i-49) * time.Hour), QuoteVolume: v})
	}
	cs[49].QuoteVolume = 550 // half an hour in, on pace for 1100 an hour
	near(t, "half-formed hour on an average pace", market.VolumeZ(cs, 48, now), 0, 0.05)
	if z := market.VolumeZ(cs, 48, now.Truncate(time.Hour).Add(5*time.Minute)); math.Abs(z+1) > 0.05 {
		t.Errorf("in the first minutes the last closed hour (1000 vs mean 1100) is used: z = %.2f", z)
	}
}

func TestAddsQualifyingHoldingsReachThePM(t *testing.T) {
	f := newTestFirm(t)
	f.runner = llm.Mock{}
	snap := testSnapshot()
	f.ledger.Positions["SOL"] = &model.Position{Coin: "SOL", Qty: 1, ValueINR: 5000, LastUSDT: snap.Coins["SOL"].PriceUSDT}
	r := &cycleRun{f: f, ctx: context.Background(), c: &model.Cycle{ID: 1}, snap: snap, held: []string{"SOL"}, sheets: map[string]*model.MathSheet{},
		forecasts: map[string]*model.Forecast{"SOL": {Coin: "SOL", Held: true, Recommend: "hold", SizeMultiple: 0}}, hist: map[string][]market.Candle{}}
	if _, _, err := r.portfolio(&model.StageRecord{}); err == nil || !strings.Contains(err.Error(), "no qualifying adds") {
		t.Fatalf("no ideas and no qualifying add must skip: %v", err)
	}
	r.forecasts["SOL"].SizeMultiple = 0.8
	if _, _, err := r.portfolio(&model.StageRecord{}); err != nil && strings.Contains(err.Error(), "no qualifying adds") {
		t.Fatal("a holding whose add qualifies must bring the PM in")
	}
}

func TestAuditRecoveryPlanReadsOldAndNewShapes(t *testing.T) {
	for in, want := range map[string]int{`"one paragraph"`: 1, `["a","b"]`: 2, `"[\"a\",\"b\",\"c\"]"`: 3, `""`: 0} {
		var x flexStrings
		if err := json.Unmarshal([]byte(in), &x); err != nil || len(x) != want {
			t.Errorf("%s → %v %v, want %d items", in, x, err, want)
		}
	}
}

// ---------- Reporting officers ----------

func TestPositioningFlags(t *testing.T) {
	cases := []struct {
		p    model.Positioning
		want string
	}{
		{model.Positioning{FundingPct: 0.06, FundingAnnualPct: 65.7}, "hot carry"},
		{model.Positioning{FundingPct: 0.035, OIChange24hPct: 14}, "crowded longs"},
		{model.Positioning{FundingPct: 0.035, OIChange24hPct: 3}, ""},
		{model.Positioning{FundingPct: -0.02, LongShortRatio: 0.8}, "shorts paying"},
		{model.Positioning{FundingPct: 0.01, OIChange24hPct: -15}, "deleveraging"},
		{model.Positioning{FundingPct: 0.01, TakerBuySell24h: 1.2}, "aggressive buying"},
		{model.Positioning{FundingPct: 0.01, TakerBuySell24h: 1.0}, ""},
	}
	for _, c := range cases {
		fl := positioningFlags(&c.p)
		got := ""
		if len(fl) > 0 {
			got = flagName(fl[0])
		}
		if got != c.want {
			t.Errorf("%+v → %q, want %q (%v)", c.p, got, c.want, fl)
		}
	}
}

func TestSpotDelistingsBlockNewBuys(t *testing.T) {
	now := time.Now()
	ds := market.SpotDelistings([]market.Announcement{
		{Title: "Binance Will Delist EPIC, QUICK on 2099-10-28", Released: now},
		{Title: "Binance Will Delist SOL and SLX (SLIMEX) on 2099-11-03", Released: now},
		{Title: "Binance Futures Will Delist PTBUSDT and MITOUSDT USDⓈ-M Perpetual Contracts (2026-10-23)", Released: now},
		{Title: "Binance Alpha Will Remove SUP, CUDIS (2026-10-09)", Released: now},
		{Title: "Notice of Removal of Spot Trading Pairs - 2026-10-23", Released: now},
	})
	if len(ds) != 2 || strings.Join(ds[0].Coins, ",") != "EPIC,QUICK" || strings.Join(ds[1].Coins, ",") != "SOL,SLX" {
		t.Fatalf("spot delistings parsed wrongly: %+v", ds)
	}
	f := newTestFirm(t)
	f.delist = ds
	snap := testSnapshot()
	price := snap.Coins["SOL"].PriceUSDT
	p := &model.Proposal{Coin: "SOL", Action: "BUY", EntryUSDT: price, StopUSDT: price * 0.95, TargetUSDT: price * 1.10, SizeINR: 5000}
	if f.complianceMonitor(p, snap, f.ledger, map[string]string{}, nil) || !strings.Contains(p.StatusReason, "delist") {
		t.Errorf("a coin Binance is delisting must not be bought: %q", p.StatusReason)
	}
}

// correlatedSnapshot has BTC and ETH moving together (β 1) and SOL apart.
func correlatedSnapshot() *market.Snapshot {
	snap := testSnapshot()
	snap.Coins["ETH"] = coinFrom(trend(300, 0.0005, 0.006, 5), "ETH")
	return snap
}

func TestApprovedSellFreesStressForAPairedBuy(t *testing.T) {
	f := newTestFirm(t)
	f.cfg.MaxStressLossPct = 5
	snap := correlatedSnapshot()
	f.ledger.Positions["ETH"] = &model.Position{Coin: "ETH", Qty: 1, ValueINR: 45000, LastUSDT: snap.Coins["ETH"].PriceUSDT}
	f.ledger.Cash -= 45000
	btc := snap.Coins["BTC"].PriceUSDT
	buy := func() *model.Proposal {
		p := &model.Proposal{Coin: "BTC", Action: "BUY", EntryUSDT: btc, StopUSDT: btc * 0.95, TargetUSDT: btc * 1.10, WinProb: 0.5, SizeINR: 20000, CreatedAt: time.Now()}
		computeEconomics(p)
		return p
	}
	if p := buy(); f.riskEngine(p, snap, f.ledger, map[string]float64{}, 0) && p.CurrentINR >= 20000 {
		t.Fatalf("₹45,000 of ETH (β 1) is 4.5%% stress, so a full ₹20,000 BTC buy must be cut or refused under a 5%% limit (₹%.0f)", p.CurrentINR)
	}
	if p := buy(); !f.riskEngine(p, snap, f.ledger, map[string]float64{"ETH": -45000}, 1) || p.CurrentINR < 20000-1 {
		t.Fatalf("an approved full ETH exit frees its stress for the buy: ₹%.0f %q", p.CurrentINR, p.StatusReason)
	}
}

func TestAllocatorRanksByTheBindingResourceAndFits(t *testing.T) {
	f := newTestFirm(t)
	f.cfg.MaxStressLossPct = 2
	snap := correlatedSnapshot()
	f.ledger.Positions["SOL"] = &model.Position{Coin: "SOL", Qty: 1, ValueINR: 1, LastUSDT: snap.Coins["SOL"].PriceUSDT}
	r := &cycleRun{f: f, ctx: context.Background(), c: &model.Cycle{ID: 1}, snap: snap, sheets: map[string]*model.MathSheet{}, forecasts: map[string]*model.Forecast{}}
	sizing := map[string]*model.SizingRef{}
	for coin, ev := range map[string]float64{"ETH": 0.4, "BTC": 1.2} {
		px := snap.Coins[coin].PriceUSDT
		r.forecasts[coin] = &model.Forecast{Coin: coin, EntryUSDT: px, StopUSDT: px * 0.95, TargetUSDT: px * 1.1, SizeMultiple: 1, Consensus: model.OutcomeProbs{EVPct: ev}}
		r.sheets[coin] = &model.MathSheet{Coin: coin, EntryUSDT: px, StopUSDT: px * 0.95, TargetUSDT: px * 1.1, OpportunityScore: ev}
		sizing[coin] = &model.SizingRef{RecommendedINR: 15000}
	}
	plan := r.allocate([]string{"ETH", "BTC"}, sizing)
	if len(plan.Lines) != 2 || plan.Lines[0].Coin != "BTC" || plan.Lines[0].Rank != 1 {
		t.Fatalf("same β, so BTC's higher EV must rank first: %+v", plan.Lines)
	}
	pending := map[string]float64{}
	for _, ln := range plan.Lines {
		if ln.AllocatedINR > ln.PlannedINR+1 {
			t.Errorf("%s allocated ₹%.0f above its planned ₹%.0f", ln.Coin, ln.AllocatedINR, ln.PlannedINR)
		}
		pending[ln.Coin] += ln.AllocatedINR
	}
	if ri := f.riskImpact(&model.Proposal{Coin: "BTC", Action: "BUY"}, 0, snap, f.ledger, pending); ri.StressBTC10Pct > 2+0.01 {
		t.Errorf("the allocation breaches the 2%% stress limit: %.2f%%", ri.StressBTC10Pct)
	}
	if plan.Lines[1].AllocatedINR >= plan.Lines[1].PlannedINR {
		t.Errorf("₹30,000 at β 1 is 3%% stress, so under a 2%% limit the second candidate must be squeezed: %+v", plan.Lines[1])
	}
}

func TestOfficersReportToEveryManagerAbove(t *testing.T) {
	f := newTestFirm(t)
	f.reportUp("risk_allocator", 1, "Risk allocation plan", "plan", "")
	f.reportUp("positioning_officer", 1, "Derivatives positioning", "flags", "")
	got := map[string][]string{}
	ms, _ := f.store.ListMemos(store.MemoFilter{Limit: 50})
	for _, m := range ms {
		got[m.From] = append(got[m.From], m.To)
	}
	sort.Strings(got["risk_allocator"])
	sort.Strings(got["positioning_officer"])
	if strings.Join(got["risk_allocator"], ",") != "board,ceo,cio,desk_head" || strings.Join(got["positioning_officer"], ",") != "board,ceo,cio" {
		t.Errorf("reports up the chain (the direct manager gets the officer's own memo): %v", got)
	}
	for i := 0; i < 12; i++ {
		f.memo(1, "risk_allocator", "ceo", "memo", "Risk allocation plan", fmt.Sprintf("plan %d", i), "", "")
	}
	f.memo(1, "cio", "ceo", "memo", "Desk update", "important", "", "")
	inbox := fmt.Sprint(f.inboxView("ceo"))
	if !strings.Contains(inbox, "important") || strings.Count(inbox, "Risk allocation plan") != 1 {
		t.Errorf("the inbox keeps one memo per officer report and never loses other mail: %s", inbox)
	}
}

func TestSwapsAreSizedInTheBindingResource(t *testing.T) {
	f := newTestFirm(t)
	f.cfg.MaxStressLossPct = 5
	snap := correlatedSnapshot()
	// ETH (β 1) fills the stress budget with a weak hold; BTC (β 1) is the better candidate.
	f.ledger.Positions["ETH"] = &model.Position{Coin: "ETH", Qty: 1, ValueINR: 49000, LastUSDT: snap.Coins["ETH"].PriceUSDT}
	f.ledger.Cash -= 49000
	r := &cycleRun{f: f, ctx: context.Background(), c: &model.Cycle{ID: 1}, snap: snap, held: []string{"ETH"}, sheets: map[string]*model.MathSheet{}, forecasts: map[string]*model.Forecast{}}
	px := snap.Coins["BTC"].PriceUSDT
	r.forecasts["BTC"] = &model.Forecast{Coin: "BTC", EntryUSDT: px, StopUSDT: px * 0.95, TargetUSDT: px * 1.1, SizeMultiple: 1, Consensus: model.OutcomeProbs{EVPct: 1.5}}
	r.sheets["BTC"] = &model.MathSheet{Coin: "BTC", EntryUSDT: px, StopUSDT: px * 0.95, OpportunityScore: 1.5}
	r.forecasts["ETH"] = &model.Forecast{Coin: "ETH", Held: true, Consensus: model.OutcomeProbs{EVPct: 0.1}}
	plan := r.allocate([]string{"BTC"}, map[string]*model.SizingRef{"BTC": {RecommendedINR: 20000}})
	if plan.Binding != "stress" || len(plan.Swaps) != 1 {
		t.Fatalf("stress binds and selling the weak ETH hold should fund BTC: binding %s, swaps %+v", plan.Binding, plan.Swaps)
	}
	sw := plan.Swaps[0]
	if sw.Sell != "ETH" || sw.BuyINR > sw.SellValueINR*1.05 || sw.GainINR <= 0 {
		t.Errorf("at equal β a swap frees about as much as it buys, and gains: %+v", sw)
	}
}

// ---------- Concept fixes from the cycle 23 walkthrough ----------

func TestAddIsSizedAsTheRoomLeftAfterTheHolding(t *testing.T) {
	f := newTestFirm(t)
	s := f.sizingRef(100000, 1, 100, 95, 0.12, 4, 6) // half-Kelly ₹12,000 for the whole position
	fresh := s.RecommendedINR
	roomAfterHolding(s, 9000)
	if s.HeldINR != 9000 || s.RecommendedINR > fresh-9000+1 || !strings.Contains(s.Binding, "already held") {
		t.Errorf("an add is the whole-position size less the ₹9,000 held: fresh ₹%.0f → add ₹%.0f (%s)", fresh, s.RecommendedINR, s.Binding)
	}
	roomAfterHolding(s, 50000)
	if s.RecommendedINR != 0 {
		t.Errorf("a holding above every whole-position size leaves no room for an add: ₹%.0f", s.RecommendedINR)
	}
}

func TestPairRemovalNoticeBecomesADelistingOfOurPair(t *testing.T) {
	a := market.Announcement{Title: "Notice of Removal of Spot Trading Pairs - 2026-10-23", Released: time.Now()}
	body := `<p>Binance will remove and cease trading on the following spot trading pairs:</p><ul><li>BONK/FDUSD, JUP/FDUSD</li><li>LDO/FDUSD, WAL/BNB</li><li>ALT/USDT</li></ul>`
	d := market.ParsePairRemoval(a, "2026-10-23", body, "USDT")
	if d == nil || strings.Join(d.Coins, ",") != "ALT" || !strings.Contains(d.Title, "ALT/USDT") {
		t.Fatalf("only the USDT pair the firm trades counts: %+v", d)
	}
	if market.ParsePairRemoval(a, "2026-10-23", "<li>BONK/FDUSD</li><li>WAL/BNB</li>", "USDT") != nil {
		t.Error("a notice with no USDT pair does not affect the firm")
	}
}

func TestClearedExitIsOnlyASellThatPassedTheHardChecks(t *testing.T) {
	pass := []model.Approval{{AgentID: "risk_engine", Decision: "pass"}}
	fail := []model.Approval{{AgentID: "risk_engine", Decision: "fail"}}
	if !clearedExit(&model.Proposal{Action: "SELL", Approvals: pass}) || clearedExit(&model.Proposal{Action: "SELL", Approvals: fail}) || clearedExit(&model.Proposal{Action: "BUY", Approvals: pass}) {
		t.Error("only a sell that passed the risk engine had its capacity counted for later buys")
	}
}

func TestHoldingIsValuedAtItsOwnLevelsAndTimeLeft(t *testing.T) {
	f := newTestFirm(t)
	snap := testSnapshot()
	cd := snap.Coins["SOL"]
	px := cd.PriceUSDT
	pos := &model.Position{Coin: "SOL", StopUSDT: px * 0.97, TargetUSDT: px * 1.06, TimeStopAt: time.Now().Add(6 * time.Hour)}
	hv := f.holdValueOf(pos, cd, nil)
	if hv.HoursLeft != 6 || hv.ToStopPct > -2.9 || hv.ToTargetPct < 5.9 {
		t.Fatalf("valued on its own stop, target and the 6 hours left: %+v", hv)
	}
	if s := hv.PTarget + hv.PStop + hv.PTimeExit; s < 0.98 || s > 1.02 {
		t.Errorf("the three endings must sum to 1: %.3f", s)
	}
	if math.Abs(hv.NetEVPct-(hv.GrossEVPct-hv.ExitCostPct)) > 0.011 || (hv.GrossEVPct > 0) != strings.HasPrefix(hv.Verdict, "hold") {
		t.Errorf("hold exactly while the expected return before costs is positive: %+v", hv)
	}
	// The panel's tilt at template levels carries onto the position's levels.
	before := hv.PTarget
	tiltHold(hv, &model.Forecast{Base: model.OutcomeProbs{PTarget: 0.30}, Consensus: model.OutcomeProbs{PTarget: 0.45}})
	if !hv.PanelTilt || hv.PTarget <= before {
		t.Errorf("a bullish panel must raise the holding's target probability: %.3f → %.3f", before, hv.PTarget)
	}
	through := f.holdValueOf(&model.Position{Coin: "SOL", StopUSDT: px * 1.01, TargetUSDT: px * 1.2}, cd, nil)
	if through.PTarget != 0 || !strings.Contains(through.Verdict, "position monitor") {
		t.Errorf("a holding already through its stop is the monitor's: %+v", through)
	}
}

func TestReportsTravelUpTheLine(t *testing.T) {
	f := newTestFirm(t)
	for _, id := range []string{"quant_researcher", "execution_trader", "ceo", "cio", "cro", "head_research", "pm"} {
		if !f.gate.Allowed(id, ScopeTeamDigest) {
			t.Errorf("%s manages a team and must see its work", id)
		}
	}
	now := time.Now()
	for i, id := range []string{"settlement", "trade_capture", "reconciliation", "pnl_controller", "treasury", "sre", "data_quality", "market_data_engineer",
		"tca_analyst", "execution_engine", "signal_engine", "math_engine", "risk_engine", "compliance_monitor", "calibration_analyst"} {
		f.lastWork[id] = workNote{TS: now.Add(time.Duration(i) * time.Second), Agent: id, Task: "t", Summary: "deep work"}
	}
	f.lastWork["cio"] = workNote{TS: now.Add(-time.Hour), Agent: "cio", Task: "Final decision", Summary: "approved two buys"}
	digest := fmt.Sprint(f.teamDigest("ceo"))
	if !strings.Contains(digest, "approved two buys") {
		t.Errorf("a manager sees every direct report's latest work before deeper notes: %s", digest)
	}
}

func TestSessionsSplitEvenlyAndMergeBack(t *testing.T) {
	coins := []string{"A", "B", "C", "D", "E", "F", "G", "H", "I"}
	parts := split(coins, 2)
	if len(parts) != 2 || len(parts[0])+len(parts[1]) != 9 || len(parts[0]) < 4 || len(parts[1]) < 4 {
		t.Fatalf("two near-equal sessions covering every coin: %v", parts)
	}
	if len(split([]string{"A"}, 3)) != 1 || len(split(coins, 0)) != 1 {
		t.Error("never more sessions than coins, never fewer than one")
	}
	m := mergeViews([]*analystOut{
		{Summary: "first", MarketRegime: "risk_on", Views: []analystView{{Coin: "A"}, {Coin: "B"}}},
		{Summary: "second", MarketRegime: "risk_on", Views: []analystView{{Coin: "C"}}},
	})
	if len(m.Views) != 3 || m.MarketRegime != "risk_on" || !strings.Contains(m.Summary, "second") {
		t.Errorf("one analyst's sessions merge into one set of views: %+v", m)
	}
}

func TestLossAuditRunsAfterSettlementForTheNextCycle(t *testing.T) {
	idx := map[string]int{}
	for i, d := range stageDefs {
		idx[d.Key] = i
	}
	if !(idx["settlement"] < idx["loss_audit"] && idx["loss_audit"] < idx["reporting"] && idx["learning"] < idx["portfolio"]) {
		t.Errorf("stage order %v: the audit follows settlement and precedes the reports", idx)
	}
}

func TestEveryHoldingIsTracedToItsFillsAndApprovals(t *testing.T) {
	f := newTestFirm(t)
	opened := time.Now().Add(-2 * time.Hour)
	for _, o := range []*model.Order{
		{ProposalID: 5, Coin: "ZRO", Side: "BUY", Status: "filled", FilledQty: 2000, NotionalINR: 4995, FeeINR: 5, TS: opened},
		{ProposalID: 33, Coin: "ZRO", Side: "BUY", Status: "filled", FilledQty: 1500, NotionalINR: 3496, FeeINR: 4, TS: opened.Add(time.Hour)},
		{ProposalID: 40, Coin: "ZRO", Side: "SELL", Status: "filled", FilledQty: 500, TS: opened.Add(90 * time.Minute)},
	} {
		f.store.CreateOrder(o)
	}
	f.ledger.Positions["ZRO"] = &model.Position{Coin: "ZRO", Qty: 3000, OpenedAt: opened, ProposalID: 33}
	lt := f.lotTraces()["ZRO"]
	if lt == nil || !lt.Traced || len(lt.Lots) != 2 || lt.Lots[0]["approval"] != int64(5) || lt.SoldQty != 500 {
		t.Fatalf("the ₹5,000 first lot and the ₹3,500 add are both traced to their approvals: %+v", lt)
	}
	f.ledger.Positions["ZRO"].Qty = 3100
	if rec := f.reconcile(); rec["breaks"].(int) == 0 {
		t.Error("a holding its fills do not explain is a reconciliation break")
	}
}

func TestAStragglerSessionCannotHoldTheFirm(t *testing.T) {
	f := newTestFirm(t)
	r := &cycleRun{f: f, ctx: context.Background(), c: &model.Cycle{ID: 1}}
	var got []int
	var cancelled bool
	start := time.Now()
	finished := r.runSessions("Test", 3, 300*time.Millisecond, time.Minute, func(ctx context.Context, i int, commit func(func())) {
		if i == 2 { // the straggler: runs until cancelled, then tries to write late
			<-ctx.Done()
			cancelled = true
			commit(func() { got = append(got, i) })
			return
		}
		commit(func() { got = append(got, i) })
	})
	if finished != 2 || len(got) != 2 || time.Since(start) > 5*time.Second {
		t.Fatalf("two sessions kept, the straggler cut after its grace: finished %d, kept %v, took %s", finished, got, time.Since(start))
	}
	time.Sleep(50 * time.Millisecond)
	if !cancelled || len(got) != 2 {
		t.Errorf("the straggler is cancelled and its late result discarded: cancelled=%v kept=%v", cancelled, got)
	}
	if n := r.runSessions("All", 4, time.Second, time.Minute, func(ctx context.Context, i int, commit func(func())) {}); n != 4 {
		t.Errorf("when every session finishes the stage waits for all: %d", n)
	}
}

// ---------- Quant desk ----------

func TestQuantDeskFormulas(t *testing.T) {
	// Rogers–Satchell: flat open/close with ±1% wicks is √(ln²1.01 + ln²0.99) per hour.
	var flat []market.Candle
	for i := 0; i < 50; i++ {
		flat = append(flat, market.Candle{Open: 100, High: 101, Low: 99, Close: 100})
	}
	near(t, "Rogers–Satchell hourly vol", rogersSatchell(flat), math.Sqrt(math.Log(1.01)*math.Log(1.01)+math.Log(0.99)*math.Log(0.99)), 1e-9)

	// Variance ratio: ≈1 for a random walk, >1 for trending, <1 for reverting returns.
	rng := rand.New(rand.NewSource(3))
	ar := func(phi float64) []float64 {
		r, prev := make([]float64, 2000), 0.0
		for i := range r {
			prev = phi*prev + rng.NormFloat64()*0.01
			r[i] = prev
		}
		return r
	}
	if vr, z := varianceRatio(ar(0), 6); math.Abs(vr-1) > 0.15 || math.Abs(z) > 2.5 {
		t.Errorf("random walk VR(6) %.2f z %.1f, want ≈1", vr, z)
	}
	if vr, z := varianceRatio(ar(0.3), 6); vr < 1.3 || z < 3 {
		t.Errorf("trending returns VR(6) %.2f z %.1f, want clearly >1", vr, z)
	}
	if vr, z := varianceRatio(ar(-0.3), 6); vr > 0.8 || z > -3 {
		t.Errorf("reverting returns VR(6) %.2f z %.1f, want clearly <1", vr, z)
	}

	// Momentum, liquidity and the noise-hit chance of the stop.
	up := trend(800, 0.002, 0.004, 9)
	q := quantMetrics(up, up, 50e6)
	if q.MomScore <= 0.2 || q.Mom7d <= 0 || q.Liquidity != "normal" || q.HoursUsed != 720 || math.Abs(q.BetaBTC-1) > 0.01 {
		t.Errorf("a steady uptrend has positive momentum, β 1 to itself and normal liquidity at $50M: %+v", q)
	}
	m := &model.MathSheet{StopPct: q.DailyVolPct, HorizonHours: 48, SetupSamples: 100, SetupIndependent: 25, SetupEVPct: 1.2, SetupSDPct: 5, CostPct: 0.2}
	tq := forTrade(q, m)
	near(t, "a stop one daily σ away is touched by a driftless day 2Φ(−1) of the time", tq.NoiseStopProb, 0.317, 0.002)
	near(t, "edge after costs t = (1.2 − 0.2) / (5/√25 independent samples)", tq.EdgeT, 1, 1e-9)
	if sizingVol(&model.MathSheet{DailyVolPct: 4, Quant: &model.QuantMetrics{EWMAVolDailyPct: 6}}) != 6 {
		t.Error("the calculator sizes on the volatility forecast")
	}
}

func TestQuantAnalystsAreDeterministicAndQuoteOneSize(t *testing.T) {
	f := newTestFirm(t)
	snap := testSnapshot()
	cd := snap.Coins["SOL"]
	px := cd.PriceUSDT
	m := f.mathSheet(cd, cd.Candles, px, px*0.95, px*1.1, 0, 0, "test")
	r := &cycleRun{f: f, ctx: context.Background(), c: &model.Cycle{ID: 1}, snap: snap, sheets: map[string]*model.MathSheet{"SOL": m},
		hist: map[string][]market.Candle{"SOL": cd.Candles, "BTC": snap.Coins["BTC"].Candles}, forecasts: map[string]*model.Forecast{}}
	r.measureSheets()
	if m.Quant == nil || m.Quant.HoursUsed == 0 {
		t.Fatal("every sheet carries the quant desk's measures")
	}
	a, b := r.quantViews([]string{"SOL"}), r.quantViews([]string{"SOL"})
	sizes := map[float64]bool{}
	for id, out := range a {
		if len(out.Views) != 1 || out.Views[0].MechanicalView == "" || fmt.Sprint(out.Views) != fmt.Sprint(b[id].Views) {
			t.Errorf("%s: one deterministic view per idea: %+v", id, out.Views)
		}
		sizes[out.Views[0].MaxSizePct] = true
	}
	if len(a) != 3 || len(sizes) != 1 {
		t.Errorf("three analysts, one calculator size between them: %d analysts, sizes %v", len(a), sizes)
	}
	if f.org.Get("math_analyst_1").Kind != "system" {
		t.Error("the math analysts are deterministic agents")
	}
}

func TestSetupBacktestCountsIndependentSamples(t *testing.T) {
	f := newTestFirm(t)
	cs := trend(1000, 0.0004, 0.006, 21)
	m := f.mathSheet(coinFrom(cs, "X"), cs, cs[len(cs)-1].Close, cs[len(cs)-1].Close*0.96, cs[len(cs)-1].Close*1.08, 0, 0, "t")
	if m.SetupSamples == 0 || m.SetupIndependent == 0 || m.SetupIndependent > m.SetupSamples || m.SetupIndependent > len(cs)/m.HorizonHours+1 || m.SetupSDPct <= 0 {
		t.Errorf("overlapping 48h windows are one sample each: %d matches, %d independent, sd %.2f%%", m.SetupSamples, m.SetupIndependent, m.SetupSDPct)
	}
}

func TestNotesReachAnyColleagueAndManagersSeeTheirWholeOrg(t *testing.T) {
	f := newTestFirm(t)
	if m := f.memo(1, "macro_analyst", "cro", "note", "BTC dominance", "rising 0.8pp today", "", ""); m == nil {
		t.Error("a note crosses departments, like an email in a real firm")
	}
	if m := f.memo(1, "macro_analyst", "cro", "memo", "x", "y", "", ""); m != nil {
		t.Error("formal memos still follow the reporting line")
	}
	for i, id := range []string{"market_data_engineer", "settlement", "math_analyst_1", "news_officer", "cio"} {
		f.lastWork[id] = workNote{TS: time.Now().Add(time.Duration(i) * time.Second), Agent: id, Task: "t", Summary: strings.Repeat("detail ", 60)}
	}
	digest := fmt.Sprint(f.teamDigest("board"))
	for _, name := range []string{"Market Data Engineer", "Settlement Analyst", "Math Analyst", "News & Incident Officer", "Chief Investment Officer"} {
		if !strings.Contains(digest, name) {
			t.Errorf("the Board sees %s's work too: %.300s", name, digest)
		}
	}
}

func TestSameInputsGiveTheSameNumbers(t *testing.T) {
	f := newTestFirm(t)
	cs := trend(600, 0.0003, 0.007, 31)
	cd := coinFrom(cs, "X")
	px := cd.PriceUSDT
	a := f.mathSheet(cd, cs, px, px*0.96, px*1.08, 0, 0, "t")
	b := f.mathSheet(cd, cs, px, px*0.96, px*1.08, 0, 0, "t")
	if a.MCProbTarget != b.MCProbTarget || a.MCExpReturnPct != b.MCExpReturnPct || a.OpportunityScore != b.OpportunityScore {
		t.Errorf("a reproducible engine: run 1 MC %.3f / EV %.2f, run 2 MC %.3f / EV %.2f", a.MCProbTarget, a.MCExpReturnPct, b.MCProbTarget, b.MCExpReturnPct)
	}
	o1, o2 := f.optimizeLevels(cd, cs), f.optimizeLevels(cd, cs)
	if o1.StopUSDT != o2.StopUSDT || o1.TargetUSDT != o2.TargetUSDT || o1.OpportunityScore != o2.OpportunityScore {
		t.Error("the level optimiser picks the same levels for the same data")
	}
	c := f.mathSheet(cd, cs, px, px*0.95, px*1.08, 0, 0, "t")
	if c.MCProbTarget == a.MCProbTarget && c.MCProbStop == a.MCProbStop {
		t.Log("different levels may coincide by chance; not an error")
	}
}
