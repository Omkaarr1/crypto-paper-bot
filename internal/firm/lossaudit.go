package firm

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"cryptofirm/internal/model"
	"cryptofirm/internal/store"
)

// ---------- approver track record ----------

// approverRecord is how one approver's rulings turned out: realised P&L of
// what they approved, what their size cuts saved or forwent, and what their
// rejections would have made (the rejected coin's forecast, resolved at its
// own levels, is the counterfactual).
type approverRecord struct {
	Agent                     string  `json:"agent"`
	Role                      string  `json:"role"`
	Approved                  int     `json:"approved"`
	ApprovedClosed            int     `json:"approved_closed"`
	ApprovedPnLINR            float64 `json:"approved_realised_pnl_inr"`
	ApprovedMeanR             float64 `json:"approved_mean_r"`
	Cuts                      int     `json:"size_cuts"`
	CutINR                    float64 `json:"rupees_cut"`
	CutEffectINR              float64 `json:"cut_effect_inr"` // + saved, − forgone (closed trades)
	Rejected                  int     `json:"rejected"`
	RejectedResolved          int     `json:"rejected_resolved"`
	RejectedTargetHit         int     `json:"rejected_target_hit"`
	RejectedAvgReturnPct      float64 `json:"rejected_avg_outcome_pct"`
	RejectedCounterfactualINR float64 `json:"rejected_counterfactual_inr"`
	Verdict                   string  `json:"verdict"`
}

var approverIDs = []string{"desk_head", "cro", "cco", "cio"}

func (f *Firm) approverRecords(eps []episode) []approverRecord {
	byProp := map[int64]episode{}
	for _, e := range eps {
		byProp[e.ProposalID] = e
	}
	recs := map[string]*approverRecord{}
	for _, id := range approverIDs {
		recs[id] = &approverRecord{Agent: id, Role: f.agentName(id)}
	}
	sumR, sumRet := map[string]float64{}, map[string]float64{}
	fee := 2 * f.cfg.FeeRate * 100
	props, _ := f.store.ListProposals(0, "", 1000)
	// One query for the forecasts the rejections below look up.
	var fids []int64
	for _, p := range props {
		fids = append(fids, p.ForecastID)
	}
	f.store.Prefetch("forecasts", fids)
	for _, p := range props {
		if p.Action != "BUY" {
			continue
		}
		ep, closed := byProp[p.ID]
		var fc *model.Forecast
		prev := p.SizeINR
		for _, a := range p.Approvals {
			rec := recs[a.AgentID]
			if rec != nil {
				switch a.Decision {
				case "approve", "modify":
					rec.Approved++
					if closed {
						rec.ApprovedClosed++
						rec.ApprovedPnLINR += ep.PnLINR
						sumR[a.AgentID] += ep.R
					}
					if cut := prev - a.SizeINR; a.Decision == "modify" && cut > 1 {
						rec.Cuts++
						rec.CutINR += cut
						if closed && ep.CostINR > 0 {
							rec.CutEffectINR -= cut * ep.PnLINR / ep.CostINR
						}
					}
				case "reject":
					rec.Rejected++
					if fc == nil && p.ForecastID > 0 {
						if v, err := f.store.GetForecast(p.ForecastID); err == nil {
							fc = v
						}
					}
					if fc != nil && fc.Resolved {
						rec.RejectedResolved++
						if fc.Outcome == "target" {
							rec.RejectedTargetHit++
						}
						sumRet[a.AgentID] += fc.OutcomeRetPct
						rec.RejectedCounterfactualINR += (fc.OutcomeRetPct - fee) / 100 * prev
					}
				}
			}
			if a.SizeINR > 0 {
				prev = a.SizeINR
			}
		}
	}
	var out []approverRecord
	for _, id := range approverIDs {
		r := recs[id]
		if r.ApprovedClosed > 0 {
			r.ApprovedMeanR = round2(sumR[id] / float64(r.ApprovedClosed))
		}
		if r.RejectedResolved > 0 {
			r.RejectedAvgReturnPct = round2(sumRet[id] / float64(r.RejectedResolved))
		}
		r.ApprovedPnLINR, r.CutINR, r.CutEffectINR, r.RejectedCounterfactualINR = round2(r.ApprovedPnLINR), round2(r.CutINR), round2(r.CutEffectINR), round2(r.RejectedCounterfactualINR)
		var v []string
		switch {
		case r.RejectedResolved >= 3 && r.RejectedCounterfactualINR > 0:
			v = append(v, fmt.Sprintf("too strict: %d resolved rejections would have made ₹%.0f (target hit in %d)", r.RejectedResolved, r.RejectedCounterfactualINR, r.RejectedTargetHit))
		case r.RejectedResolved >= 3:
			v = append(v, fmt.Sprintf("good filter: %d resolved rejections would have lost ₹%.0f", r.RejectedResolved, -r.RejectedCounterfactualINR))
		}
		if r.ApprovedClosed >= 3 {
			v = append(v, fmt.Sprintf("approved trades realised ₹%+.0f, %+.2fR on average", r.ApprovedPnLINR, r.ApprovedMeanR))
		}
		if r.Cuts >= 3 {
			if r.CutEffectINR >= 0 {
				v = append(v, fmt.Sprintf("size cuts saved ₹%.0f", r.CutEffectINR))
			} else {
				v = append(v, fmt.Sprintf("size cuts forwent ₹%.0f", -r.CutEffectINR))
			}
		}
		if len(v) == 0 {
			v = []string{"too few outcomes to judge yet"}
		}
		r.Verdict = strings.Join(v, "; ")
		out = append(out, *r)
	}
	return out
}

