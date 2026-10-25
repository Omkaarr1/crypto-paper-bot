package firm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"cryptofirm/internal/market"
	"cryptofirm/internal/model"
	"cryptofirm/internal/store"
)

type stageDef struct{ Key, Name, Dept, Lead string }

var stageDefs = []stageDef{
	{"market_data", "Market Data", "technology", "market_data_engineer"},
	{"learning", "Learning & Recovery Plan", "risk", "recovery_decider"},
	{"intel", "Reporting Officers", "research", "news_officer"},
	{"trend_desk", "Rules Book & Event Check", "quant", "trend_trader"},
	{"screening", "Quant Screen", "quant", "signal_engine"},
	{"research", "Research & Forecast Panel", "research", "head_research"},
	{"consensus", "Consensus & Confirmation", "research", "forecast_aggregator"},
	{"synthesis", "Research Notes", "research", "head_research"},
	{"math", "Math Desk", "quant", "quant_researcher"},
	{"portfolio", "Portfolio Construction", "investment", "pm"},
	{"risk", "Risk & Compliance", "risk", "cro"},
	{"approval", "Approval Chain", "investment", "cio"},
	{"execution", "Execution", "trading", "execution_trader"},
	{"settlement", "Settlement & P&L", "operations", "coo"},
	{"loss_audit", "Loss Audit", "risk", "loss_auditor"},
	{"followups", "Follow-up Tasks", "governance", "ceo"},
	{"reporting", "Reporting & Governance", "governance", "ceo"},
}

// errSkip marks a stage with nothing to do.
type errSkip struct{ reason string }

func (e errSkip) Error() string { return e.reason }

func skip(format string, a ...any) error { return errSkip{fmt.Sprintf(format, a...)} }

// ---------- agent output shapes ----------

type analystView struct {
	Coin        string   `json:"coin"`
	Stance      string   `json:"stance"`
	Confidence  int      `json:"confidence"`
	KeyPoints   []string `json:"key_points"`
	Risks       []string `json:"risks"`
	PriceTarget float64  `json:"price_target_usdt"`
	PTarget     float64  `json:"p_target_first"`
	TimeoutRet  float64  `json:"time_exit_return_pct"`
}

type analystOut struct {
	Summary      string        `json:"summary"`
	MarketRegime string        `json:"market_regime"`
	Views        []analystView `json:"views"`
}

type ideaOut struct {
	Coin         string   `json:"coin"`
	Direction    string   `json:"direction"`
	Thesis       string   `json:"thesis"`
	Conviction   int      `json:"conviction"`
	Catalysts    []string `json:"catalysts"`
	Invalidation string   `json:"invalidation"`
	TargetUSDT   float64  `json:"target_usdt"`
	HorizonHours int      `json:"horizon_hours"`
	Evidence     []string `json:"evidence"`
}

type posReview struct {
	Coin       string `json:"coin"`
	Assessment string `json:"assessment"`
	Reason     string `json:"reason"`
}

type synthOut struct {
	Summary         string      `json:"summary"`
	MarketRegime    string      `json:"market_regime"`
	Ideas           []ideaOut   `json:"ideas"`
	PositionReviews []posReview `json:"position_reviews"`
	Rejected        []struct {
		Coin   string `json:"coin"`
		Reason string `json:"reason"`
	} `json:"rejected"`
}

type mathView struct {
	Coin           string   `json:"coin"`
	MechanicalView string   `json:"mechanical_view"`
	FairWinProb    float64  `json:"fair_win_probability"`
	StopUSDT       float64  `json:"recommended_stop_usdt"`
	TargetUSDT     float64  `json:"recommended_target_usdt"`
	MaxSizePct     float64  `json:"max_size_pct_equity"`
	Notes          []string `json:"notes"`
}

type mathOut struct {
	Summary string     `json:"summary"`
	Views   []mathView `json:"views"`
}

type paOut struct {
	Summary             string   `json:"summary"`
	ConcentrationNotes  []string `json:"concentration_notes"`
	CorrelationWarnings []string `json:"correlation_warnings"`
	MaxAllocation       []struct {
		Coin   string  `json:"coin"`
		MaxPct float64 `json:"max_pct"`
	} `json:"max_allocation"`
	CashView string `json:"cash_view"`
}

type pmProposal struct {
	Coin           string  `json:"coin"`
	Action         string  `json:"action"`
	SizeINR        float64 `json:"size_inr"`
	SellFraction   float64 `json:"sell_fraction"`
	EntryUSDT      float64 `json:"entry_usdt"`
	StopUSDT       float64 `json:"stop_loss_usdt"`
	TargetUSDT     float64 `json:"take_profit_usdt"`
	WinProbability float64 `json:"win_probability"`
	TimeHorizon    string  `json:"time_horizon"`
	Rationale      string  `json:"rationale"`
}

type pmOut struct {
	Summary   string       `json:"summary"`
	Proposals []pmProposal `json:"proposals"`
}

type riskAssess struct {
	ProposalID     int64    `json:"proposal_id"`
	RiskLevel      string   `json:"risk_level"`
	Recommendation string   `json:"recommendation"`
	SuggestedSize  float64  `json:"suggested_size_inr"`
	Notes          []string `json:"notes"`
}

type riskOut struct {
	Summary     string       `json:"summary"`
	Assessments []riskAssess `json:"assessments"`
}

type decisionOut struct {
	ProposalID   int64   `json:"proposal_id"`
	Decision     string  `json:"decision"`
	ApprovedSize float64 `json:"approved_size_inr"`
	Comment      string  `json:"comment"`
}

type approvalOut struct {
	Summary   string        `json:"summary"`
	Decisions []decisionOut `json:"decisions"`
}

type execPlan struct {
	ProposalID     int64   `json:"proposal_id"`
	Style          string  `json:"style"`
	MaxSlippageBps float64 `json:"max_slippage_bps"`
	Note           string  `json:"note"`
}

type execOut struct {
	Summary string     `json:"summary"`
	Plans   []execPlan `json:"plans"`
}

// ---------- cycle state ----------

type cycleRun struct {
	f   *Firm
	ctx context.Context
	c   *model.Cycle

	mu         sync.Mutex
	snap       *market.Snapshot
	candidates []string
	held       []string
	views      map[string]*analystOut
	synth      *synthOut
	ideas      []ideaOut
	forecasts  map[string]*model.Forecast
	sheets     map[string]*model.MathSheet
	hist       map[string][]market.Candle
	mathViews  map[string]*mathOut
	pa         *paOut
	paDone     chan struct{}
	chainStart map[int64]float64
	pm         *pmOut
	proposals  []*model.Proposal
	riskViews  map[string]*riskOut
	orders     []*model.Order
	evidence   []string
	stageIdx   int

	learner   *learner
	recovery  *recoveryPlan
	approvers []approverRecord

	earlyDone     chan struct{} // the Desk Head and the CCO rule while the risk analysts work
	earlyVerdicts map[string]verdict

	positioning map[string]*model.Positioning
	holdVals    map[string]*model.HoldValue
	alloc       *allocPlan
	posDone     chan struct{}
	newsDone    chan struct{}

	// The News Officer's raw feeds, published as soon as they are fetched,
	// for the event check on the rules book (council.go).
	raw         *newsRaw
	rawOnce     sync.Once
	newsRawDone chan struct{}
}

// sysStage maps deterministic agents to the stage they work in, so their
// participation is credited correctly while stages run concurrently.
var sysStage = map[string]string{
	"market_data_engineer": "market_data", "data_quality": "market_data", "signal_engine": "screening",
	"math_engine": "math", "risk_engine": "risk", "compliance_monitor": "risk",
	"execution_engine": "execution", "tca_analyst": "execution",
	"trade_capture": "settlement", "settlement": "settlement", "reconciliation": "settlement", "pnl_controller": "settlement",
	"treasury": "settlement", "sre": "settlement", "cto": "settlement", "coo": "settlement", "cfo": "settlement",
	"head_people": "reporting", "forecast_aggregator": "consensus", "confirmation_engine": "consensus",
	"calibration_analyst": "settlement", "systematic_trader": "portfolio",
	"trade_learner": "learning", "recovery_decider": "learning",
	"math_analyst_1": "math", "math_analyst_2": "math", "math_analyst_3": "math", "market_risk": "risk", "liquidity_risk": "risk",
	"positioning_officer": "intel", "risk_allocator": "portfolio", "trend_trader": "trend_desk",
}

// touch records that agent took part in the stage with key (or the stage
// currently running when the key is not a stage).
func (r *cycleRun) touch(key, agent string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	idx := r.stageIdx
	if key == "" {
		key = sysStage[agent]
	}
	for i := range r.c.Stages {
		if r.c.Stages[i].Key == key {
			idx = i
		}
	}
	st := &r.c.Stages[idx]
	for _, a := range st.AgentIDs {
		if a == agent {
			return
		}
	}
	st.AgentIDs = append(st.AgentIDs, agent)
}

// publish saves the cycle and broadcasts a consistent copy of it.
func (r *cycleRun) publish() {
	r.mu.Lock()
	cp := *r.c
	cp.Stages = make([]model.StageRecord, len(r.c.Stages))
	for i, st := range r.c.Stages {
		st.AgentIDs = append([]string{}, st.AgentIDs...)
		cp.Stages[i] = st
	}
	cp.Candidates = append([]string{}, r.c.Candidates...)
	cp.Ideas = append([]string{}, r.c.Ideas...)
	r.mu.Unlock()
	r.f.storeErr(fmt.Sprintf("cycle #%d", cp.ID), r.f.store.SaveCycle(&cp))
	r.f.bus.Publish("cycle", &cp)
}

func (r *cycleRun) addCost(c float64) {
	r.mu.Lock()
	r.c.Stats.LLMCalls++
	r.c.Stats.CostUSD += c
	r.mu.Unlock()
}

func (r *cycleRun) sheetsFor(coins []string) map[string]any {
	r.mu.Lock()
	out := map[string]any{}
	for _, c := range coins {
		if s := r.sheets[c]; s != nil {
			out[c] = s
		}
	}
	if len(out) == 0 {
		r.mu.Unlock()
		return nil
	}
	views := map[string][]mathView{}
	for id, mv := range r.mathViews {
		for _, v := range mv.Views {
			for _, c := range coins {
				if v.Coin == c {
					v.Notes = append([]string{"by " + r.f.agentName(id)}, v.Notes...)
					views[c] = append(views[c], v)
				}
			}
		}
	}
	r.mu.Unlock()
	sizing := map[string]float64{}
	eq := r.f.book().Equity()
	for c, v := range out {
		m := v.(*model.MathSheet)
		if sz := r.f.sizingRef(eq, 1, m.EntryUSDT, m.StopUSDT, r.halfKelly(c, m), sizingVol(m), m.VaR95Pct); eq > 0 {
			r.decide(sz, c, "pm", r.ideaEV(c, m), m.RewardRisk, m.StopPct, m)
			sizing[c] = round2(sz.RecommendedINR / eq * 100)
		}
	}
	return map[string]any{"sheets": out, "math_analyst_views": views, "sizing_calculator_pct_of_equity": sizing}
}

// ideaEV is the house EV of an idea at the math desk's template levels: the
// forecast consensus when it priced those levels, else the sheet's blend.
func (r *cycleRun) ideaEV(coin string, m *model.MathSheet) float64 {
	if fc := r.forecasts[coin]; fc != nil && m != nil && sameLevels(fc.StopUSDT, m.StopUSDT) && sameLevels(fc.TargetUSDT, m.TargetUSDT) {
		return fc.Consensus.EVPct
	}
	if m == nil {
		return 0
	}
	return m.OpportunityScore
}

func (f *Firm) runCycle(ctx context.Context, trigger string) {
	c := &model.Cycle{StartedAt: time.Now(), Status: "running", Trigger: trigger}
	for _, d := range stageDefs {
		c.Stages = append(c.Stages, model.StageRecord{Key: d.Key, Name: d.Name, Dept: d.Dept, Status: "pending", AgentIDs: []string{}})
	}
	if err := f.store.CreateCycle(c); err != nil {
		f.log("error", "system", "ceo", 0, "could not create cycle: "+err.Error(), nil)
		return
	}
	r := &cycleRun{f: f, ctx: ctx, c: c, views: map[string]*analystOut{}, forecasts: map[string]*model.Forecast{},
		sheets: map[string]*model.MathSheet{}, hist: map[string][]market.Candle{}, mathViews: map[string]*mathOut{}, riskViews: map[string]*riskOut{}}
	f.mu.Lock()
	f.run = r
	f.status.CycleID = c.ID
	f.mu.Unlock()
	f.log("info", "stage", "ceo", c.ID, fmt.Sprintf("Trading cycle #%d started (%s)", c.ID, trigger), nil)
	f.bulletin(c.ID, "ceo", fmt.Sprintf("Cycle #%d started", c.ID), "A new trading cycle has begun. All departments stand by for their stage.")
	r.publish()

	steps := []func(*model.StageRecord) (string, any, error){
		r.marketData, r.learningStage, nil, r.trendDesk, r.screening, r.research, r.consensus, r.synthesis, r.math, r.portfolio,
		r.risk, r.approval, r.execution, r.settlement, r.lossAuditStage, r.followups, r.reporting,
	}
	// Stages in the same group run concurrently: the research notes and the
	// math desk; the loss audit and the follow-ups. The reporting officers
	// (2) run in the background alongside everything up to portfolio
	// construction. The Trend Desk (3) trades before the committee so its
	// rules-based orders are in the book the committee sees. The loss audit
	// runs after settlement, so the next cycle starts with it.
	groups := [][]int{{0}, {1}, {2}, {3}, {4}, {5}, {6}, {7, 8}, {9}, {10}, {11}, {12}, {13}, {14, 15}, {16}}
	status := "completed"
	for _, g := range groups {
		if ctx.Err() != nil {
			status = "aborted"
			break
		}
		if stageDefs[g[0]].Key == "intel" {
			r.startIntel(g[0])
			continue
		}
		fns := make([]func(*model.StageRecord) (string, any, error), len(g))
		for k, i := range g {
			fns[k] = steps[i]
		}
		failedAt, err := r.runGroup(g, fns)
		if err == nil {
			continue
		}
		if errors.Is(err, errBudget) {
			status = "aborted"
			c.Summary = "Aborted: the daily AI budget is exhausted. Trading resumes tomorrow or when the budget is raised."
			f.log("warn", "system", "sre", c.ID, c.Summary, nil)
			break
		}
		status = "failed"
		c.Summary = fmt.Sprintf("Failed at %s: %v", stageDefs[failedAt].Name, err)
		f.mu.Lock()
		f.status.LastError = c.Summary
		f.mu.Unlock()
		break
	}
	for i := range c.Stages {
		if c.Stages[i].Status == "pending" {
			c.Stages[i].Status = "skipped"
		}
	}
	now := time.Now()
	c.EndedAt = &now
	c.Status = status
	if c.Summary == "" {
		c.Summary = r.headline()
	}
	r.publish()
	ref := f.ev.WriteDossier(c.ID, r.dossier())
	f.log(map[bool]string{true: "success", false: "warn"}[status == "completed"], "stage", "ceo", c.ID,
		fmt.Sprintf("Cycle #%d %s in %s: %s", c.ID, status, now.Sub(c.StartedAt).Round(time.Second), c.Summary), map[string]any{"dossier": ref})
	f.bulletin(c.ID, "ceo", fmt.Sprintf("Cycle #%d %s", c.ID, status), c.Summary)
}

