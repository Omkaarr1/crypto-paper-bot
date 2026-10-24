// Package firm is the multi-agent trading firm: its organisation, access
// controls, communications, evidence, trading pipeline and paper book.
package firm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"cryptofirm/internal/config"
	"cryptofirm/internal/events"
	"cryptofirm/internal/llm"
	"cryptofirm/internal/market"
	"cryptofirm/internal/model"
	"cryptofirm/internal/store"
)

type Status struct {
	Paused         bool      `json:"paused"`
	CycleActive    bool      `json:"cycle_active"`
	CycleID        int64     `json:"cycle_id"`
	Stage          string    `json:"stage"`
	StageName      string    `json:"stage_name"`
	NextCycleAt    time.Time `json:"next_cycle_at"`
	LastCycleAt    time.Time `json:"last_cycle_at"`
	CyclesRun      int       `json:"cycles_run"`
	StartedAt      time.Time `json:"started_at"`
	LLMMode        string    `json:"llm_mode"`
	BudgetExceeded bool      `json:"budget_exceeded"`
	ReportsPending bool      `json:"reports_pending"`
	MonitorAt      time.Time `json:"monitor_at"`
	LastError      string    `json:"last_error,omitempty"`
}

type workNote struct {
	TS       time.Time `json:"ts"`
	Agent    string    `json:"agent"`
	Task     string    `json:"task"`
	Summary  string    `json:"summary"`
	Evidence string    `json:"evidence,omitempty"`
}

type Firm struct {
	cfg   config.Config
	store *store.Store
	bus   *events.Bus
	mkt   *market.Client
	// fundingFeed is Binance's funding history (a stub in tests).
	fundingFeed func(ctx context.Context, coin string, since time.Time) ([]market.FundingEvent, bool, error)
	runner      llm.Runner
	org         *Org
	gate        *Gate
	ev          *Evidence
	sem         chan struct{}

	ledgerMu sync.Mutex
	ledger   *Ledger
	ledgerW  *ledgerWriter // nil until Start

	mu          sync.RWMutex
	status      Status
	snap        *market.Snapshot
	lastWork    map[string]workNote
	followUps   []*model.Task
	forceReport bool
	run         *cycleRun
	latencyMin  float64 // EWMA of market-snapshot → execution delay, minutes
	delist      []market.Delisting

	warnMu sync.Mutex
	warnAt map[string]time.Time // warnLimited's last warning per key
	trend  trendCache           // the Trend Desk's hourly history and signals

	runNow  chan string
	reviewQ chan int64
}

var errBudget = errors.New("daily AI budget exhausted")

func New(cfg config.Config, st *store.Store, bus *events.Bus) (*Firm, error) {
	org := newOrg(cfg.ModelDefault, cfg.ModelFinal, cfg.Effort, cfg.Headcount)
	roundTripFeesPct = 2 * cfg.FeeRate * 100
	f := &Firm{
		cfg: cfg, store: st, bus: bus, mkt: market.NewClient(cfg.QuoteAsset), org: org,
		gate: newGate(org), ev: newEvidence(filepath.Join(cfg.DataDir, "evidence"), org),
		sem: make(chan struct{}, max(1, cfg.LLMConcurrency)), lastWork: map[string]workNote{},
		runNow: make(chan string, 1), reviewQ: make(chan int64, 64),
	}
	f.fundingFeed = f.mkt.FundingSince
	switch cfg.LLMMode {
	case "mock":
		f.runner = llm.Mock{}
	default:
		f.runner = &llm.ClaudeCLI{Bin: cfg.ClaudeBin, WorkDir: filepath.Join(cfg.DataDir, "sandbox"), Timeout: cfg.LLMTimeout}
	}
	var l Ledger
	if ok, err := st.GetState("ledger", &l); err != nil {
		return nil, err
	} else if ok {
		if l.Positions == nil {
			l.Positions = map[string]*model.Position{}
		}
		if l.LastStopOut == nil {
			l.LastStopOut = map[string]time.Time{}
		}
		if l.Desk == nil {
			l.Desk = map[string]*model.Position{}
		}
		f.ledger = &l
	} else {
		f.ledger = newLedger(cfg.StartingCapitalINR)
		st.SetState("ledger", f.ledger)
	}
	st.GetState("last_work", &f.lastWork)
	st.GetState("latency_min", &f.latencyMin)
	st.GetState("delistings", &f.delist)
	if f.lastWork == nil {
		f.lastWork = map[string]workNote{}
	}
	st.MarkInterruptedCycles()
	f.status = Status{Paused: !cfg.AutoStart, StartedAt: time.Now(), LLMMode: cfg.LLMMode, CyclesRun: st.CountCycles()}
	return f, nil
}