// ---------- forensics: the facts the Loss Auditor works from ----------

type pathStats struct {
	Basis           string  `json:"basis"`
	MaxFavorablePct float64 `json:"max_favorable_pct"`
	MaxAdversePct   float64 `json:"max_adverse_pct"`
	TargetTraded    bool    `json:"target_traded_during_hold"`
	StopTraded      bool    `json:"stop_traded_during_hold"`
	After24hHighPct float64 `json:"after_exit_24h_high_pct,omitempty"`
	After24hLowPct  float64 `json:"after_exit_24h_low_pct,omitempty"`
	After24hLastPct float64 `json:"after_exit_24h_last_pct,omitempty"`
	TargetAfterExit bool    `json:"target_traded_within_24h_after_exit,omitempty"`
	BTCChangePct    float64 `json:"btc_change_during_hold_pct"`
}

// pricePath measures a trade's path from hourly candles: the best and worst
// it got while held, whether either level traded, and what the price did in
// the 24 hours after the exit (to = zero time for an open position).
func (f *Firm) pricePath(ctx context.Context, coin string, from, to time.Time, entry, stop, target, exitPx float64) *pathStats {
	if entry <= 0 || from.IsZero() {
		return nil
	}
	start := from.Truncate(time.Hour)
	n := int(time.Since(start).Hours()) + 2
	if n > 1000 {
		return nil
	}
	cs, err := f.mkt.KlinesFrom(ctx, f.mkt.Symbol(coin), "1h", start, n)
	if err != nil || len(cs) == 0 {
		return nil
	}
	open := to.IsZero()
	if open {
		to = time.Now()
	}
	ps := &pathStats{Basis: "hourly candles (the first and last hour include price action just outside the hold)"}
	hi, lo := entry, entry
	ahi, alo, alast := 0.0, math.MaxFloat64, 0.0
	for _, c := range cs {
		end := c.OpenTime.Add(time.Hour)
		if end.After(from) && c.OpenTime.Before(to) {
			hi, lo = math.Max(hi, c.High), math.Min(lo, c.Low)
		}
		if !open && !c.OpenTime.Before(to.Truncate(time.Hour)) && c.OpenTime.Before(to.Add(24*time.Hour)) {
			ahi, alo, alast = math.Max(ahi, c.High), math.Min(alo, c.Low), c.Close
		}
	}
	ps.MaxFavorablePct, ps.MaxAdversePct = round2((hi/entry-1)*100), round2((lo/entry-1)*100)
	ps.TargetTraded, ps.StopTraded = target > 0 && hi >= target, stop > 0 && lo <= stop
	if !open && exitPx > 0 && alast > 0 {
		ps.After24hHighPct, ps.After24hLowPct, ps.After24hLastPct = round2((ahi/exitPx-1)*100), round2((alo/exitPx-1)*100), round2((alast/exitPx-1)*100)
		ps.TargetAfterExit = target > 0 && ahi >= target
	}
	if bs, err := f.mkt.KlinesFrom(ctx, f.mkt.Symbol("BTC"), "1h", start, n); err == nil && len(bs) > 0 {
		first, last := 0.0, 0.0
		for _, c := range bs {
			if c.OpenTime.Add(time.Hour).After(from) && c.OpenTime.Before(to) {
				if first == 0 {
					first = c.Open
				}
				last = c.Close
			}
		}
		if first > 0 {
			ps.BTCChangePct = round2((last/first - 1) * 100)
		}
	}
	return ps
}

// decisionFacts is what the firm knew and decided when it bought.
func (f *Firm) decisionFacts(p *model.Proposal) map[string]any {
	sp := stopPctOf(p) * 100
	d := map[string]any{"proposal_id": p.ID, "cycle": p.CycleID, "origin": p.Origin, "entry_usdt": p.EntryUSDT,
		"stop_usdt": p.StopUSDT, "stop_pct": round2(sp), "target_usdt": p.TargetUSDT, "target_pct": round2((p.TargetUSDT/p.EntryUSDT - 1) * 100),
		"reward_risk": p.RewardRisk, "size_inr": p.FinalINR, "house_ev_pct": round2(houseEV(p)), "pm_win_prob": p.WinProb,
		"rationale": truncate(p.Rationale, 320)}
	if p.Consensus != nil {
		d["consensus"] = p.Consensus
	}
	if p.Math != nil {
		d["extension_z_vs_ema50"], d["daily_vol_pct"], d["mechanical_signal"] = round2(p.Math.ZScoreEMA50), round2(p.Math.DailyVolPct), p.Math.Mechanical
		d["similar_setups"] = fmt.Sprintf("%d samples, target-first %.0f%%, EV %+.2f%%", p.Math.SetupSamples, p.Math.SetupTargetFirst*100, p.Math.SetupEVPct)
	}
	if p.Sizing != nil {
		d["sizing_binding"] = p.Sizing.Binding
	}
	if c, err := f.store.GetCycleSummary(p.CycleID); err == nil && c.Regime != "" {
		// The Head of Research's market view, not the BTC trend rule the risk engine applies.
		d["research_regime"] = c.Regime + " (the research desk's view; the binding rule is trend_filter)"
	}
	d["trend_filter"] = "no trend-filter check (it predates the filter, or the filter was off)"
	for _, c := range p.Checks {
		if c.Name == "trend filter" {
			d["trend_filter"] = c.Result + ": " + c.Detail
		}
	}
	if p.ForecastID > 0 {
		if fc, err := f.store.GetForecast(p.ForecastID); err == nil {
			st := map[string]int{}
			for _, e := range fc.Panel {
				st[e.Stance]++
			}
			var failed []string
			for _, c := range fc.Checks {
				if c.Result != "pass" {
					failed = append(failed, c.Name)
				}
			}
			d["panel_stances"], d["confirmations"], d["confirmations_failed"] = st, fmt.Sprintf("%d/%d", fc.ConfirmPassed, fc.ConfirmTotal), failed
		}
	}
	var chain []string
	for _, a := range p.Approvals {
		chain = append(chain, fmt.Sprintf("%s: %s ₹%.0f — %s", a.Role, a.Decision, a.SizeINR, truncate(a.Comment, 140)))
	}
	d["approval_chain"] = chain
	if len(p.RiskNotes) > 0 {
		var notes []string
		for _, n := range p.RiskNotes {
			notes = append(notes, truncate(n, 160))
		}
		d["risk_notes"] = notes
	}
	if p.Learn != nil {
		d["learner_at_entry"] = p.Learn
	}
	if p.Positioning != nil {
		d["derivatives_positioning_at_entry"] = p.Positioning
	}
	return d
}

