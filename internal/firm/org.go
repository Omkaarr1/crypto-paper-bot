package firm

import (
	"fmt"
	"sort"
	"sync"
	"time"
)

// Department is one function of the firm.
type Department struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Short       string `json:"short"`
	Head        string `json:"head"`
	Color       string `json:"color"`
	Icon        string `json:"icon"`
	Description string `json:"description"`
}

// Agent is one employee of the firm. LLM agents think with Claude via the
// Claude Code CLI; system agents are deterministic code with a defined role.
type Agent struct {
	ID               string   `json:"id"`
	Role             string   `json:"role"`
	Specialty        string   `json:"specialty,omitempty"`
	Seat             int      `json:"seat,omitempty"`
	Name             string   `json:"name"`
	Title            string   `json:"title"`
	Dept             string   `json:"dept"`
	ReportsTo        string   `json:"reports_to"`
	Kind             string   `json:"kind"` // llm | system
	Model            string   `json:"model,omitempty"`
	Effort           string   `json:"effort,omitempty"`
	Description      string   `json:"description"`
	Responsibilities []string `json:"responsibilities"`
	Guidance         string   `json:"guidance,omitempty"`
	Scopes           []string `json:"scopes"`
	Approver         bool     `json:"approver"`
	FinalDecision    bool     `json:"final_decision"`
}

// AgentState is the live status of an agent.
type AgentState struct {
	State      string    `json:"state"` // idle, working, error
	Task       string    `json:"task"`
	Since      time.Time `json:"since"`
	LastActive time.Time `json:"last_active"`
	LastError  string    `json:"last_error,omitempty"`
	Runs       int       `json:"runs"`
}

type Org struct {
	Departments []Department
	Agents      []*Agent
	byID        map[string]*Agent

	mu    sync.RWMutex
	state map[string]*AgentState
}

func (o *Org) Get(id string) *Agent { return o.byID[id] }

// ByRole returns every agent filling a role (a role can have many seats).
func (o *Org) ByRole(role string) []*Agent {
	var out []*Agent
	for _, a := range o.Agents {
		if a.Role == role {
			out = append(out, a)
		}
	}
	return out
}

// RoleIDs returns the agent ids filling a role.
func (o *Org) RoleIDs(role string) []string {
	var out []string
	for _, a := range o.ByRole(role) {
		out = append(out, a.ID)
	}
	return out
}

// Manager returns the agent id that id reports to ("" for the board).
func (o *Org) Manager(id string) string {
	if a := o.byID[id]; a != nil {
		return a.ReportsTo
	}
	return ""
}

// DirectReports returns the ids reporting directly to id.
func (o *Org) DirectReports(id string) []string {
	var out []string
	for _, a := range o.Agents {
		if a.ReportsTo == id {
			out = append(out, a.ID)
		}
	}
	return out
}

// Subtree returns id and everyone below it.
func (o *Org) Subtree(id string) []string {
	out := []string{id}
	for _, c := range o.DirectReports(id) {
		out = append(out, o.Subtree(c)...)
	}
	return out
}

// Chain returns the reporting line from the top of the firm down to id.
func (o *Org) Chain(id string) []string {
	var chain []string
	for cur := id; cur != ""; cur = o.Manager(cur) {
		chain = append([]string{cur}, chain...)
		if len(chain) > 20 {
			break
		}
	}
	return chain
}

func (o *Org) IsAbove(boss, id string) bool {
	for cur := o.Manager(id); cur != ""; cur = o.Manager(cur) {
		if cur == boss {
			return true
		}
	}
	return false
}

func (o *Org) SetState(id, state, task string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	s := o.state[id]
	if s == nil {
		s = &AgentState{}
		o.state[id] = s
	}
	if state == "working" && s.State != "working" {
		s.Runs++
	}
	if state == "error" {
		s.LastError = task
	} else if state == "working" {
		s.LastError = ""
	}
	s.State, s.Task, s.Since = state, task, time.Now()
	s.LastActive = time.Now()
}

func (o *Org) State(id string) AgentState {
	o.mu.RLock()
	defer o.mu.RUnlock()
	if s := o.state[id]; s != nil {
		return *s
	}
	return AgentState{State: "idle"}
}

func (o *Org) States() map[string]AgentState {
	o.mu.RLock()
	defer o.mu.RUnlock()
	out := make(map[string]AgentState, len(o.state))
	for k, v := range o.state {
		out[k] = *v
	}
	return out
}

// Data scopes. Every piece of information handed to an agent is tagged with
// one of these and passes through the access gate.
const (
	ScopeMarketOverview    = "market.overview"
	ScopeMarketSnapshot    = "market.snapshot"
	ScopeMarketOrderbook   = "market.orderbook"
	ScopeQuantScreen       = "quant.screen"
	ScopeCorrelations      = "quant.correlations"
	ScopeMathSheets        = "quant.math"
	ScopeResearchViews     = "research.views"
	ScopeSynthesis         = "research.synthesis"
	ScopeConsensus         = "forecast.consensus"
	ScopeForecastBrief     = "forecast.brief"
	ScopeHoldings          = "portfolio.holdings"
	ScopeBook              = "portfolio.book"
	ScopePortfolioReview   = "portfolio.analysis"
	ScopeRiskLimits        = "risk.limits"
	ScopeProposals         = "proposals"
	ScopeRiskAssessments   = "risk.assessments"
	ScopeApprovalChain     = "approvals.chain"
	ScopeApprovedOrders    = "orders.approved"
	ScopeOpsRecords        = "ops.records"
	ScopeTradeHistory      = "history.trades"
	ScopePerformance       = "history.performance"
	ScopeDecisionHistory   = "history.decisions"
	ScopeForecastHistory   = "history.forecasts"
	ScopeLessons           = "lessons"
	ScopeFirmReports       = "reports.firm"
	ScopeAuditTrail        = "audit.trail"
	ScopeTradeDossier      = "trade.dossier"
	ScopeBulletin          = "firm.bulletin"
	ScopeDirectives        = "firm.directives"
	ScopeInbox             = "comms.inbox"
	ScopeTeamDigest        = "team.digest"
	ScopeLearningDigest    = "learning.digest"
	ScopeLossAudit         = "learning.audit"
	ScopeLossForensics     = "learning.forensics"
	ScopeMarketPositioning = "market.positioning"
	ScopeMarketNews        = "market.news"
	ScopeRiskAllocation    = "portfolio.allocation"
)

// ScopeInfo describes a data scope for the access-control page.
type ScopeInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Sensitivity string `json:"sensitivity"` // public, internal, restricted
}