// runGroup runs one or more stages concurrently and returns the first
// hard failure (skips are not failures).
func (r *cycleRun) runGroup(idx []int, fns []func(*model.StageRecord) (string, any, error)) (int, error) {
	f, c := r.f, r.c
	var names []string
	r.mu.Lock()
	r.stageIdx = idx[0]
	now := time.Now()
	for _, i := range idx {
		st := &c.Stages[i]
		st.Status, st.StartedAt = "running", &now
		names = append(names, st.Name)
	}
	c.Stage = c.Stages[idx[0]].Key
	r.mu.Unlock()
	f.mu.Lock()
	f.status.Stage, f.status.StageName = c.Stages[idx[0]].Key, strings.Join(names, " + ")
	f.mu.Unlock()
	r.publish()
	f.publishStatus()
	for _, i := range idx {
		f.log("info", "stage", stageDefs[i].Lead, c.ID, "Stage started: "+c.Stages[i].Name, nil)
	}

	type result struct {
		summary string
		out     any
		err     error
	}
	results := make([]result, len(idx))
	var wg sync.WaitGroup
	for k, i := range idx {
		wg.Add(1)
		go func(k, i int) {
			defer wg.Done()
			defer func() {
				if p := recover(); p != nil {
					results[k] = result{err: fmt.Errorf("stage crashed: %v", p)}
				}
			}()
			sm, out, err := fns[k](&c.Stages[i])
			results[k] = result{sm, out, err}
			r.finishStage(i, sm, out, err)
		}(k, i)
	}
	wg.Wait()
	for k, i := range idx {
		var sk errSkip
		if err := results[k].err; err != nil && !errors.As(err, &sk) {
			return i, err
		}
	}
	return -1, nil
}

func (r *cycleRun) finishStage(i int, summary string, out any, err error) {
	f, c := r.f, r.c
	r.mu.Lock()
	st := &c.Stages[i]
	end := time.Now()
	st.EndedAt = &end
	var sk errSkip
	switch {
	case err == nil:
		st.Status, st.Summary = "done", summary
	case errors.As(err, &sk):
		st.Status, st.Summary = "skipped", sk.reason
	default:
		st.Status, st.Summary = "failed", err.Error()
	}
	if out != nil {
		if b, jerr := json.Marshal(out); jerr == nil {
			st.Output = b
		}
	}
	name, status, sum := st.Name, st.Status, st.Summary
	r.mu.Unlock()
	r.publish()
	switch status {
	case "done":
		f.log("success", "stage", stageDefs[i].Lead, c.ID, name+": "+sum, nil)
		f.bulletin(c.ID, stageDefs[i].Lead, name+" complete", sum)
	case "skipped":
		f.log("info", "stage", stageDefs[i].Lead, c.ID, name+" skipped: "+sum, nil)
	default:
		f.log("error", "stage", stageDefs[i].Lead, c.ID, name+" failed: "+sum, nil)
	}
}

func (r *cycleRun) headline() string {
	s := r.c.Stats
	parts := []string{fmt.Sprintf("%d candidates", len(r.candidates)), fmt.Sprintf("%d ideas", len(r.ideas)),
		fmt.Sprintf("%d forecasts", s.Forecasts), fmt.Sprintf("%d proposals", s.Proposals),
		fmt.Sprintf("%d approved", s.Approved), fmt.Sprintf("%d executed", s.Executed)}
	rules := ""
	if r.f.cfg.TrendDesk {
		rules = fmt.Sprintf(". Rules book: %d trade(s)", s.RulesTrades)
	}
	l := r.f.book()
	return strings.Join(parts, " → ") + rules + fmt.Sprintf(". Equity ₹%.0f (%+.2f%%). %d AI calls, $%.3f.", l.Equity(),
		(l.Equity()-l.StartingCapital)/l.StartingCapital*100, s.LLMCalls, s.CostUSD)
}

// parallel runs fn for each id concurrently and waits.
func parallel(ids []string, fn func(id string)) {
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			fn(id)
		}(id)
	}
	wg.Wait()
}

// ---------- 1. market data ----------

func (r *cycleRun) marketData(st *model.StageRecord) (string, any, error) {
	f := r.f
	var snap *market.Snapshot
	err := f.sysWork("market_data_engineer", r.c.ID, "Market data ingestion", func() (string, string, error) {
		var err error
		snap, err = f.mkt.BuildSnapshot(r.ctx, f.cfg.Universe)
		if err != nil {
			return "", "", err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "USDT/INR **%.2f** · Fear & Greed **%d (%s)** · BTC dominance **%.1f%%** · total market cap 24h **%+.2f%%**\n\n",
			snap.USDTINR, snap.FearGreed.Value, snap.FearGreed.Classification, snap.Global.BTCDominance, snap.Global.MarketCapChange24)
		b.WriteString("| Coin | Price USDT | 1h % | 24h % | 7d % | RSI 1h | Trend 4h | ATR % | Spread bps | Vol 24h $M |\n|---|---|---|---|---|---|---|---|---|---|\n")
		for _, c := range snap.Order {
			d := snap.Coins[c]
			fmt.Fprintf(&b, "| %s | %.6g | %+.2f | %+.2f | %+.2f | %.1f | %s | %.2f | %.2f | %.0f |\n", c, d.PriceUSDT, d.Change1h, d.Change24h, d.Change7d, d.RSI14, d.Trend4h, d.ATRPct, d.SpreadBps, d.QuoteVol24h/1e6)
		}
		return fmt.Sprintf("Snapshot of %d coins; USDT/INR %.2f; Fear & Greed %d (%s)", len(snap.Coins), snap.USDTINR, snap.FearGreed.Value, snap.FearGreed.Classification), b.String(), nil
	})
	if err != nil {
		return "", nil, err
	}
	f.sysWork("data_quality", r.c.ID, "Data quality checks", func() (string, string, error) {
		var b strings.Builder
		bad := 0
		for _, c := range snap.Order {
			if iss := snap.Coins[c].DataIssues; len(iss) > 0 {
				bad++
				fmt.Fprintf(&b, "- **%s**: %s\n", c, strings.Join(iss, "; "))
			}
		}
		for _, iss := range snap.Issues {
			fmt.Fprintf(&b, "- %s\n", iss)
		}
		if b.Len() == 0 {
			b.WriteString("All coins passed timestamp continuity, staleness and price-consistency checks.\n")
		}
		return fmt.Sprintf("%d of %d coins clean, %d flagged, %d fetch issues", len(snap.Coins)-bad, len(snap.Coins), bad, len(snap.Issues)), b.String(), nil
	})
	r.snap = snap
	f.mu.Lock()
	f.snap = snap
	f.mu.Unlock()
	f.markBook(snap)
	f.bus.Publish("market", f.MarketView())
	var coins []map[string]any
	for _, c := range snap.Order {
		d := snap.Coins[c]
		coins = append(coins, map[string]any{"coin": c, "price_usdt": d.PriceUSDT, "change_24h": round2(d.Change24h), "rsi": round2(d.RSI14), "trend_4h": d.Trend4h, "score": math.Round(d.Score), "signal": d.Signal})
	}
	return fmt.Sprintf("%d coins ingested · USDT/INR %.2f · Fear & Greed %d (%s)", len(snap.Coins), snap.USDTINR, snap.FearGreed.Value, snap.FearGreed.Classification),
		map[string]any{"overview": overview(snap), "coins": coins, "issues": snap.Issues}, nil
}

// ---------- 2. quant screen ----------

func (r *cycleRun) screening(st *model.StageRecord) (string, any, error) {
	f, snap := r.f, r.snap
	r.held = f.heldCoins()
	restricted := map[string]bool{}
	for _, c := range f.cfg.RestrictedCoins {
		restricted[c] = true
	}
	var eligible []string
	for _, c := range snap.Order {
		d := snap.Coins[c]
		if !restricted[c] && d.QuoteVol24h >= f.cfg.MinVolumeUSDT && len(d.DataIssues) == 0 {
			eligible = append(eligible, c)
		}
	}
	scan := union(eligible, r.held)

	// The math engine optimises stop/target geometry for every eligible coin
	// over ~6 weeks of hourly history and ranks them by blended expected value.
	f.sysWork("math_engine", r.c.ID, "Opportunity scan", func() (string, string, error) {
		var wg sync.WaitGroup
		sem := make(chan struct{}, 6)
		for _, c := range scan {
			cd := snap.Coins[c]
			if cd == nil {
				continue
			}
			wg.Add(1)
			go func(c string, cd *market.CoinData) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				hist, err := f.mkt.Klines(r.ctx, f.mkt.Symbol(c), "1h", f.cfg.HistoryHours)
				if err != nil {
					hist = nil
				}
				sheet := f.optimizeLevels(cd, hist)
				r.mu.Lock()
				r.hist[c], r.sheets[c] = hist, sheet
				r.mu.Unlock()
			}(c, cd)
		}
		wg.Wait()
		var b strings.Builder
		b.WriteString("| Coin | Screen | Best stop | Best target | R:R | Hist EV | Similar-setup EV | MC EV | Blended EV after costs | Signal |\n|---|---|---|---|---|---|---|---|---|---|\n")
		for _, c := range r.rankByOpportunity(scan) {
			m := r.sheets[c]
			if m == nil {
				continue
			}
			fmt.Fprintf(&b, "| %s | %.0f | −%.2f%% | +%.2f%% | %.2f | %+.2f%% | %+.2f%% (n=%d) | %+.2f%% | **%+.2f%%** | %s |\n", c, snap.Coins[c].Score, m.StopPct, m.TargetPct, m.RewardRisk, m.EVPctHist, m.SetupEVPct, m.SetupSamples, m.EVPctMC, m.OpportunityScore, m.Mechanical)
		}
		pos := 0
		for _, c := range scan {
			if m := r.sheets[c]; m != nil && m.OpportunityScore > 0 {
				pos++
			}
		}
		return fmt.Sprintf("Optimised levels for %d coins; %d show positive blended expected value after costs", len(scan), pos), b.String(), nil
	})
	r.measureSheets()
	r.valueHoldings()

	// Candidates: the best new opportunities by expected value first, topped
	// up with the strongest screen scores; held coins are reviewed on top, so
	// they never crowd new ideas out of the panel.
	isHeld := map[string]bool{}
	for _, c := range r.held {
		isHeld[c] = true
	}
	var picked []string
	for _, c := range r.rankByOpportunity(eligible) {
		if m := r.sheets[c]; m != nil && !isHeld[c] && m.OpportunityScore > 0 && len(picked) < f.cfg.CandidatesPerCycle {
			picked = append(picked, c)
		}
	}
	for _, c := range eligible {
		if len(picked) >= f.cfg.CandidatesPerCycle {
			break
		}
		if !isHeld[c] {
			picked = union(picked, []string{c})
		}
	}
	r.candidates = union(picked, r.held)
	r.c.Candidates = r.candidates
	f.sysWork("signal_engine", r.c.ID, "Universe screen", func() (string, string, error) {
		var b strings.Builder
		b.WriteString("| Rank | Coin | Score | Signal | Reasons |\n|---|---|---|---|---|\n")
		for i, c := range snap.Order {
			d := snap.Coins[c]
			fmt.Fprintf(&b, "| %d | %s | %.1f | %s | %s |\n", i+1, c, d.Score, d.Signal, strings.Join(d.Reasons, "; "))
		}
		return fmt.Sprintf("Candidates: %s (held coins always reviewed: %s)", strings.Join(r.candidates, ", "), orNone(r.held)), b.String(), nil
	})
	return fmt.Sprintf("Scanned %d coins → candidates %s", len(scan), strings.Join(r.candidates, ", ")),
		map[string]any{"candidates": r.candidates, "held": r.held, "screen": screenPackets(snap, snap.Order), "opportunities": r.scanDigest(scan)}, nil
}

// rankByOpportunity orders coins by the math engine's blended expected value.
func (r *cycleRun) rankByOpportunity(coins []string) []string {
	out := append([]string{}, coins...)
	r.mu.Lock()
	defer r.mu.Unlock()
	score := func(c string) float64 {
		if m := r.sheets[c]; m != nil {
			return m.OpportunityScore
		}
		return -1e9
	}
	sort.SliceStable(out, func(i, j int) bool { return score(out[i]) > score(out[j]) })
	return out
}

// scanDigest is the opportunity scan as seen by entitled agents.
func (r *cycleRun) scanDigest(coins []string) []map[string]any {
	var out []map[string]any
	for _, c := range r.rankByOpportunity(coins) {
		r.mu.Lock()
		m := r.sheets[c]
		r.mu.Unlock()
		if m == nil {
			continue
		}
		out = append(out, map[string]any{"coin": c, "screen_score": r.snap.Coins[c].Score, "best_stop_pct": m.StopPct, "best_target_pct": m.TargetPct,
			"reward_risk": m.RewardRisk, "hist_ev_pct": m.EVPctHist, "similar_setup_ev_pct": m.SetupEVPct, "similar_setups": m.SetupSamples,
			"mc_ev_pct": m.EVPctMC, "blended_ev_after_costs_pct": m.OpportunityScore, "mechanical": m.Mechanical, "kelly": m.Kelly})
	}
	return out
}

func orNone(xs []string) string {
	if len(xs) == 0 {
		return "none"
	}
	return strings.Join(xs, ", ")
}

// ---------- 3. research ----------

