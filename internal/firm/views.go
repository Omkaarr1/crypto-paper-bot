package firm

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"

	"cryptofirm/internal/model"
	"cryptofirm/internal/store"
)

type Metrics struct {
	StartingCapital    float64 `json:"starting_capital"`
	Equity             float64 `json:"equity"`
	Cash               float64 `json:"cash"`
	Invested           float64 `json:"invested"`
	TotalPnL           float64 `json:"total_pnl"`
	TotalReturnPct     float64 `json:"total_return_pct"`
	Realized           float64 `json:"realized"`
	Unrealized         float64 `json:"unrealized"`
	Fees               float64 `json:"fees"`
	Trades             int     `json:"closed_trades"`
	Wins               int     `json:"wins"`
	Losses             int     `json:"losses"`
	WinRatePct         float64 `json:"win_rate_pct"`
	AvgWinPct          float64 `json:"avg_win_pct"`
	AvgLossPct         float64 `json:"avg_loss_pct"`
	ProfitFactor       float64 `json:"profit_factor"`
	ExpectancyINR      float64 `json:"expectancy_inr"`
	BestTradeINR       float64 `json:"best_trade_inr"`
	WorstTradeINR      float64 `json:"worst_trade_inr"`
	MaxDrawdownPct     float64 `json:"max_drawdown_pct"`
	CurrentDrawdownPct float64 `json:"current_drawdown_pct"`
	SharpeApprox       float64 `json:"sharpe_annualised_approx"`
	ExposurePct        float64 `json:"exposure_pct"`
	OpenPositions      int     `json:"open_positions"`
	DayPnLPct          float64 `json:"today_pnl_pct"`
	Executions         int     `json:"executions"`

	// P&L attribution over closed trades: realised = market − execution − fees.
	MarketPnL     float64 `json:"attr_market_pnl"`
	ExecutionCost float64 `json:"attr_execution_cost"`
	TradingFees   float64 `json:"attr_fees"`
	// Forecast calibration: did trades hit target as often as predicted?
	CalibrationTrades int     `json:"calibration_trades"`
	PredictedWinPct   float64 `json:"pm_predicted_win_pct"`
	MechanicalWinPct  float64 `json:"mechanical_predicted_win_pct"`
	ActualHitPct      float64 `json:"actual_target_hit_pct"`
	BrierPM           float64 `json:"brier_pm"`
	BrierMechanical   float64 `json:"brier_mechanical"`
}

func (f *Firm) Metrics() Metrics {
	l := f.book()
	eq := l.Equity()
	m := Metrics{StartingCapital: l.StartingCapital, Equity: round2(eq), Cash: round2(l.Cash), Invested: round2(l.invested() + l.deskValue()),
		TotalPnL: round2(eq - l.StartingCapital), TotalReturnPct: round2((eq - l.StartingCapital) / l.StartingCapital * 100),
		Realized: round2(l.RealizedINR), Unrealized: round2(l.unrealized()), Fees: round2(l.FeesINR),
		CurrentDrawdownPct: round2(l.drawdownPct()), OpenPositions: l.openPositions(), DayPnLPct: round2(l.dailyPnLPct())}
	if eq > 0 {
		m.ExposurePct = round2(l.grossExposure() / eq * 100)
	}
	trades, _ := f.store.ListTrades(10000)
	var gw, gl, sw, sl float64
	for i, t := range trades {
		if t.PnLINR > 0 {
			m.Wins++
			gw += t.PnLINR
			sw += t.PnLPct
		} else {
			m.Losses++
			gl += -t.PnLINR
			sl += t.PnLPct
		}
		if i == 0 || t.PnLINR > m.BestTradeINR {
			m.BestTradeINR = round2(t.PnLINR)
		}
		if i == 0 || t.PnLINR < m.WorstTradeINR {
			m.WorstTradeINR = round2(t.PnLINR)
		}
	}
	m.Trades = len(trades)
	var pPM, pMech, hits, bPM, bMech float64
	for _, t := range trades {
		m.MarketPnL += t.MarketPnLINR
		m.ExecutionCost += t.ExecCostINR
		m.TradingFees += t.FeesINR
		if t.PMWinProb > 0 {
			m.CalibrationTrades++
			o := 0.0
			if t.TargetHit {
				o = 1
			}
			pPM += t.PMWinProb
			pMech += t.MechWinProb
			hits += o
			bPM += (t.PMWinProb - o) * (t.PMWinProb - o)
			bMech += (t.MechWinProb - o) * (t.MechWinProb - o)
		}
	}
	m.MarketPnL, m.ExecutionCost, m.TradingFees = round2(m.MarketPnL), round2(m.ExecutionCost), round2(m.TradingFees)
	if n := float64(m.CalibrationTrades); n > 0 {
		m.PredictedWinPct = round2(pPM / n * 100)
		m.MechanicalWinPct = round2(pMech / n * 100)
		m.ActualHitPct = round2(hits / n * 100)
		m.BrierPM = round3(bPM / n)
		m.BrierMechanical = round3(bMech / n)
	}
	if m.Trades > 0 {
		m.WinRatePct = round2(float64(m.Wins) / float64(m.Trades) * 100)
		m.ExpectancyINR = round2((gw - gl) / float64(m.Trades))
	}
	if m.Wins > 0 {
		m.AvgWinPct = round2(sw / float64(m.Wins))
	}
	if m.Losses > 0 {
		m.AvgLossPct = round2(sl / float64(m.Losses))
	}
	if gl > 0 {
		m.ProfitFactor = round2(gw / gl)
	}
	pts, _ := f.store.ListEquity(time.Time{}, 3000)
	peak := 0.0
	for _, p := range pts {
		peak = math.Max(peak, p.Equity)
		if peak > 0 {
			m.MaxDrawdownPct = math.Max(m.MaxDrawdownPct, (peak-p.Equity)/peak*100)
		}
	}
	m.MaxDrawdownPct = round2(math.Max(m.MaxDrawdownPct, m.CurrentDrawdownPct))
	if week, _ := f.store.ListEquity(time.Now().Add(-7*24*time.Hour), 168); len(week) > 24 {
		var rets []float64
		for i := 1; i < len(week); i++ {
			if week[i-1].Equity > 0 {
				rets = append(rets, week[i].Equity/week[i-1].Equity-1)
			}
		}
		span := week[len(week)-1].TS.Sub(week[0].TS).Hours() / float64(len(rets))
		if sd := stdOf(rets); sd > 0 && span > 0 {
			m.SharpeApprox = round2(meanOf(rets) / sd * math.Sqrt(24*365/span))
		}
	}
	orders, _ := f.store.ListOrders(0, 100000)
	m.Executions = len(orders)
	return m
}

