// Package model holds the records shared by the firm, the store and the API.
package model

import (
	"encoding/json"
	"time"
)

// Event is one line of the firm-wide audit log.
type Event struct {
	ID      int64           `json:"id"`
	TS      time.Time       `json:"ts"`
	Level   string          `json:"level"` // debug, info, success, warn, error
	Kind    string          `json:"kind"`  // stage, llm, trade, approval, risk, system, report, data, forecast
	Dept    string          `json:"dept"`
	AgentID string          `json:"agent_id"`
	CycleID int64           `json:"cycle_id"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// LLMCall records one Claude Code invocation made by an agent.
type LLMCall struct {
	ID             int64           `json:"id"`
	TS             time.Time       `json:"ts"`
	CycleID        int64           `json:"cycle_id"`
	AgentID        string          `json:"agent_id"`
	Model          string          `json:"model"`
	Effort         string          `json:"effort"`
	Stage          string          `json:"stage"`
	Task           string          `json:"task"`
	SystemPrompt   string          `json:"system_prompt,omitempty"`
	Prompt         string          `json:"prompt,omitempty"`
	Response       string          `json:"response,omitempty"`
	Output         json.RawMessage `json:"output,omitempty"`
	CostUSD        float64         `json:"cost_usd"`
	InputTokens    int             `json:"input_tokens"`
	OutputTokens   int             `json:"output_tokens"`
	CacheRead      int             `json:"cache_read_tokens"`
	CacheWrite     int             `json:"cache_write_tokens"`
	ThinkingTokens int             `json:"thinking_tokens"`
	DurationMS     int64           `json:"duration_ms"`
	Status         string          `json:"status"` // ok, error
	Attempts       int             `json:"attempts"`
	Error          string          `json:"error,omitempty"`
}

// StageRecord is one step of a trading cycle.
type StageRecord struct {
	Key       string          `json:"key"`
	Name      string          `json:"name"`
	Dept      string          `json:"dept"`
	Status    string          `json:"status"` // pending, running, done, skipped, failed
	StartedAt *time.Time      `json:"started_at,omitempty"`
	EndedAt   *time.Time      `json:"ended_at,omitempty"`
	Summary   string          `json:"summary"`
	AgentIDs  []string        `json:"agent_ids"`
	Output    json.RawMessage `json:"output,omitempty"`
}

// CycleStats are the headline numbers of a trading cycle.
type CycleStats struct {
	LLMCalls  int     `json:"llm_calls"`
	CostUSD   float64 `json:"cost_usd"`
	Proposals int     `json:"proposals"`
	Approved  int     `json:"approved"`
	Rejected  int     `json:"rejected"`
	Executed  int     `json:"executed"`
	// Rules-book fills in the cycle (entries, exits, early exits); they skip
	// the committee's proposals and approvals, so Executed leaves them out.
	RulesTrades int `json:"rules_trades"`
	Forecasts   int `json:"forecasts"`
}

// Cycle is one full pass through the firm's trade lifecycle.
type Cycle struct {
	ID         int64         `json:"id"`
	StartedAt  time.Time     `json:"started_at"`
	EndedAt    *time.Time    `json:"ended_at,omitempty"`
	Status     string        `json:"status"` // running, completed, failed, aborted
	Trigger    string        `json:"trigger"`
	Stage      string        `json:"stage"`
	Summary    string        `json:"summary"`
	Regime     string        `json:"regime"`
	Candidates []string      `json:"candidates"`
	Ideas      []string      `json:"ideas"`
	Stages     []StageRecord `json:"stages"`
	Stats      CycleStats    `json:"stats"`
}

// ForecastEntry is one forecaster's independent probability for a trade.
type ForecastEntry struct {
	AgentID    string  `json:"agent_id"`
	PTarget    float64 `json:"p_target"`
	TimeoutRet float64 `json:"timeout_return_pct"`
	Stance     string  `json:"stance"`
	Confidence int     `json:"confidence"`
	Reason     string  `json:"reason"`
	Weight     float64 `json:"weight"`
}

// OutcomeProbs describes a trade's three possible endings: the target, the
// stop, or the time stop (valued at its expected return). EVPct is after fees:
// EV = pTarget×gain − pStop×loss + pTimeout×timeoutReturn − fees.
type OutcomeProbs struct {
	PTarget    float64 `json:"p_target"`
	PStop      float64 `json:"p_stop"`
	PTimeout   float64 `json:"p_timeout"`
	TimeoutRet float64 `json:"timeout_return_pct"`
	EVPct      float64 `json:"ev_pct"`
}

// Forecast is the calibrated forecast panel's record for one coin: the
// statistical base rate, every analyst's independent forecast, the pooled
// consensus, the confirmation checklist and, later, what actually happened.
type Forecast struct {
	ID            int64           `json:"id"`
	CycleID       int64           `json:"cycle_id"`
	Coin          string          `json:"coin"`
	CreatedAt     time.Time       `json:"created_at"`
	HorizonHours  int             `json:"horizon_hours"`
	EntryUSDT     float64         `json:"entry_usdt"`
	StopUSDT      float64         `json:"stop_usdt"`
	TargetUSDT    float64         `json:"target_usdt"`
	GainPct       float64         `json:"gain_pct"`
	LossPct       float64         `json:"loss_pct"`
	Base          OutcomeProbs    `json:"base"`
	Panel         []ForecastEntry `json:"panel"`
	PanelPTarget  float64         `json:"panel_p_target"`
	PanelEVPct    float64         `json:"panel_ev_pct"` // EV on the panel's own pooled numbers, after costs
	Consensus     OutcomeProbs    `json:"consensus"`
	Raw           *OutcomeProbs   `json:"raw_consensus,omitempty"` // the pooled forecast before recalibration
	BaseWeight    float64         `json:"base_weight"`
	Dispersion    float64         `json:"dispersion"`
	Checks        []Check         `json:"checks"`
	ConfirmScore  float64         `json:"confirm_score"`
	ConfirmPassed int             `json:"confirm_passed"`
	ConfirmTotal  int             `json:"confirm_total"`
	SizeMultiple  float64         `json:"size_multiple"`
	Held          bool            `json:"held"`
	Recommend     string          `json:"recommendation"` // buy, watch, avoid, hold, exit
	Selected      bool            `json:"selected"`
	Summary       string          `json:"summary"`
	Resolved      bool            `json:"resolved"`
	Outcome       string          `json:"outcome,omitempty"` // target, stop, timeout
	OutcomeRetPct float64         `json:"outcome_return_pct"`
	ResolvedAt    *time.Time      `json:"resolved_at,omitempty"`
}

// Check is the result of one deterministic risk or compliance rule.
type Check struct {
	Agent  string `json:"agent"`
	Name   string `json:"name"`
	Result string `json:"result"` // pass, fail, adjusted
	Detail string `json:"detail"`
}

// Approval is one approver's ruling on a proposal.
type Approval struct {
	Step      int       `json:"step"`
	Role      string    `json:"role"`
	AgentID   string    `json:"agent_id"`
	Model     string    `json:"model"`
	Decision  string    `json:"decision"` // approve, modify, reject, pass, fail
	SizeINR   float64   `json:"size_inr"`
	Comment   string    `json:"comment"`
	TS        time.Time `json:"ts"`
	LLMCallID int64     `json:"llm_call_id"`
}

// Proposal is a money decision moving through risk, compliance and approvals.
type Proposal struct {
	ID                int64         `json:"id"`
	CycleID           int64         `json:"cycle_id"`
	CreatedAt         time.Time     `json:"created_at"`
	Coin              string        `json:"coin"`
	Action            string        `json:"action"` // BUY, SELL
	Origin            string        `json:"origin"` // pm (discretionary) or systematic
	SizeINR           float64       `json:"size_inr"`
	SellFraction      float64       `json:"sell_fraction"`
	EntryUSDT         float64       `json:"entry_usdt"`
	StopUSDT          float64       `json:"stop_usdt"`
	TargetUSDT        float64       `json:"target_usdt"`
	WinProb           float64       `json:"win_probability"`
	Horizon           string        `json:"time_horizon"`
	Rationale         string        `json:"rationale"`
	ForecastID        int64         `json:"forecast_id"`
	RewardRisk        float64       `json:"reward_risk"`
	EVPct             float64       `json:"ev_pct"`
	BreakEvenProb     float64       `json:"break_even_prob"`      // three-outcome, after fees
	BreakEvenStopOnly float64       `json:"break_even_stop_only"` // if every non-target ending were a stop
	RiskINR           float64       `json:"risk_inr"`
	Research          *ResearchCase `json:"research,omitempty"`
	Math              *MathSheet    `json:"math,omitempty"`
	Consensus         *OutcomeProbs `json:"consensus,omitempty"` // forecast consensus at these levels
	Sizing            *SizingRef    `json:"sizing,omitempty"`
	Learn             *LearnScore   `json:"learning,omitempty"`    // outcome learner's score at decision time
	Positioning       *Positioning  `json:"positioning,omitempty"` // derivatives positioning at decision time
	Hold              *HoldValue    `json:"hold_value,omitempty"`  // SELL: the holding valued as it stands
	Risk              *RiskImpact   `json:"risk_impact,omitempty"`
	Checks            []Check       `json:"checks"`
	RiskNotes         []string      `json:"risk_notes"`
	Approvals         []Approval    `json:"approvals"`
	CurrentINR        float64       `json:"current_size_inr"`
	FinalINR          float64       `json:"final_size_inr"`
	Status            string        `json:"status"` // proposed, rejected, approved, executed, failed
	StatusReason      string        `json:"status_reason"`
	OrderID           int64         `json:"order_id"`
}

// Order is an executed (or attempted) paper transaction.
type Order struct {
	ID             int64     `json:"id"`
	ProposalID     int64     `json:"proposal_id"`
	CycleID        int64     `json:"cycle_id"`
	TS             time.Time `json:"ts"`
	Coin           string    `json:"coin"`
	Side           string    `json:"side"`           // BUY, SELL; SHORT, COVER for the Trend Desk's futures shorts
	Source         string    `json:"source"`         // committee, stop_loss, take_profit, trend_desk, trend_exit, trail_stop
	Book           string    `json:"book,omitempty"` // "desk" for the Trend Desk's book, empty for the main book
	Style          string    `json:"style"`
	RequestedINR   float64   `json:"requested_inr"`
	RequestedQty   float64   `json:"requested_qty"`
	MaxSlippageBps float64   `json:"max_slippage_bps"`
	Status         string    `json:"status"` // filled, partial, rejected
	FilledQty      float64   `json:"filled_qty"`
	AvgPriceUSDT   float64   `json:"avg_price_usdt"`
	AvgPriceINR    float64   `json:"avg_price_inr"`
	ArrivalUSDT    float64   `json:"arrival_mid_usdt"`
	SlippageBps    float64   `json:"slippage_bps"`
	NotionalINR    float64   `json:"notional_inr"`
	FeeINR         float64   `json:"fee_inr"`
	USDTINR        float64   `json:"usdt_inr"`
	Levels         int       `json:"levels"`
	RealizedINR    float64   `json:"realized_inr"`
	CashAfter      float64   `json:"cash_after"`
	Reason         string    `json:"reason"`
	Note           string    `json:"note"`
	Settled        bool      `json:"settled"`
	DecisionUSDT   float64   `json:"decision_price_usdt"`
	DelayCostINR   float64   `json:"delay_cost_inr"`
	SlipCostINR    float64   `json:"slippage_cost_inr"`
	ImplShortfall  float64   `json:"implementation_shortfall_inr"`
	Confirmed      bool      `json:"confirmed"`
	ConfirmNote    string    `json:"confirm_note,omitempty"`
	SettleINR      float64   `json:"settle_inr,omitempty"` // cash a COVER returned (collateral ± P&L − fee)
}

// Trade is a realised (closed or partially closed) round trip.
type Trade struct {
	ID           int64     `json:"id"`
	OrderID      int64     `json:"order_id"`
	Coin         string    `json:"coin"`
	OpenedAt     time.Time `json:"opened_at"`
	ClosedAt     time.Time `json:"closed_at"`
	Qty          float64   `json:"qty"`
	EntryINR     float64   `json:"entry_price_inr"`
	ExitINR      float64   `json:"exit_price_inr"`
	CostBasisINR float64   `json:"cost_basis_inr"`
	ProceedsINR  float64   `json:"proceeds_inr"`
	PnLINR       float64   `json:"pnl_inr"`
	PnLPct       float64   `json:"pnl_pct"`
	ExitReason   string    `json:"exit_reason"`
	ProposalID   int64     `json:"entry_proposal_id"`
	Reviewed     bool      `json:"reviewed"`
	Book         string    `json:"book,omitempty"` // "desk" for the Trend Desk
	Side         string    `json:"side,omitempty"` // "short" for a futures short
	// P&L attribution: PnL = MarketPnL − ExecutionCost − Fees + Funding (exactly).
	MarketPnLINR float64 `json:"market_pnl_inr"`
	ExecCostINR  float64 `json:"execution_cost_inr"`
	FeesINR      float64 `json:"fees_inr"`
	FundingINR   float64 `json:"funding_inr,omitempty"` // perpetual funding received (+) or paid (−) by a short
	// Forecasts made at entry, kept for calibration.
	PMWinProb   float64 `json:"pm_win_prob"`
	MechWinProb float64 `json:"mech_win_prob"`
	TargetHit   bool    `json:"target_hit"`
}

// Position is a currently held coin.
type Position struct {
	Coin          string    `json:"coin"`
	Qty           float64   `json:"qty"`
	CostBasisINR  float64   `json:"cost_basis_inr"`
	AvgEntryUSDT  float64   `json:"avg_entry_usdt"`
	AvgEntryINR   float64   `json:"avg_entry_inr"`
	StopUSDT      float64   `json:"stop_usdt"`
	TargetUSDT    float64   `json:"target_usdt"`
	OpenedAt      time.Time `json:"opened_at"`
	TimeStopAt    time.Time `json:"time_stop_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	ProposalID    int64     `json:"proposal_id"`
	ArrivalINR    float64   `json:"arrival_value_inr"`
	SlipINR       float64   `json:"entry_slippage_inr"`
	EntryFeesINR  float64   `json:"entry_fees_inr"`
	PMWinProb     float64   `json:"pm_win_prob"`
	MechWinProb   float64   `json:"mech_win_prob"`
	LastUSDT      float64   `json:"last_usdt"`
	LastINR       float64   `json:"last_inr"`
	ValueINR      float64   `json:"value_inr"`
	UnrealizedINR float64   `json:"unrealized_inr"`
	UnrealizedPct float64   `json:"unrealized_pct"`
	// Trend Desk positions only.
	Book         string    `json:"book,omitempty"`         // "desk"
	Side         string    `json:"side,omitempty"`         // "short" for a futures short, empty for a long
	ExtremeUSDT  float64   `json:"extreme_usdt,omitempty"` // highest close since entry (long) or lowest (short), for the trailing stop
	InitStopUSDT float64   `json:"initial_stop_usdt,omitempty"`
	FundingINR   float64   `json:"funding_inr,omitempty"` // funding received (+) or paid (−) while open
	FundingAt    time.Time `json:"funding_at,omitempty"`  // the last funding settlement booked
	EntryReason  string    `json:"entry_reason,omitempty"`
	Strategy     string    `json:"strategy,omitempty"` // desk sleeve: "trend" or "btc_regime"
}