func (r *cycleRun) research(st *model.StageRecord) (string, any, error) {
	f := r.f
	var team []string
	for _, role := range []string{"technical_analyst", "market_structure_analyst", "macro_analyst", "sentiment_analyst"} {
		team = append(team, f.org.RoleIDs(role)...)
	}
	team = append(team, "quant_researcher")
	coins := r.candidates
	r.wait(r.posDone, 45*time.Second, "Positioning report")
	r.wait(r.newsDone, 45*time.Second, "News report")
	// The slowest disciplines split their coins over two parallel sessions,
	// within the firm's limit on concurrent AI sessions.
	type job struct {
		id       string
		coins    []string
		part, of int
	}
	var jobs []job
	for _, id := range team {
		n := 1
		if strings.HasPrefix(id, "technical_analyst") && len(coins) >= 8 {
			n = 2
		}
		parts := split(coins, n)
		for i, cs := range parts {
			jobs = append(jobs, job{id, cs, i + 1, len(parts)})
		}
	}
	var firstErr error
	got := map[string][]*analystOut{}
	prev := r.f.previousViews()
	r.runSessions("Research panel", len(jobs), 45*time.Second, 7*time.Minute, func(ctx context.Context, k int, commit func(func())) {
		j := jobs[k]
		id, coins := j.id, j.coins
		a := f.org.Get(id)
		spec := a.Title
		if a.Specialty != "" {
			spec += " — " + a.Specialty
		}
		session := ""
		if j.of > 1 {
			session = fmt.Sprintf(" (session %d of %d: your other session covers the rest of the candidates)", j.part, j.of)
		}
		var held []string
		for _, c := range coins {
			for _, h := range r.held {
				if c == h {
					held = append(held, c)
				}
			}
		}
		var out analystOut
		_, err := f.callAgent(ctx, callSpec{
			Agent: id, Stage: "research", Task: "Research views" + session, CycleID: r.c.ID, Focus: coins,
			Instructions: fmt.Sprintf(`Coins in this session%s: %s. Of these, held now (review them too): %s.
Assess every one strictly from your discipline (%s) and return exactly one view per coin.
Your own view of each coin from last cycle, and the price move since, are in your briefing: start from it and change only what new evidence changes. Do not re-derive analysis that still holds, and do not recompute the firm's numbers (base rates, quant desk, positioning): use them as given.

You are also an independent forecaster on the firm's forecast panel. For each coin the forecast brief gives the exact trade (entry, stop, target, %dh time stop) and the statistical base rate. Give:
- p_target_first: your calibrated probability that the target trades before the stop within the time stop.
- time_exit_return_pct: your expected return if neither level trades before the time stop.
Method (superforecasting): start from the base rate, then adjust only for specific evidence from your own discipline. Keep adjustments modest (typically within ±10 points) unless the evidence is strong, and say what moved you in key_points. Your forecasts are scored against what actually happens (Brier score) and accurate forecasters get more weight.`,
				session, strings.Join(coins, ", "), orNone(held), spec, f.cfg.MCHorizon),
			Schema: analystSchema(),
			Sections: func(p *Pack) {
				p.Add("", "Your own views last cycle and the price move since (start from them; update only what changed)", r.previousFor(prev, id, coins))
				f.marketSections(p, coins)
				f.mathSections(p, coins)
				p.Add(ScopeForecastBrief, "Forecast brief: the trades to forecast and their statistical base rates", r.forecastBrief(coins))
				p.Add(ScopeQuantScreen, "Quant opportunity scan (optimised levels, expected value per trade)", r.scanDigest(coins))
				p.Add(ScopeCorrelations, "Return correlations (72h, hourly)", func() any { return market.Correlations(r.snap, coins, 72) })
			},
			Mock: func() any { return mockAnalyst(r, coins) },
		}, &out)
		commit(func() {
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			got[id] = append(got[id], &out)
		})
	})
	for id, parts := range got {
		r.views[id] = mergeViews(parts)
	}
	r.saveViews()
	if len(r.views) == 0 {
		return "", nil, fmt.Errorf("no research analyst produced a view: %v", firstErr)
	}
	tally := map[string]map[string]int{}
	for _, v := range r.views {
		for _, cv := range v.Views {
			if tally[cv.Coin] == nil {
				tally[cv.Coin] = map[string]int{}
			}
			tally[cv.Coin][cv.Stance]++
		}
	}
	var parts []string
	for _, c := range coins {
		t := tally[c]
		parts = append(parts, fmt.Sprintf("%s %d↑/%d↓/%d→", c, t["bullish"], t["bearish"], t["neutral"]))
	}
	return fmt.Sprintf("%d of %d analysts reported independent views and forecasts. Stance tally: %s", len(r.views), len(team), strings.Join(parts, ", ")), r.viewsDigest(), nil
}

func (r *cycleRun) viewsDigest() map[string]any {
	out := map[string]any{}
	for id, v := range r.views {
		out[r.f.agentName(id)] = v
	}
	return out
}

// ---------- 4. synthesis ----------

func (r *cycleRun) synthesis(st *model.StageRecord) (string, any, error) {
	f := r.f
	if len(r.ideas) == 0 && len(r.held) == 0 {
		return "", nil, skip("no ideas selected and no holdings to review")
	}
	ideaCoins := r.ideaCoins()
	var out synthOut
	_, err := f.callAgent(r.ctx, callSpec{
		Agent: "head_research", Stage: "synthesis", Task: "Research notes", CycleID: r.c.ID, Focus: union(ideaCoins, r.held), AllowTasks: true,
		Instructions: fmt.Sprintf("The forecast consensus selected these ideas by expected value: %s. Holdings to review: %s.\nWrite one research note per idea in ideas (keep each coin and direction): a tight thesis, the realistic price target your analysts' evidence supports within the %dh holding period, the evidence and the invalidation. Review every held coin in position_reviews. Use rejected only to flag an idea with a serious factual problem (data error, delisting risk); the PM will see it. Your notes from last cycle are in your briefing: keep what still holds and change only what the new evidence changes; holdings are kept or exited on their value as they stand, which the firm has computed for you.",
			orNone(ideaCoins), orNone(r.held), f.cfg.MCHorizon),
		Schema: synthesisSchema(),
		Sections: func(p *Pack) {
			p.Add("", "Your research notes last cycle (keep what still holds; update only what changed)", f.previousSynthesis())
			p.Add(ScopeResearchViews, "Analyst views this cycle", r.viewsDigest())
			p.Add(ScopeConsensus, "Forecast consensus for the selected ideas", r.consensusDigest(union(ideaCoins, r.held)))
			f.marketSections(p, union(ideaCoins, r.held))
		},
		Mock: func() any { return mockSynthesis(r) },
	}, &out)
	if err != nil {
		// Notes are helpful, not essential: ideas keep the analysts' targets and evidence.
		f.log("warn", "llm", "head_research", r.c.ID, "Research notes unavailable; ideas keep the analysts' targets and evidence: "+err.Error(), nil)
		return "", nil, skip("research notes unavailable (%v)", err)
	}
	for _, note := range out.Ideas {
		coin := strings.ToUpper(strings.TrimSpace(note.Coin))
		for i := range r.ideas {
			if r.ideas[i].Coin != coin {
				continue
			}
			if note.Thesis != "" {
				r.ideas[i].Thesis = note.Thesis
			}
			if note.TargetUSDT > 0 {
				r.ideas[i].TargetUSDT = note.TargetUSDT
			}
			if len(note.Evidence) > 0 {
				r.ideas[i].Evidence = note.Evidence
			}
			if note.Invalidation != "" {
				r.ideas[i].Invalidation = note.Invalidation
			}
			if note.Conviction > 0 {
				r.ideas[i].Conviction = note.Conviction
			}
		}
	}
	r.synth = &out
	f.store.SetState("last_synthesis", map[string]any{"cycle": r.c.ID, "at": time.Now(), "notes": out})
	r.mu.Lock()
	r.c.Regime = out.MarketRegime
	r.mu.Unlock()
	return fmt.Sprintf("Regime %s. Notes written for %s; %d holding(s) reviewed", out.MarketRegime, orNone(ideaCoins), len(out.PositionReviews)), out, nil
}

// ---------- 6. math desk ----------

func (r *cycleRun) math(st *model.StageRecord) (string, any, error) {
	if len(r.ideas) == 0 {
		return "", nil, skip("no ideas to analyse")
	}
	f := r.f
	l := f.book()
	var coins []string
	f.sysWork("math_engine", r.c.ID, "Trade math sheets", func() (string, string, error) {
		var b strings.Builder
		var parts []string
		for _, idea := range r.ideas {
			cd := r.snap.Coins[idea.Coin]
			r.mu.Lock()
			hist, base := r.hist[idea.Coin], r.sheets[idea.Coin]
			r.mu.Unlock()
			if hist == nil {
				if h, err := f.mkt.Klines(r.ctx, f.mkt.Symbol(idea.Coin), "1h", f.cfg.HistoryHours); err == nil {
					hist = h
					r.mu.Lock()
					r.hist[idea.Coin] = h
					r.mu.Unlock()
				}
			}
			rt := 0.0
			if idea.Direction == "long" && idea.TargetUSDT > cd.PriceUSDT {
				rt = idea.TargetUSDT
			}
			var sheet *model.MathSheet
			if pos := l.Positions[idea.Coin]; idea.Direction == "exit" && pos != nil && pos.StopUSDT > 0 && pos.StopUSDT < cd.PriceUSDT && pos.TargetUSDT > cd.PriceUSDT {
				sheet = f.mathSheet(cd, hist, cd.PriceUSDT, pos.StopUSDT, pos.TargetUSDT, 0, 0, "hold_from_here")
			} else if base != nil && base.Optimized {
				// Re-run the optimised geometry with the research target checked.
				sheet = f.mathSheet(cd, hist, cd.PriceUSDT, base.StopUSDT, base.TargetUSDT, rt, idea.HorizonHours, "optimized")
				sheet.Optimized, sheet.GridTested, sheet.Grid = true, base.GridTested, base.Grid
			} else {
				stop, target := f.atrLevels(cd)
				sheet = f.mathSheet(cd, hist, cd.PriceUSDT, stop, target, rt, idea.HorizonHours, "atr_template")
			}
			r.mu.Lock()
			r.sheets[idea.Coin] = sheet
			r.mu.Unlock()
			coins = append(coins, idea.Coin)
			parts = append(parts, fmt.Sprintf("%s %s (MC %.0f%% vs break-even %.0f%%; %d similar past setups hit target first %.0f%% vs baseline %.0f%%)", idea.Coin, sheet.Mechanical,
				sheet.MCProbTarget*100, sheet.BreakEvenProb*100, sheet.SetupSamples, sheet.SetupTargetFirst*100, sheet.BaseTargetFirst*100))
			sb, _ := json.MarshalIndent(sheet, "", "  ")
			fmt.Fprintf(&b, "## %s (%s)\n\n```json\n%s\n```\n\n", idea.Coin, sheet.Basis, sb)
		}
		return strings.Join(parts, "; "), b.String(), nil
	})
	// The math analysts are deterministic: the quant desk's measures and
	// rule-based views, computed in milliseconds from the coin data.
	r.measureSheets()
	views := r.quantViews(coins)
	for _, id := range f.org.RoleIDs("math_analyst") {
		out := views[id]
		f.sysWork(id, r.c.ID, "Quant desk view", func() (string, string, error) {
			var b strings.Builder
			fmt.Fprintf(&b, "Deterministic analysis: %s.\n\n| Coin | View | Fair p(target) | Max size %% | Notes |\n|---|---|---|---|---|\n", f.org.Get(id).Specialty)
			for _, v := range out.Views {
				fmt.Fprintf(&b, "| %s | %s | %.0f%% | %.1f | %s |\n", v.Coin, v.MechanicalView, v.FairWinProb*100, v.MaxSizePct, strings.Join(v.Notes, "; "))
			}
			return out.Summary, b.String(), nil
		})
		r.mu.Lock()
		r.mathViews[id] = out
		r.mu.Unlock()
	}
	var parts []string
	for _, c := range coins {
		votes := map[string]int{}
		for _, mv := range r.mathViews {
			for _, v := range mv.Views {
				if v.Coin == c {
					votes[v.MechanicalView]++
				}
			}
		}
		s := r.sheets[c]
		parts = append(parts, fmt.Sprintf("%s: engine %s, analysts %d fav/%d marg/%d unfav", c, s.Mechanical, votes["favorable"], votes["marginal"], votes["unfavorable"]))
	}
	return strings.Join(parts, "; "), r.sheetsFor(coins), nil
}

func mathSchema() js {
	return objAll(js{
		"summary": str("mechanical summary across ideas"),
		"views": arr(objAll(js{
			"coin":                    str("coin"),
			"mechanical_view":         enum("numbers-only view", "favorable", "marginal", "unfavorable"),
			"fair_win_probability":    num("0-1 your best mechanical estimate of hitting target before stop"),
			"recommended_stop_usdt":   num("stop price"),
			"recommended_target_usdt": num("target price"),
			"max_size_pct_equity":     num("maximum position size as % of equity (fractional Kelly, capped by risk)"),
			"notes":                   strList("2-4 numeric observations"),
		}), "one per idea"),
	})
}

// ---------- 7. portfolio construction ----------