// ---------- API views ----------

type AgentView struct {
	*Agent
	State         AgentState       `json:"state"`
	Stats         store.AgentStats `json:"stats"`
	DirectReports []string         `json:"direct_reports"`
	Chain         []string         `json:"chain"`
	EvidenceDir   string           `json:"evidence_dir"`
	LastWork      *workNote        `json:"last_work,omitempty"`
}

func (f *Firm) agentView(a *Agent, stats map[string]store.AgentStats) AgentView {
	v := AgentView{Agent: a, State: f.org.State(a.ID), Stats: stats[a.ID], DirectReports: f.org.DirectReports(a.ID), Chain: f.org.Chain(a.ID), EvidenceDir: f.ev.AgentDir(a.ID)}
	if v.DirectReports == nil {
		v.DirectReports = []string{}
	}
	f.mu.RLock()
	if n, ok := f.lastWork[a.ID]; ok {
		v.LastWork = &n
	}
	f.mu.RUnlock()
	return v
}

func (f *Firm) OrgView() map[string]any {
	stats, _ := f.store.AgentStats()
	agents := make([]AgentView, 0, len(f.org.Agents))
	for _, a := range f.org.Agents {
		agents = append(agents, f.agentView(a, stats))
	}
	return map[string]any{"firm": f.cfg.FirmName, "departments": f.org.Departments, "agents": agents, "scopes": ScopeCatalog}
}

func (f *Firm) AgentDetail(id string) map[string]any {
	a := f.org.Get(id)
	if a == nil {
		return nil
	}
	stats, _ := f.store.AgentStats()
	calls, _ := f.store.ListLLMCalls(store.LLMFilter{AgentID: id, Limit: 40})
	evs, _ := f.store.ListEvents(store.EventFilter{AgentID: id, Limit: 60})
	tasks, _ := f.store.ListTasks(id, "", 0, 30)
	out := map[string]any{
		"agent":   f.agentView(a, stats),
		"calls":   calls,
		"events":  evs,
		"memos":   f.memosFor(id, 40),
		"tasks":   tasks,
		"access":  f.gate.Stats()[id],
		"denials": f.gate.Log(true, id, 30),
	}
	if a.Kind == "llm" {
		out["system_prompt"] = f.systemPrompt(a)
	}
	return out
}

func (f *Firm) PortfolioView() map[string]any {
	l := f.book()
	return map[string]any{
		"metrics":   f.Metrics(),
		"positions": l.sortedPositions(),
		"desk":      f.DeskView(),
		"limits":    f.limitsView(l),
		"usdt_inr":  l.USDTINR,
		"marked_at": l.MarkedAt,
	}
}

func (f *Firm) MarketView() map[string]any {
	snap := f.Snapshot()
	if snap == nil {
		return map[string]any{"ready": false}
	}
	coins := make([]any, 0, len(snap.Order))
	for i, c := range snap.Order {
		d := snap.Coins[c]
		coins = append(coins, map[string]any{"rank": i + 1, "data": d})
	}
	return map[string]any{"ready": true, "at": snap.At, "usdt_inr": snap.USDTINR, "fear_greed": snap.FearGreed, "global": snap.Global, "coins": coins, "issues": snap.Issues}
}

