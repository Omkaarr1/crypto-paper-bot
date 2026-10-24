package firm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"cryptofirm/internal/model"
	"cryptofirm/internal/store"
)

type reportOut struct {
	Title       string          `json:"title"`
	Headline    string          `json:"headline"`
	Body        string          `json:"body"`
	Bullets     []string        `json:"bullets"`
	Rating      string          `json:"overall_rating"`
	Findings    []model.Finding `json:"findings"`
	Priorities  []string        `json:"priorities"`
	Resolutions []string        `json:"resolutions"`
}

// runReports produces the periodic governance pack: performance and audit
// reports, the investor update, the CEO letter (whose priorities become
// firm-wide directives) and the Board's review.
func (f *Firm) runReports(ctx context.Context, cycle int64) ([]*model.Report, error) {
	var reports []*model.Report
	var mu sync.Mutex
	var firstErr error
	write := func(agent, kind, instructions string, schema js, extra func(p *Pack), mock func() any) *reportOut {
		var out reportOut
		res, err := f.callAgent(ctx, callSpec{Agent: agent, Stage: "reporting", Task: strings.Title(kind) + " report", CycleID: cycle,
			Focus: f.heldCoins(), Instructions: instructions, Schema: schema, Sections: extra, Mock: mock, AllowTasks: agent == "ceo" || agent == "board"}, &out)
		if err != nil {
			mu.Lock()
			if firstErr == nil {
				firstErr = err
			}
			mu.Unlock()
			return nil
		}
		rp := &model.Report{TS: time.Now(), CycleID: cycle, AgentID: agent, Kind: kind, Title: out.Title, Headline: out.Headline, Body: out.Body,
			Bullets: out.Bullets, Rating: out.Rating, Findings: out.Findings, LLMCallID: res.CallID}
		f.store.CreateReport(rp)
		f.bus.Publish("report", rp)
		f.log("success", "report", agent, cycle, fmt.Sprintf("%s published: %s", rp.Title, rp.Headline), map[string]any{"report_id": rp.ID})
		mu.Lock()
		reports = append(reports, rp)
		mu.Unlock()
		return &out
	}

	firmReports := func() any { return f.reportDigest(6) }
	// Wave 1 in parallel: performance, audit and the investor update.
	parallel([]string{"performance", "audit", "investor"}, func(kind string) {
		if kind == "investor" {
			write("ir_head", "investor", "Write the investor update: performance, risk, positioning and outlook in plain language. Be balanced and never promise returns.",
				reportSchema(nil), func(p *Pack) { p.Add(ScopeFirmReports, "Latest internal reports", firmReports) },
				mockReport("Investor update", "The fund is in its build-out phase with risk tightly controlled."))
			return
		}
		if kind == "performance" {
			write("performance_analyst", "performance",
				"Write the periodic performance report: returns, drawdown, win rate, attribution by coin, costs, and whether results reflect skill or luck. Use the outcome learner (realised versus house-model R) and the Loss Auditor's findings to say what the firm has learned.",
				reportSchema(nil), nil, mockReport("Performance report", "Returns remain modest while the process matures."))
			return
		}
		write("internal_auditor", "audit",
			"Audit the firm's controls since the last audit: did every trade pass the full approval chain, were access controls respected (see denials), were there control exceptions or process breaks? Rate the control environment.",
			reportSchema(js{
				"overall_rating": enum("control environment rating", "satisfactory", "needs_improvement", "unsatisfactory"),
				"findings": arr(objAll(js{
					"severity":       enum("severity", "low", "medium", "high"),
					"area":           str("area audited"),
					"finding":        str("what was found"),
					"recommendation": str("what to fix"),
				}), "audit findings"),
			}),
			func(p *Pack) {
				p.Add(ScopeAuditTrail, "Audit trail digest", func() any { return f.auditTrail(cycle) })
				p.Add(ScopeApprovalChain, "Approval chains since last audit", func() any { return f.recentChains(15) })
				p.Add(ScopeOpsRecords, "Reconciliation", func() any { return f.reconcile() })
			},
			func() any {
				m := mockReport("Internal audit report", "Controls operated as designed with minor observations.")().(map[string]any)
				m["overall_rating"] = "satisfactory"
				m["findings"] = []map[string]string{{"severity": "low", "area": "Approval chain", "finding": "All executed trades carried CIO approval.", "recommendation": "Continue sampling each cycle."}}
				return m
			})
	})
	if errors.Is(firstErr, errBudget) {
		return reports, firstErr
	}
	// Wave 2 in parallel: the CEO letter and the Board review, both reading wave 1.
	parallel([]string{"ceo", "board"}, func(who string) {
		if who == "ceo" {
			if ceo := write("ceo", "ceo", fmt.Sprintf("Write the CEO letter to the firm. Then list 3-5 concrete priorities: they will be broadcast to every agent as standing directives for the next %d cycles, then lapse unless you re-issue them. Each must be something agents can act on within a cycle and must respect the house rules: no halts on new entries (only the automatic kill switches halt trading), no zero-drift EV gates, no fill conditions to be signed off, and nothing that needs code changes, tests or signatures. Steer focus, sizing and risk appetite inside the hard limits. Address the Loss Auditor's latest findings and the Recovery Decider's mode: say what the firm learned from its losses and how it balances them without forcing a recovery (house rule 8).", f.cfg.DirectiveTTL),
				reportSchema(js{"priorities": strList("3-5 concrete, actionable directives for the whole firm")}),
				func(p *Pack) { p.Add(ScopeFirmReports, "Latest internal reports", firmReports) },
				func() any {
					m := mockReport("CEO letter", "Discipline over activity.")().(map[string]any)
					m["priorities"] = []string{"Trade every consensus BUY at full calculator size × confirmation multiple", "Keep at least 25% cash until the track record is established", "Cut losers at the approved stop; never widen stops"}
					return m
				}); ceo != nil {
				for _, pr := range ceo.Priorities {
					f.memo(cycle, "ceo", "all", "directive", "CEO directive", pr, "", "")
				}
			}
			return
		}
		if board := write("board", "board", "Review leadership's performance, the audit results and risk governance. Issue 1-3 resolutions to the CEO. Resolutions must respect the house rules: the Board cannot halt new entries (only the automatic kill switches do), impose zero-drift EV gates, or require code changes, tests, signatures or written confirmations. Judge leadership on risk-adjusted profit as well as control: idle capital and rejected positive-EV trades are a cost to investors. Check that the firm learns from its losses: the Loss Auditor's findings, whether the approvers' track records show them too strict or too loose, and whether the recovery follows house rule 8.",
			reportSchema(js{"resolutions": strList("1-3 board resolutions")}),
			func(p *Pack) {
				p.Add(ScopeFirmReports, "Latest internal reports", firmReports)
				p.Add(ScopeAuditTrail, "Audit trail digest", func() any { return f.auditTrail(cycle) })
			},
			func() any {
				m := mockReport("Board review", "The Board endorses the cautious build-out.")().(map[string]any)
				m["resolutions"] = []string{"Maintain the current risk limits for the next review period."}
				return m
			}); board != nil {
			for _, res := range board.Resolutions {
				f.memo(cycle, "board", "ceo", "directive", "Board resolution", res, "", "")
			}
		}
	})
	f.sysWork("head_people", cycle, "Agent scorecards", func() (string, string, error) {
		return f.scorecards()
	})
	return reports, firstErr
}