// forensics is the Loss Auditor's case file: recent losing positions (and a
// few winners for contrast) with what was known, what happened and why, plus
// every open position currently losing.
func (f *Firm) forensics(ctx context.Context, eps []episode) map[string]any {
	lessons := map[string]string{}
	if ms, _ := f.store.ListMemos(store.MemoFilter{Kind: "lesson", Limit: 60}); len(ms) > 0 {
		for _, m := range ms {
			if _, ok := lessons[m.Ref]; !ok {
				lessons[m.Ref] = truncate(m.Body, 300)
			}
		}
	}
	var picked []episode
	wins := 0
	for i := len(eps) - 1; i >= 0 && i >= len(eps)-14; i-- {
		if e := eps[i]; e.PnLINR <= 0 {
			picked = append(picked, e)
		} else if wins < 3 {
			picked = append(picked, e)
			wins++
		}
	}
	// Load the case file's proposals, trades, cycles and forecasts in a few
	// queries rather than a few per position.
	var pids, tids []int64
	for _, e := range picked {
		pids = append(pids, e.ProposalID)
		tids = append(tids, e.TradeIDs...)
	}
	for _, pos := range f.book().sortedPositions() {
		pids = append(pids, pos.ProposalID)
	}
	f.store.Prefetch("proposals", pids)
	f.store.Prefetch("trades", tids)
	var cids, fids []int64
	for _, id := range pids {
		if p, err := f.store.GetProposal(id); err == nil {
			cids, fids = append(cids, p.CycleID), append(fids, p.ForecastID)
		}
	}
	f.store.Prefetch("cycles", cids)
	f.store.Prefetch("forecasts", fids)
	var closed []map[string]any
	for _, e := range picked {
		p, err := f.store.GetProposal(e.ProposalID)
		if err != nil {
			continue
		}
		var mkt, exec, fees, exitINR, entryINR float64
		var lesson string
		for _, id := range e.TradeIDs {
			if t, err := f.store.GetTrade(id); err == nil {
				mkt, exec, fees = mkt+t.MarketPnLINR, exec+t.ExecCostINR, fees+t.FeesINR
				exitINR, entryINR = t.ExitINR, t.EntryINR
				if l := lessons[fmt.Sprintf("trade:%d", id)]; l != "" {
					lesson = l
				}
			}
		}
		exitPx := 0.0
		if entryINR > 0 {
			exitPx = p.EntryUSDT * exitINR / entryINR
		}
		rec := map[string]any{
			"coin": e.Coin, "result": map[bool]string{true: "LOSS", false: "win"}[e.PnLINR <= 0], "trade_ids": e.TradeIDs,
			"opened": e.OpenedAt.In(ist).Format("02 Jan 15:04"), "closed": e.ClosedAt.In(ist).Format("02 Jan 15:04"),
			"held_hours": round2(e.ClosedAt.Sub(e.OpenedAt).Hours()), "exit_reason": e.Exit, "pnl_inr": e.PnLINR,
			"realised_r": e.R, "house_expected_r": e.ExpectedR, "residual_r": e.Residual, "exit_price_usdt_approx": sig(exitPx, 6),
			"attribution_inr": map[string]float64{"market_move": round2(mkt), "execution_cost": round2(exec), "fees": round2(fees)},
			"decision":        f.decisionFacts(p),
		}
		if ps := f.pricePath(ctx, e.Coin, e.OpenedAt, e.ClosedAt, p.EntryUSDT, p.StopUSDT, p.TargetUSDT, exitPx); ps != nil {
			rec["price_path"] = ps
		}
		if lesson != "" {
			rec["post_trade_review"] = lesson
		}
		closed = append(closed, rec)
	}
	var open []map[string]any
	for _, pos := range f.book().sortedPositions() {
		if pos.UnrealizedPct > -0.5 {
			continue
		}
		rec := map[string]any{"coin": pos.Coin, "unrealized_inr": round2(pos.UnrealizedINR), "unrealized_pct": round2(pos.UnrealizedPct),
			"avg_entry_usdt": pos.AvgEntryUSDT, "last_usdt": pos.LastUSDT, "stop_usdt": pos.StopUSDT, "target_usdt": pos.TargetUSDT,
			"held_for": time.Since(pos.OpenedAt).Round(time.Minute).String(), "time_stop_at": pos.TimeStopAt.In(ist).Format("02 Jan 15:04")}
		if p, err := f.store.GetProposal(pos.ProposalID); err == nil {
			rec["decision"] = f.decisionFacts(p)
		}
		// Every lot in the position: an add merges into it and the position
		// carries the latest lot's proposal, stop and target.
		if ps, _ := f.store.ListProposals(0, "executed", 300); len(ps) > 0 {
			var lots []string
			for i := len(ps) - 1; i >= 0; i-- {
				if q := ps[i]; q.Coin == pos.Coin && q.Action == "BUY" && !q.CreatedAt.Before(pos.OpenedAt.Add(-time.Hour)) {
					lots = append(lots, fmt.Sprintf("#%d %s ₹%.0f approved (%s)", q.ID, q.CreatedAt.In(ist).Format("02 Jan 15:04"), q.FinalINR, q.Origin))
				}
			}
			rec["lots"] = lots
		}
		if ps := f.pricePath(ctx, pos.Coin, pos.OpenedAt, time.Time{}, pos.AvgEntryUSDT, pos.StopUSDT, pos.TargetUSDT, 0); ps != nil {
			rec["price_path_so_far"] = ps
		}
		if hv := f.holdValue(pos.Coin); hv != nil {
			rec["holding_as_it_stands"] = hv
		}
		open = append(open, rec)
	}
	return map[string]any{"closed_positions": closed, "open_losing_positions": open,
		"note": "R = P&L ÷ planned loss at the stop. house_expected_r = house EV ÷ stop distance; residual_r is what the house model missed. A held coin's panel EV charges both fee legs, but its entry leg is already paid: the remaining trade is worth about one fee (0.1%) more, and exiting now costs the exit fee plus half the spread. So holding beats exiting until the panel EV is below about minus the round-trip cost (≈ −0.25%), which is where the panel calls exit. The daily trade limit is off (no limit)."}
}

