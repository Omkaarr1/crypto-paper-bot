// Package config loads the firm's settings from the environment, with an
// optional firm.env file for local overrides.
package config

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	FirmName           string  `json:"firm_name"`
	Addr               string  `json:"addr"`
	DataDir            string  `json:"data_dir"`
	StartingCapitalINR float64 `json:"starting_capital_inr"`

	// Records go to Postgres (Neon) when DatabaseURL is set, else to SQLite in
	// DataDir. The URL and the Realtime secret are never served to the dashboard.
	DatabaseURL    string `json:"-"`
	Database       string `json:"database"` // "postgres" or "sqlite"
	RealtimeURL    string `json:"-"`        // Neon Realtime (Live SQL API) URL
	RealtimeSecret string `json:"-"`
	// Dashboard sign-in through Neon Auth, on when AuthBaseURL is set.
	AuthBaseURL   string   `json:"-"` // NEON_AUTH_BASE_URL
	AuthOrigin    string   `json:"-"` // AUTH_ORIGIN: the dashboard origin Neon Auth trusts
	AuthAllowed   []string `json:"-"` // AUTH_ALLOWED_EMAILS
	SessionSecret string   `json:"-"` // SESSION_SECRET: signs session cookies
	Auth          bool     `json:"auth"`

	Universe   []string `json:"universe"`
	QuoteAsset string   `json:"quote_asset"`

	CycleInterval      time.Duration `json:"-"`
	MonitorInterval    time.Duration `json:"-"`
	CycleIntervalText  string        `json:"cycle_interval"`
	MonitorIntervalTxt string        `json:"monitor_interval"`
	CandidatesPerCycle int           `json:"candidates_per_cycle"`
	IdeasPerCycle      int           `json:"ideas_per_cycle"`
	ReportEvery        int           `json:"report_every_cycles"`
	AutoStart          bool          `json:"auto_start"`

	LLMMode        string        `json:"llm_mode"` // claude | mock
	ClaudeBin      string        `json:"claude_bin"`
	ModelDefault   string        `json:"model_default"`
	ModelFinal     string        `json:"model_final_decision"`
	Effort         string        `json:"effort"`
	LLMConcurrency int           `json:"llm_concurrency"`
	LLMTimeout     time.Duration `json:"-"`
	DailyBudgetUSD float64       `json:"daily_budget_usd"`

	MaxPositionPct     float64       `json:"max_position_pct"`
	MaxExposurePct     float64       `json:"max_exposure_pct"`
	MaxRiskPerTradePct float64       `json:"max_risk_per_trade_pct"`
	MinRewardRisk      float64       `json:"min_reward_risk"`
	MaxDrawdownPct     float64       `json:"max_drawdown_pct"`
	DailyLossLimitPct  float64       `json:"daily_loss_limit_pct"`
	MaxOpenPositions   int           `json:"max_open_positions"`
	MinOrderINR        float64       `json:"min_order_inr"`
	MinStopPct         float64       `json:"min_stop_pct"`
	MaxStopPct         float64       `json:"max_stop_pct"`
	FeeRate            float64       `json:"fee_rate"`
	MaxSlippageBps     float64       `json:"max_slippage_bps"`
	MinVolumeUSDT      float64       `json:"min_volume_usdt"`
	RestrictedCoins    []string      `json:"restricted_coins"`
	StopCooldown       time.Duration `json:"-"`
	StopCooldownText   string        `json:"stop_cooldown"`
	MaxTradesPerDay    int           `json:"max_trades_per_day"`

	PositionVolTargetPct float64 `json:"position_vol_target_pct"`
	MaxPortfolioVaRPct   float64 `json:"max_portfolio_var_pct"`
	MaxStressLossPct     float64 `json:"max_stress_loss_pct"`
	HistoryHours         int     `json:"history_hours"`
	DriftShrink          float64 `json:"drift_shrink"`
	TimeStop             bool    `json:"time_stop"`

	SystematicSleeve       bool    `json:"systematic_sleeve"`
	SystematicMinEV        float64 `json:"systematic_min_ev_pct"`
	SystematicSizeFraction float64 `json:"systematic_size_fraction"`
	SystematicMaxPerCycle  int     `json:"systematic_max_per_cycle"`
	// Recalibrate the forecast consensus on its own resolved record (a
	// recency-weighted log-odds shift for p(target) and an offset for the
	// time-exit return).
	ForecastRecalibrate bool `json:"forecast_recalibrate"`

	// Trend Desk: rules-based trend following (internal/strategy), long when
	// BTC is in an uptrend and short (paper perpetual futures) when it is in a
	// downtrend, with a chandelier trailing stop and no profit target.
	TrendDesk   bool `json:"trend_desk"`
	TrendShorts bool `json:"trend_shorts"`
	TrendFilter bool `json:"trend_filter"` // committee buys need the coin above its 30d EMA and a BTC regime that is not risk-off
	// One council (docs/one-council.md): the Event Risk Officer may block a
	// rules-book entry or close a rules position early, only for a cited hard
	// event; every block is scored against the rules.
	NewsVeto          bool    `json:"news_veto"`
	TrendATRMult      float64 `json:"trend_atr_mult"`
	TrendRiskPct      float64 `json:"trend_risk_pct"`
	TrendMaxPositions int     `json:"trend_max_positions"`
	TrendMaxWeightPct float64 `json:"trend_max_weight_pct"`
	// BTC regime sleeve of the Trend Desk (internal/strategy/regime.go): ADX
	// regime switch on BTC (long / perpetual short / cash), sized by
	// volatility targeting within BTCRegimeAllocPct of equity.
	BTCRegime         bool    `json:"btc_regime"`
	BTCRegimeAllocPct float64 `json:"btc_regime_alloc_pct"`

	LLMRetries        int           `json:"llm_retries"`
	LLMRetryBackoff   time.Duration `json:"-"`
	MinTargetProb     float64       `json:"min_target_prob"`
	MaxTimeoutProb    float64       `json:"max_timeout_prob"`
	MaxTargetSigma    float64       `json:"max_target_sigma"`
	VaRBudgetMultiple float64       `json:"var_budget_multiple"`
	ConsensusMinEV    float64       `json:"consensus_min_ev_pct"`
	MinConfirmScore   float64       `json:"min_confirm_score"`
	MaxApproverCutPct float64       `json:"max_approver_cut_pct"`
	SystematicMinConf float64       `json:"systematic_min_confirm"`
	DirectiveTTL      int           `json:"directive_ttl_cycles"`

	// Latency guards: trades must survive the time the firm needs to decide.
	OrderTTL       time.Duration `json:"-"`
	OrderTTLText   string        `json:"order_ttl"`
	LatencySigmas  float64       `json:"latency_sigmas"`
	MaxDriftOfStop float64       `json:"max_drift_of_stop"`
	MinLatencyMin  float64       `json:"min_latency_minutes"`

	// Headcount sets how many agents fill a role, e.g.
	// HEADCOUNT=technical_analyst:3,math_analyst:4,bull_researcher:2
	Headcount    map[string]int `json:"headcount"`
	MCPaths      int            `json:"monte_carlo_paths"`
	MCHorizon    int            `json:"monte_carlo_horizon_hours"`
	MaxFollowUps int            `json:"max_follow_up_tasks_per_cycle"`
}