func (f *Firm) reportDigest(n int) []map[string]any {
	rs, _ := f.store.ListReports("", n)
	var out []map[string]any
	for _, r := range rs {
		m := map[string]any{"kind": r.Kind, "by": f.agentName(r.AgentID), "title": r.Title, "headline": r.Headline, "bullets": r.Bullets, "when": r.TS.In(ist).Format("02 Jan 15:04")}
		if r.Rating != "" {
			m["rating"] = r.Rating
			m["findings"] = r.Findings
		}
		out = append(out, m)
	}
	return out
}

func (f *Firm) auditTrail(cycle int64) map[string]any {
	denied := f.gate.Log(true, "", 400)
	byAgent := map[string]int{}
	for _, d := range denied {
		byAgent[d.Agent+" → "+d.Scope]++
	}
	type kv struct {
		K string
		V int
	}
	var top []kv
	for k, v := range byAgent {
		top = append(top, kv{k, v})
	}
	sort.Slice(top, func(i, j int) bool { return top[i].V > top[j].V })
	var topS []string
	for i, t := range top {
		if i >= 12 {
			break
		}
		topS = append(topS, fmt.Sprintf("%s ×%d", t.K, t.V))
	}
	errs, _ := f.store.ListEvents(store.EventFilter{Level: "error,warn", Limit: 25})
	var exc []string
	for _, e := range errs {
		exc = append(exc, e.TS.In(ist).Format("02 Jan 15:04")+" "+e.AgentID+": "+truncate(e.Message, 160))
	}
	tasks, _ := f.store.ListTasks("", "denied", 0, 20)
	var deniedTasks []string
	for _, t := range tasks {
		deniedTasks = append(deniedTasks, fmt.Sprintf("%s → %s: %s", t.From, t.To, t.Error))
	}
	return map[string]any{
		"access_withheld_recent":  len(denied),
		"top_withheld_scopes":     topS,
		"access_note":             "Agents cannot request data: the firm assembles each briefing and the access gate withholds every section outside the agent's clearance. A withheld scope shows the gate working, not an agent breach.",
		"warnings_and_errors":     exc,
		"denied_task_assignments": deniedTasks,
		"reconciliation":          f.reconcile(),
		"cycle":                   cycle,
	}
}