func (r *cycleRun) portfolio(st *model.StageRecord) (string, any, error) {
	f := r.f
	exitReview := false
	if r.synth != nil {
		for _, pr := range r.synth.PositionReviews {
			if pr.Assessment == "exit" || pr.Assessment == "reduce" {
				exitReview = true
			}
		}
	}
	// The trend filter is a hard check in the risk engine: a BUY it blocks
	// cannot pass, so blocked coins are neither sized nor offered to the PM.
	gate := r.buyGate()
	// Holdings whose add would pass as a new buy are opportunities too.
	var addCoins, addNotes []string
	for _, c := range r.held {
		if fc := r.forecasts[c]; fc != nil && fc.Held && fc.SizeMultiple > 0 && gate.ok(c) {
			addCoins = append(addCoins, c)
			addNotes = append(addNotes, fmt.Sprintf("%s (EV %+.2f%%, %d/%d confirmations, size multiple %.2f)", c, fc.Consensus.EVPct, fc.ConfirmPassed, fc.ConfirmTotal, fc.SizeMultiple))
		}
	}
	var ideaCoins, liveIdeas []string
	for _, i := range r.ideas {
		ideaCoins = append(ideaCoins, i.Coin)
		if gate.ok(i.Coin) {
			liveIdeas = append(liveIdeas, i.Coin)
		}
	}
	if len(liveIdeas) == 0 && !exitReview && len(addCoins) == 0 {
		if len(gate.blocked) > 0 {
			return "", nil, skip("no BUY can pass the trend filter (%s) and no position is flagged for reduction", gate.summary())
		}
		return "", nil, skip("no ideas, no qualifying adds and no position flagged for reduction")
	}
	buyCoins := union(liveIdeas, addCoins)
	scope := union(ideaCoins, r.held)

	if r.paDone != nil {
		<-r.paDone
	}
	r.wait(r.newsDone, 3*time.Minute, "News report")
	// The plan was set at the start of the cycle; its hold verdicts are
	// refreshed now that this cycle's forecasts exist.
	if plan := f.recoveryPlan(); plan != nil {
		r.mu.Lock()
		r.recovery = plan
		r.mu.Unlock()
		f.store.SetState("recovery_plan", plan)
		r.saveDigest()
	}

	sizing := map[string]*model.SizingRef{}
	learned := map[string]*model.LearnScore{}
	eqNow := f.book().Equity()
	for _, i := range r.ideas {
		if s := r.sheets[i.Coin]; s != nil && i.Direction == "long" && gate.ok(i.Coin) {
			sz := f.sizingRef(eqNow, r.snap.USDTINR, s.EntryUSDT, s.StopUSDT, r.halfKelly(i.Coin, s), sizingVol(s), s.VaR95Pct)
			learned[i.Coin] = r.decide(sz, i.Coin, "pm", r.ideaEV(i.Coin, s), s.RewardRisk, s.StopPct, s)
			sizing[i.Coin] = sz
		}
	}
	for _, c := range addCoins {
		if s, fc := r.sheets[c], r.forecasts[c]; s != nil && sizing[c] == nil {
			sz := f.sizingRef(eqNow, r.snap.USDTINR, fc.EntryUSDT, fc.StopUSDT, r.halfKelly(c, s), sizingVol(s), s.VaR95Pct)
			learned[c] = r.decide(sz, c, "pm", fc.Consensus.EVPct, s.RewardRisk, fc.LossPct, s)
			sizing[c] = sz
		}
	}
	if len(sizing) > 0 {
		r.riskAllocator(buyCoins, sizing)
	}
	addLine := "\n- The Risk Allocator's plan (in your briefing) ranks the ideas and adds by expected rupees per rupee of stress and sizes each to fit the remaining stress, VaR, exposure, cash and slots. Follow its order and sizes unless you give a specific reason, and propose its swaps when they gain (SELL the holding, BUY the candidate): an approved sell's freed capacity counts for the buy in the same cycle." + f.delistNote()
	if len(gate.blocked) > 0 {
		addLine += "\n- " + gate.instruction()
	}
	if len(addNotes) > 0 {
		addLine += "\n- Holdings whose add qualifies this cycle exactly as a new buy would (consensus EV, confirmations and panel gate): " + strings.Join(addNotes, "; ") + ". Propose an add as a BUY of the held coin at its consensus entry, stop and target, sized calculator × size multiple, and rank it with the new ideas by expected rupees. When there are no new ideas, the adds are this cycle's positive-EV trades."
	}

	l0 := f.book()
	var pm pmOut
	_, err := f.callAgent(r.ctx, callSpec{
		Agent: "pm", Stage: "portfolio", Task: "Portfolio decision", CycleID: r.c.ID, Focus: scope, AllowTasks: true,
		Instructions: f.latencyNote() + "\n" + r.levelFloors(buyCoins) + "\n" + f.houseModelNote() + "\n" + r.recoveryNote() + "\n\n" + fmt.Sprintf(`Decide what to propose this cycle.
Ideas after the forecast panel and math review are listed in the data. Held coins: %s.
Rules (hard limits are enforced automatically afterwards, so stay within them):
- BUY: entry_usdt = the current price from the market data; stop %.1f–%.1f%% below entry; reward-to-risk ≥ %.2f; size_inr so that the loss at the stop is ≤ %.1f%% of equity, and the position stays ≤ %.0f%% of equity.
- SELL: only coins currently held; sell_fraction between 0 and 1.
- Position slots: %d of %d in use. The limit counts coins, not trades. A BUY in a coin already held adds to that position and uses no slot; the whole position then carries the add's stop, target and time stop, so propose an add at that coin's consensus levels and size it with its size_multiple. A full SELL (sell_fraction 1) frees its slot for a BUY in this same cycle. When slots are short, rank adds and new entries together by expected rupees (EV %% × size).
- Propose every idea with positive expected value after round-trip costs (%.2f%% fees plus the coin's quoted spread; use the math desk's optimised levels and probabilities). Idle cash earns nothing; put capital to work when the edge is positive.
- Size by conviction, not all-or-nothing: calculator size (it already includes the recovery scale and the idea's learned multiple) × the consensus size_multiple (0.5–1.0 from the confirmation checklist). ZERO only when the consensus expected value is negative. Every position carries a pre-approved time stop at the math desk's horizon, so a thesis that fails to play out is exited automatically.
- A systematic sleeve will also take probe positions mechanically in high-EV coins you do not propose; your discretionary proposals take precedence.%s
- Use the position-sizing calculator as given (quantity = risk budget ÷ planned loss per unit, cross-checked with half-Kelly, the volatility forecast and the cap). After you propose, the firm recomputes it at your exact levels and the risk engine fits the size to every limit, so do not recompute it; explain only a deliberate deviation from its size.
- Do not recompute numbers the firm has already computed (house EV, probabilities, costs, the quant desk's measures, holdings' values): use them as given and spend your reasoning on the decision.
- At most %d proposals.%s`, orNone(r.held), f.cfg.MinStopPct, f.cfg.MaxStopPct, f.cfg.MinRewardRisk, f.cfg.MaxRiskPerTradePct, f.cfg.MaxPositionPct, l0.openPositions(), f.cfg.MaxOpenPositions, 2*f.cfg.FeeRate*100, f.deskNote(l0), f.cfg.IdeasPerCycle+len(r.held), addLine),
		Schema: pmSchema(),
		Sections: func(p *Pack) {
			p.Add(ScopeSynthesis, "Research synthesis and position reviews", r.synth)
			p.Add(ScopeConsensus, "Forecast panel consensus and confirmations per idea", r.consensusDigest(scope))
			p.Add(ScopeMathSheets, "Math desk", r.sheetsFor(buyCoins))
			if len(sizing) > 0 {
				p.Add(ScopeBook, "Position-sizing calculator at the math desk's template levels (after the Recovery Decider)", sizing)
				p.Add(ScopeLossAudit, "Outcome learner's score per idea (what similar past trades realised versus the house model)", learned)
			}
			if r.pa != nil {
				p.Add(ScopePortfolioReview, "Portfolio analyst's review", r.pa)
			}
			f.marketSections(p, scope)
		},
		Mock: func() any { return mockPM(r) },
	}, &pm)
	if err != nil {
		return "", nil, err
	}
	r.pm = &pm
	l := f.book()
	seen := map[string]bool{}
	for _, pp := range pm.Proposals {
		coin := strings.ToUpper(strings.TrimSpace(pp.Coin))
		action := strings.ToUpper(strings.TrimSpace(pp.Action))
		cd := r.snap.Coins[coin]
		if cd == nil || seen[coin] || (action != "BUY" && action != "SELL") {
			continue
		}
		if action == "SELL" && l.Positions[coin] == nil {
			f.log("warn", "risk", "pm", r.c.ID, "Ignored SELL proposal for "+coin+": not held", nil)
			continue
		}
		if l.Desk[coin] != nil {
			f.log("warn", "risk", "pm", r.c.ID, fmt.Sprintf("Ignored %s proposal for %s: the Trend Desk holds it", action, coin), nil)
			continue
		}
		seen[coin] = true
		p := &model.Proposal{CycleID: r.c.ID, CreatedAt: time.Now(), Coin: coin, Action: action, SizeINR: round2(pp.SizeINR), Origin: "pm",
			SellFraction: pp.SellFraction, EntryUSDT: pp.EntryUSDT, StopUSDT: pp.StopUSDT, TargetUSDT: pp.TargetUSDT,
			WinProb: math.Max(0, math.Min(1, pp.WinProbability)), Horizon: pp.TimeHorizon, Rationale: pp.Rationale, Status: "proposed",
			Checks: []model.Check{}, Approvals: []model.Approval{}, RiskNotes: []string{}}
		if fc := r.forecasts[coin]; fc != nil {
			p.ForecastID = fc.ID
		}
		if action == "BUY" {
			if p.EntryUSDT <= 0 {
				p.EntryUSDT = cd.PriceUSDT
			}
			p.Research = r.researchCase(coin, p.EntryUSDT)
			rt, rh := 0.0, 0
			if p.Research != nil && p.Research.TargetUSDT > p.EntryUSDT {
				rt, rh = p.Research.TargetUSDT, p.Research.HorizonHours
			}
			p.Math = f.mathSheet(cd, r.hist[coin], p.EntryUSDT, p.StopUSDT, p.TargetUSDT, rt, rh, "proposal")
			if base := r.sheets[coin]; base != nil && base.Quant != nil {
				p.Math.Quant = forTrade(base.Quant, p.Math)
			}
			if fc := r.forecasts[coin]; fc != nil && sameLevels(fc.StopUSDT, p.StopUSDT) && sameLevels(fc.TargetUSDT, p.TargetUSDT) {
				cons := fc.Consensus
				p.Consensus = &cons
			}
			computeEconomics(p)
			hk := p.Math.HalfKelly
			if o := proposalOutcomes(p); o != nil {
				hk = houseHalfKelly(p.Math, o.EVPct)
			}
			p.Sizing = f.sizingRef(l.Equity(), r.snap.USDTINR, p.EntryUSDT, p.StopUSDT, hk, sizingVol(p.Math), p.Math.VaR95Pct)
			p.Learn = r.decide(p.Sizing, coin, "pm", houseEV(p), p.RewardRisk, stopPctOf(p)*100, p.Math)
			p.Positioning = r.positioningOf(coin)
			p.Sizing.ProposedINR = p.SizeINR
		} else {
			p.Research = r.researchCase(coin, cd.PriceUSDT)
			p.Hold = f.holdValue(coin)
		}
		p.CurrentINR = p.SizeINR
		f.store.CreateProposal(p)
		if p.Math != nil {
			p.Math.ProposalID = p.ID
		}
		f.store.SaveProposal(p)
		r.proposals = append(r.proposals, p)
		f.bus.Publish("proposal", p)
		f.log("info", "approval", "pm", r.c.ID, fmt.Sprintf("Proposal #%d: %s %s %s", p.ID, action, coin, describeSize(p)), map[string]any{"proposal_id": p.ID})
	}
	if f.cfg.SystematicSleeve {
		r.systematicSleeve(seen)
	}
	r.c.Stats.Proposals = len(r.proposals)
	if len(r.proposals) == 0 {
		return "No trades proposed by the PM or the systematic sleeve: " + truncate(pm.Summary, 200), pm, nil
	}
	var parts []string
	for _, p := range r.proposals {
		parts = append(parts, fmt.Sprintf("#%d %s %s %s", p.ID, p.Action, p.Coin, describeSize(p)))
	}
	return strings.Join(parts, "; "), pm, nil
}

// pastTense renders an approval decision for the activity log.
func pastTense(decision string) string {
	switch decision {
	case "approve":
		return "APPROVED"
	case "modify":
		return "MODIFIED"
	case "reject":
		return "REJECTED"
	}
	return strings.ToUpper(decision)
}

func describeSize(p *model.Proposal) string {
	if p.Action == "SELL" {
		return fmt.Sprintf("%.0f%% of holding", p.SellFraction*100)
	}
	return fmt.Sprintf("₹%.0f (stop %.6g, target %.6g, R:R %.2f, EV %+.2f%%)", p.SizeINR, p.StopUSDT, p.TargetUSDT, p.RewardRisk, p.EVPct)
}

// ---------- 8. risk & compliance ----------

func (r *cycleRun) risk(st *model.StageRecord) (string, any, error) {
	if len(r.proposals) == 0 {
		return "", nil, skip("no proposals to assess")
	}
	f := r.f
	r.refreshMarket(proposalCoins(r.proposals))
	l := f.book()
	// Sells first (their freed capacity funds buys), then buys in the Risk
	// Allocator's order, so the scarce capacity goes to the best first.
	rank := func(p *model.Proposal) int {
		if p.Action == "SELL" {
			return -1
		}
		if ln := r.allocFor(p.Coin); ln != nil {
			return ln.Rank
		}
		return 1 << 20
	}
	sort.SliceStable(r.proposals, func(i, j int) bool { return rank(r.proposals[i]) < rank(r.proposals[j]) })
	pending := map[string]float64{}
	freed := 0
	var exits []string // sells cleared by the hard checks: their capacity funds the buys after them
	cycleCoins := map[string]string{}
	for _, p := range r.proposals {
		var ok bool
		f.sysWork("risk_engine", r.c.ID, fmt.Sprintf("Pre-trade checks #%d %s %s", p.ID, p.Action, p.Coin), func() (string, string, error) {
			ok = f.riskEngine(p, r.snap, l, pending, freed)
			if ok && p.Sizing != nil && p.Sizing.RecommendedINR >= 0 {
				if p.SizeINR > 1.5*p.Sizing.RecommendedINR+1 {
					p.Checks = append(p.Checks, model.Check{Agent: "risk_engine", Name: "sizing calculator", Result: "warn",
						Detail: fmt.Sprintf("PM asked ₹%.0f vs calculator ₹%.0f (binding: %s); risk budget ₹%.0f ÷ loss per unit ₹%.4g = %.6g units", p.SizeINR, p.Sizing.RecommendedINR, p.Sizing.Binding, p.Sizing.RiskBudgetINR, p.Sizing.LossPerUnitINR, p.Sizing.QtyByRisk)})
				} else {
					p.Checks = append(p.Checks, model.Check{Agent: "risk_engine", Name: "sizing calculator", Result: "pass",
						Detail: fmt.Sprintf("PM ₹%.0f within 1.5× calculator ₹%.0f (binding: %s)", p.SizeINR, p.Sizing.RecommendedINR, p.Sizing.Binding)})
				}
			}
			if ok && p.Math != nil {
				mech := edgeProb(p)
				if p.WinProb > mech+0.15 {
					p.Checks = append(p.Checks, model.Check{Agent: "risk_engine", Name: "mechanical cross-check", Result: "warn",
						Detail: fmt.Sprintf("PM win probability %.0f%% exceeds mechanical estimates (simulated %.0f%%, historical %.0f%%)", p.WinProb*100, p.Math.MCProbTarget*100, p.Math.EmpProbTarget*100)})
				} else {
					p.Checks = append(p.Checks, model.Check{Agent: "risk_engine", Name: "mechanical cross-check", Result: "pass",
						Detail: fmt.Sprintf("PM %.0f%% vs simulated %.0f%% / historical %.0f%% (engine: %s)", p.WinProb*100, p.Math.MCProbTarget*100, p.Math.EmpProbTarget*100, p.Math.Mechanical)})
				}
			}
			return checkSummary(p, "risk_engine"), checksTable(p, "risk_engine"), nil
		})
		decision := "pass"
		if !ok {
			decision = "fail"
		} else if hasResult(p, "risk_engine", "adjusted") {
			decision = "modify"
		}
		p.Approvals = append(p.Approvals, model.Approval{Step: 1, Role: "Pre-Trade Risk Engine", AgentID: "risk_engine", Model: "deterministic", Decision: decision, SizeINR: p.CurrentINR, Comment: checkSummary(p, "risk_engine"), TS: time.Now()})
		if ok {
			f.sysWork("compliance_monitor", r.c.ID, fmt.Sprintf("Policy checks #%d %s %s", p.ID, p.Action, p.Coin), func() (string, string, error) {
				ok = f.complianceMonitor(p, r.snap, l, cycleCoins, r.forecasts[p.Coin])
				return checkSummary(p, "compliance_monitor"), checksTable(p, "compliance_monitor"), nil
			})
			decision = "pass"
			if !ok {
				decision = "fail"
			}
			p.Approvals = append(p.Approvals, model.Approval{Step: 2, Role: "Compliance Rules Engine", AgentID: "compliance_monitor", Model: "deterministic", Decision: decision, SizeINR: p.CurrentINR, Comment: checkSummary(p, "compliance_monitor"), TS: time.Now()})
		}
		cycleCoins[p.Coin] = p.Action
		if ok && p.Action == "BUY" {
			pending[p.Coin] += p.CurrentINR
		}
		if ok && p.Action == "SELL" {
			pending[p.Coin] -= p.CurrentINR
			exits = append(exits, p.Coin)
			if p.SellFraction >= 0.999 {
				freed++
			}
		}
		if ok && p.Action == "BUY" {
			if len(exits) > 0 {
				p.Checks = append(p.Checks, model.Check{Agent: "risk_engine", Name: "paired exits", Result: "pass",
					Detail: fmt.Sprintf("sized with the capacity freed by the exit of %s cleared this cycle; if that exit is rejected or does not execute, this buy is re-checked against the live limits at fill", strings.Join(exits, ", "))})
			}
			// Keep the record self-consistent when the engine changed the size.
			var adj []string
			for _, c := range p.Checks {
				if c.Agent == "risk_engine" && c.Result == "adjusted" {
					adj = append(adj, c.Name)
				}
			}
			if len(adj) > 0 {
				p.Rationale += fmt.Sprintf(" [Risk engine: size adjusted from ₹%.0f to ₹%.0f by the %s check.]", p.SizeINR, p.CurrentINR, strings.Join(adj, " and "))
			}
		}
		if !ok {
			r.c.Stats.Rejected++
			f.log("warn", "risk", "risk_engine", r.c.ID, fmt.Sprintf("Proposal #%d rejected by controls: %s", p.ID, p.StatusReason), map[string]any{"proposal_id": p.ID})
		}
		f.store.SaveProposal(p)
		f.bus.Publish("proposal", p)
	}
	live := r.live()
	if len(live) == 0 {
		return "All proposals stopped by hard limits or policy", r.proposalDigest(), nil
	}
	// The risk desk rates every proposal by rule in milliseconds; then all
	// three reviewers rule at once.
	r.riskDesk(live)
	r.startEarlyReviews(live)
	for _, p := range live {
		f.store.SaveProposal(p)
	}
	return fmt.Sprintf("%d of %d proposals passed hard limits and policy; %d risk analysts reported", len(live), len(r.proposals), len(r.riskViews)), r.proposalDigest(), nil
}