var ScopeCatalog = []ScopeInfo{
	{ScopeBulletin, "Firm bulletin", "Headline firm news posted after every stage: what happened, not the confidential detail.", "public"},
	{ScopeDirectives, "Leadership directives", "Standing priorities issued by the CEO and the Board.", "public"},
	{ScopeInbox, "Own inbox", "Memos addressed to this agent along its reporting line.", "public"},
	{ScopeTradeHistory, "P&L history", "Realised profit and loss of every closed trade, overall and per coin.", "internal"},
	{ScopeLessons, "Lessons learned", "Post-trade reviews of what went right and wrong.", "internal"},
	{ScopeTeamDigest, "Team digest", "Latest work of the agent's own direct reports (managers only).", "internal"},
	{ScopeMarketOverview, "Market overview", "Regime data: Fear & Greed, BTC dominance, USDT/INR, total market cap move.", "internal"},
	{ScopeMarketSnapshot, "Market snapshot", "Prices and indicators for the coins under review.", "internal"},
	{ScopeMarketOrderbook, "Order-book data", "Spreads and depth within 1% of mid.", "internal"},
	{ScopeQuantScreen, "Quant screen", "Deterministic screener scores and the reasons behind them.", "internal"},
	{ScopeCorrelations, "Correlations", "Pairwise correlation of recent hourly returns.", "internal"},
	{ScopeMathSheets, "Math sheets", "Math engine output: Monte Carlo and historical hit-rates, EV, Kelly, VaR/ES, plus the math analysts' mechanical views.", "internal"},
	{ScopeResearchViews, "Analyst views", "Raw output of the research analysts.", "internal"},
	{ScopeSynthesis, "Research synthesis", "The Head of Research's selected ideas and theses.", "internal"},
	{ScopeForecastBrief, "Forecast brief", "The trade levels to forecast against and their statistical base rates (target / stop / time exit).", "internal"},
	{ScopeConsensus, "Forecast consensus", "The pooled forecast panel, confirmation checklist and recommendation per coin.", "internal"},
	{ScopeHoldings, "Holdings list", "Which coins the firm holds and their unrealised P&L %, without sizes or cash.", "internal"},
	{ScopeBook, "Portfolio book", "Cash, position sizes, cost basis, equity and exposure.", "restricted"},
	{ScopePortfolioReview, "Portfolio analysis", "The portfolio analyst's concentration and correlation review.", "restricted"},
	{ScopeRiskLimits, "Risk limits", "Hard limits and their current utilisation.", "restricted"},
	{ScopeProposals, "Trade proposals", "PM proposals with sizing, stops, targets and hard-check results.", "restricted"},
	{ScopeRiskAssessments, "Risk assessments", "Market and liquidity risk analysts' opinions on proposals.", "restricted"},
	{ScopeApprovalChain, "Approval chain", "Decisions already made by earlier approvers.", "restricted"},
	{ScopeApprovedOrders, "Approved orders", "Orders authorised by the CIO for execution.", "restricted"},
	{ScopeOpsRecords, "Execution records", "Fills, fees, slippage and settlement records.", "restricted"},
	{ScopePerformance, "Performance metrics", "Return, drawdown, win rate, profit factor and equity statistics.", "restricted"},
	{ScopeDecisionHistory, "Decision history", "Past proposals, who approved them and how they turned out.", "restricted"},
	{ScopeForecastHistory, "Forecast track record", "Past forecasts, what actually happened and each forecaster's calibration (Brier score).", "internal"},
	{ScopeFirmReports, "Firm reports", "Periodic performance, audit, investor and CEO reports.", "restricted"},
	{ScopeAuditTrail, "Audit trail", "Event-log digest, access denials and control exceptions.", "restricted"},
	{ScopeTradeDossier, "Trade dossier", "Everything recorded about one closed trade, for post-trade review.", "restricted"},
	{ScopeLearningDigest, "Learning digest", "What the firm is learning: the Recovery Decider's mode and size scale, and what the latest loss audit found and how it is being fixed.", "internal"},
	{ScopeLossAudit, "Loss audit & learning", "The Loss Auditor's full findings, the recovery plan, the outcome learner's weights and every approver's track record.", "restricted"},
	{ScopeMarketPositioning, "Derivatives positioning", "The Positioning Officer's futures data per coin: funding, premium, open interest, long/short ratio, taker flow and flags.", "internal"},
	{ScopeMarketNews, "News & incidents", "The News Officer's report on headlines and Binance announcements, and Binance's spot delistings.", "internal"},
	{ScopeRiskAllocation, "Risk allocation plan", "The Risk Allocator's ranking of ideas and adds by expected rupees per rupee of stress, their fitted sizes and the swaps that would gain.", "restricted"},
	{ScopeLossForensics, "Loss forensics", "The forensic record of losing trades and positions: decision-time evidence, price paths, exits and cost attribution.", "restricted"},
}

// Scopes every LLM agent gets: the firm's public channels plus the
// institutional memory of past profit and loss.
var baseScopes = []string{ScopeBulletin, ScopeDirectives, ScopeInbox, ScopeTradeHistory, ScopeLessons, ScopeLearningDigest}

// team expands a role template into headcount seats, each with its own
// specialty. A single seat keeps the bare role id.
func team(t Agent, specialties []string, n int, mk func(Agent) *Agent) []*Agent {
	if n < 1 {
		n = 1
	}
	var out []*Agent
	for i := 1; i <= n; i++ {
		a := t
		a.Role = t.ID
		a.Seat = i
		if len(specialties) > 0 {
			a.Specialty = specialties[(i-1)%len(specialties)]
			if i > len(specialties) {
				a.Specialty += fmt.Sprintf(" (seat %d)", i)
			}
			a.Name = t.Name + " · " + a.Specialty
			a.Description = t.Description + " Specialty: " + a.Specialty + "."
		}
		if n > 1 {
			a.ID = fmt.Sprintf("%s_%d", t.ID, i)
		}
		a.Responsibilities = append([]string{}, t.Responsibilities...)
		a.Scopes = append([]string{}, t.Scopes...)
		out = append(out, mk(a))
	}
	return out
}