// ---------- the loss audit ----------

type lossDriver struct {
	Coin          string   `json:"coin"`
	Ref           string   `json:"ref"`
	RootCause     string   `json:"root_cause"`
	WhatWentWrong string   `json:"what_went_wrong"`
	Evidence      []string `json:"evidence"`
	Avoidable     string   `json:"avoidable"`
	Severity      string   `json:"severity"`
	Fix           string   `json:"fix"`
}

type openVerdict struct {
	Coin    string `json:"coin"`
	Verdict string `json:"verdict"`
	Reason  string `json:"reason"`
}

type lossAuditOut struct {
	Summary        string        `json:"summary"`
	LossDrivers    []lossDriver  `json:"loss_drivers"`
	Patterns       []string      `json:"patterns"`
	ApproverChecks []string      `json:"approver_checks"`
	PMGuidance     []string      `json:"pm_guidance"`
	OpenPositions  []openVerdict `json:"open_positions"`
	RecoveryPlan   flexStrings   `json:"recovery_plan"`
	Confidence     int           `json:"confidence"`
}

// flexStrings is a list of strings that also accepts a single string (older
// audits stored the recovery plan as one paragraph; models sometimes do too).
type flexStrings []string

func (x *flexStrings) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		var many []string
		if strings.HasPrefix(strings.TrimSpace(one), "[") && json.Unmarshal([]byte(one), &many) == nil {
			*x = many
		} else if one != "" {
			*x = []string{one}
		} else {
			*x = nil
		}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*x = many
	return nil
}

// lossAuditState is the latest audit, kept until a newer one replaces it.
type lossAuditState struct {
	CycleID      int64         `json:"cycle_id"`
	At           time.Time     `json:"at"`
	ThroughTrade int64         `json:"through_trade_id"`
	Losers       []string      `json:"open_losers"`
	Mode         string        `json:"mode"`
	ReportID     int64         `json:"report_id"`
	Audit        *lossAuditOut `json:"audit"`
}

var rootCauses = []string{"normal_variance", "entry_timing", "against_regime", "overestimated_edge", "stop_too_tight", "target_too_far",
	"premature_exit", "late_exit", "correlated_cluster", "execution_cost", "oversized", "model_or_data_error"}

func lossAuditSchema() js {
	return objAll(js{
		"summary": str("3-5 sentences: what lost money, why, and whether it was process or variance"),
		"loss_drivers": arr(objAll(js{
			"coin":            str("coin"),
			"ref":             str("which record, e.g. \"trade #4\" or \"open position\""),
			"root_cause":      enum("primary root cause", rootCauses...),
			"what_went_wrong": str("what went wrong, specifically"),
			"evidence":        strList("2-4 facts from the forensic record that show it"),
			"avoidable":       enum("was it avoidable with the information at entry?", "yes", "partly", "no"),
			"severity":        enum("severity", "low", "medium", "high"),
			"fix":             str("the process change that would have prevented or shrunk it (never a halt or a zero-drift gate)"),
		}), "one per losing trade or losing open position"),
		"patterns":        strList("patterns that repeat across trades, each with the number of trades showing it; empty if none"),
		"approver_checks": strList("2-5 checks approvers apply to the next run's proposals: the evidence to look at and the size response"),
		"pm_guidance":     strList("1-4 concrete changes for the PM's next proposals"),
		"open_positions": arr(objAll(js{
			"coin":    str("held coin"),
			"verdict": enum("what to do with it", "hold", "exit_candidate", "watch"),
			"reason":  str("why, on the house EV of the remaining trade (house rule 2)"),
		}), "one per losing open position"),
		"recovery_plan": strList("2-4 steps: how the firm balances the loss over the next cycles at the Recovery Decider's size, without forcing it"),
		"confidence":    integer("0-100: how sure you are, given the sample size"),
	})
}