func (r *cycleRun) live() []*model.Proposal {
	var out []*model.Proposal
	for _, p := range r.proposals {
		if p.Status == "proposed" {
			out = append(out, p)
		}
	}
	return out
}

func proposalCoins(ps []*model.Proposal) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Coin)
	}
	return out
}

func hasResult(p *model.Proposal, agent, result string) bool {
	for _, c := range p.Checks {
		if c.Agent == agent && c.Result == result {
			return true
		}
	}
	return false
}

func checkSummary(p *model.Proposal, agent string) string {
	var pass, adj, warn int
	var fail string
	for _, c := range p.Checks {
		if c.Agent != agent {
			continue
		}
		switch c.Result {
		case "pass":
			pass++
		case "adjusted":
			adj++
		case "warn":
			warn++
		case "fail":
			fail = c.Name + ": " + c.Detail
		}
	}
	if fail != "" {
		return "FAILED — " + fail
	}
	s := fmt.Sprintf("%d checks passed", pass)
	if adj > 0 {
		s += fmt.Sprintf(", %d adjusted (size now ₹%.0f)", adj, p.CurrentINR)
	}
	if warn > 0 {
		s += fmt.Sprintf(", %d warning(s)", warn)
	}
	return s
}

func checksTable(p *model.Proposal, agent string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Proposal #%d: %s %s %s\n\n| Check | Result | Detail |\n|---|---|---|\n", p.ID, p.Action, p.Coin, describeSize(p))
	for _, c := range p.Checks {
		if c.Agent == agent {
			fmt.Fprintf(&b, "| %s | %s | %s |\n", c.Name, strings.ToUpper(c.Result), c.Detail)
		}
	}
	return b.String()
}

// proposalPackets is the proposals view for agents; withChain adds the
// approval chain (shown only to those cleared for approvals.chain).
func proposalPackets(ps []*model.Proposal, withChain bool) []map[string]any {
	var out []map[string]any
	for _, p := range ps {
		m := map[string]any{"proposal_id": p.ID, "coin": p.Coin, "action": p.Action, "origin": p.Origin, "rationale": p.Rationale, "time_horizon": p.Horizon}
		if p.Action == "BUY" && p.Math != nil {
			m["time_stop_hours"] = p.Math.HorizonHours
		}
		if p.Action == "BUY" {
			m["requested_size_inr"] = p.SizeINR
			m["current_size_inr"] = p.CurrentINR
			m["entry_usdt"], m["stop_usdt"], m["target_usdt"] = p.EntryUSDT, p.StopUSDT, p.TargetUSDT
			m["reward_risk"], m["ev_pct"], m["break_even_prob"], m["pm_win_prob"] = p.RewardRisk, p.EVPct, p.BreakEvenProb, p.WinProb
			m["loss_at_stop_inr"] = round2(p.CurrentINR * (p.EntryUSDT - p.StopUSDT) / p.EntryUSDT)
			if p.Math != nil {
				m["mechanical"] = map[string]any{"signal": p.Math.Mechanical, "mc_prob_target": p.Math.MCProbTarget, "hist_prob_target": p.Math.EmpProbTarget, "ev_mc_pct": p.Math.EVPctMC, "kelly": p.Math.Kelly,
					"similar_setups": map[string]any{"match": p.Math.SetupMatch, "samples": p.Math.SetupSamples, "prob_target_first": p.Math.SetupTargetFirst, "ev_pct": p.Math.SetupEVPct, "edge_vs_baseline_pct": p.Math.SetupEdgePct}}
			}
			if p.Research != nil {
				m["research_case"] = map[string]any{"target_usdt": p.Research.TargetUSDT, "upside_pct": p.Research.UpsidePct, "horizon_hours": p.Research.HorizonHours, "evidence": p.Research.Evidence, "analyst_targets": p.Research.AnalystTargets}
				if p.Math != nil && p.Math.ResearchTarget > 0 {
					m["research_target_plausibility"] = map[string]any{"sigmas": p.Math.TargetSigma, "mc_prob_reach": p.Math.MCProbReachTarget, "hist_prob_reach": p.Math.HistProbReachTgt}
				}
			}
			if p.Sizing != nil {
				m["sizing_calculator"] = p.Sizing
			}
			if p.Positioning != nil {
				m["derivatives_positioning"] = p.Positioning
			}
			// One set of numbers for everyone downstream: computed and
			// reconciled once, used as given.
			hn := map[string]any{"use_as_given": "computed and reconciled by the firm's engines; do not recompute",
				"house_ev_pct": round2(houseEV(p)), "expected_inr": round2(houseEV(p) / 100 * p.CurrentINR),
				"loss_at_stop_inr": round2(p.CurrentINR * (p.EntryUSDT - p.StopUSDT) / p.EntryUSDT), "reward_risk": p.RewardRisk}
			if o := proposalOutcomes(p); o != nil {
				hn["p_target"], hn["p_stop"], hn["p_time_exit"], hn["time_exit_return_pct"] = o.PTarget, o.PStop, o.PTimeout, o.TimeoutRet
			}
			if p.Math != nil {
				hn["round_trip_cost_pct"] = sheetCost(p.Math)
				if p.Math.Quant != nil {
					hn["quant_desk"] = quantBrief(p.Math.Quant)
				}
			}
			if p.Sizing != nil {
				hn["calculator_size_inr"], hn["size_note"] = p.Sizing.RecommendedINR, p.Sizing.DeciderNote
			}
			m["house_numbers"] = hn
			if p.Learn != nil {
				m["learning"] = map[string]any{"house_expected_r": p.Learn.ExpectedR, "learned_residual_r": p.Learn.ResidualR, "sd_r": p.Learn.SDR,
					"confidence": p.Learn.Confidence, "learned_size_multiple": p.Learn.Multiple, "drivers": p.Learn.Drivers, "trades_learned": p.Learn.Trades}
			}
		} else {
			m["sell_fraction"] = p.SellFraction
			m["approx_value_inr"] = p.CurrentINR
			if p.Hold != nil {
				m["holding_as_it_stands"] = p.Hold
			}
		}
		if p.Risk != nil {
			m["risk_impact"] = p.Risk
		}
		var checks []string
		for _, c := range p.Checks {
			checks = append(checks, fmt.Sprintf("[%s] %s: %s", strings.ToUpper(c.Result), c.Name, c.Detail))
		}
		m["control_checks"] = checks
		if len(p.RiskNotes) > 0 {
			m["risk_analyst_notes"] = p.RiskNotes
		}
		if withChain {
			var chain []string
			for _, a := range p.Approvals {
				chain = append(chain, fmt.Sprintf("Step %d %s: %s ₹%.0f — %s", a.Step, a.Role, strings.ToUpper(a.Decision), a.SizeINR, a.Comment))
			}
			m["approval_chain"] = chain
		}
		out = append(out, m)
	}
	return out
}

func (r *cycleRun) proposalDigest() []map[string]any {
	var out []map[string]any
	for _, p := range r.proposals {
		out = append(out, map[string]any{"id": p.ID, "coin": p.Coin, "action": p.Action, "status": p.Status, "size_inr": p.CurrentINR, "reason": p.StatusReason})
	}
	return out
}

// ---------- 9. approval chain ----------

type approverDef struct{ Agent, Role, Brief string }

// The Desk Head, CRO and CCO review in parallel and independently (none sees
// another's ruling, which avoids anchoring); the CIO then makes the final
// money decision with all three rulings in front of them.
var reviewers = []approverDef{
	{"desk_head", "Desk Head", "You are one of three independent reviewers (Desk Head, CRO, CCO) working in parallel; you will not see the others' rulings. Rule on the desk's mandate and strategy: does each proposal fit the strategy and the book, and is capital going to the most expected rupees (the Risk Allocator's ranking)? Risk is the CRO's ruling and compliance the CCO's: do not re-rule on them."},
	{"cro", "Chief Risk Officer", "You are one of three independent reviewers (Desk Head, CRO, CCO) working in parallel. Rule independently on risk only: loss at stop, gap loss, book VaR before and after, stress, correlation and liquidity, using the risk analysts' assessments. Approve, reduce or reject on risk grounds."},
	{"cco", "Chief Compliance Officer", "You are one of three independent reviewers (Desk Head, CRO, CCO) working in parallel. Give compliance sign-off only: every control check passed, the record is complete and consistent (size changes are recorded in the checks and the chain), no wash trade or churn, no restricted or delisted coin, and the house rules are respected. Expected value, size and risk belong to the Desk Head, the CRO and the CIO: do not re-derive them. Approve every compliant proposal; modify or reject only for a compliance breach, and name the rule."},
}

var finalApprover = approverDef{"cio", "CIO — Final Decision", "You are the FINAL step and the Investment Committee chair. The Desk Head, CRO and CCO have ruled independently (see the approval chain). Capital moves only if you approve. This is the money decision."}

// houseModelNote explains the firm's modelling policy to approvers and risk
// analysts, so trades are judged on the firm's model rather than re-derived.
func (f *Firm) houseModelNote() string {
	return fmt.Sprintf(`HOUSE MODEL (firm policy): probabilities and EV come from the forecast consensus: independent analyst forecasts pooled with the math desk's statistics, which keep %.0f%% of each coin's recent drift (a standard momentum shrinkage) and value the %dh time exit at its expected return. EV = p(target)×gain − p(stop)×loss + p(time exit)×time-exit return − round-trip costs (fees on both legs plus the quoted bid-ask spread, shown as round_trip_cost_pct). "break_even_prob" is the three-outcome break-even after costs; "break_even_stop_only" is the figure if every non-target ending were a stop (also after costs, the same basis as the math sheet's break-even).
- Zero drift is context, never a gate (house rule 1): at zero drift every trade's EV is minus its costs (%.2f%% fees plus spread), whatever its levels.
- A positive average time-exit return is expected when the stop is nearer than the target, even at zero drift: the paths that survive to the time stop are the ones the stop did not cut off. It is not a modelling error.
- The panel gate is mechanical (house rule 7): a new long also needs the analysts' own pooled numbers to give positive EV, and a majority-bearish panel halves the size multiple. Every BUY that reaches you has already passed it (see the compliance checks).
- The Calibration Analyst scores the model against outcomes and the weights adapt. Evidence quality is already priced into the size through the confirmation multiple.`,
		f.cfg.DriftShrink*100, f.cfg.MCHorizon, 2*f.cfg.FeeRate*100)
}

// sizePolicyNote is the approvers' size policy.
func (f *Firm) sizePolicyNote() string {
	return fmt.Sprintf(`NO REWORK: each proposal's house_numbers are computed and reconciled by the firm's engines (house EV, probabilities, costs, expected rupees, loss at stop, the calculator size, the quant desk's measures). Use them as given; do not recompute or re-derive them. Spend your reasoning on your own role's judgement.
SIZE POLICY: you may cut a size by at most %.0f%% of the size that entered the approval chain; if you believe a larger cut is warranted, reject instead and give the specific reason. Approve positive-EV trades within the limits. Rule now: approve, modify or reject. Conditions on a fill are not tracked (house rule 3).`, f.cfg.MaxApproverCutPct)
}

type verdict struct {
	out approvalOut
	res *callResult
	err error
}

func (r *cycleRun) askApprover(step approverDef, live []*model.Proposal) verdict {
	return r.askApproverWith(step, live, proposalPackets(live, false), proposalPackets(live, true), true)
}

// askApproverWith asks one approver to rule, with the proposal packets built
// by the caller; withRisk adds the risk analysts' assessments.
func (r *cycleRun) askApproverWith(step approverDef, live []*model.Proposal, packets, chain []map[string]any, withRisk bool) verdict {
	f := r.f
	coins := proposalCoins(live)
	var v verdict
	v.res, v.err = f.callAgent(r.ctx, callSpec{
		Agent: step.Agent, Stage: "approval", Task: "Approval: " + step.Role, CycleID: r.c.ID, Focus: coins, AllowTasks: step.Agent == "cio",
		Instructions: fmt.Sprintf("%s\n\n%s\n%s\n%s\n\nProposals awaiting your decision: %s.\nFor each: approve, modify (reduce size only, within the size policy) or reject, with a clear comment. Missing decisions count as rejections.", step.Brief, f.houseModelNote(), f.sizePolicyNote(), r.auditNote(), idsOf(live)),
		Schema:       approvalSchema(),
		Sections: func(p *Pack) {
			p.Add(ScopeProposals, "Proposals", packets)
			p.Add(ScopeApprovalChain, "Approval chain so far", chain)
			if withRisk {
				p.Add(ScopeRiskAssessments, "Risk analysts' assessments", r.riskViewsDigest())
			}
			p.Add(ScopeConsensus, "Forecast panel consensus", r.consensusDigest(coins))
			p.Add(ScopeMathSheets, "Math desk", r.sheetsFor(coins))
			f.marketSections(p, coins)
		},
		Mock: func() any { return mockApproval(live, step.Agent) },
	}, &v.out)
	return v
}