func (f *Firm) Config() config.Config { return f.cfg }
func (f *Firm) Org() *Org             { return f.org }
func (f *Firm) Gate() *Gate           { return f.gate }
func (f *Firm) Evidence() *Evidence   { return f.ev }

// Start launches the scheduler, the position monitor and the post-trade
// review worker. It returns immediately.
func (f *Firm) Start(ctx context.Context) {
	os.MkdirAll(filepath.Join(f.cfg.DataDir, "sandbox"), 0o755)
	f.startLedgerWriter(ctx)
	f.log("info", "system", "ceo", 0, fmt.Sprintf("%s opened for business with %d agents in %d departments (AI mode: %s, model: %s, effort: %s)",
		f.cfg.FirmName, len(f.org.Agents), len(f.org.Departments), f.cfg.LLMMode, f.cfg.ModelDefault, f.cfg.Effort), nil)
	f.memo(0, "ceo", "all", "bulletin", "Firm online", fmt.Sprintf("%s is online. Book equity ₹%.0f. Cycles every %s.", f.cfg.FirmName, f.book().Equity(), f.cfg.CycleInterval), "", "")
	f.restoreFollowUps()
	go f.scheduler(ctx)
	go f.monitor(ctx)
	go f.reviewWorker(ctx)
	f.queueUnreviewedTrades()
}

func (f *Firm) scheduler(ctx context.Context) {
	f.mu.Lock()
	f.status.NextCycleAt = time.Now().Add(5 * time.Second)
	f.mu.Unlock()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case trigger := <-f.runNow:
			f.startCycle(ctx, trigger)
		case <-tick.C:
			f.mu.RLock()
			due := !f.status.Paused && !f.status.CycleActive && time.Now().After(f.status.NextCycleAt)
			f.mu.RUnlock()
			if due {
				f.startCycle(ctx, "schedule")
			}
		}
	}
}

func (f *Firm) startCycle(ctx context.Context, trigger string) {
	f.mu.Lock()
	if f.status.CycleActive {
		f.mu.Unlock()
		return
	}
	f.status.CycleActive = true
	f.mu.Unlock()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				f.log("error", "system", "cto", 0, fmt.Sprintf("cycle crashed: %v", r), nil)
			}
			f.mu.Lock()
			f.status.CycleActive = false
			f.status.Stage, f.status.StageName = "", ""
			f.status.LastCycleAt = time.Now()
			f.status.NextCycleAt = time.Now().Add(f.cfg.CycleInterval)
			f.status.CyclesRun = f.store.CountCycles()
			f.run = nil
			f.mu.Unlock()
			f.publishStatus()
		}()
		f.runCycle(ctx, trigger)
	}()
}

// ---------- controls ----------

func (f *Firm) RunNow() bool {
	select {
	case f.runNow <- "manual":
		return true
	default:
		return false
	}
}

func (f *Firm) SetPaused(p bool) {
	f.mu.Lock()
	f.status.Paused = p
	if !p && time.Until(f.status.NextCycleAt) > f.cfg.CycleInterval {
		f.status.NextCycleAt = time.Now().Add(5 * time.Second)
	}
	f.mu.Unlock()
	state := "resumed"
	if p {
		state = "paused"
	}
	f.log("warn", "system", "ceo", 0, "Trading schedule "+state+" by the owner", nil)
	f.publishStatus()
}