// needAudit decides whether the losses changed enough for a new audit.
func needAudit(prev *lossAuditState, trades []model.Trade, losers []string, mode string) (bool, string) {
	if prev == nil || prev.Audit == nil {
		if len(trades) > 0 || len(losers) > 0 {
			return true, "first audit"
		}
		return false, "no closed trades or losing positions to audit yet"
	}
	newLoss, newN := 0, 0
	for _, t := range trades {
		if t.ID > prev.ThroughTrade {
			newN++
			if t.PnLINR <= 0 {
				newLoss++
			}
		}
	}
	known := map[string]bool{}
	for _, c := range prev.Losers {
		known[c] = true
	}
	var fresh []string
	for _, c := range losers {
		if !known[c] {
			fresh = append(fresh, c)
		}
	}
	switch {
	case newLoss > 0:
		return true, fmt.Sprintf("%d new losing exit(s)", newLoss)
	case newN >= 3:
		return true, fmt.Sprintf("%d new closed trades", newN)
	case len(fresh) > 0:
		return true, "new losing position(s): " + strings.Join(fresh, ", ")
	case mode != prev.Mode && (mode == "defensive" || mode == "halted" || prev.Mode == "defensive" || prev.Mode == "halted"):
		return true, fmt.Sprintf("recovery mode changed from %s to %s", prev.Mode, mode)
	case len(losers) > 0 && time.Since(prev.At) > 24*time.Hour:
		return true, "losing positions still open a day after the last audit"
	}
	return false, fmt.Sprintf("audit from cycle %d still current: no new losses since", prev.CycleID)
}

func (f *Firm) latestAudit() *lossAuditState {
	var st lossAuditState
	if ok, _ := f.store.GetState("loss_audit", &st); !ok || st.Audit == nil {
		return nil
	}
	return &st
}

// lossAudit runs the Loss Auditor when the losses changed, otherwise keeps
// the last audit in force.
func (r *cycleRun) lossAudit() (string, any, error) {
	f := r.f
	L, plan := r.learning()
	trades, _ := f.store.ListTrades(400)
	trades = committeeTrades(trades)
	var losers []string
	for _, lv := range plan.OpenLosers {
		if lv.UnrealizedPct <= -0.5 {
			losers = append(losers, lv.Coin)
		}
	}
	prev := f.latestAudit()
	need, why := needAudit(prev, trades, losers, plan.Mode)
	if !need {
		return why, prev, nil
	}
	dossier := f.forensics(r.ctx, L.Episodes)
	var out lossAuditOut
	res, err := f.callAgent(r.ctx, callSpec{
		Agent: "loss_auditor", Stage: "loss_audit", Task: "Loss audit", CycleID: r.c.ID, Focus: union(losers, proposalCoinsOfEpisodes(L.Episodes)),
		Instructions: fmt.Sprintf(`Audit the firm's losses (%s). Gather the evidence from the forensic record and find out what went wrong and why, loss by loss:
- Decision time: house EV, consensus probabilities, confirmations that failed, panel stances, regime, extension vs EMA50, volatility, reward:risk, sizing, the approval chain and the risk notes.
- What happened: the price path (best and worst while held, whether the target or the stop traded), the exit reason, the 24 hours after the exit (did the target trade after an early exit? did the price keep falling?), BTC's move, and the cost attribution.
- Classify each loss's root cause. A positive-EV trade that hits its stop is normal variance unless the evidence at entry was weak, mis-read or ignored: say which, with facts. Compare losers with the winners to find patterns that repeat, with counts. Use the outcome learner's weights as statistical evidence and say plainly when the sample is too small.
Then write the approver checks for the next run (each names the evidence to look at and the size response; never a blanket halt, a pause or a zero-drift gate), the PM guidance, a verdict on every losing open position (on the house EV of the remaining trade, house rule 2), and a recovery plan that balances the loss through positive-EV trades at the Recovery Decider's size (mode %s, ×%.2f) without forcing it (house rule 8).`, why, plan.Mode, plan.Scale),
		Schema: lossAuditSchema(),
		Sections: func(p *Pack) {
			p.Add(ScopeLossForensics, "Forensic record: recent closed positions and losing open positions", dossier)
			// Market data only: the audit runs alongside the forecast panel, so
			// it must not read the cycle's forecasts or sizing.
			if snap := f.Snapshot(); snap != nil {
				p.Add(ScopeMarketOverview, "Market overview", func() any { return overview(snap) })
				p.Add(ScopeMarketSnapshot, "Market data for the losing positions", func() any { return coinPackets(snap, losers) })
			}
		},
		Mock: func() any { return mockLossAudit(dossier, plan) },
	}, &out)
	if err != nil {
		if prev != nil {
			return "", prev, fmt.Errorf("loss audit failed (%v); the audit from cycle %d stays in force", err, prev.CycleID)
		}
		return "", nil, fmt.Errorf("loss audit failed: %v", err)
	}
	st := &lossAuditState{CycleID: r.c.ID, At: time.Now(), Losers: losers, Mode: plan.Mode, Audit: &out}
	if len(trades) > 0 {
		st.ThroughTrade = trades[0].ID
	}
	rp := &model.Report{TS: time.Now(), CycleID: r.c.ID, AgentID: "loss_auditor", Kind: "loss_audit", Title: fmt.Sprintf("Loss audit — cycle %d", r.c.ID),
		Headline: firstSentence(out.Summary), Body: lossAuditBody(&out, plan, why), Bullets: out.ApproverChecks, LLMCallID: res.CallID}
	for _, d := range out.LossDrivers {
		rp.Findings = append(rp.Findings, model.Finding{Severity: d.Severity, Area: d.Coin + " · " + strings.ReplaceAll(d.RootCause, "_", " "), Finding: d.WhatWentWrong, Recommendation: d.Fix})
	}
	f.store.CreateReport(rp)
	f.bus.Publish("report", rp)
	st.ReportID = rp.ID
	f.store.SetState("loss_audit", st)
	r.saveDigest()
	f.broadcastAudit(r.c.ID, &out, rp.ID)
	f.log("success", "report", "loss_auditor", r.c.ID, fmt.Sprintf("Loss audit (%s): %s", why, truncate(out.Summary, 220)), map[string]any{"report_id": rp.ID})
	return fmt.Sprintf("Loss audit written (%s): %d loss driver(s), %d approver check(s)", why, len(out.LossDrivers), len(out.ApproverChecks)), st, nil
}