// applyVerdict records one approver's ruling on every proposal it reviewed.
func (r *cycleRun) applyVerdict(step approverDef, n int, live []*model.Proposal, v verdict) {
	f := r.f
	decisions := map[int64]decisionOut{}
	if v.err == nil {
		for _, d := range v.out.Decisions {
			decisions[d.ProposalID] = d
		}
	}
	a := f.org.Get(step.Agent)
	for _, p := range live {
		ap := model.Approval{Step: n, Role: step.Role, AgentID: step.Agent, Model: a.Model, TS: time.Now()}
		if v.res != nil {
			ap.LLMCallID = v.res.CallID
		}
		d, ok := decisions[p.ID]
		switch {
		case v.err != nil:
			ap.Decision, ap.Comment = "reject", "Fail-safe rejection: approver unavailable ("+truncate(v.err.Error(), 120)+")"
		case !ok:
			ap.Decision, ap.Comment = "reject", "No decision returned for this proposal (treated as rejection)"
		default:
			ap.Decision, ap.Comment = d.Decision, d.Comment
		}
		if ap.Decision == "approve" && p.Action == "BUY" && d.ApprovedSize > 0 && d.ApprovedSize < p.CurrentINR-1 {
			ap.Decision = "modify"
		}
		if ap.Decision == "modify" && p.Action == "BUY" {
			if d.ApprovedSize > 0 {
				size := d.ApprovedSize
				if floor := r.chainStart[p.ID] * (1 - f.cfg.MaxApproverCutPct/100); size < floor {
					size = floor
					ap.Comment += fmt.Sprintf(" [size policy: cut limited to %.0f%%, so ₹%.0f instead of ₹%.0f]", f.cfg.MaxApproverCutPct, floor, d.ApprovedSize)
				}
				p.CurrentINR = round2(math.Min(p.CurrentINR, size))
			}
			if p.CurrentINR < f.cfg.MinOrderINR {
				ap.Decision, ap.Comment = "reject", ap.Comment+fmt.Sprintf(" (reduced size ₹%.0f is below the ₹%.0f minimum)", p.CurrentINR, f.cfg.MinOrderINR)
			}
		}
		if ap.Decision != "approve" && ap.Decision != "modify" {
			ap.Decision = "reject"
		}
		ap.SizeINR = p.CurrentINR
		p.Approvals = append(p.Approvals, ap)
		r.mu.Lock()
		if ap.Decision == "reject" && p.Status == "proposed" {
			p.Status, p.StatusReason = "rejected", step.Role+": "+ap.Comment
			r.c.Stats.Rejected++
		} else if step.Agent == "cio" && ap.Decision != "reject" && p.Status == "proposed" {
			p.Status, p.FinalINR = "approved", p.CurrentINR
			r.c.Stats.Approved++
		}
		r.mu.Unlock()
		f.store.SaveProposal(p)
		f.bus.Publish("proposal", p)
		lvl := "info"
		if ap.Decision == "reject" {
			lvl = "warn"
		} else if step.Agent == "cio" {
			lvl = "success"
		}
		f.log(lvl, "approval", step.Agent, r.c.ID, fmt.Sprintf("%s %s proposal #%d (%s %s, ₹%.0f): %s", step.Role, pastTense(ap.Decision), p.ID, p.Action, p.Coin, p.CurrentINR, truncate(ap.Comment, 160)), map[string]any{"proposal_id": p.ID})
	}
}

func (r *cycleRun) approval(st *model.StageRecord) (string, any, error) {
	live := r.live()
	if len(live) == 0 {
		return "", nil, skip("no proposals reached the approval chain")
	}
	r.chainStart = map[int64]float64{}
	for _, p := range live {
		r.chainStart[p.ID] = p.CurrentINR
	}
	// The three reviewers have been ruling in parallel since the hard checks.
	verdicts := make([]verdict, len(reviewers))
	if r.earlyDone != nil {
		<-r.earlyDone
	}
	for k, step := range reviewers {
		if v, ok := r.earlyVerdicts[step.Agent]; ok {
			verdicts[k] = v
		} else {
			verdicts[k] = r.askApprover(step, live)
		}
	}
	for _, v := range verdicts {
		if errors.Is(v.err, errBudget) {
			return "", nil, v.err
		}
	}
	for k, step := range reviewers {
		r.applyVerdict(step, k+3, live, verdicts[k])
	}
	if survivors := r.live(); len(survivors) > 0 {
		v := r.askApprover(finalApprover, survivors)
		if errors.Is(v.err, errBudget) {
			return "", nil, v.err
		}
		r.applyVerdict(finalApprover, 6, survivors, v)
	}
	var parts []string
	for _, p := range r.proposals {
		parts = append(parts, fmt.Sprintf("#%d %s %s: %s", p.ID, p.Action, p.Coin, p.Status))
	}
	return strings.Join(parts, "; "), r.proposalDigest(), nil
}

func idsOf(ps []*model.Proposal) string {
	var s []string
	for _, p := range ps {
		s = append(s, fmt.Sprintf("#%d (%s %s)", p.ID, p.Action, p.Coin))
	}
	return strings.Join(s, ", ")
}

func (r *cycleRun) riskViewsDigest() map[string]any {
	out := map[string]any{}
	for id, v := range r.riskViews {
		out[r.f.agentName(id)] = v
	}
	return out
}

// ---------- 10. execution ----------

func (r *cycleRun) execution(st *model.StageRecord) (string, any, error) {
	var approved []*model.Proposal
	for _, p := range r.proposals {
		if p.Status == "approved" {
			approved = append(approved, p)
		}
	}
	if len(approved) == 0 {
		return "", nil, skip("no orders authorised by the CIO")
	}
	f := r.f
	coins := proposalCoins(approved)
	plans := map[int64]execPlan{}
	var out execOut
	if _, err := f.callAgent(r.ctx, callSpec{
		Agent: "execution_trader", Stage: "execution", Task: "Execution plan", CycleID: r.c.ID, Focus: coins,
		Instructions: fmt.Sprintf("Plan execution for each authorised order: choose an urgency style and the maximum slippage versus mid (hard cap %.0f bps) given spread and depth.", f.cfg.MaxSlippageBps),
		Schema:       executionSchema(),
		Sections: func(p *Pack) {
			p.Add(ScopeApprovedOrders, "Orders authorised by the CIO", authorisedPackets(approved))
			p.Add(ScopeOpsRecords, "Recent executions (for transaction-cost context)", func() any { return f.recentExecutions(8) })
			f.marketSections(p, coins)
		},
		Mock: func() any {
			var ps []map[string]any
			for _, p := range approved {
				ps = append(ps, map[string]any{"proposal_id": p.ID, "style": "standard", "max_slippage_bps": 25, "note": "Spread tight; take liquidity."})
			}
			return map[string]any{"summary": "Standard urgency across orders.", "plans": ps}
		},
	}, &out); err == nil {
		for _, pl := range out.Plans {
			plans[pl.ProposalID] = pl
		}
	} else if errors.Is(err, errBudget) {
		return "", nil, err
	}
	sort.SliceStable(approved, func(i, j int) bool { return approved[i].Action == "SELL" && approved[j].Action != "SELL" })
	var parts []string
	syms := make([]string, 0, len(approved))
	for _, p := range approved {
		syms = append(syms, f.mkt.Symbol(p.Coin))
	}
	livePx, _ := f.mkt.Prices(r.ctx, syms)
	sellsChecked, sellMissed := false, false
	for _, p := range approved {
		// Sells run first. A buy may have counted on an approved sell's freed
		// stress, VaR and cash, so if any sell did not execute every buy is
		// re-checked against the live book.
		if p.Action == "BUY" && !sellsChecked {
			sellsChecked = true
			for _, q := range r.proposals {
				sellMissed = sellMissed || (clearedExit(q) && q.Status != "executed")
			}
		}
		live := livePx[f.mkt.Symbol(p.Coin)]
		if live <= 0 {
			live = decisionPrice(p, r.snap)
		}
		fresh, why := f.freshnessGate(p, live)
		res := map[bool]string{true: "pass", false: "fail"}[fresh]
		p.Checks = append(p.Checks, model.Check{Agent: "execution_engine", Name: "pre-trade freshness", Result: res, Detail: why})
		p.Approvals = append(p.Approvals, model.Approval{Step: 7, Role: "Execution Freshness Gate", AgentID: "execution_engine", Model: "deterministic",
			Decision: map[bool]string{true: "pass", false: "fail"}[fresh], SizeINR: p.FinalINR, Comment: why, TS: time.Now()})
		if !fresh {
			p.Status, p.StatusReason = "expired", "Freshness gate: "+why
			f.store.SaveProposal(p)
			f.bus.Publish("proposal", p)
			f.log("warn", "trade", "execution_engine", r.c.ID, fmt.Sprintf("Proposal #%d (%s %s) not executed: %s", p.ID, p.Action, p.Coin, why), map[string]any{"proposal_id": p.ID})
			parts = append(parts, fmt.Sprintf("#%d %s %s → expired", p.ID, p.Action, p.Coin))
			continue
		}
		// A buy may have counted on a full exit that was rejected or failed,
		// so the position count is checked again against the live book.
		if bk := f.book(); p.Action == "BUY" && bk.Positions[p.Coin] == nil && len(bk.Positions) >= f.cfg.MaxOpenPositions {
			why := fmt.Sprintf("%d open positions (max %d): the full exit this buy counted on did not execute", len(bk.Positions), f.cfg.MaxOpenPositions)
			p.Status, p.StatusReason = "expired", "Position limit at fill: "+why
			f.store.SaveProposal(p)
			f.bus.Publish("proposal", p)
			f.log("warn", "trade", "execution_engine", r.c.ID, fmt.Sprintf("Proposal #%d (%s %s) not executed: %s", p.ID, p.Action, p.Coin, why), map[string]any{"proposal_id": p.ID})
			parts = append(parts, fmt.Sprintf("#%d %s %s → expired", p.ID, p.Action, p.Coin))
			continue
		}
		if sellMissed && p.Action == "BUY" {
			if ri := f.riskImpact(p, p.FinalINR, r.snap, f.book(), nil); ri.BookVaRAfterPct > f.cfg.MaxPortfolioVaRPct || ri.StressBTC10Pct > f.cfg.MaxStressLossPct {
				why := fmt.Sprintf("book VaR95 %.2f%% (limit %.1f%%) or BTC −10%% stress %.2f%% (limit %.1f%%) on the live book: the sell this buy counted on did not execute", ri.BookVaRAfterPct, f.cfg.MaxPortfolioVaRPct, ri.StressBTC10Pct, f.cfg.MaxStressLossPct)
				p.Status, p.StatusReason = "expired", "Risk limit at fill: "+why
				f.store.SaveProposal(p)
				f.bus.Publish("proposal", p)
				f.log("warn", "trade", "execution_engine", r.c.ID, fmt.Sprintf("Proposal #%d (%s %s) not executed: %s", p.ID, p.Action, p.Coin, why), map[string]any{"proposal_id": p.ID})
				parts = append(parts, fmt.Sprintf("#%d %s %s → expired", p.ID, p.Action, p.Coin))
				continue
			}
		}
		pl := plans[p.ID]
		if pl.Style == "" {
			pl.Style, pl.MaxSlippageBps = "standard", f.cfg.MaxSlippageBps/2
		}
		var o *model.Order
		var tr *model.Trade
		f.sysWork("execution_engine", r.c.ID, fmt.Sprintf("Execute #%d %s %s", p.ID, p.Action, p.Coin), func() (string, string, error) {
			var err error
			o, tr, err = f.execute(r.ctx, execRequest{Coin: p.Coin, Side: p.Action, SpendINR: p.FinalINR, SellFraction: p.SellFraction,
				MaxSlippageBps: pl.MaxSlippageBps, Source: "committee", Style: pl.Style, Note: pl.Note, ProposalID: p.ID, CycleID: r.c.ID,
				StopUSDT: p.StopUSDT, TargetUSDT: p.TargetUSDT, DecisionUSDT: decisionPrice(p, r.snap), PMWinProb: p.WinProb, MechWinProb: mechProb(p),
				TimeStopHours: f.timeStopHours(p)})
			if err != nil {
				return "", "", err
			}
			return orderLine(o), orderEvidence(o), nil
		})
		if o == nil || o.Status == "rejected" {
			p.Status = "failed"
			if o != nil {
				p.StatusReason = "Execution rejected: " + o.Reason
			} else {
				p.StatusReason = "Execution failed"
			}
		} else {
			p.Status, p.OrderID = "executed", o.ID
			r.c.Stats.Executed++
			f.recordLatency(time.Since(r.snap.At).Minutes())
			r.orders = append(r.orders, o)
			f.announceFill(o, tr)
		}
		f.store.SaveProposal(p)
		f.bus.Publish("proposal", p)
		parts = append(parts, fmt.Sprintf("#%d %s %s → %s", p.ID, p.Action, p.Coin, p.Status))
	}
	if len(r.orders) > 0 {
		f.sysWork("tca_analyst", r.c.ID, "Transaction cost analysis", func() (string, string, error) {
			var slip, fees, delay, is float64
			var b strings.Builder
			b.WriteString("| Order | Side | Coin | Decision | Arrival mid | Avg fill | Delay ₹ | Slippage ₹ | Fees ₹ | Impl. shortfall ₹ |\n|---|---|---|---|---|---|---|---|---|---|\n")
			for _, o := range r.orders {
				slip += o.SlippageBps
				fees += o.FeeINR
				delay += o.DelayCostINR
				is += o.ImplShortfall
				fmt.Fprintf(&b, "| #%d | %s | %s | %.6g | %.6g | %.6g | %.2f | %.2f | %.2f | %.2f |\n", o.ID, o.Side, o.Coin, o.DecisionUSDT, o.ArrivalUSDT, o.AvgPriceUSDT, o.DelayCostINR, o.SlipCostINR, o.FeeINR, o.ImplShortfall)
			}
			return fmt.Sprintf("%d fills: avg slippage %.2f bps vs arrival mid, delay cost ₹%.2f, fees ₹%.2f, implementation shortfall ₹%.2f", len(r.orders), slip/float64(len(r.orders)), delay, fees, is), b.String(), nil
		})
	}
	return strings.Join(parts, "; "), r.orders, nil
}

func authorisedPackets(ps []*model.Proposal) []map[string]any {
	var out []map[string]any
	for _, p := range ps {
		out = append(out, map[string]any{"proposal_id": p.ID, "coin": p.Coin, "side": p.Action, "authorised_inr": p.FinalINR, "sell_fraction": p.SellFraction, "stop_usdt": p.StopUSDT, "target_usdt": p.TargetUSDT})
	}
	return out
}

func orderLine(o *model.Order) string {
	if o.Status == "rejected" {
		return fmt.Sprintf("%s %s rejected: %s", o.Side, o.Coin, o.Reason)
	}
	return fmt.Sprintf("%s %.6g %s @ ₹%.2f (%.6g USDT), notional ₹%.2f, fee ₹%.2f, slippage %.2f bps, %s", o.Side, o.FilledQty, o.Coin, o.AvgPriceINR, o.AvgPriceUSDT, o.NotionalINR, o.FeeINR, o.SlippageBps, o.Status)
}

func orderEvidence(o *model.Order) string {
	b, _ := json.MarshalIndent(o, "", "  ")
	return "## Execution record\n\n```json\n" + string(b) + "\n```\n"
}

// announceFill tells the firm about a fill and queues post-trade reviews.
func (f *Firm) announceFill(o *model.Order, tr *model.Trade) {
	lvl := "success"
	msg := orderLine(o)
	if tr != nil {
		msg += fmt.Sprintf(" — realised %+.2f INR (%+.2f%%)", tr.PnLINR, tr.PnLPct)
		if tr.PnLINR < 0 {
			lvl = "warn"
		}
	}
	f.log(lvl, "trade", "execution_engine", o.CycleID, msg, map[string]any{"order_id": o.ID})
	f.memo(o.CycleID, "execution_engine", "all", "alert", "Fill: "+o.Side+" "+o.Coin, msg, o.Coin, fmt.Sprintf("order:%d", o.ID))
	f.bus.Publish("trade", map[string]any{"order": o, "trade": tr})
	f.bus.Publish("portfolio", f.PortfolioView())
	if tr != nil {
		select {
		case f.reviewQ <- tr.ID:
		default:
		}
	}
}