func Load() Config {
	loadEnvFile("firm.env")
	c := Config{
		FirmName:           str("FIRM_NAME", "Aurora Paper Capital"),
		Addr:               str("ADDR", "127.0.0.1:8080"),
		DataDir:            str("DATA_DIR", "data"),
		DatabaseURL:        str("DATABASE_URL", ""),
		RealtimeURL:        str("NEON_REALTIME_URL", ""),
		RealtimeSecret:     str("NEON_REALTIME_SECRET", ""),
		AuthBaseURL:        str("NEON_AUTH_BASE_URL", ""),
		AuthOrigin:         str("AUTH_ORIGIN", "http://localhost:8080"),
		AuthAllowed:        strings.Split(str("AUTH_ALLOWED_EMAILS", ""), ","),
		SessionSecret:      str("SESSION_SECRET", ""),
		StartingCapitalINR: num("STARTING_CAPITAL_INR", 100000),

		Universe:   list("UNIVERSE", "BTC,ETH,SOL,NEAR,XRP,WLD,BNB,PEPE,SUI,UNI,ARB,DOGE,TRX,AVAX,LTC,AAVE,LINK,INJ,TIA,ADA,HBAR,FET,OP,FIL,DOT,GTC,STRK,ERA,ALT,PHA,ZRO,COMP,PUMP,BMT,ENA,ZEC,QNT,ONDO,TAO,TRUMP,HYPE"),
		QuoteAsset: str("QUOTE_ASSET", "USDT"),

		CycleInterval:      dur("CYCLE_INTERVAL", time.Hour),
		MonitorInterval:    dur("MONITOR_INTERVAL", 15*time.Second),
		CandidatesPerCycle: integer("CANDIDATES_PER_CYCLE", 6),
		IdeasPerCycle:      integer("IDEAS_PER_CYCLE", 3),
		ReportEvery:        integer("REPORT_EVERY_CYCLES", 4),
		AutoStart:          boolean("AUTO_START", true),

		LLMMode:        str("LLM_MODE", "claude"),
		ClaudeBin:      str("CLAUDE_BIN", "claude"),
		ModelDefault:   str("MODEL_DEFAULT", "claude-haiku-5-5"),
		ModelFinal:     str("MODEL_FINAL_DECISION", "claude-haiku-5-5"),
		Effort:         str("AGENT_EFFORT", "high"),
		LLMConcurrency: integer("LLM_CONCURRENCY", 8),
		LLMTimeout:     dur("LLM_TIMEOUT", 4*time.Minute),
		DailyBudgetUSD: num("DAILY_BUDGET_USD", 10),

		MaxPositionPct:     num("MAX_POSITION_PCT", 25),
		MaxExposurePct:     num("MAX_EXPOSURE_PCT", 90),
		MaxRiskPerTradePct: num("MAX_RISK_PER_TRADE_PCT", 2),
		MinRewardRisk:      num("MIN_REWARD_RISK", 1.0),
		MaxDrawdownPct:     num("MAX_DRAWDOWN_PCT", 15),
		DailyLossLimitPct:  num("DAILY_LOSS_LIMIT_PCT", 5),
		MaxOpenPositions:   integer("MAX_OPEN_POSITIONS", 6),
		MinOrderINR:        num("MIN_ORDER_INR", 1000),
		MinStopPct:         num("MIN_STOP_PCT", 0.5),
		MaxStopPct:         num("MAX_STOP_PCT", 15),
		FeeRate:            num("FEE_RATE", 0.001),
		MaxSlippageBps:     num("MAX_SLIPPAGE_BPS", 50),
		MinVolumeUSDT:      num("MIN_VOLUME_USDT", 5_000_000),
		RestrictedCoins:    list("RESTRICTED_COINS", ""),
		StopCooldown:       dur("STOP_COOLDOWN", 2*time.Hour),
		MaxTradesPerDay:    integer("MAX_TRADES_PER_DAY", 20),

		PositionVolTargetPct: num("POSITION_VOL_TARGET_PCT", 1.0),
		MaxPortfolioVaRPct:   num("MAX_PORTFOLIO_VAR_PCT", 8),
		MaxStressLossPct:     num("MAX_STRESS_LOSS_PCT", 15),
		HistoryHours:         integer("HISTORY_HOURS", 1000),
		DriftShrink:          num("DRIFT_SHRINK", 0.35),
		TimeStop:             boolean("TIME_STOP", true),

		SystematicSleeve:       boolean("SYSTEMATIC_SLEEVE", true),
		SystematicMinEV:        num("SYSTEMATIC_MIN_EV_PCT", 0.25),
		SystematicSizeFraction: num("SYSTEMATIC_SIZE_FRACTION", 0.5),
		SystematicMaxPerCycle:  integer("SYSTEMATIC_MAX_PER_CYCLE", 2),
		ForecastRecalibrate:    boolean("FORECAST_RECALIBRATE", true),

		TrendDesk:         boolean("TREND_DESK", true),
		TrendShorts:       boolean("TREND_SHORTS", true),
		TrendFilter:       boolean("TREND_FILTER", true),
		NewsVeto:          boolean("NEWS_VETO", true),
		TrendATRMult:      num("TREND_ATR_MULT", 4),
		TrendRiskPct:      num("TREND_RISK_PCT", 1),
		TrendMaxPositions: integer("TREND_MAX_POSITIONS", 10),
		TrendMaxWeightPct: num("TREND_MAX_WEIGHT_PCT", 20),
		BTCRegime:         boolean("BTC_REGIME", true),
		BTCRegimeAllocPct: num("BTC_REGIME_ALLOC_PCT", 50),

		LLMRetries:        integer("LLM_RETRIES", 3),
		LLMRetryBackoff:   dur("LLM_RETRY_BACKOFF", 2*time.Second),
		MinTargetProb:     num("MIN_TARGET_PROB", 0.20),
		MaxTimeoutProb:    num("MAX_TIMEOUT_PROB", 0.65),
		MaxTargetSigma:    num("MAX_TARGET_SIGMA", 2.5),
		VaRBudgetMultiple: num("VAR_BUDGET_MULTIPLE", 1.5),
		ConsensusMinEV:    num("CONSENSUS_MIN_EV_PCT", 0.10),
		MinConfirmScore:   num("MIN_CONFIRM_SCORE", 0.5),
		MaxApproverCutPct: num("MAX_APPROVER_CUT_PCT", 50),
		SystematicMinConf: num("SYSTEMATIC_MIN_CONFIRM", 0.6),
		DirectiveTTL:      integer("DIRECTIVE_TTL_CYCLES", 4),

		OrderTTL:       dur("ORDER_TTL", 30*time.Minute),
		LatencySigmas:  num("LATENCY_SIGMAS", 3),
		MaxDriftOfStop: num("MAX_DRIFT_OF_STOP", 0.25),
		MinLatencyMin:  num("MIN_LATENCY_MINUTES", 15),

		Headcount:    headcount(str("HEADCOUNT", "")),
		MCPaths:      integer("MC_PATHS", 4000),
		MCHorizon:    integer("MC_HORIZON_HOURS", 48),
		MaxFollowUps: integer("MAX_FOLLOW_UPS", 4),
	}
	c.CycleIntervalText = c.CycleInterval.String()
	c.MonitorIntervalTxt = c.MonitorInterval.String()
	c.StopCooldownText = c.StopCooldown.String()
	c.OrderTTLText = c.OrderTTL.String()
	c.Database = "sqlite"
	if c.DatabaseURL != "" {
		c.Database = "postgres"
	}
	c.Auth = c.AuthBaseURL != ""
	return c
}