func proposalCoinsOfEpisodes(eps []episode) []string {
	var out []string
	for i := len(eps) - 1; i >= 0 && i >= len(eps)-6; i-- {
		out = append(out, eps[i].Coin)
	}
	return out
}

func firstSentence(s string) string {
	if i := strings.Index(s, ". "); i > 0 && i < 240 {
		return s[:i+1]
	}
	return truncate(s, 240)
}

func lossAuditBody(o *lossAuditOut, plan *recoveryPlan, why string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**Why now:** %s. **Recovery Decider:** mode %s, size scale ×%.2f. **Confidence:** %d/100.\n\n%s\n\n", why, plan.Mode, plan.Scale, o.Confidence, o.Summary)
	if len(o.LossDrivers) > 0 {
		b.WriteString("## What went wrong\n\n| Coin | Record | Root cause | Avoidable | What went wrong | Fix |\n|---|---|---|---|---|---|\n")
		for _, d := range o.LossDrivers {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n", d.Coin, d.Ref, strings.ReplaceAll(d.RootCause, "_", " "), d.Avoidable,
				strings.ReplaceAll(d.WhatWentWrong, "|", "/"), strings.ReplaceAll(d.Fix, "|", "/"))
		}
	}
	sec := func(title string, xs []string) {
		if len(xs) == 0 {
			return
		}
		fmt.Fprintf(&b, "\n## %s\n\n", title)
		for _, x := range xs {
			fmt.Fprintf(&b, "- %s\n", x)
		}
	}
	sec("Patterns", o.Patterns)
	sec("Checks for the approvers", o.ApproverChecks)
	sec("PM guidance", o.PMGuidance)
	if len(o.OpenPositions) > 0 {
		b.WriteString("\n## Losing open positions\n\n")
		for _, v := range o.OpenPositions {
			fmt.Fprintf(&b, "- **%s** — %s: %s\n", v.Coin, strings.ReplaceAll(v.Verdict, "_", " "), v.Reason)
		}
	}
	sec("Recovery plan", o.RecoveryPlan)
	return b.String()
}

// ---------- the learning stage ----------

// learnAndDecide trains the outcome learner and sets the recovery plan.
// Both are deterministic and fast, so every later stage sizes with them.
func (r *cycleRun) learnAndDecide() string {
	f := r.f
	var parts []string
	f.sysWork("trade_learner", r.c.ID, "Learn from closed trades", func() (string, string, error) {
		L := trainLearner(f.episodes())
		recs := f.approverRecords(L.Episodes)
		r.mu.Lock()
		r.learner, r.approvers = L, recs
		r.mu.Unlock()
		parts = append(parts, L.headline())
		var b strings.Builder
		b.WriteString(L.evidence())
		b.WriteString("\n## Approver track record\n\n| Approver | Approved | Closed | Realised ₹ | Mean R | Cuts | Cut effect ₹ | Rejected | Resolved | Counterfactual ₹ | Verdict |\n|---|---|---|---|---|---|---|---|---|---|---|\n")
		for _, a := range recs {
			fmt.Fprintf(&b, "| %s | %d | %d | %+.0f | %+.2f | %d | %+.0f | %d | %d | %+.0f | %s |\n", a.Role, a.Approved, a.ApprovedClosed, a.ApprovedPnLINR, a.ApprovedMeanR, a.Cuts, a.CutEffectINR, a.Rejected, a.RejectedResolved, a.RejectedCounterfactualINR, a.Verdict)
		}
		return L.headline(), b.String(), nil
	})
	f.sysWork("recovery_decider", r.c.ID, "Recovery plan", func() (string, string, error) {
		plan := f.recoveryPlan()
		r.mu.Lock()
		r.recovery = plan
		r.mu.Unlock()
		f.store.SetState("recovery_plan", plan)
		parts = append(parts, plan.headline())
		var b strings.Builder
		fmt.Fprintf(&b, "- Mode: **%s**\n- Size scale: **×%.2f** (drawdown ×%.2f, today ×%.2f, losing streak ×%.2f)\n- Equity ₹%.0f, peak ₹%.0f, ₹%.0f to recover\n\n## Why\n\n",
			plan.Mode, plan.Scale, plan.Components["drawdown"], plan.Components["today"], plan.Components["losing_streak"], plan.EquityINR, plan.PeakEquityINR, plan.LossToRecoverINR)
		for _, x := range plan.Reasons {
			fmt.Fprintf(&b, "- %s\n", x)
		}
		b.WriteString("\n## Rules for this cycle\n\n")
		for _, x := range plan.Rules {
			fmt.Fprintf(&b, "- %s\n", x)
		}
		if len(plan.OpenLosers) > 0 {
			b.WriteString("\n## Losing open positions\n\n")
			for _, lv := range plan.OpenLosers {
				fmt.Fprintf(&b, "- %s %+.2f%% (₹%+.0f), stop %+.2f%% away: %s\n", lv.Coin, lv.UnrealizedPct, lv.UnrealizedINR, lv.ToStopPct, lv.Verdict)
			}
		}
		return plan.headline(), b.String(), nil
	})
	r.saveDigest()
	return strings.Join(parts, " · ")
}