func (f *Firm) recentExecutions(n int) []string {
	orders, _ := f.store.ListOrders(0, n)
	var out []string
	for _, o := range orders {
		out = append(out, o.TS.In(ist).Format("02 Jan 15:04")+" "+orderLine(&o))
	}
	if len(out) == 0 {
		return []string{"no executions yet"}
	}
	return out
}

// ---------- 11. settlement ----------

func (r *cycleRun) settlement(st *model.StageRecord) (string, any, error) {
	f := r.f
	var parts []string
	unsettled := f.unsettledOrders()
	f.sysWork("trade_capture", r.c.ID, "Trade capture & confirmation", func() (string, string, error) {
		var b strings.Builder
		b.WriteString("| Order | Side | Coin | Qty × price = notional | Fee check | FX check | Slippage ≤ limit | Result |\n|---|---|---|---|---|---|---|---|\n")
		bad := 0
		for i := range unsettled {
			o := &unsettled[i]
			ok, note := f.confirm(o)
			o.Confirmed, o.ConfirmNote = ok, note
			f.store.SaveOrder(o)
			if !ok {
				bad++
			}
			fmt.Fprintf(&b, "| #%d | %s | %s | %.8g × %.2f = %.2f | %.2f | %.4g | %.2f ≤ %.0f bps | %s |\n", o.ID, o.Side, o.Coin, o.FilledQty, o.AvgPriceINR, o.NotionalINR, o.FeeINR, o.USDTINR, o.SlippageBps, o.MaxSlippageBps, map[bool]string{true: "CONFIRMED", false: "BREAK: " + note}[ok])
		}
		s := fmt.Sprintf("%d execution(s) confirmed, %d break(s)", len(unsettled)-bad, bad)
		parts = append(parts, s)
		return s, b.String(), nil
	})
	f.sysWork("settlement", r.c.ID, "Settlement", func() (string, string, error) {
		n := 0
		for i := range unsettled {
			if o := &unsettled[i]; o.Confirmed {
				o.Settled = true
				f.store.SaveOrder(o)
				n++
			}
		}
		return fmt.Sprintf("%d confirmed trade(s) settled (paper, T+0); %d held back for investigation", n, len(unsettled)-n), "", nil
	})
	var recon map[string]any
	f.sysWork("reconciliation", r.c.ID, "Cash & position reconciliation", func() (string, string, error) {
		recon = f.reconcile()
		s := fmt.Sprintf("Reconciliation: %v break(s)", recon["breaks"])
		parts = append(parts, s)
		b, _ := json.MarshalIndent(recon, "", "  ")
		return s, "```json\n" + string(b) + "\n```", nil
	})
	f.sysWork("calibration_analyst", r.c.ID, "Forecast resolution & calibration", func() (string, string, error) {
		n, err := f.resolveForecasts(r.ctx, 40)
		if err != nil {
			return "", "", err
		}
		cal := f.calibration()
		if cal.Resolved == 0 {
			return fmt.Sprintf("%d forecast(s) resolved this cycle; none resolved yet (each resolves %dh after it is made)", n, f.cfg.MCHorizon), "", nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "| Forecaster | Resolved | Brier | Weight |\n|---|---|---|---|\n| Base rate | %d | %.3f | %.2f |\n| Panel (pooled) | %d | %.3f | %.2f |\n| Consensus | %d | %.3f | — |\n",
			cal.Base.N, cal.Base.Brier, cal.BaseWeight, cal.Panel.N, cal.Panel.Brier, 1-cal.BaseWeight, cal.Consensus.N, cal.Consensus.Brier)
		for id, st := range cal.Agents {
			fmt.Fprintf(&b, "| %s | %d | %.3f | %.2f |\n", f.agentName(id), st.N, st.Brier, cal.weight(id))
		}
		return fmt.Sprintf("%d forecast(s) resolved this cycle; %d total, target hit %.0f%%; Brier consensus %.3f vs base rate %.3f (lower is better)", n, cal.Resolved, cal.HitRate*100, cal.Consensus.Brier, cal.Base.Brier), b.String(), nil
	})
	f.sysWork("pnl_controller", r.c.ID, "Mark-to-market & independent P&L check", func() (string, string, error) {
		f.refreshMarks(r.ctx)
		l := f.book()
		f.recordEquity(l)
		chk := f.pnlCheck()
		s := fmt.Sprintf("Equity ₹%.2f (%+.2f%%), cash ₹%.2f, invested ₹%.2f (committee ₹%.2f, rules book ₹%.2f), realised ₹%+.2f, unrealised ₹%+.2f; P&L identity gap ₹%.4f, %v break(s)", l.Equity(),
			(l.Equity()-l.StartingCapital)/l.StartingCapital*100, l.Cash, l.invested()+l.deskValue(), l.invested(), l.deskValue(), l.RealizedINR, l.unrealized(), chk["identity_gap_inr"], chk["breaks"])
		parts = append(parts, s)
		b, _ := json.MarshalIndent(chk, "", "  ")
		return s, "Equity − starting capital must equal realised + unrealised P&L, realised P&L must equal the sum of closed trades, and each trade's market − execution − fees must equal its P&L.\n\n```json\n" + string(b) + "\n```", nil
	})
	f.sysWork("treasury", r.c.ID, "Treasury check", func() (string, string, error) {
		l := f.book()
		return fmt.Sprintf("Cash buffer %.1f%% of equity at USDT/INR %.2f", l.Cash/l.Equity()*100, l.USDTINR), "", nil
	})
	f.sysWork("sre", r.c.ID, "Platform health", func() (string, string, error) {
		day := time.Now().In(ist)
		u, _ := f.store.UsageSince(time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, ist))
		limit := "no daily limit"
		if f.cfg.DailyBudgetUSD > 0 {
			limit = fmt.Sprintf("of $%.2f budget", f.cfg.DailyBudgetUSD)
		}
		return fmt.Sprintf("Today: %d AI calls, %d errors, avg %.1fs, $%.3f %s", u.Calls, u.Errors, u.AvgMS/1000, u.CostUSD, limit), "", nil
	})
	for _, exec := range []string{"cto", "coo", "cfo"} {
		exec := exec
		f.sysWork(exec, r.c.ID, "Department summary", func() (string, string, error) {
			return f.teamHeadline(exec), "", nil
		})
	}
	f.bus.Publish("portfolio", f.PortfolioView())
	return strings.Join(parts, " · "), recon, nil
}

// teamHeadline summarises a system executive's team for the CEO.
func (f *Firm) teamHeadline(exec string) string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	var parts []string
	for _, id := range f.org.DirectReports(exec) {
		if n, ok := f.lastWork[id]; ok && time.Since(n.TS) < 2*time.Hour {
			parts = append(parts, f.org.Get(id).Name+": "+truncate(n.Summary, 120))
		}
	}
	if len(parts) == 0 {
		return "No team activity in the last two hours."
	}
	return strings.Join(parts, " | ")
}

// ---------- 12. follow-ups ----------

func (r *cycleRun) followups(st *model.StageRecord) (string, any, error) {
	f := r.f
	f.mu.RLock()
	n := len(f.followUps)
	f.mu.RUnlock()
	if n == 0 {
		return "", nil, skip("no follow-up tasks assigned")
	}
	done, failed, deferred := f.runFollowUps(r.ctx, r.c.ID)
	return fmt.Sprintf("%d follow-up task(s) completed, %d failed, %d deferred to next cycle", done, failed, deferred), nil, nil
}

// ---------- 13. reporting ----------

func (r *cycleRun) reporting(st *model.StageRecord) (string, any, error) {
	f := r.f
	f.mu.Lock()
	due := f.forceReport || r.c.ID == 1 || (f.cfg.ReportEvery > 0 && r.c.ID%int64(f.cfg.ReportEvery) == 0)
	f.forceReport = false
	f.status.ReportsPending = false
	f.mu.Unlock()
	overdue := ""
	if !due && f.cfg.ReportEvery > 0 {
		overdue = f.reportsOverdue(r.c.ID)
		due = overdue != ""
	}
	if !due {
		return "", nil, skip("reports are due every %d cycles", f.cfg.ReportEvery)
	}
	if overdue != "" {
		f.log("info", "report", "ceo", r.c.ID, "Reports are overdue, catching up: "+overdue, nil)
	}
	reports, err := f.runReports(r.ctx, r.c.ID)
	if err != nil && len(reports) == 0 {
		return "", nil, err
	}
	var titles []string
	for _, rp := range reports {
		titles = append(titles, rp.Title)
	}
	return fmt.Sprintf("%d report(s): %s", len(reports), strings.Join(titles, "; ")), nil, nil
}

// reportsOverdue names the periodic reports whose latest edition is at least
// ReportEvery cycles old, as when the cycle that was due for them was
// interrupted; "" when none is.
func (f *Firm) reportsOverdue(cycle int64) string {
	var late []string
	for _, kind := range []string{"performance", "audit", "investor", "ceo", "board"} {
		rs, err := f.store.PageReports(kind, store.Page{Limit: 1})
		if err != nil {
			continue
		}
		if len(rs) == 0 {
			late = append(late, kind+" (none yet)")
		} else if cycle-rs[0].CycleID >= int64(f.cfg.ReportEvery) {
			late = append(late, fmt.Sprintf("%s (last at cycle %d)", kind, rs[0].CycleID))
		}
	}
	return strings.Join(late, ", ")
}

// ---------- dossier ----------

func (r *cycleRun) dossier() string {
	c := r.c
	var b strings.Builder
	fmt.Fprintf(&b, "# Cycle #%d dossier\n\n- Started: %s\n- Status: **%s**\n- Trigger: %s\n- Regime: %s\n- Summary: %s\n\n", c.ID, c.StartedAt.In(ist).Format(time.RFC1123), c.Status, c.Trigger, c.Regime, c.Summary)
	b.WriteString("## Stages\n\n| Stage | Status | Agents | Summary |\n|---|---|---|---|\n")
	for _, s := range c.Stages {
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", s.Name, s.Status, strings.Join(s.AgentIDs, ", "), strings.ReplaceAll(s.Summary, "|", "/"))
	}
	if len(r.forecasts) > 0 {
		b.WriteString("\n## Forecast panel\n\n")
		for _, c := range r.candidates {
			if fc := r.forecasts[c]; fc != nil {
				fmt.Fprintf(&b, "- **%s**: %s\n", c, fc.Summary)
			}
		}
	}
	if len(r.proposals) > 0 {
		b.WriteString("\n## Proposals and approval chain\n\n")
		for _, p := range r.proposals {
			fmt.Fprintf(&b, "### #%d %s %s — %s\n\n%s\n\n", p.ID, p.Action, p.Coin, strings.ToUpper(p.Status), describeSize(p))
			for _, a := range p.Approvals {
				fmt.Fprintf(&b, "- Step %d **%s** (%s): %s ₹%.0f — %s\n", a.Step, a.Role, a.Model, strings.ToUpper(a.Decision), a.SizeINR, a.Comment)
			}
			b.WriteString("\n")
		}
	}
	if len(r.orders) > 0 {
		b.WriteString("## Executions\n\n")
		for _, o := range r.orders {
			fmt.Fprintf(&b, "- %s\n", orderLine(o))
		}
	}
	fmt.Fprintf(&b, "\n## Evidence\n\nEvery agent's evidence for this cycle is in its own folder under `cycle-%06d/`, nested by reporting line.\n", c.ID)
	return b.String()
}

// researchCase assembles the research desk's case for a coin: the Head of
// Research's target and evidence plus each analyst's own target.
func (r *cycleRun) researchCase(coin string, price float64) *model.ResearchCase {
	targets := map[string]float64{}
	for id, v := range r.views {
		for _, cv := range v.Views {
			if cv.Coin == coin && cv.PriceTarget > 0 {
				targets[r.f.agentName(id)] = cv.PriceTarget
			}
		}
	}
	var idea *ideaOut
	for i := range r.ideas {
		if r.ideas[i].Coin == coin {
			idea = &r.ideas[i]
		}
	}
	if idea == nil && len(targets) == 0 {
		return nil
	}
	rc := &model.ResearchCase{AnalystTargets: targets}
	if idea != nil {
		rc.Thesis, rc.TargetUSDT, rc.HorizonHours, rc.Evidence, rc.Invalidation, rc.Conviction = idea.Thesis, idea.TargetUSDT, idea.HorizonHours, idea.Evidence, idea.Invalidation, idea.Conviction
	}
	if rc.TargetUSDT <= 0 && len(targets) > 0 {
		var ts []float64
		for _, t := range targets {
			ts = append(ts, t)
		}
		sort.Float64s(ts)
		rc.TargetUSDT = ts[len(ts)/2]
	}
	if price > 0 && rc.TargetUSDT > 0 {
		rc.UpsidePct = round2((rc.TargetUSDT/price - 1) * 100)
		rc.TargetINR = round2(rc.TargetUSDT * r.snap.USDTINR)
	}
	return rc
}

func decisionPrice(p *model.Proposal, snap *market.Snapshot) float64 {
	if p.Action == "BUY" && p.EntryUSDT > 0 {
		return p.EntryUSDT
	}
	if cd := snap.Coins[p.Coin]; cd != nil {
		return cd.PriceUSDT
	}
	return 0
}

func mechProb(p *model.Proposal) float64 {
	if p.Math == nil {
		return 0
	}
	return p.Math.MCProbTarget
}

// portfolioAnalysis runs the portfolio analyst (concurrently with debates
// and the math desk).
func (r *cycleRun) portfolioAnalysis() {
	f := r.f
	var ideaCoins []string
	for _, i := range r.ideas {
		ideaCoins = append(ideaCoins, i.Coin)
	}
	scope := union(ideaCoins, r.held)
	var pa paOut
	if _, err := f.callAgent(r.ctx, callSpec{
		Agent: "portfolio_analyst", Stage: "portfolio", Task: "Portfolio impact analysis", CycleID: r.c.ID, Focus: scope,
		Instructions: fmt.Sprintf("Analyse how the ideas (%s) would change the portfolio: concentration, correlation with holdings (%s) and the cash buffer. Suggest a maximum allocation per idea.", orNone(ideaCoins), orNone(r.held)),
		Schema:       portfolioAnalysisSchema(),
		Sections: func(p *Pack) {
			p.Add(ScopeSynthesis, "Research ideas", r.synth)
			p.Add(ScopeCorrelations, "Return correlations (72h)", func() any { return market.Correlations(r.snap, scope, 72) })
			f.marketSections(p, scope)
			f.mathSections(p, scope)
		},
		Mock: func() any {
			return map[string]any{"summary": "Ideas add moderate crypto-beta; keep each under 20% of equity.", "concentration_notes": []string{"Book is concentrated in large caps"}, "correlation_warnings": []string{"Alt majors correlate >0.7 with BTC on hourly returns"}, "max_allocation": []map[string]any{}, "cash_view": "Maintain at least 20% cash."}
		},
	}, &pa); err == nil {
		r.mu.Lock()
		r.pa = &pa
		r.mu.Unlock()
	}
}