func (f *Firm) Overview() map[string]any {
	now := time.Now().In(ist)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, ist)
	today, _ := f.store.UsageSince(day)
	all, _ := f.store.UsageSince(time.Time{})
	cycles, _ := f.store.ListCycles(1)
	var last *model.Cycle
	if len(cycles) > 0 {
		last = &cycles[0]
	}
	forecasts, _ := f.store.ListForecasts(0, 6)
	props, _ := f.store.ListProposals(0, "", 6)
	working := 0
	for _, s := range f.org.States() {
		if s.State == "working" {
			working++
		}
	}
	llmAgents := 0
	for _, a := range f.org.Agents {
		if a.Kind == "llm" {
			llmAgents++
		}
	}
	return map[string]any{
		"firm":         f.cfg.FirmName,
		"status":       f.Status(),
		"portfolio":    f.PortfolioView(),
		"usage_today":  today,
		"usage_all":    all,
		"budget_usd":   f.cfg.DailyBudgetUSD,
		"last_cycle":   last,
		"forecasts":    forecasts,
		"calibration":  f.calibration(),
		"proposals":    props,
		"agents":       len(f.org.Agents),
		"llm_agents":   llmAgents,
		"departments":  len(f.org.Departments),
		"working":      working,
		"model":        f.cfg.ModelDefault,
		"final_model":  f.cfg.ModelFinal,
		"effort":       f.cfg.Effort,
		"interval":     f.cfg.CycleInterval.String(),
		"market_ready": f.Snapshot() != nil,
	}
}

func (f *Firm) AccessView() map[string]any {
	type row struct {
		Agent  string   `json:"agent"`
		Name   string   `json:"name"`
		Dept   string   `json:"dept"`
		Kind   string   `json:"kind"`
		Scopes []string `json:"scopes"`
	}
	var rows []row
	for _, a := range f.org.Agents {
		rows = append(rows, row{a.ID, a.Name, a.Dept, a.Kind, a.Scopes})
	}
	stats := f.gate.Stats()
	var granted, denied int
	for _, m := range stats {
		for _, s := range m {
			granted += s.Granted
			denied += s.Denied
		}
	}
	return map[string]any{
		"scopes": ScopeCatalog, "matrix": rows, "stats": stats,
		"log": f.gate.Log(false, "", 300), "denials": f.gate.Log(true, "", 300),
		"granted_total": granted, "denied_total": denied,
	}
}

// Comms returns memos for the communications page.
func (f *Firm) Comms(filter store.MemoFilter) []model.Memo {
	ms, _ := f.store.ListMemos(filter)
	return ms
}

func sortedKeys[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Lifecycle assembles everything the firm recorded about one proposal,
// organised by the eight roles of the trade lifecycle.
func (f *Firm) Lifecycle(id int64) (map[string]any, error) {
	p, err := f.store.GetProposal(id)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"proposal": p}
	if c, err := f.store.GetCycle(p.CycleID); err == nil {
		out["cycle"] = map[string]any{"id": c.ID, "started_at": c.StartedAt, "status": c.Status, "regime": c.Regime, "summary": c.Summary}
		for _, st := range c.Stages {
			switch st.Key {
			case "research":
				var views map[string]analystOut
				if json.Unmarshal(st.Output, &views) == nil {
					coinViews := map[string]analystView{}
					for name, v := range views {
						for _, cv := range v.Views {
							if cv.Coin == p.Coin {
								coinViews[name] = cv
							}
						}
					}
					out["analyst_views"] = coinViews
				}
			case "synthesis":
				var syn synthOut
				if json.Unmarshal(st.Output, &syn) == nil {
					for _, i := range syn.Ideas {
						if i.Coin == p.Coin {
							out["idea"] = i
						}
					}
				}
			}
		}
	}
	if p.ForecastID > 0 {
		if fc, err := f.store.GetForecast(p.ForecastID); err == nil {
			out["forecast"] = fc
		}
	}
	orders, _ := f.store.ListOrders(p.CycleID, 0)
	var entry []model.Order
	for _, o := range orders {
		if o.ProposalID == p.ID {
			entry = append(entry, o)
		}
	}
	out["orders"] = entry
	trades, _ := f.store.ListTrades(10000)
	var closed []model.Trade
	exitIDs := map[int64]bool{}
	for _, t := range trades {
		if t.ProposalID == p.ID || (p.Action == "SELL" && p.OrderID > 0 && t.OrderID == p.OrderID) {
			closed = append(closed, t)
			exitIDs[t.OrderID] = true
		}
	}
	out["trades"] = closed
	if len(exitIDs) > 0 {
		all, _ := f.store.ListOrders(0, 5000)
		var exits []model.Order
		for _, o := range all {
			if exitIDs[o.ID] && o.ProposalID != p.ID {
				exits = append(exits, o)
			}
		}
		out["exit_orders"] = exits
	}
	reviews, _ := f.store.ListReports("review", 500)
	var rv []model.Report
	for _, r := range reviews {
		for _, t := range closed {
			if r.Ref == fmt.Sprintf("trade:%d", t.ID) {
				rv = append(rv, r)
			}
		}
	}
	out["reviews"] = rv
	l := f.book()
	if pos := l.Positions[p.Coin]; pos != nil && pos.ProposalID == p.ID {
		out["position"] = pos
	}
	return out, nil
}