// RequestReports makes the next cycle include the reporting stage.
func (f *Firm) RequestReports() {
	f.mu.Lock()
	f.forceReport = true
	f.status.ReportsPending = true
	f.mu.Unlock()
	f.publishStatus()
}

func (f *Firm) Status() Status {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.status
}

func (f *Firm) publishStatus() { f.bus.Publish("status", f.Status()) }

func (f *Firm) Snapshot() *market.Snapshot {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.snap
}

// ---------- logging, memos and agent state ----------

func (f *Firm) deptOf(agent string) string {
	if a := f.org.Get(agent); a != nil {
		return a.Dept
	}
	return ""
}

func (f *Firm) log(level, kind, agent string, cycle int64, msg string, data any) {
	e := &model.Event{TS: time.Now(), Level: level, Kind: kind, Dept: f.deptOf(agent), AgentID: agent, CycleID: cycle, Message: msg}
	if data != nil {
		if b, err := json.Marshal(data); err == nil {
			e.Data = b
		}
	}
	if err := f.store.AddEvent(e); err != nil {
		fmt.Fprintln(os.Stderr, "event:", err)
	}
	f.bus.Publish("event", e)
}

// warnLimited logs a warning at most once every 10 minutes per key, so a
// failing write or feed is reported without flooding the log.
func (f *Firm) warnLimited(key, kind, agent, msg string) {
	f.warnMu.Lock()
	if f.warnAt == nil {
		f.warnAt = map[string]time.Time{}
	}
	if time.Since(f.warnAt[key]) < 10*time.Minute {
		f.warnMu.Unlock()
		return
	}
	f.warnAt[key] = time.Now()
	f.warnMu.Unlock()
	fmt.Fprintln(os.Stderr, "warn:", msg)
	f.log("warn", kind, agent, 0, msg, nil)
}

// storeErr reports a failed write to the store.
func (f *Firm) storeErr(what string, err error) {
	if err != nil {
		f.warnLimited("store:"+what, "system", "ceo", fmt.Sprintf("Could not save %s: %v", what, err))
	}
}

// memo records a message. Upward memos and task results may only travel
// along the reporting line; bulletins, directives, alerts and lessons go to
// everyone.
func (f *Firm) memo(cycle int64, from, to, kind, subject, body, coin, ref string) *model.Memo {
	if to != "all" && to != "" && from != "" && kind != "note" {
		if f.org.Manager(from) != to && f.org.Manager(to) != from && !f.org.IsAbove(from, to) && !f.org.IsAbove(to, from) {
			f.log("warn", "access", from, cycle, fmt.Sprintf("Memo from %s to %s blocked: not on the same reporting line", from, to), nil)
			return nil
		}
	}
	m := &model.Memo{TS: time.Now(), CycleID: cycle, From: from, To: to, Kind: kind, Subject: subject, Body: body, Coin: coin, Ref: ref}
	if err := f.store.CreateMemo(m); err != nil {
		return nil
	}
	f.bus.Publish("memo", m)
	return m
}

func (f *Firm) bulletin(cycle int64, from, subject, body string) {
	f.memo(cycle, from, "all", "bulletin", subject, body, "", "")
}

func (f *Firm) setState(agent, state, task string) {
	f.org.SetState(agent, state, task)
	f.bus.Publish("agent", map[string]any{"id": agent, "state": f.org.State(agent)})
}

func (f *Firm) noteWork(agent, task, summary, evidence string) {
	f.mu.Lock()
	f.lastWork[agent] = workNote{TS: time.Now(), Agent: agent, Task: task, Summary: truncate(summary, 600), Evidence: evidence}
	snapshot := make(map[string]workNote, len(f.lastWork))
	for k, v := range f.lastWork {
		snapshot[k] = v
	}
	f.mu.Unlock()
	f.store.SetState("last_work", snapshot)
}