// EquityPoint is one mark-to-market snapshot of the book.
type EquityPoint struct {
	TS         time.Time `json:"ts"`
	Equity     float64   `json:"equity"`
	Cash       float64   `json:"cash"`
	Invested   float64   `json:"invested"`
	Realized   float64   `json:"realized"`
	Unrealized float64   `json:"unrealized"`
}

// Tick is the book marked to market at one monitor pass (every
// MONITOR_INTERVAL): what the dashboard's live P&L chart streams.
type Tick struct {
	TS         time.Time  `json:"ts"`
	Equity     float64    `json:"equity"`
	PnL        float64    `json:"pnl"`     // equity − starting capital
	DayPnL     float64    `json:"day_pnl"` // equity − equity at the start of the IST day
	Realized   float64    `json:"realized"`
	Unrealized float64    `json:"unrealized"`
	Marks      []TickMark `json:"marks"`
}

// TickMark is one open position at a tick.
type TickMark struct {
	Coin   string  `json:"coin"`
	Book   string  `json:"book"` // committee or desk
	Side   string  `json:"side"` // long or short
	Price  float64 `json:"price"`
	PnL    float64 `json:"pnl"` // unrealised, INR
	PnLPct float64 `json:"pnl_pct"`
}

// Finding is one internal-audit observation.
type Finding struct {
	Severity       string `json:"severity"`
	Area           string `json:"area"`
	Finding        string `json:"finding"`
	Recommendation string `json:"recommendation"`
}