func newOrg(modelDefault, modelFinal, effort string, headcount map[string]int) *Org {
	hc := func(role string, def int) int {
		if n, ok := headcount[role]; ok && n > 0 {
			return n
		}
		return def
	}
	depts := []Department{
		{"governance", "Board & Executive Office", "Executive", "board", "#6366f1", "crown", "Ownership, governance, firm strategy and oversight of leadership."},
		{"investment", "Investment Management", "Investment", "cio", "#0ea5e9", "target", "Capital allocation, portfolio construction and final money decisions."},
		{"research", "Research", "Research", "head_research", "#8b5cf6", "search", "Technical, market-structure, macro and sentiment research, and a calibrated forecast panel whose independent probabilities are pooled into a consensus."},
		{"quant", "Quantitative Research", "Quant", "quant_researcher", "#14b8a6", "sigma", "Systematic screening, signal statistics and correlation analysis."},
		{"risk", "Risk Management", "Risk", "cro", "#ef4444", "shield", "Independent challenge of exposures, hard pre-trade limits and live stop monitoring."},
		{"trading", "Trading & Execution", "Trading", "execution_trader", "#f59e0b", "zap", "Implements authorised orders against the live order book while controlling costs."},
		{"technology", "Technology & Data", "Technology", "cto", "#64748b", "cpu", "Market-data ingestion, data quality and platform reliability."},
		{"operations", "Operations & Settlement", "Operations", "coo", "#10b981", "layers", "Trade capture, settlement and reconciliation of cash and positions."},
		{"finance", "Finance & Performance", "Finance", "cfo", "#22c55e", "chart", "Mark-to-market P&L, treasury, performance measurement and post-trade review."},
		{"compliance", "Compliance & Audit", "Compliance", "cco", "#ec4899", "scale", "Policy rules, compliance sign-off and independent internal audit."},
		{"investor_relations", "Investor Relations", "IR", "ir_head", "#a855f7", "users", "Investor-facing reporting on performance and risk."},
		{"people", "People & Administration", "People", "head_people", "#f97316", "id", "Agent scorecards, workload and organisational health."},
	}

	llm := func(a Agent) *Agent {
		a.Kind = "llm"
		a.Model = modelDefault
		if a.FinalDecision {
			a.Model = modelFinal
		}
		a.Effort = effort
		a.Scopes = append(append([]string{}, baseScopes...), a.Scopes...)
		return &a
	}
	sys := func(a Agent) *Agent { a.Kind = "system"; return &a }

	agents := []*Agent{
		// Governance
		llm(Agent{ID: "board", Name: "Board of Directors", Title: "Governing Body", Dept: "governance",
			Description:      "Oversees leadership, financial health and material risks. Does not approve individual trades.",
			Responsibilities: []string{"Review strategy, performance and risk governance", "Oversee internal control and audit findings", "Issue resolutions to the CEO"},
			Guidance:         "Write as a governing body: hold leadership accountable, focus on drawdown, control weaknesses and whether risk-taking is within appetite.",
			Scopes:           []string{ScopeRiskAllocation, ScopeMarketNews, ScopeMarketPositioning, ScopeLossAudit, ScopeMarketOverview, ScopeBook, ScopePerformance, ScopeDecisionHistory, ScopeFirmReports, ScopeAuditTrail, ScopeRiskLimits, ScopeTeamDigest}}),
		llm(Agent{ID: "ceo", Name: "Chief Executive Officer", Title: "CEO", Dept: "governance", ReportsTo: "board",
			Description:      "Sets the firm's direction, supervises the executive team and is accountable for the enterprise.",
			Responsibilities: []string{"Set overall business direction and priorities", "Resolve conflicts between departments", "Write the CEO letter and issue directives to the whole firm"},
			Guidance:         "Your priorities are broadcast to every agent as standing directives, so make them concrete and actionable.",
			Scopes:           []string{ScopeRiskAllocation, ScopeMarketNews, ScopeMarketPositioning, ScopeLossAudit, ScopeMarketOverview, ScopeBook, ScopePerformance, ScopeDecisionHistory, ScopeFirmReports, ScopeRiskLimits, ScopeTeamDigest}}),

		// Investment management
		llm(Agent{ID: "cio", Name: "Chief Investment Officer", Title: "CIO · Investment Committee Chair", Dept: "investment", ReportsTo: "ceo", Approver: true, FinalDecision: true,
			Description:      "Allocates capital and makes the final money decision on every trade after the approval chain.",
			Responsibilities: []string{"Final approval, modification or rejection of every money decision", "Compare opportunity, diversification and risk usage", "Avoid allocating capital solely on recent returns"},
			Guidance:         "You are the last line before capital moves and you are paid on profit. Approve trades whose expected value after costs is positive and that sit within the limits; reduce size when conviction is lower rather than rejecting. Reject only negative-EV trades or genuine control concerns. Every rejected positive-EV trade is profit forgone. You may reduce size but never increase it.",
			Scopes:           []string{ScopeRiskAllocation, ScopeMarketNews, ScopeMarketPositioning, ScopeLossAudit, ScopeMathSheets, ScopeMarketOverview, ScopeMarketSnapshot, ScopeSynthesis, ScopeConsensus, ScopeBook, ScopePortfolioReview, ScopeRiskLimits, ScopeProposals, ScopeRiskAssessments, ScopeApprovalChain, ScopePerformance, ScopeDecisionHistory, ScopeForecastHistory, ScopeTeamDigest}}),
		llm(Agent{ID: "desk_head", Name: "Head of Strategy", Title: "Desk Head", Dept: "investment", ReportsTo: "cio", Approver: true,
			Description:      "Leads the trading desk, maximises desk P&L within the mandate and is one of the independent approvers.",
			Responsibilities: []string{"Check each proposal fits the desk mandate and strategy", "Review P&L, drawdown and risk usage", "Escalate unusual performance"},
			Scopes:           []string{ScopeRiskAllocation, ScopeMarketNews, ScopeMarketPositioning, ScopeLossAudit, ScopeMathSheets, ScopeMarketOverview, ScopeMarketSnapshot, ScopeSynthesis, ScopeConsensus, ScopeBook, ScopeRiskLimits, ScopeProposals, ScopeRiskAssessments, ScopeDecisionHistory, ScopeTeamDigest}}),
		llm(Agent{ID: "pm", Name: "Portfolio Manager", Title: "Portfolio Manager", Dept: "investment", ReportsTo: "desk_head",
			Description:      "Decides which opportunities to pursue and proposes entries, exits, sizes, stops and targets.",
			Responsibilities: []string{"Evaluate expected return against potential loss", "Set entry, stop, target and size within the mandate", "Consider how each trade affects the whole portfolio", "Reduce or exit positions when the thesis breaks"},
			Guidance:         "You run money to make money. Start from the math desk's optimised levels (the stop/target with the best historical and simulated expected value) and the sizing calculator (quantity = risk budget ÷ loss per unit). Propose every idea whose expected value after fees is positive and that fits the limits; size by conviction and the calculator. If you pass on a positive-EV idea you must say exactly why its EV estimate is wrong.",
			Scopes:           []string{ScopeRiskAllocation, ScopeMarketNews, ScopeMarketPositioning, ScopeLossAudit, ScopeMathSheets, ScopeMarketOverview, ScopeMarketSnapshot, ScopeSynthesis, ScopeConsensus, ScopeBook, ScopePortfolioReview, ScopeRiskLimits, ScopeDecisionHistory, ScopeTeamDigest}}),
		sys(Agent{ID: "risk_allocator", Name: "Portfolio Risk Allocator", Title: "Risk Budget Allocation Officer", Dept: "investment", ReportsTo: "pm",
			Description:      "Hands the firm's scarce risk capacity (BTC −10% stress, VaR, exposure, cash and slots) to the ideas and adds with the most expected rupees per rupee of stress, sizes each to fit, and finds the swaps out of weaker holdings that would gain. Reports to every manager above it.",
			Responsibilities: []string{"Rank buy candidates by expected rupees per rupee of stress", "Size each to fit the remaining stress, VaR, exposure, cash and slots", "Propose swaps that beat a holding's expected rupees plus the exit cost"},
			Scopes:           []string{ScopeBook, ScopeRiskLimits, ScopeConsensus, ScopeMathSheets, ScopeCorrelations, ScopeRiskAllocation}}),
		llm(Agent{ID: "portfolio_analyst", Name: "Portfolio Analyst", Title: "Portfolio Analyst", Dept: "investment", ReportsTo: "pm",
			Description:      "Analyses concentration, correlation and how proposed ideas would change the portfolio.",
			Responsibilities: []string{"Calculate concentration and correlation exposure", "Suggest maximum allocation per idea", "Investigate unexpected portfolio behaviour"},
			Scopes:           []string{ScopeMathSheets, ScopeMarketSnapshot, ScopeCorrelations, ScopeBook, ScopeRiskLimits, ScopeSynthesis}}),

		// Research
		sys(Agent{ID: "forecast_aggregator", Name: "Forecast Aggregator", Title: "Consensus Engine", Dept: "research", ReportsTo: "head_research",
			Description:      "Pools the analysts' independent forecasts in log-odds space, weighted by each forecaster's measured accuracy and blended with the statistical base rate, into one consistent three-outcome expected value.",
			Responsibilities: []string{"Pool independent forecasts (weighted log-odds)", "Blend with the math desk's base rate", "Rank coins by consensus expected value and select ideas"},
			Scopes:           []string{ScopeForecastBrief, ScopeConsensus, ScopeForecastHistory}}),
		sys(Agent{ID: "positioning_officer", Name: "Derivatives Positioning Officer", Title: "Futures Positioning Reporting Officer", Dept: "research", ReportsTo: "head_research",
			Description:      "Reads the futures market for every coin the firm trades or holds: funding rates, perpetual premium, open interest, the long/short account ratio and taker flow, and flags crowded longs, crowded shorts and deleveraging. Runs alongside screening and reports to every manager above it.",
			Responsibilities: []string{"Fetch Binance perpetual-futures positioning for every coin", "Flag hot carry, crowded longs, crowded shorts, deleveraging and one-sided taker flow", "Report to the Head of Research, the CIO, the CEO and the Board"},
			Scopes:           []string{ScopeMarketSnapshot, ScopeMarketPositioning}}),
		llm(Agent{ID: "news_officer", Name: "News & Incident Officer", Title: "News & Incident Reporting Officer", Dept: "research", ReportsTo: "head_research",
			Description:      "Reads the crypto press and Binance's announcements every cycle and reports the events that can move or impair the firm's coins: exploits, delistings, regulatory action, unlocks, listings. Runs alongside research and reports to every manager above it.",
			Responsibilities: []string{"Read the last 24 hours of crypto headlines and Binance's announcements", "Report coin events with severity and the action they call for", "Keep Binance's spot delisting list current (it blocks new buys automatically)"},
			Guidance:         "Report only what a headline states, about a coin it is clearly about. Most cycles most coins have no news: an empty list is the right answer then.",
			Scopes:           []string{ScopeMarketNews, ScopeMarketOverview, ScopeHoldings}}),
		llm(Agent{ID: "head_research", Name: "Head of Research", Title: "Head of Research", Dept: "research", ReportsTo: "cio",
			Description:      "Sets research standards and writes the research note (thesis, target, evidence) for each idea the forecast consensus selects.",
			Responsibilities: []string{"Review analyst theses and separate facts from opinion", "Write the research note for each idea selected by the forecast consensus", "Flag held positions whose thesis has weakened"},
			Guidance:         "The forecast consensus has already selected the ideas by expected value. Write a tight research note for each: thesis, a realistic price target with evidence, invalidation. Review every held coin. Be specific and quantitative.",
			Scopes:           []string{ScopeMarketNews, ScopeMarketPositioning, ScopeLossAudit, ScopeForecastBrief, ScopeConsensus, ScopeMarketOverview, ScopeMarketSnapshot, ScopeQuantScreen, ScopeResearchViews, ScopeHoldings, ScopeForecastHistory, ScopeTeamDigest}}),
	}
	agents = append(agents, team(Agent{ID: "technical_analyst", Name: "Technical Analyst", Title: "Technical Analyst", Dept: "research", ReportsTo: "head_research",
		Description:      "Studies trend, momentum and price structure across timeframes.",
		Responsibilities: []string{"Read trend from EMAs on 1h and 4h", "Assess momentum (RSI, MACD) and extension", "Distinguish descriptive patterns from signals with predictive value"},
		Scopes:           []string{ScopeMarketPositioning, ScopeForecastBrief, ScopeForecastHistory, ScopeMarketSnapshot}},
		[]string{"Trend Following", "Momentum & Mean Reversion", "Multi-Timeframe Structure"}, hc("technical_analyst", 2), llm)...)
	agents = append(agents, team(Agent{ID: "market_structure_analyst", Name: "Market Structure Analyst", Title: "Market Structure Analyst", Dept: "research", ReportsTo: "head_research",
		Description:      "Studies volume, liquidity, spreads and order-book depth.",
		Responsibilities: []string{"Assess liquidity and execution conditions", "Detect volume expansion and thin markets", "Warn where depth cannot absorb the firm's size"},
		Scopes:           []string{ScopeMarketPositioning, ScopeForecastBrief, ScopeForecastHistory, ScopeMarketSnapshot, ScopeMarketOrderbook}},
		[]string{"Liquidity & Depth", "Volume & Flow"}, hc("market_structure_analyst", 1), llm)...)
	agents = append(agents, team(Agent{ID: "macro_analyst", Name: "Macro Analyst", Title: "Macro Analyst", Dept: "research", ReportsTo: "head_research",
		Description:      "Studies market regime, BTC dominance and cross-asset context.",
		Responsibilities: []string{"Classify the regime as risk-on, risk-off or neutral", "Interpret dominance and total market-cap shifts", "Explain how the regime affects each candidate"},
		Scopes:           []string{ScopeMarketNews, ScopeMarketPositioning, ScopeForecastBrief, ScopeForecastHistory, ScopeMarketOverview, ScopeMarketSnapshot}},
		[]string{"Regime & Dominance", "Cross-Asset Rotation"}, hc("macro_analyst", 1), llm)...)
	agents = append(agents, team(Agent{ID: "sentiment_analyst", Name: "Sentiment Analyst", Title: "Sentiment Analyst", Dept: "research", ReportsTo: "head_research",
		Description:      "Studies crowd positioning and sentiment extremes.",
		Responsibilities: []string{"Interpret Fear & Greed and its extremes", "Spot crowded, extended moves likely to mean-revert", "Assess whether sentiment confirms or contradicts price"},
		Scopes:           []string{ScopeMarketNews, ScopeMarketPositioning, ScopeForecastBrief, ScopeForecastHistory, ScopeMarketOverview, ScopeMarketSnapshot}},
		[]string{"Fear & Greed Positioning", "Crowding & Extension"}, hc("sentiment_analyst", 1), llm)...)
	agents = append(agents, []*Agent{

		// Quant
		llm(Agent{ID: "quant_researcher", Name: "Head of Quant Research", Title: "Head of Quant Research", Dept: "quant", ReportsTo: "cio",
			Description:      "Reviews the systematic screen's statistical evidence and its known failure modes.",
			Responsibilities: []string{"Assess whether screener signals are robust or noise", "Flag overfitting, regime sensitivity and correlation crowding", "Estimate volatility and drawdown risk per candidate"},
			Scopes:           []string{ScopeMarketPositioning, ScopeLossAudit, ScopeForecastBrief, ScopeForecastHistory, ScopeMathSheets, ScopeMarketSnapshot, ScopeQuantScreen, ScopeCorrelations, ScopePerformance}}),
		sys(Agent{ID: "signal_engine", Name: "Quant Screener", Title: "Signal Engine", Dept: "quant", ReportsTo: "quant_researcher",
			Description:      "Deterministic screener that scores every coin in the universe for long setups.",
			Responsibilities: []string{"Score trend, momentum, volume and liquidity", "Rank the universe and select candidates", "Always include held coins for review"},
			Scopes:           []string{ScopeMarketSnapshot, ScopeHoldings}}),

		sys(Agent{ID: "confirmation_engine", Name: "Confirmation Engine", Title: "Signal Confirmation Checklist", Dept: "quant", ReportsTo: "quant_researcher",
			Description:      "Deterministic checklist that confirms a trade on independent evidence: trend on two timeframes, EMA alignment, momentum, RSI zone, volume, relative strength, similar-setup edge, panel agreement and liquidity.",
			Responsibilities: []string{"Score each candidate on ten independent confirmations", "Turn the score into a position-size multiple"},
			Scopes:           []string{ScopeMarketSnapshot, ScopeMathSheets, ScopeConsensus}}),
		sys(Agent{ID: "calibration_analyst", Name: "Calibration Analyst", Title: "Forecast Calibration", Dept: "quant", ReportsTo: "quant_researcher",
			Description:      "Resolves every forecast against what the price actually did and keeps each forecaster's Brier score, so accurate forecasters get more weight.",
			Responsibilities: []string{"Resolve forecasts at their horizon (target, stop or time exit)", "Maintain Brier scores for every forecaster, the base rate and the consensus", "Set the pooling weights"},
			Scopes:           []string{ScopeForecastHistory, ScopeMarketSnapshot}}),
		sys(Agent{ID: "trade_learner", Name: "Outcome Learner", Title: "Reinforcement Learning Engine", Dept: "quant", ReportsTo: "quant_researcher",
			Description:      "Learns from every closed position: a Bayesian contextual bandit whose reward is the realised R-multiple minus what the house model expected, with older trades slowly forgotten. It scores each new buy on what similar trades actually returned and turns that into a bounded size multiple (0.5–1.3, 1 until the evidence is clear).",
			Responsibilities: []string{"Learn which setups the house model over- or under-rates from realised outcomes", "Score every new buy and set its learned size multiple", "Keep each approver's track record, including what their rejections would have made"},
			Scopes:           []string{ScopeTradeHistory, ScopeDecisionHistory, ScopeForecastHistory, ScopeLossAudit}}),
		sys(Agent{ID: "systematic_trader", Name: "Systematic Trader", Title: "Systematic Strategy Sleeve", Dept: "quant", ReportsTo: "quant_researcher",
			Description:      "Deterministic strategy that takes probe positions in the highest expected-value coins the PM did not propose; every order still passes the hard limits and the full approval chain.",
			Responsibilities: []string{"Propose probe-size buys where the blended expected value after fees is clearly positive", "Use the math desk's optimised levels and time stop", "Never bypass risk controls or approvals"},
			Scopes:           []string{ScopeConsensus, ScopeMathSheets, ScopeQuantScreen, ScopeBook, ScopeRiskLimits}}),
		sys(Agent{ID: "trend_trader", Name: "Trend Rules", Title: "Rules Book: Systematic Trend Rules", Dept: "quant", ReportsTo: "cio",
			Description:      "The rules book of the one council: fixed, backtested rules decide its entries, sizes, stops and exits (a proof of concept showed AI take/half/skip overrides earned +27% where the rules earned +47%), under a pre-approved mandate inside the firm's hard limits; the Event Risk Officer checks every rules trade for hard news. BTC regime sleeve (winner of the BTC strategy tournament, 2018–2026): Wilder ADX regime switch, long in a confirmed bull trend, perpetual short in a confirmed down-trend, cash in a range, sized by volatility targeting. Alt trend sleeve (backtested on a year of hourly data for the universe): long coins in an uptrend when BTC is risk-on, perpetual shorts of coins in a downtrend when BTC is risk-off, chandelier trailing stops and no profit target.",
			Responsibilities: []string{"Decide BTC long, short or cash at each daily close", "Read the BTC regime and every coin's trend each cycle", "Ratchet trailing stops and exit trends that broke", "Open new positions in the regime's direction, sized to a fixed share of equity at the stop", "Put every new rules trade and open rules position to the event check before acting", "Respect the drawdown kill-switch, daily loss limit, exposure, VaR and stress limits"},
			Scopes:           []string{ScopeMarketSnapshot, ScopeQuantScreen, ScopeBook, ScopeRiskLimits}}),
		sys(Agent{ID: "math_engine", Name: "Math Engine", Title: "Monte Carlo & Statistics Engine", Dept: "quant", ReportsTo: "quant_researcher",
			Description:      "Deterministic trade mathematics: Monte Carlo first-passage simulation, historical hit-rates, expected value, Kelly sizing, VaR/ES and ATR geometry.",
			Responsibilities: []string{"Simulate thousands of bootstrap price paths per trade", "Back-test how often the stop/target pair was hit historically", "Compute EV, Kelly fraction, VaR95/ES95 and ATR multiples"},
			Scopes:           []string{ScopeMarketSnapshot, ScopeProposals}}),
	}...)
	agents = append(agents, team(Agent{ID: "math_analyst", Name: "Math Analyst", Title: "Quant Desk Analyst (deterministic)", Dept: "quant", ReportsTo: "quant_researcher",
		Description:      "Deterministic quant-desk analytics from the coin data, with a rule-based view of each idea: Probability & EV (edge t-statistic, estimator agreement), Volatility & Tail Risk (Rogers–Satchell and EWMA volatility, regime, tails, downside beta, noise-hit chance of the stop) or Statistical Edge & Regime (variance ratios, volatility-scaled momentum, liquidity-conditioned reversal, MAX, futures crowding).",
		Responsibilities: []string{"Compute evidence-based measures of every idea from its hourly candles", "Give a rule-based view: favorable, marginal or unfavorable", "Quote the sizing calculator's size so the desk speaks with one number"},
		Scopes:           []string{ScopeMarketPositioning, ScopeForecastBrief, ScopeConsensus, ScopeMarketSnapshot, ScopeQuantScreen, ScopeCorrelations, ScopeMathSheets}},
		[]string{"Probability & Expected Value", "Volatility & Tail Risk", "Statistical Edge & Regime"}, hc("math_analyst", 3), sys)...)
	agents = append(agents, []*Agent{
		// Risk
		llm(Agent{ID: "cro", Name: "Chief Risk Officer", Title: "CRO", Dept: "risk", ReportsTo: "ceo", Approver: true,
			Description:      "Owns the risk framework and independently approves or blocks risk-taking.",
			Responsibilities: []string{"Approve, reduce or reject proposals on risk grounds", "Challenge leverage, concentration and illiquid exposure", "Escalate breaches"},
			Guidance:         "You are independent of the investment team. Your job is to keep risk within appetite, not to minimise it: approve positive-EV trades that sit within the limits, reduce size when risk is elevated, and reject only when appetite would be breached or the risk is not understood.",
			Scopes:           []string{ScopeRiskAllocation, ScopeMarketNews, ScopeMarketPositioning, ScopeLossAudit, ScopeMathSheets, ScopeMarketOverview, ScopeBook, ScopeRiskLimits, ScopeProposals, ScopeRiskAssessments, ScopeApprovalChain, ScopeConsensus, ScopePerformance, ScopeDecisionHistory, ScopeTeamDigest}}),
	}...)
	agents = append(agents, llm(Agent{ID: "event_risk_officer", Name: "Event Risk Officer", Title: "Event Risk Officer (rules-book event check)", Dept: "risk", ReportsTo: "cro",
		Description:      "Checks every rules-book trade and open rules position for hard news. May block a new rules trade, or close a rules position early, only for a cited hard event: a delisting, an exploit or hack, regulatory action against the project, a trading halt or a large token unlock (for a short only a delisting or a trading halt). Every block is followed with the rules as a shadow trade and scored.",
		Responsibilities: []string{"Read the numbered evidence for each rules trade's coin (headlines, Binance announcements, delistings, pair status, the News Officer's events)", "Block only for a hard event in an allowed category, citing the evidence IDs", "Let the rules trade otherwise: price action, sentiment and opinion are never reasons"},
		Guidance:         "The rules book makes its money from a few large trends; a needless block can cost the trade that pays for the year. Block only on a hard, checkable event that the evidence states about this coin's own project. When in doubt, allow.",
		Scopes:           []string{ScopeMarketNews}}))
	agents = append(agents, team(Agent{ID: "market_risk", Name: "Market Risk Analyst", Title: "Market Risk Analyst", Dept: "risk", ReportsTo: "cro",
		Description:      "Deterministic: rates each proposal's price, volatility and correlation risk by rule from the risk engine's fitted impact (loss at stop, gap loss, VaR and stress against their limits, correlation, betas) and the quant desk's measures.",
		Responsibilities: []string{"Rate loss at stop, gap, VaR and stress use against the limits", "Flag correlation with the book, down-market beta and the volatility regime", "Give the CRO the numbers without anyone recomputing them"},
		Scopes:           []string{ScopeRiskAllocation, ScopeMarketNews, ScopeMarketPositioning, ScopeMarketSnapshot, ScopeCorrelations, ScopeBook, ScopeRiskLimits, ScopeProposals, ScopeMathSheets}},
		[]string{"Volatility & Gap Risk", "Correlation & Concentration"}, hc("market_risk", 1), sys)...)
	agents = append(agents, team(Agent{ID: "liquidity_risk", Name: "Liquidity Risk Analyst", Title: "Liquidity Risk Analyst", Dept: "risk", ReportsTo: "cro",
		Description:      "Deterministic: compares each order with the order book (share of the depth within 1% of mid, spread, Amihud price impact) and caps any order above 20% of the exit depth.",
		Responsibilities: []string{"Compare order size with order-book depth", "Estimate price impact", "Cap orders above 20% of the exit depth"},
		Scopes:           []string{ScopeMarketPositioning, ScopeMarketSnapshot, ScopeMarketOrderbook, ScopeBook, ScopeProposals}},
		nil, hc("liquidity_risk", 1), sys)...)
	agents = append(agents, []*Agent{
		sys(Agent{ID: "risk_engine", Name: "Pre-Trade Risk Engine", Title: "Risk Systems", Dept: "risk", ReportsTo: "cro",
			Description:      "Hard pre-trade limits that no agent can override: sizing caps, stop validity, exposure, drawdown kill-switch.",
			Responsibilities: []string{"Enforce max risk per trade, position and exposure caps", "Validate stop/target geometry and expected value", "Halt buying on drawdown or daily-loss breach"},
			Scopes:           []string{ScopeProposals, ScopeBook, ScopeRiskLimits, ScopeMarketSnapshot}}),
		sys(Agent{ID: "recovery_decider", Name: "Recovery Decider", Title: "Drawdown & Recovery Control", Dept: "risk", ReportsTo: "cro",
			Description:      "Decides every cycle how the firm balances its losses without forcing a recovery: it scales every buy down smoothly in a drawdown, a losing streak or a bad day (never up because of a loss), keeps the firm adding positive-EV trades, and sets the recovery plan the PM and approvers follow.",
			Responsibilities: []string{"Set the size scale from drawdown, today's P&L and the losing streak", "Track the loss to recover and how many positive-EV trades close it", "Flag losing open positions whose hold EV has turned negative"},
			Scopes:           []string{ScopeBook, ScopeRiskLimits, ScopeTradeHistory, ScopeLossAudit}}),
		llm(Agent{ID: "loss_auditor", Name: "Loss Auditor", Title: "Loss Forensics & Audit", Dept: "risk", ReportsTo: "cro",
			Description:      "Gathers the facts behind every loss (decision-time evidence, price path, exit, costs, approval chain), finds out what went wrong and why, and writes the audit that the PM, the approvers and leadership use in the next run.",
			Responsibilities: []string{"Investigate every losing trade and losing open position from the forensic record", "Separate avoidable process errors from normal variance and find repeating patterns", "Write checks for the approvers, guidance for the PM and a recovery plan that does not force the recovery"},
			Guidance:         "Be a forensic accountant, not a pessimist: every claim cites a fact from the record. A stop-out on a positive-EV trade is variance unless the entry evidence was weak or ignored. Fixes change process or size; they never halt trading.",
			Scopes:           []string{ScopeRiskAllocation, ScopeMarketNews, ScopeMarketPositioning, ScopeLossForensics, ScopeLossAudit, ScopeDecisionHistory, ScopeForecastHistory, ScopePerformance, ScopeBook, ScopeRiskLimits, ScopeMarketOverview, ScopeMarketSnapshot}}),
		sys(Agent{ID: "position_monitor", Name: "Position Monitor", Title: "Stop & Target Monitor", Dept: "risk", ReportsTo: "cro",
			Description:      "Watches live prices and executes the stop-loss and take-profit levels approved at entry.",
			Responsibilities: []string{"Mark positions to market continuously", "Trigger pre-approved stop-loss and take-profit exits", "Raise alerts on large moves"},
			Scopes:           []string{ScopeBook, ScopeMarketSnapshot}}),

		// Trading
		llm(Agent{ID: "execution_trader", Name: "Execution Trader", Title: "Execution Trader", Dept: "trading", ReportsTo: "desk_head",
			Description:      "Implements authorised orders, choosing urgency and slippage protection.",
			Responsibilities: []string{"Choose execution style for each authorised order", "Set maximum slippage protection", "Monitor fills, partial fills and rejections"},
			Scopes:           []string{ScopeApprovedOrders, ScopeMarketOrderbook, ScopeOpsRecords}}),
		sys(Agent{ID: "execution_engine", Name: "Execution Engine", Title: "Order Router (Paper)", Dept: "trading", ReportsTo: "execution_trader",
			Description:      "Simulates fills by walking the live Binance order book, applying fees and slippage limits.",
			Responsibilities: []string{"Walk the real order book to compute VWAP fills", "Enforce slippage limits and partial fills", "Charge exchange fees"},
			Scopes:           []string{ScopeApprovedOrders, ScopeMarketOrderbook}}),
		sys(Agent{ID: "tca_analyst", Name: "Execution Analyst", Title: "Transaction Cost Analysis", Dept: "trading", ReportsTo: "execution_trader",
			Description:      "Measures slippage and costs of every execution.",
			Responsibilities: []string{"Calculate slippage versus arrival mid", "Track fees and execution quality over time"},
			Scopes:           []string{ScopeOpsRecords}}),

		// Technology
		sys(Agent{ID: "cto", Name: "Chief Technology Officer", Title: "CTO", Dept: "technology", ReportsTo: "ceo",
			Description:      "Owns platform reliability, model access and data infrastructure.",
			Responsibilities: []string{"Monitor AI-call reliability and latency", "Coordinate data and platform health"},
			Scopes:           []string{ScopeAuditTrail}}),
		sys(Agent{ID: "market_data_engineer", Name: "Market Data Engineer", Title: "Market Data Engineer", Dept: "technology", ReportsTo: "cto",
			Description:      "Ingests prices, candles, order books, FX and sentiment from public APIs.",
			Responsibilities: []string{"Fetch Binance tickers, candles and order books", "Fetch USDT/INR, Fear & Greed and global market data", "Compute indicators"},
			Scopes:           []string{ScopeMarketSnapshot, ScopeMarketOverview, ScopeMarketOrderbook}}),
		sys(Agent{ID: "data_quality", Name: "Data Quality Analyst", Title: "Data Quality", Dept: "technology", ReportsTo: "cto",
			Description:      "Detects gaps, stale candles and inconsistent prices before anyone trades on them.",
			Responsibilities: []string{"Validate timestamps and continuity", "Flag coins with unreliable data so compliance blocks them"},
			Scopes:           []string{ScopeMarketSnapshot}}),
		sys(Agent{ID: "sre", Name: "Site Reliability Engineer", Title: "SRE", Dept: "technology", ReportsTo: "cto",
			Description:      "Tracks service health: API errors, AI-call failures and budget usage.",
			Responsibilities: []string{"Monitor AI spend and any daily budget", "Report failures and latency"},
			Scopes:           []string{ScopeAuditTrail}}),

		// Operations
		sys(Agent{ID: "coo", Name: "Chief Operating Officer", Title: "COO", Dept: "operations", ReportsTo: "ceo",
			Description:      "Owns trade processing, settlement and reconciliation controls.",
			Responsibilities: []string{"Oversee operational processes", "Coordinate response to breaks"},
			Scopes:           []string{ScopeOpsRecords}}),
		sys(Agent{ID: "trade_capture", Name: "Trade Capture Analyst", Title: "Trade Capture", Dept: "operations", ReportsTo: "coo",
			Description:      "Verifies each execution record is complete and consistent.",
			Responsibilities: []string{"Check side, quantity, price, fees and account", "Flag incomplete records"},
			Scopes:           []string{ScopeOpsRecords}}),
		sys(Agent{ID: "settlement", Name: "Settlement Analyst", Title: "Settlement", Dept: "operations", ReportsTo: "coo",
			Description:      "Marks paper trades as settled and tracks failures.",
			Responsibilities: []string{"Settle executed trades", "Escalate failed settlements"},
			Scopes:           []string{ScopeOpsRecords}}),
		sys(Agent{ID: "reconciliation", Name: "Reconciliation Analyst", Title: "Reconciliation", Dept: "operations", ReportsTo: "coo",
			Description:      "Rebuilds cash and positions from the transaction record and compares with the book.",
			Responsibilities: []string{"Recompute positions and cash from all executions", "Report and escalate breaks"},
			Scopes:           []string{ScopeOpsRecords, ScopeBook}}),

		// Finance
		sys(Agent{ID: "cfo", Name: "Chief Financial Officer", Title: "CFO", Dept: "finance", ReportsTo: "ceo",
			Description:      "Owns P&L control, treasury and performance reporting.",
			Responsibilities: []string{"Oversee P&L and performance measurement", "Distinguish trading P&L from costs"},
			Scopes:           []string{ScopeBook, ScopePerformance}}),
		sys(Agent{ID: "pnl_controller", Name: "P&L Controller", Title: "P&L Control", Dept: "finance", ReportsTo: "cfo",
			Description:      "Independently marks the book to market and records equity.",
			Responsibilities: []string{"Mark positions using live prices", "Record equity, realised and unrealised P&L"},
			Scopes:           []string{ScopeBook, ScopeMarketSnapshot}}),
		sys(Agent{ID: "treasury", Name: "Treasury Analyst", Title: "Treasury", Dept: "finance", ReportsTo: "cfo",
			Description:      "Monitors the cash buffer and USDT/INR conversion.",
			Responsibilities: []string{"Track cash availability", "Report the FX rate used for INR marks"},
			Scopes:           []string{ScopeBook, ScopeMarketOverview}}),
		llm(Agent{ID: "performance_analyst", Name: "Performance Analyst", Title: "Performance Analyst", Dept: "finance", ReportsTo: "cfo",
			Description:      "Attributes returns and writes the periodic performance report.",
			Responsibilities: []string{"Calculate and explain returns and drawdowns", "Attribute P&L to coins, signals and execution", "Separate skill from luck"},
			Scopes:           []string{ScopeLossAudit, ScopeBook, ScopePerformance, ScopeOpsRecords, ScopeRiskLimits, ScopeDecisionHistory, ScopeTeamDigest}}),
		llm(Agent{ID: "post_trade_reviewer", Name: "Post-Trade Review Analyst", Title: "Post-Trade Review", Dept: "finance", ReportsTo: "performance_analyst",
			Description:      "Reviews every closed trade and writes the lesson the whole firm learns from.",
			Responsibilities: []string{"Compare the outcome with the original thesis, the forecast consensus and the math desk's probabilities", "Identify what went right and wrong", "Write one actionable lesson"},
			Scopes:           []string{ScopeLossAudit, ScopeTradeDossier, ScopeDecisionHistory, ScopeForecastHistory}}),

		// Compliance
		llm(Agent{ID: "cco", Name: "Chief Compliance Officer", Title: "CCO", Dept: "compliance", ReportsTo: "ceo", Approver: true,
			Description:      "Gives compliance sign-off on every proposal before the CIO decides.",
			Responsibilities: []string{"Check proposals against firm policy and the restricted list", "Check the approval chain was followed", "Block churning and policy breaches"},
			Scopes:           []string{ScopeMarketNews, ScopeLossAudit, ScopeProposals, ScopeApprovalChain, ScopeRiskLimits, ScopeBook, ScopeDecisionHistory, ScopeTeamDigest}}),
		sys(Agent{ID: "compliance_monitor", Name: "Compliance Monitor", Title: "Compliance Rules Engine", Dept: "compliance", ReportsTo: "cco",
			Description:      "Deterministic policy rules: restricted coins, cooldowns, trade limits, data-quality blocks.",
			Responsibilities: []string{"Enforce restricted list and daily trade limits", "Block re-entry after a recent stop-out", "Block trading on coins with data-quality issues"},
			Scopes:           []string{ScopeProposals, ScopeBook}}),
		llm(Agent{ID: "internal_auditor", Name: "Internal Auditor", Title: "Internal Audit", Dept: "compliance", ReportsTo: "board",
			Description:      "Independently tests whether controls and the decision process worked. Reports to the Board, not the CEO.",
			Responsibilities: []string{"Test that every trade passed the full approval chain", "Review access denials and control exceptions", "Rate the control environment and recommend fixes"},
			Scopes:           []string{ScopeLossAudit, ScopeAuditTrail, ScopePerformance, ScopeDecisionHistory, ScopeApprovalChain, ScopeOpsRecords, ScopeFirmReports, ScopeRiskLimits, ScopeBook}}),

		// Investor relations
		llm(Agent{ID: "ir_head", Name: "Head of Investor Relations", Title: "Investor Relations", Dept: "investor_relations", ReportsTo: "ceo",
			Description:      "Writes the investor update on performance, risk and outlook.",
			Responsibilities: []string{"Communicate approved, consistent performance information", "Explain risk and drawdowns plainly"},
			Scopes:           []string{ScopeMarketNews, ScopeLossAudit, ScopeBook, ScopePerformance, ScopeFirmReports, ScopeMarketOverview}}),

		// People
		sys(Agent{ID: "head_people", Name: "Head of People", Title: "People & Admin", Dept: "people", ReportsTo: "ceo",
			Description:      "Maintains a scorecard for every agent: workload, reliability, latency and cost.",
			Responsibilities: []string{"Track each agent's workload and error rate", "Report organisational health to the CEO"},
			Scopes:           []string{ScopeAuditTrail}}),
	}...)

	o := &Org{Departments: depts, Agents: agents, byID: map[string]*Agent{}, state: map[string]*AgentState{}}
	for _, a := range agents {
		if a.Role == "" {
			a.Role = a.ID
		}
		o.byID[a.ID] = a
		o.state[a.ID] = &AgentState{State: "idle"}
	}
	// Every AI manager sees its team's work: reports travel up the line.
	for _, a := range agents {
		if a.Kind == "llm" && len(o.DirectReports(a.ID)) > 0 {
			a.Scopes = appendUnique(a.Scopes, ScopeTeamDigest)
		}
		sort.Strings(a.Scopes)
	}
	return o
}