// sysWork runs a deterministic (system) agent's task with full status,
// evidence and memo handling, mirroring what callAgent does for LLM agents.
func (f *Firm) sysWork(agent string, cycle int64, task string, fn func() (summary, evidence string, err error)) error {
	f.setState(agent, "working", task)
	start := time.Now()
	summary, evidence, err := fn()
	if d := time.Since(start); d < 350*time.Millisecond {
		time.Sleep(350*time.Millisecond - d) // keep the activity visible on the dashboard
	}
	if r := f.currentRun(); r != nil && r.c.ID == cycle {
		r.touch("", agent)
	}
	ref := ""
	if evidence != "" {
		a := f.org.Get(agent)
		ref = f.ev.Write(agent, cycle, task, fmt.Sprintf("# %s — %s\n\n- Agent: `%s` (%s, system agent)\n- Cycle: %d\n- Time: %s\n\n%s\n",
			a.Name, task, agent, a.Title, cycle, time.Now().Format(time.RFC1123), evidence))
	}
	if err != nil {
		f.setState(agent, "error", err.Error())
		f.log("error", "system", agent, cycle, task+" failed: "+err.Error(), nil)
		return err
	}
	f.noteWork(agent, task, summary, ref)
	if mgr := f.org.Manager(agent); mgr != "" && summary != "" {
		f.memo(cycle, agent, mgr, "memo", task, summary, "", ref)
	}
	f.log("info", "system", agent, cycle, task+": "+summary, nil)
	f.setState(agent, "idle", "")
	return nil
}

func (f *Firm) currentRun() *cycleRun {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.run
}

func (f *Firm) budgetOK() bool {
	if f.cfg.LLMMode == "mock" || f.cfg.DailyBudgetUSD <= 0 {
		return true
	}
	now := time.Now().In(ist)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, ist)
	u, err := f.store.UsageSince(day)
	ok := err != nil || u.CostUSD < f.cfg.DailyBudgetUSD
	f.mu.Lock()
	changed := f.status.BudgetExceeded == ok
	f.status.BudgetExceeded = !ok
	f.mu.Unlock()
	if changed {
		f.publishStatus()
	}
	return ok
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// expectedLatency is how long, in minutes, the firm takes from the market
// snapshot its analysis is based on to sending the order: the measured
// average, never below the configured floor.
func (f *Firm) expectedLatency() float64 {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return math.Max(f.cfg.MinLatencyMin, f.latencyMin)
}

func (f *Firm) recordLatency(minutes float64) {
	f.mu.Lock()
	if f.latencyMin == 0 {
		f.latencyMin = minutes
	} else {
		f.latencyMin = 0.7*f.latencyMin + 0.3*minutes
	}
	v := f.latencyMin
	f.mu.Unlock()
	f.store.SetState("latency_min", v)
}

// minHorizonHours is the shortest trade horizon the firm accepts: setups
// must play out over many multiples of the decision latency.
func (f *Firm) minHorizonHours() int {
	return int(math.Max(4, math.Ceil(8*f.expectedLatency()/60)))
}

// latencyNote reminds decision-makers that their analysis takes time.
func (f *Firm) latencyNote() string {
	return fmt.Sprintf("TIMING: the firm needs about %.0f minutes from this market snapshot to an executed order (analysis, forecasting, approvals). Only pursue setups that play out over at least %d hours, with stops and targets far enough away that the price drift during that delay cannot decide the trade. Anything already played out, or likely to be by execution time, must be rejected; a freshness gate re-checks the live price before every order. The firm's holding period is %d hours: every buy has a pre-approved time stop at that horizon, and all of the math desk's statistics assume it.",
		f.expectedLatency(), f.minHorizonHours(), f.cfg.MCHorizon)
}

// timeStopHours is the holding period after which a buy is exited if
// neither its stop nor its target has traded: the math desk's horizon.
func (f *Firm) timeStopHours(p *model.Proposal) int {
	if !f.cfg.TimeStop || p.Action != "BUY" {
		return 0
	}
	if p.Math != nil && p.Math.HorizonHours > 0 {
		return p.Math.HorizonHours
	}
	return f.cfg.MCHorizon
}