// Report is a periodic document written by an agent.
type Report struct {
	ID        int64     `json:"id"`
	TS        time.Time `json:"ts"`
	CycleID   int64     `json:"cycle_id"`
	AgentID   string    `json:"agent_id"`
	Kind      string    `json:"kind"` // performance, audit, ceo, investor, board
	Title     string    `json:"title"`
	Headline  string    `json:"headline"`
	Body      string    `json:"body"`
	Bullets   []string  `json:"bullets"`
	Rating    string    `json:"rating,omitempty"`
	Findings  []Finding `json:"findings,omitempty"`
	Ref       string    `json:"ref,omitempty"`
	LLMCallID int64     `json:"llm_call_id"`
}

// Memo is a message between agents: an upward memo to a manager, a
// firm-wide bulletin, a leadership directive, an alert or a lesson learned.
type Memo struct {
	ID      int64     `json:"id"`
	TS      time.Time `json:"ts"`
	CycleID int64     `json:"cycle_id"`
	From    string    `json:"from"`
	To      string    `json:"to"`   // agent id, or "all"
	Kind    string    `json:"kind"` // memo, bulletin, directive, alert, lesson
	Subject string    `json:"subject"`
	Body    string    `json:"body"`
	Coin    string    `json:"coin,omitempty"`
	Ref     string    `json:"ref,omitempty"` // evidence path or record reference
}