// broadcastAudit makes the whole firm learn from an audit: a firm-wide
// lesson every agent sees, and the full audit in the CEO's and the Board's
// inboxes (managers and approvers also get it in every briefing).
func (f *Firm) broadcastAudit(cycle int64, a *lossAuditOut, reportID int64) {
	var b strings.Builder
	b.WriteString(firstSentence(a.Summary))
	for i, d := range a.LossDrivers {
		if i >= 3 {
			break
		}
		fmt.Fprintf(&b, " %s: %s → %s.", d.Coin, strings.ReplaceAll(d.RootCause, "_", " "), strings.TrimSuffix(d.Fix, "."))
	}
	for i, p := range a.Patterns {
		if i >= 2 {
			break
		}
		b.WriteString(" Pattern: " + strings.TrimSuffix(p, ".") + ".")
	}
	ref := fmt.Sprintf("report:%d", reportID)
	f.memo(cycle, "loss_auditor", "all", "lesson", "Loss audit: what went wrong and the fix", truncate(b.String(), 900), "", ref)
	body := truncate(a.Summary, 600)
	if len(a.ApproverChecks) > 0 {
		body += " Approver checks: " + strings.Join(a.ApproverChecks, " | ")
	}
	if len(a.RecoveryPlan) > 0 {
		body += " Recovery plan: " + strings.Join(a.RecoveryPlan, " ")
	}
	for _, to := range []string{"ceo", "board"} {
		f.memo(cycle, "loss_auditor", to, "memo", "Loss audit for leadership", truncate(body, 1500), "", ref)
	}
}

// learningStage trains the outcome learner and sets the recovery plan. Both
// are deterministic and fast, so every later stage sizes with them.
func (r *cycleRun) learningStage(st *model.StageRecord) (string, any, error) {
	return r.learnAndDecide(), nil, nil
}

// lossAuditStage runs after settlement, on everything that closed this
// cycle, so the next cycle's PM, approvers and leadership start with it.
func (r *cycleRun) lossAuditStage(st *model.StageRecord) (string, any, error) {
	L, plan := trainLearner(r.f.episodes()), r.f.recoveryPlan()
	r.mu.Lock()
	r.learner, r.recovery = L, plan
	r.mu.Unlock()
	sum, out, err := r.lossAudit()
	r.saveDigest()
	return sum, out, err
}

// learningBrief is what managers, approvers and the auditor see of the
// learning loop: the latest audit, the recovery plan, the learner and the
// approvers' track records.
func (f *Firm) learningBrief(agent string) any {
	var L *learner
	var plan *recoveryPlan
	var recs []approverRecord
	if r := f.currentRun(); r != nil {
		L, plan = r.learning()
		r.mu.Lock()
		recs = r.approvers
		r.mu.Unlock()
	} else {
		L, plan = trainLearner(f.episodes()), f.recoveryPlan()
	}
	if recs == nil {
		recs = f.approverRecords(L.Episodes)
	}
	var sig []map[string]any
	for _, w := range L.weights() {
		if z := w["z"].(float64); math.Abs(z) >= 1 {
			sig = append(sig, w)
		}
	}
	sum := L.summary()
	learn := map[string]any{"headline": sum["headline"], "method": sum["method"], "by_exit": sum["by_exit"], "by_origin": sum["by_origin"], "recent_closed": sum["recent_closed"]}
	if len(sig) > 0 {
		learn["learned_effects_|z|>=1"] = sig
	} else {
		learn["learned_effects_|z|>=1"] = "none yet: no feature has a correction larger than its uncertainty"
	}
	out := map[string]any{"recovery_decider": plan, "outcome_learner": learn, "approver_track_record": recs,
		"approver_track_record_method": "Counterfactual of a rejection = the rejected coin's forecast resolved at its own levels (target, stop or time exit) less fees, at the size that was rejected."}
	if st := f.latestAudit(); st != nil {
		out["loss_audit"] = map[string]any{"written_in_cycle": st.CycleID, "age": time.Since(st.At).Round(time.Minute).String(), "audit": st.Audit}
	} else {
		out["loss_audit"] = "No loss audit yet."
	}
	if agent != "" {
		out["you"] = agent
	}
	return out
}

// learningDigest is the short version every agent sees: the recovery mode,
// what the latest loss audit found and how the firm is fixing it.
func (f *Firm) learningDigest() any {
	var d map[string]any
	if ok, _ := f.store.GetState("learning_digest", &d); !ok {
		return "The learning loop has not run yet."
	}
	return d
}

// saveDigest refreshes the digest after the learner, the decider or the
// auditor has run.
func (r *cycleRun) saveDigest() {
	f := r.f
	L, plan := r.learning()
	d := map[string]any{
		"recovery":        fmt.Sprintf("Mode %s, every buy sized ×%.2f (%s). %s", plan.Mode, plan.Scale, strings.Join(plan.Reasons, "; "), houseRule8Short),
		"outcome_learner": L.headline(),
	}
	if st := f.latestAudit(); st != nil {
		a := st.Audit
		var fixes []string
		for i, x := range a.LossDrivers {
			if i >= 4 {
				break
			}
			fixes = append(fixes, fmt.Sprintf("%s (%s): %s", x.Coin, strings.ReplaceAll(x.RootCause, "_", " "), x.Fix))
		}
		d["latest_loss_audit"] = map[string]any{"cycle": st.CycleID, "summary": a.Summary, "patterns": a.Patterns, "fixes": fixes}
	}
	f.store.SetState("learning_digest", d)
}