// loadEnvFile sets KEY=VALUE pairs from path without overriding variables
// that are already present in the environment.
func loadEnvFile(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if _, exists := os.LookupEnv(k); !exists {
			os.Setenv(k, v)
		}
	}
}

func str(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func num(k string, def float64) float64 {
	if v, err := strconv.ParseFloat(strings.TrimSpace(os.Getenv(k)), 64); err == nil {
		return v
	}
	return def
}

func integer(k string, def int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(k))); err == nil {
		return v
	}
	return def
}

func boolean(k string, def bool) bool {
	if v, err := strconv.ParseBool(strings.TrimSpace(os.Getenv(k))); err == nil {
		return v
	}
	return def
}

func dur(k string, def time.Duration) time.Duration {
	if v, err := time.ParseDuration(strings.TrimSpace(os.Getenv(k))); err == nil && v > 0 {
		return v
	}
	return def
}

func headcount(s string) map[string]int {
	out := map[string]int{}
	for _, part := range strings.Split(s, ",") {
		role, n, ok := strings.Cut(strings.TrimSpace(part), ":")
		if !ok {
			continue
		}
		if v, err := strconv.Atoi(strings.TrimSpace(n)); err == nil && v > 0 && v <= 12 {
			out[strings.TrimSpace(role)] = v
		}
	}
	return out
}

func list(k, def string) []string {
	out := []string{}
	for _, p := range strings.Split(str(k, def), ",") {
		if p = strings.ToUpper(strings.TrimSpace(p)); p != "" {
			out = append(out, p)
		}
	}
	return out
}