// Task is work assigned by a superior to someone below them in the
// reporting line, such as a follow-up question from a manager.
type Task struct {
	ID          int64      `json:"id"`
	CycleID     int64      `json:"cycle_id"`
	CreatedAt   time.Time  `json:"created_at"`
	From        string     `json:"from"`
	To          string     `json:"to"`
	Origin      string     `json:"origin"` // follow_up
	Instruction string     `json:"instruction"`
	Context     string     `json:"context"`
	Coin        string     `json:"coin,omitempty"`
	Status      string     `json:"status"` // queued, running, done, failed, denied
	Answer      string     `json:"answer"`
	Evidence    []string   `json:"evidence"`
	Confidence  int        `json:"confidence"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	LLMCallID   int64      `json:"llm_call_id"`
	Error       string     `json:"error,omitempty"`
}

// MathSheet is the math engine's mechanical view of one trade setup.
type MathSheet struct {
	Coin            string  `json:"coin"`
	Basis           string  `json:"basis"` // atr_template or proposal
	ProposalID      int64   `json:"proposal_id,omitempty"`
	EntryUSDT       float64 `json:"entry_usdt"`
	StopUSDT        float64 `json:"stop_usdt"`
	TargetUSDT      float64 `json:"target_usdt"`
	StopPct         float64 `json:"stop_pct"`
	TargetPct       float64 `json:"target_pct"`
	RewardRisk      float64 `json:"reward_risk"`
	BreakEvenProb   float64 `json:"break_even_stop_only"` // stop-only, after costs
	CostPct         float64 `json:"round_trip_cost_pct"`  // fees on both legs + quoted spread
	ATRPct          float64 `json:"atr_pct_1h"`
	StopATR         float64 `json:"stop_in_atr"`
	TargetATR       float64 `json:"target_in_atr"`
	HourlyVolPct    float64 `json:"hourly_vol_pct"`
	DailyVolPct     float64 `json:"daily_vol_pct"`
	DriftPctPerDay  float64 `json:"drift_pct_per_day"`
	HorizonHours    int     `json:"horizon_hours"`
	Paths           int     `json:"mc_paths"`
	MCProbTarget    float64 `json:"mc_prob_target_first"`
	MCProbStop      float64 `json:"mc_prob_stop_first"`
	MCProbNeither   float64 `json:"mc_prob_neither"`
	MCProbDriftless float64 `json:"mc_prob_target_first_driftless"`
	DriftShrink     float64 `json:"drift_shrink"`
	MCExpReturnPct  float64 `json:"mc_expected_return_pct"`
	EmpProbTarget   float64 `json:"hist_prob_target_first"`
	EmpProbStop     float64 `json:"hist_prob_stop_first"`
	EmpSamples      int     `json:"hist_samples"`
	EVPctMC         float64 `json:"ev_pct_mc"`
	EVPctHist       float64 `json:"ev_pct_hist"`
	Kelly           float64 `json:"kelly_fraction"`
	HalfKelly       float64 `json:"half_kelly"`
	TradeSDPct      float64 `json:"trade_return_sd_pct"` // σ of the simulated per-trade return
	VaR95Pct        float64 `json:"var95_1d_pct"`
	ES95Pct         float64 `json:"es95_1d_pct"`
	ZScoreEMA50     float64 `json:"zscore_vs_ema50"`
	Autocorr1       float64 `json:"autocorr_lag1"`
	HistoryHours    int     `json:"history_hours"`

	// Research target plausibility.
	ResearchTarget     float64 `json:"research_target_usdt,omitempty"`
	TargetUpsidePct    float64 `json:"target_upside_pct,omitempty"`
	TargetSigma        float64 `json:"target_in_sigmas,omitempty"`
	TargetHorizonHours int     `json:"target_horizon_hours,omitempty"`
	MCProbReachTarget  float64 `json:"mc_prob_reach_research_target,omitempty"`
	HistProbReachTgt   float64 `json:"hist_prob_reach_research_target,omitempty"`

	// Similar-setup back-test: how did past hours that looked like now perform?
	SetupMatch       string  `json:"setup_match"`
	SetupSamples     int     `json:"setup_samples"`
	SetupTargetFirst float64 `json:"setup_prob_target_first"`
	SetupStopFirst   float64 `json:"setup_prob_stop_first"`
	SetupEVPct       float64 `json:"setup_ev_pct"`
	SetupIndependent int     `json:"setup_independent_samples"` // matches whose windows do not overlap
	SetupSDPct       float64 `json:"setup_trade_sd_pct"`
	SetupFwd24Mean   float64 `json:"setup_fwd24_mean_pct"`
	SetupFwd24Up     float64 `json:"setup_fwd24_positive"`
	BaseFwd24Mean    float64 `json:"baseline_fwd24_mean_pct"`
	BaseTargetFirst  float64 `json:"baseline_prob_target_first"`
	SetupEdgePct     float64 `json:"setup_edge_vs_baseline_pct"`
	// Geometry optimisation: the stop/target pair with the best expected value.
	Optimized        bool       `json:"optimized"`
	GridTested       int        `json:"grid_tested"`
	Grid             []GridCell `json:"grid_top,omitempty"`
	OpportunityScore float64    `json:"opportunity_score"` // blended EV after fees, % per trade

	Mechanical       string `json:"mechanical_signal"` // favorable, marginal, unfavorable
	MechanicalReason string `json:"mechanical_reason"`

	Quant *QuantMetrics `json:"quant,omitempty"` // the quant desk's deterministic analytics
}

// QuantMetrics are the quant desk's deterministic measures of one coin,
// computed from its hourly candles (and BTC's) every cycle.
type QuantMetrics struct {
	HoursUsed       int     `json:"hours_used"`
	HourlyVolPct    float64 `json:"rs_vol_hourly_pct"` // Rogers–Satchell, last 30 days
	DailyVolPct     float64 `json:"rs_vol_daily_pct"`
	EWMAVolDailyPct float64 `json:"ewma_vol_daily_pct"` // forecast, half-life ≈ one day
	VolRegime       float64 `json:"vol_regime"`         // EWMA forecast ÷ 30-day level
	VR6             float64 `json:"variance_ratio_6h"`
	VR6Z            float64 `json:"variance_ratio_6h_z"`
	VR24            float64 `json:"variance_ratio_24h"`
	VR24Z           float64 `json:"variance_ratio_24h_z"`
	Mom1d           float64 `json:"momentum_1d_z"` // log return ÷ (σ·√h)
	Mom3d           float64 `json:"momentum_3d_z"`
	Mom7d           float64 `json:"momentum_7d_z"`
	Mom14d          float64 `json:"momentum_14d_z"`
	MomScore        float64 `json:"momentum_score"` // −1 … 1 across the four horizons
	Amihud          float64 `json:"amihud_pct_per_musd"`
	Liquidity       string  `json:"liquidity_tier"`
	Max30dPct       float64 `json:"max_daily_return_30d_pct"`
	BetaBTC         float64 `json:"beta_btc_7d"`
	DownBetaBTC     float64 `json:"downside_beta_btc_7d"`
	CorrBTC         float64 `json:"corr_btc_7d"`
	Skew            float64 `json:"skew_7d"`
	ExKurt          float64 `json:"excess_kurtosis_7d"`
	StopSigma       float64 `json:"stop_in_daily_sigmas"`
	NoiseStopProb   float64 `json:"noise_touches_stop_within_a_day_prob"` // driftless: context only (house rule 1)
	EdgeT           float64 `json:"edge_t_stat"`
	ProbEdge        float64 `json:"prob_edge_positive"`
	EstimatorSpread float64 `json:"ev_estimator_spread_pp"`
}

// Summary returns the call without its (large) prompt and response bodies.
func (c *LLMCall) Summary() LLMCall {
	s := *c
	s.SystemPrompt, s.Prompt, s.Response = "", "", ""
	return s
}

// ResearchCase is the research desk's case for a trade: a price target and
// the evidence behind it.
type ResearchCase struct {
	Thesis         string             `json:"thesis"`
	TargetUSDT     float64            `json:"target_usdt"`
	TargetINR      float64            `json:"target_inr"`
	UpsidePct      float64            `json:"upside_pct"`
	HorizonHours   int                `json:"horizon_hours"`
	Evidence       []string           `json:"evidence"`
	Invalidation   string             `json:"invalidation"`
	Conviction     int                `json:"conviction"`
	AnalystTargets map[string]float64 `json:"analyst_targets,omitempty"`
}

// SizingRef is the deterministic position-sizing calculator:
// quantity = risk budget ÷ planned loss per unit, cross-checked against
// half-Kelly, a volatility target and the position cap.
type SizingRef struct {
	EquityINR      float64 `json:"equity_inr"`
	RiskBudgetINR  float64 `json:"risk_budget_inr"`
	LossPerUnitINR float64 `json:"loss_per_unit_inr"`
	QtyByRisk      float64 `json:"qty_by_risk"`
	SizeByRiskINR  float64 `json:"size_by_risk_inr"`
	HalfKellyINR   float64 `json:"size_half_kelly_inr"`
	VolTargetINR   float64 `json:"size_vol_target_inr"`
	PositionCapINR float64 `json:"position_cap_inr"`
	VaRCapINR      float64 `json:"var_cap_inr"`
	RecommendedINR float64 `json:"recommended_inr"`
	Binding        string  `json:"binding_constraint"`
	ProposedINR    float64 `json:"proposed_inr,omitempty"`
	// Recovery decider: RecommendedINR = BaseINR × RecoveryScale × LearnedMultiple,
	// never above the risk budget or the position cap.
	HeldINR         float64 `json:"held_inr,omitempty"` // an add: every size above is room left after this holding
	BaseINR         float64 `json:"base_inr,omitempty"`
	RecoveryScale   float64 `json:"recovery_scale,omitempty"`
	LearnedMultiple float64 `json:"learned_multiple,omitempty"`
	DeciderFactor   float64 `json:"decider_factor,omitempty"`
	DeciderNote     string  `json:"decider_note,omitempty"`
}

// Positioning is the futures market's positioning in one coin (Binance
// USDⓈ-M perpetuals): what leveraged traders pay and hold.
type Positioning struct {
	Coin             string    `json:"coin"`
	Symbol           string    `json:"futures_symbol"`
	FundingPct       float64   `json:"funding_rate_pct_8h"`    // last settled funding, % per 8h
	Funding24hPct    float64   `json:"funding_avg_24h_pct_8h"` // mean of the last three settlements
	FundingAnnualPct float64   `json:"funding_annualised_pct"`
	PremiumPct       float64   `json:"perp_premium_pct"` // mark vs index price
	OIUSDT           float64   `json:"open_interest_usdt"`
	OIChange24hPct   float64   `json:"open_interest_change_24h_pct"`
	LongShortRatio   float64   `json:"long_short_account_ratio"`
	TakerBuySell1h   float64   `json:"taker_buy_sell_1h"`
	TakerBuySell24h  float64   `json:"taker_buy_sell_24h"`
	Flags            []string  `json:"flags"`
	At               time.Time `json:"at"`
}

// HoldValue is a holding valued as it stands: the remaining trade from the
// current price to the position's own stop and target over the hours left to
// its time stop, with the forecast panel's view carried onto those levels.
type HoldValue struct {
	Coin           string    `json:"coin"`
	PriceUSDT      float64   `json:"price_usdt"`
	StopUSDT       float64   `json:"stop_usdt"`
	TargetUSDT     float64   `json:"target_usdt"`
	ToStopPct      float64   `json:"to_stop_pct"`
	ToTargetPct    float64   `json:"to_target_pct"`
	HoursLeft      int       `json:"hours_left"`
	PTarget        float64   `json:"p_target"`
	PStop          float64   `json:"p_stop"`
	PTimeExit      float64   `json:"p_time_exit"`
	TimeExitRetPct float64   `json:"time_exit_return_pct"`
	GrossEVPct     float64   `json:"expected_return_before_costs_pct"`
	ExitCostPct    float64   `json:"exit_cost_pct"`
	NetEVPct       float64   `json:"expected_return_after_exit_cost_pct"`
	PanelTilt      bool      `json:"includes_panel_view"`
	Verdict        string    `json:"verdict"`
	At             time.Time `json:"at"`
}

// LearnScore is the outcome learner's view of one buy: how much better or
// worse than the house model's expectation similar past trades realised, in
// multiples of the planned risk (R), and the size multiple that follows.
type LearnScore struct {
	Features   []float64 `json:"features"`
	ExpectedR  float64   `json:"house_expected_r"`   // house EV ÷ stop distance
	ResidualR  float64   `json:"learned_residual_r"` // learned correction to ExpectedR
	SDR        float64   `json:"sd_r"`               // uncertainty of the correction
	Confidence float64   `json:"confidence"`         // 0-1 signal-to-noise of the correction
	Multiple   float64   `json:"size_multiple"`
	Trades     int       `json:"trades_learned"`
	Drivers    []string  `json:"drivers"`
}

// RiskImpact is the quantitative risk engine's view of a proposal: what it
// can lose on its own and what it does to the rest of the portfolio.
type RiskImpact struct {
	SizeINR          float64 `json:"size_inr"`
	LossAtStopINR    float64 `json:"loss_at_stop_inr"`
	LossAtStopPct    float64 `json:"loss_at_stop_pct_equity"`
	GapLossINR       float64 `json:"gap_loss_inr"`
	PositionVaR95INR float64 `json:"position_var95_1d_inr"`
	PositionES95INR  float64 `json:"position_es95_1d_inr"`
	BookVaRBeforeINR float64 `json:"book_var95_before_inr"`
	BookVaRAfterINR  float64 `json:"book_var95_after_inr"`
	MarginalVaRINR   float64 `json:"marginal_var_inr"`
	BookVaRAfterPct  float64 `json:"book_var95_after_pct_equity"`
	BookESAfterINR   float64 `json:"book_es95_after_inr"`
	CorrWithBook     float64 `json:"corr_with_book"`
	BetaToBTC        float64 `json:"beta_to_btc"`
	StressBTC10INR   float64 `json:"stress_btc_minus10_inr"`
	StressBTC10Pct   float64 `json:"stress_btc_minus10_pct_equity"`
	StressCrash20INR float64 `json:"stress_all_minus20_inr"`
	WeightAfterPct   float64 `json:"weight_after_pct"`
	ExposureAfterPct float64 `json:"exposure_after_pct"`
	Observations     int     `json:"observations"`
}

// GridCell is one stop/target geometry tested by the optimiser.
type GridCell struct {
	StopATR   float64 `json:"stop_atr"`
	RR        float64 `json:"rr"`
	StopPct   float64 `json:"stop_pct"`
	TargetPct float64 `json:"target_pct"`
	HistEV    float64 `json:"hist_ev_pct"`
	SetupEV   float64 `json:"setup_ev_pct"`
	SetupN    int     `json:"setup_n"`
	MCEV      float64 `json:"mc_ev_pct"`
	Score     float64 `json:"score_pct"`
}