const houseRule8Short = "Losses are recovered by process: keep taking positive-EV trades at this size; never pick or size a trade to win a loss back."

// recoveryNote is the PM's recovery brief.
func (r *cycleRun) recoveryNote() string {
	_, plan := r.learning()
	var b strings.Builder
	fmt.Fprintf(&b, "RECOVERY DECIDER: mode %s, size scale ×%.2f (%s).", plan.Mode, plan.Scale, strings.Join(plan.Reasons, "; "))
	if plan.TradesToRecover > 0 {
		fmt.Fprintf(&b, " At about ₹%.0f expected per trade, roughly %.0f positive-EV trades close the ₹%.0f gap: breadth recovers a loss, size does not.", plan.ExpectedPerTradeINR*plan.Scale, plan.TradesToRecover, plan.LossToRecoverINR)
	}
	b.WriteString(" The sizing calculator already includes this scale and each idea's learned multiple (decider_note). Keep proposing every positive-EV idea; never choose or size a trade to win a loss back (house rule 8). The Loss Auditor's latest findings are in your briefing: do not repeat the patterns it names.")
	if len(plan.OpenLosers) > 0 {
		var ls []string
		for _, lv := range plan.OpenLosers {
			ls = append(ls, fmt.Sprintf("%s %+.2f%% (%s)", lv.Coin, lv.UnrealizedPct, lv.Verdict))
		}
		b.WriteString(" Losing positions: " + strings.Join(ls, "; ") + ".")
	}
	return b.String()
}

// auditNote tells approvers how to use the learning loop.
func (r *cycleRun) auditNote() string {
	_, plan := r.learning()
	return fmt.Sprintf(`LOSS AUDIT & LEARNING: your briefing has the Loss Auditor's latest audit, the Recovery Decider's plan (mode %s, size scale ×%.2f), the outcome learner and every approver's track record, yours included.
- Check each proposal against the audit's approver checks and patterns. If it repeats a named loss pattern, say which and respond through size within the size policy; reject only if the audit shows that pattern lost money over several trades and the house EV does not already price it.
- Each BUY's calculator size already includes the recovery scale and its learned multiple (sizing_calculator.decider_note and learning), and for an add it is the room left after the holding (held_inr). The Risk Allocator and the risk engine have already fitted it to the stress, VaR, exposure and position limits. Do not cut again for the same drawdown, the same learned pattern, whole-position size or portfolio capacity, and do not impose caps (cluster caps, concentration caps) that are not among the firm's limits.
- A buy that counts on an exit cleared this cycle (control check "paired exits") is re-checked at fill if you reject that exit; rule on the pair consistently.
- Use your track record: rejections whose counterfactual made money mean you are too strict; approvals that lose on average mean you are too loose.
- A loss is never a reason to stop adding positive-EV trades (house rule 8).`, plan.Mode, plan.Scale)
}

// LearningView is the learning loop for the dashboard.
func (f *Firm) LearningView() map[string]any {
	eps := f.episodes()
	L := trainLearner(eps)
	out := map[string]any{"recovery": f.recoveryPlan(), "learner": L.summary(), "approvers": f.approverRecords(eps)}
	if st := f.latestAudit(); st != nil {
		out["audit"] = st
	}
	return out
}

func mockLossAudit(dossier map[string]any, plan *recoveryPlan) any {
	var drivers []map[string]any
	if cs, ok := dossier["closed_positions"].([]map[string]any); ok {
		for _, c := range cs {
			if c["result"] != "LOSS" {
				continue
			}
			drivers = append(drivers, map[string]any{"coin": c["coin"], "ref": fmt.Sprintf("trades %v", c["trade_ids"]), "root_cause": "normal_variance",
				"what_went_wrong": fmt.Sprintf("Exited via %v at %+.2fR against an expected %+.2fR.", c["exit_reason"], c["realised_r"], c["house_expected_r"]),
				"evidence":        []string{fmt.Sprintf("residual %+.2fR", c["residual_r"])}, "avoidable": "no", "severity": "low", "fix": "Keep sizing from the calculator; no process change indicated by one trade."})
		}
	}
	var open []map[string]any
	if os, ok := dossier["open_losing_positions"].([]map[string]any); ok {
		for _, o := range os {
			open = append(open, map[string]any{"coin": o["coin"], "verdict": "hold", "reason": "Stop and time stop manage the remaining trade."})
		}
	}
	if drivers == nil {
		drivers = []map[string]any{}
	}
	if open == nil {
		open = []map[string]any{}
	}
	return map[string]any{"summary": fmt.Sprintf("Losses so far look like variance on positive-EV trades. Recovery mode %s at ×%.2f.", plan.Mode, plan.Scale),
		"loss_drivers": drivers, "patterns": []string{}, "approver_checks": []string{"Check the learner's multiple on every BUY and cite it when cutting size."},
		"pm_guidance": []string{"Keep proposing every positive-EV idea at calculator size."}, "open_positions": open,
		"recovery_plan": []string{"Recover through breadth of positive-EV trades at the decider's size."}, "confidence": 40}
}