func (f *Firm) recentChains(n int) []string {
	ps, _ := f.store.ListProposals(0, "", n)
	var out []string
	for _, p := range ps {
		var chain []string
		for _, a := range p.Approvals {
			chain = append(chain, a.Role+"="+a.Decision)
		}
		executedWithoutCIO := p.Status == "executed"
		for _, a := range p.Approvals {
			if a.AgentID == "cio" && (a.Decision == "approve" || a.Decision == "modify") {
				executedWithoutCIO = false
			}
		}
		line := fmt.Sprintf("#%d %s %s %s: %s", p.ID, p.Action, p.Coin, p.Status, strings.Join(chain, " → "))
		switch {
		case deskOrigin(p.Origin):
			line += " (rules book: pre-approved rules trade, event-checked by the Event Risk Officer)"
		case executedWithoutCIO:
			line += " ⚠ EXECUTED WITHOUT CIO APPROVAL"
		}
		out = append(out, line)
	}
	return out
}

func (f *Firm) scorecards() (string, string, error) {
	stats, err := f.store.AgentStats()
	if err != nil {
		return "", "", err
	}
	var b strings.Builder
	b.WriteString("| Agent | Kind | Calls (system agents: runs since the last restart) | Errors | Avg latency | Cost |\n|---|---|---|---|---|---|\n")
	busiest, bcalls := "", 0
	totalErr := 0
	for _, a := range f.org.Agents {
		st := stats[a.ID]
		runs := f.org.State(a.ID).Runs
		calls := st.Calls
		if a.Kind == "system" {
			calls = runs
		}
		if calls > bcalls {
			busiest, bcalls = a.Name, calls
		}
		if a.Kind == "system" {
			fmt.Fprintf(&b, "| %s | system | %d | — | — | — |\n", a.Name, calls)
			continue
		}
		totalErr += st.Errors
		fmt.Fprintf(&b, "| %s | %s | %d | %d | %.1fs | $%.4f |\n", a.Name, a.Kind, calls, st.Errors, st.AvgMS/1000, st.CostUSD)
	}
	return fmt.Sprintf("%d agents on staff; busiest: %s (%d tasks); %d AI errors to date", len(f.org.Agents), busiest, bcalls, totalErr), b.String(), nil
}

// ---------- post-trade review ----------

func (f *Firm) queueUnreviewedTrades() {
	trades, _ := f.store.ListTrades(50)
	for _, t := range trades {
		if !t.Reviewed {
			select {
			case f.reviewQ <- t.ID:
			default:
			}
		}
	}
}

func (f *Firm) reviewWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-f.reviewQ:
			if err := f.reviewTrade(ctx, id); err != nil && !errors.Is(err, errBudget) {
				f.log("warn", "report", "post_trade_reviewer", 0, fmt.Sprintf("Post-trade review of trade #%d failed: %v", id, err), nil)
			}
		}
	}
}

type lessonOut struct {
	Grade     string   `json:"grade"`
	Lesson    string   `json:"lesson"`
	WentRight []string `json:"went_right"`
	WentWrong []string `json:"went_wrong"`
	AppliesTo []string `json:"applies_to"`
	LuckSkill string   `json:"luck_vs_skill"`
}