// levelFloors tells the PM how far stops and targets must sit for each idea
// so the firm's decision latency cannot decide the trade.
func (r *cycleRun) levelFloors(coins []string) string {
	lat := r.f.expectedLatency()
	var parts []string
	for _, c := range coins {
		cd := r.snap.Coins[c]
		if cd == nil {
			continue
		}
		vol := cd.ATRPct / 1.25
		if s := r.sheets[c]; s != nil && s.HourlyVolPct > 0 {
			vol = s.HourlyVolPct
		}
		parts = append(parts, fmt.Sprintf("%s ≥ %.2f%%", c, r.f.cfg.LatencySigmas*vol*math.Sqrt(lat/60)))
	}
	if len(parts) == 0 {
		return ""
	}
	return "Minimum distance of BOTH stop and target from entry (" + fmt.Sprintf("%.0fσ of latency noise", r.f.cfg.LatencySigmas) + "): " + strings.Join(parts, ", ") + "."
}

// refreshMarket re-fetches live data for coins before risk checks. Analysis
// takes many minutes, so risk is always assessed on the market as it is now.
func (r *cycleRun) refreshMarket(coins []string) {
	f := r.f
	if len(coins) == 0 {
		return
	}
	fresh, err := f.mkt.BuildSnapshot(r.ctx, union(coins, []string{"BTC"}))
	if err != nil {
		f.log("warn", "data", "market_data_engineer", r.c.ID, "Could not refresh market data before risk checks: "+err.Error(), nil)
		return
	}
	r.mu.Lock()
	ns := *r.snap
	ns.Coins = make(map[string]*market.CoinData, len(r.snap.Coins))
	for c, cd := range r.snap.Coins {
		ns.Coins[c] = cd
	}
	var moved []string
	for _, c := range coins {
		if cd := fresh.Coins[c]; cd != nil {
			if old := ns.Coins[c]; old != nil && old.PriceUSDT > 0 {
				moved = append(moved, fmt.Sprintf("%s %+.2f%%", c, (cd.PriceUSDT/old.PriceUSDT-1)*100))
			}
			ns.Coins[c] = cd
		}
	}
	ns.USDTINR = fresh.USDTINR
	r.snap = &ns
	r.mu.Unlock()
	f.mu.Lock()
	f.snap = &ns
	f.mu.Unlock()
	f.log("info", "data", "market_data_engineer", r.c.ID, fmt.Sprintf("Live market data refreshed for the risk desk (%s since the cycle snapshot)", strings.Join(moved, ", ")), nil)
}

// systematicSleeve mechanically proposes probe positions in the coins the
// forecast consensus recommends buying that the PM did not propose. They go
// through exactly the same hard limits and approval chain.
func (r *cycleRun) systematicSleeve(seen map[string]bool) {
	f := r.f
	l := f.book()
	gate := r.buyGate()
	var picks []*model.Forecast
	for _, c := range r.candidates {
		fc := r.forecasts[c]
		if fc == nil || !fc.Selected || fc.Recommend != "buy" || seen[c] || l.held(c) || fc.Consensus.EVPct < f.cfg.SystematicMinEV || fc.ConfirmScore < f.cfg.SystematicMinConf {
			continue
		}
		if !gate.ok(c) {
			continue
		}
		picks = append(picks, fc)
	}
	sort.Slice(picks, func(i, j int) bool { return picks[i].Consensus.EVPct > picks[j].Consensus.EVPct })
	if len(picks) > f.cfg.SystematicMaxPerCycle {
		picks = picks[:f.cfg.SystematicMaxPerCycle]
	}
	// Only as many probes as there are free position slots after the PM's buys.
	slots := f.cfg.MaxOpenPositions - l.openPositions()
	for _, p := range r.proposals {
		if p.Action == "BUY" && l.Positions[p.Coin] == nil {
			slots--
		}
	}
	if len(picks) > 0 && slots <= 0 {
		n := len(picks)
		f.sysWork("systematic_trader", r.c.ID, "Systematic sleeve", func() (string, string, error) {
			return fmt.Sprintf("%d probe(s) not proposed: the book is at the %d-position limit", n, f.cfg.MaxOpenPositions), "", nil
		})
		return
	}
	if len(picks) > 0 && len(picks) > slots {
		picks = picks[:slots]
	}
	if len(picks) == 0 {
		f.sysWork("systematic_trader", r.c.ID, "Systematic sleeve", func() (string, string, error) {
			s := fmt.Sprintf("No reviewed consensus idea left unproposed with EV ≥ %+.2f%% and ≥ %.0f%% confirmations", f.cfg.SystematicMinEV, f.cfg.SystematicMinConf*100)
			if len(gate.blocked) > 0 {
				s += " that passes the trend filter (" + gate.summary() + ")"
			}
			return s, "", nil
		})
		return
	}
	var lines []string
	for _, fc := range picks {
		c := fc.Coin
		cd, m := r.snap.Coins[c], r.sheets[c]
		if cd == nil || m == nil {
			continue
		}
		sz := f.sizingRef(l.Equity(), r.snap.USDTINR, m.EntryUSDT, m.StopUSDT, r.halfKelly(c, m), sizingVol(m), m.VaR95Pct)
		learn := r.decide(sz, c, "systematic", fc.Consensus.EVPct, m.RewardRisk, m.StopPct, m)
		size := round2(sz.RecommendedINR * f.cfg.SystematicSizeFraction * fc.SizeMultiple)
		if size < f.cfg.MinOrderINR {
			lines = append(lines, fmt.Sprintf("%s skipped: probe size ₹%.0f below the minimum", c, size))
			continue
		}
		p := &model.Proposal{CycleID: r.c.ID, CreatedAt: time.Now(), Coin: c, Action: "BUY", Origin: "systematic", SizeINR: size,
			EntryUSDT: fc.EntryUSDT, StopUSDT: fc.StopUSDT, TargetUSDT: fc.TargetUSDT, Horizon: fmt.Sprintf("%dh (time stop)", fc.HorizonHours),
			Status: "proposed", Checks: []model.Check{}, Approvals: []model.Approval{}, RiskNotes: []string{}, ForecastID: fc.ID, WinProb: fc.Consensus.PTarget}
		p.Math = m
		p.Learn = learn
		p.Positioning = r.positioningOf(c)
		cons := fc.Consensus
		p.Consensus = &cons
		computeEconomics(p)
		p.Research = r.researchCase(c, p.EntryUSDT)
		p.Sizing = sz
		p.Sizing.ProposedINR = size
		p.Rationale = fmt.Sprintf("Systematic sleeve: forecast consensus %.0f%% target-first (base rate %.0f%%, panel %.0f%%), stop %.0f%%, time exit %.0f%% at %+.2f%%; expected value %+.2f%% after fees at stop −%.2f%% / target +%.2f%% with a %dh time stop; %d/%d confirmations. Probe size = calculator ₹%.0f (%s) × %.0f%% × size multiple %.2f.",
			cons.PTarget*100, fc.Base.PTarget*100, fc.PanelPTarget*100, cons.PStop*100, cons.PTimeout*100, cons.TimeoutRet, cons.EVPct, fc.LossPct, fc.GainPct, fc.HorizonHours,
			fc.ConfirmPassed, fc.ConfirmTotal, sz.RecommendedINR, sz.DeciderNote, f.cfg.SystematicSizeFraction*100, fc.SizeMultiple)
		p.CurrentINR = p.SizeINR
		f.store.CreateProposal(p)
		r.proposals = append(r.proposals, p)
		seen[c] = true
		f.store.SaveProposal(p)
		f.bus.Publish("proposal", p)
		f.log("info", "approval", "systematic_trader", r.c.ID, fmt.Sprintf("Systematic proposal #%d: BUY %s %s", p.ID, c, describeSize(p)), map[string]any{"proposal_id": p.ID})
		lines = append(lines, fmt.Sprintf("#%d BUY %s ₹%.0f (consensus EV %+.2f%%)", p.ID, c, size, cons.EVPct))
	}
	f.sysWork("systematic_trader", r.c.ID, "Systematic sleeve", func() (string, string, error) {
		return strings.Join(lines, "; "), "", nil
	})
}

func (r *cycleRun) ideaCoins() []string {
	var out []string
	for _, i := range r.ideas {
		out = append(out, i.Coin)
	}
	return out
}

// sameLevels reports whether two price levels match within 0.2%.
// halfKelly sizes a coin on the forecast consensus when it priced the same
// levels as the sheet, otherwise on the sheet's own blended estimate.
func (r *cycleRun) halfKelly(coin string, m *model.MathSheet) float64 {
	if fc := r.forecasts[coin]; fc != nil && m != nil && sameLevels(fc.StopUSDT, m.StopUSDT) && sameLevels(fc.TargetUSDT, m.TargetUSDT) {
		return houseHalfKelly(m, fc.Consensus.EVPct)
	}
	if m == nil {
		return 0
	}
	return m.HalfKelly
}

func sameLevels(a, b float64) bool { return a > 0 && b > 0 && math.Abs(a/b-1) < 0.002 }

// clearedExit reports whether a sell passed the hard checks, so its freed
// capacity was counted for the buys after it.
func clearedExit(p *model.Proposal) bool {
	return p.Action == "SELL" && len(p.Approvals) > 0 && p.Approvals[0].AgentID == "risk_engine" && p.Approvals[0].Decision == "pass"
}

// positioningOf is a copy of the Positioning Officer's data for a coin.
func (r *cycleRun) positioningOf(coin string) *model.Positioning {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p := r.positioning[coin]; p != nil {
		cp := *p
		return &cp
	}
	return nil
}

// split divides xs into n nearly equal parts, keeping their order.
func split[T any](xs []T, n int) [][]T {
	if n < 1 {
		n = 1
	}
	if n > len(xs) {
		n = len(xs)
	}
	var out [][]T
	for i := 0; i < n; i++ {
		lo, hi := i*len(xs)/n, (i+1)*len(xs)/n
		out = append(out, xs[lo:hi])
	}
	return out
}

// each runs fn(0..n-1) concurrently and waits.
func each(n int, fn func(i int)) {
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			fn(i)
		}(i)
	}
	wg.Wait()
}

// mergeViews joins one analyst's sessions into one set of views.
func mergeViews(parts []*analystOut) *analystOut {
	out := &analystOut{}
	votes := map[string]int{}
	var sums []string
	for _, p := range parts {
		sums = append(sums, p.Summary)
		votes[p.MarketRegime]++
		out.Views = append(out.Views, p.Views...)
	}
	out.Summary = strings.Join(sums, " ")
	for regime, n := range votes {
		if n > votes[out.MarketRegime] || out.MarketRegime == "" {
			out.MarketRegime = regime
		}
	}
	return out
}

// startEarlyReviews has the Desk Head, the CRO and the CCO rule in parallel
// as soon as the hard checks and the risk desk are done.
func (r *cycleRun) startEarlyReviews(live []*model.Proposal) {
	r.earlyDone = make(chan struct{})
	r.earlyVerdicts = map[string]verdict{}
	pk, chain := proposalPackets(live, false), proposalPackets(live, true)
	early := reviewers
	go func() {
		defer close(r.earlyDone)
		var mu sync.Mutex
		each(len(early), func(k int) {
			v := r.askApproverWith(early[k], live, pk, chain, true)
			mu.Lock()
			r.earlyVerdicts[early[k].Agent] = v
			mu.Unlock()
		})
	}()
}

// runSessions runs an advisory stage's sessions in parallel without letting
// a straggler hold the firm: once all but one have finished, the last gets a
// grace period and is then cancelled, and the stage never runs past its hard
// cap. Sessions keep results only through commit, so nothing is written once
// the stage has moved on.
func (r *cycleRun) runSessions(what string, n int, grace, hardCap time.Duration, fn func(ctx context.Context, i int, commit func(func()))) int {
	ctx, cancel := context.WithCancel(r.ctx)
	var mu sync.Mutex
	closed := false
	commit := func(write func()) {
		mu.Lock()
		defer mu.Unlock()
		if !closed {
			write()
		}
	}
	done := make(chan struct{}, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer func() { done <- struct{}{} }()
			fn(ctx, i, commit)
		}(i)
	}
	start, last := time.Now(), time.Now()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	finished := 0
	for finished < n {
		select {
		case <-done:
			finished++
			last = time.Now()
			continue
		case <-tick.C:
		case <-r.ctx.Done():
		}
		straggler := n > 1 && finished == n-1 && time.Since(last) >= grace
		if straggler || time.Since(start) >= hardCap || r.ctx.Err() != nil {
			mu.Lock()
			closed = true
			mu.Unlock()
			cancel()
			r.f.log("warn", "stage", "cio", r.c.ID, fmt.Sprintf("%s: %d of %d sessions finished; the rest were cancelled after %s so the firm moves on with the views it has", what, finished, n, time.Since(start).Round(time.Second)), nil)
			return finished
		}
	}
	cancel()
	return finished
}

// prevView is one analyst's view of a coin from an earlier cycle.
type prevView struct {
	CycleID    int64     `json:"cycle"`
	At         time.Time `json:"at"`
	Stance     string    `json:"stance"`
	Confidence int       `json:"confidence"`
	PTarget    float64   `json:"p_target_first"`
	TimeoutRet float64   `json:"time_exit_return_pct"`
	KeyPoints  []string  `json:"key_points"`
	PriceUSDT  float64   `json:"price_then_usdt"`
}

func (f *Firm) previousViews() map[string]map[string]prevView {
	var v map[string]map[string]prevView
	f.store.GetState("last_views", &v)
	return v
}

// saveViews keeps every analyst's latest view of each coin for next cycle.
func (r *cycleRun) saveViews() {
	all := r.f.previousViews()
	if all == nil {
		all = map[string]map[string]prevView{}
	}
	for id, out := range r.views {
		if all[id] == nil {
			all[id] = map[string]prevView{}
		}
		for _, v := range out.Views {
			price := 0.0
			if cd := r.snap.Coins[v.Coin]; cd != nil {
				price = cd.PriceUSDT
			}
			all[id][v.Coin] = prevView{CycleID: r.c.ID, At: time.Now(), Stance: v.Stance, Confidence: v.Confidence, PTarget: v.PTarget, TimeoutRet: v.TimeoutRet, KeyPoints: v.KeyPoints, PriceUSDT: price}
		}
	}
	r.f.store.SetState("last_views", all)
}

// previousFor is an analyst's earlier views of the coins with the price move since.
func (r *cycleRun) previousFor(prev map[string]map[string]prevView, id string, coins []string) any {
	var out []map[string]any
	for _, c := range coins {
		v, ok := prev[id][c]
		if !ok {
			continue
		}
		m := map[string]any{"coin": c, "cycle": v.CycleID, "age": time.Since(v.At).Round(time.Minute).String(), "stance": v.Stance, "confidence": v.Confidence,
			"p_target_first": v.PTarget, "time_exit_return_pct": v.TimeoutRet, "key_points": v.KeyPoints}
		if cd := r.snap.Coins[c]; cd != nil && v.PriceUSDT > 0 {
			m["price_move_since_pct"] = round2((cd.PriceUSDT/v.PriceUSDT - 1) * 100)
		}
		out = append(out, m)
	}
	if len(out) == 0 {
		return "No earlier view of these coins: assess them from scratch."
	}
	return out
}

func (f *Firm) previousSynthesis() any {
	var v map[string]any
	if ok, _ := f.store.GetState("last_synthesis", &v); !ok {
		return "No earlier notes."
	}
	return v
}