func (f *Firm) reviewTrade(ctx context.Context, id int64) error {
	t, err := f.store.GetTrade(id)
	if err != nil || t.Reviewed {
		return err
	}
	dossier := map[string]any{"trade": t}
	// The closing order says what ended the trade (stop, target, time stop,
	// trailing stop or a committee sell) and why.
	if t.OrderID > 0 {
		if ords, err := f.store.ListOrdersByID([]int64{t.OrderID}); err == nil && len(ords) == 1 {
			o := ords[0]
			dossier["exit_order"] = map[string]any{"id": o.ID, "source": o.Source, "reason": o.Reason, "note": o.Note, "side": o.Side,
				"avg_price_usdt": o.AvgPriceUSDT, "decision_price_usdt": o.DecisionUSDT, "slippage_bps": o.SlippageBps, "at": o.TS}
		}
	}
	if t.ProposalID > 0 {
		props, _ := f.store.ListProposals(0, "", 500)
		for _, p := range props {
			if p.ID == t.ProposalID {
				dossier["entry_proposal"] = p
				if p.ForecastID > 0 {
					if fc, err := f.store.GetForecast(p.ForecastID); err == nil {
						dossier["forecast_consensus"] = fc.Summary
						dossier["forecast_panel"] = fc.Panel
						dossier["confirmations"] = fc.Checks
					}
				}
			}
		}
	}
	var out lessonOut
	res, err := f.callAgent(ctx, callSpec{
		Agent: "post_trade_reviewer", Stage: "review", Task: fmt.Sprintf("Post-trade review %s #%d", t.Coin, t.ID), Focus: []string{t.Coin},
		Instructions: "Review this closed trade against its original thesis and research target, PM win probability versus the math desk's mechanical probability, the similar-setup back-test, the forecast panel consensus and confirmations, and the P&L attribution (market move versus execution cost versus fees). Grade the decision process (not just the outcome), separate luck from skill, and write one actionable lesson for the whole firm. The lesson must be consistent with the house rules: no zero-drift EV gates, no fill conditions, no halts. One closed trade is a sample of one, so lessons are about process, not proof that an edge is absent.",
		Schema:       lessonSchema(),
		Sections:     func(p *Pack) { p.Add(ScopeTradeDossier, "Trade dossier", dossier) },
		Mock: func() any {
			return map[string]any{"grade": "B", "lesson": "Respect the approved stop; the exit plan worked as designed.", "went_right": []string{"Stop honoured"}, "went_wrong": []string{"Entry chased a 24h move"}, "applies_to": []string{"pm", t.Coin}, "luck_vs_skill": "Mostly process; outcome partly luck."}
		},
	}, &out)
	if err != nil {
		return err
	}
	t.Reviewed = true
	f.store.SaveTrade(t)
	body := fmt.Sprintf("Grade %s — %s (P&L %+.0f INR, %+.2f%%, exit %s). %s", out.Grade, out.Lesson, t.PnLINR, t.PnLPct, t.ExitReason, out.LuckSkill)
	f.memo(0, "post_trade_reviewer", "all", "lesson", "Lesson from "+t.Coin+" trade", body, t.Coin, fmt.Sprintf("trade:%d", t.ID))
	rp := &model.Report{TS: time.Now(), AgentID: "post_trade_reviewer", Kind: "review", Title: fmt.Sprintf("Post-trade review: %s (%+.2f%%)", t.Coin, t.PnLPct),
		Headline: out.Lesson, Body: reviewBody(out, t), Bullets: append(prefix("✓ ", out.WentRight), prefix("✗ ", out.WentWrong)...), Rating: out.Grade, LLMCallID: res.CallID,
		Ref: fmt.Sprintf("trade:%d", t.ID)}
	f.store.CreateReport(rp)
	f.bus.Publish("report", rp)
	return nil
}

func reviewBody(o lessonOut, t *model.Trade) string {
	b, _ := json.MarshalIndent(t, "", "  ")
	return fmt.Sprintf("**Grade:** %s\n\n**Lesson:** %s\n\n**Luck vs skill:** %s\n\n**Applies to:** %s\n\n```json\n%s\n```", o.Grade, o.Lesson, o.LuckSkill, strings.Join(o.AppliesTo, ", "), b)
}

func prefix(p string, xs []string) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = p + x
	}
	return out
}

// deskOrigin reports whether a proposal came from the Trend Desk (its alt
// trend sleeve or its BTC regime sleeve).
func deskOrigin(origin string) bool { return origin == "trend" || origin == "btc_regime" }
