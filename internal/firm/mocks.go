package firm

import (
	"fmt"
	"math"

	"cryptofirm/internal/market"
	"cryptofirm/internal/model"
)

// Mock outputs are used only when LLM_MODE=mock, so the whole firm can be
// exercised end to end without calling Claude. They derive from real data.

func stanceFor(cd *market.CoinData) (string, int) {
	switch {
	case cd.Score >= 60:
		return "bullish", int(50 + cd.Score/3)
	case cd.Score <= 40:
		return "bearish", int(50 + (100-cd.Score)/3)
	}
	return "neutral", 50
}

func mockMath(r *cycleRun, coins []string) any {
	var views []map[string]any
	for _, c := range coins {
		s := r.sheets[c]
		if s == nil {
			continue
		}
		views = append(views, map[string]any{"coin": c, "mechanical_view": s.Mechanical, "fair_win_probability": s.MCProbTarget,
			"recommended_stop_usdt": s.StopUSDT, "recommended_target_usdt": s.TargetUSDT, "max_size_pct_equity": math.Max(0, math.Min(20, s.HalfKelly*100)),
			"notes": []string{fmt.Sprintf("MC %.0f%% vs break-even %.0f%%", s.MCProbTarget*100, s.BreakEvenProb*100)}})
	}
	return map[string]any{"summary": "Mechanical edges are thin; size conservatively.", "views": views}
}

func mockPM(r *cycleRun) any {
	var props []map[string]any
	eq := r.f.book().Equity()
	for _, idea := range r.ideas {
		cd := r.snap.Coins[idea.Coin]
		fc := r.forecasts[idea.Coin]
		if idea.Direction != "long" || cd == nil || fc == nil || fc.Recommend != "buy" {
			continue
		}
		stop, target := r.f.atrLevels(cd)
		if m := r.sheets[idea.Coin]; m != nil {
			stop, target = m.StopUSDT, m.TargetUSDT
		}
		stopPct := (cd.PriceUSDT - stop) / cd.PriceUSDT
		size := math.Min(eq*0.015/stopPct, eq*0.2)
		props = append(props, map[string]any{"coin": idea.Coin, "action": "BUY", "size_inr": math.Round(size), "sell_fraction": 0,
			"entry_usdt": cd.PriceUSDT, "stop_loss_usdt": stop, "take_profit_usdt": target, "win_probability": mockProb(r.sheets[idea.Coin]),
			"time_horizon": "1-3 days", "rationale": "Forecast consensus recommends BUY; sized from the risk budget × confirmation multiple."})
	}
	return map[string]any{"summary": "Taking every consensus BUY.", "proposals": props}
}

func mockRisk(ps []*model.Proposal) any {
	var as []map[string]any
	for _, p := range ps {
		as = append(as, map[string]any{"proposal_id": p.ID, "risk_level": "medium", "recommendation": "approve", "suggested_size_inr": p.CurrentINR, "notes": []string{"Within limits"}})
	}
	return map[string]any{"summary": "Risk acceptable within limits.", "assessments": as}
}

func mockApproval(ps []*model.Proposal, agent string) any {
	var ds []map[string]any
	for _, p := range ps {
		dec, size := "approve", p.CurrentINR
		if agent == "cro" && p.Action == "BUY" {
			dec, size = "modify", math.Round(p.CurrentINR*0.9)
		}
		ds = append(ds, map[string]any{"proposal_id": p.ID, "decision": dec, "approved_size_inr": size, "comment": "Consistent with mandate and limits."})
	}
	return map[string]any{"summary": "Reviewed.", "decisions": ds}
}

func mockReport(title, headline string) func() any {
	return func() any {
		return map[string]any{"title": title, "headline": headline,
			"body":    "## Summary\n\nThe firm is operating within its risk framework. This report was generated in mock mode.",
			"bullets": []string{"Risk within limits", "Process followed", "Track record still short"}}
	}
}

func mockProb(m *model.MathSheet) float64 {
	if m == nil || m.MCProbTarget+m.MCProbStop == 0 {
		return 0.5
	}
	return math.Round(m.MCProbTarget/(m.MCProbTarget+m.MCProbStop)*100) / 100
}

func mockAnalyst(r *cycleRun, coins []string) any {
	var views []map[string]any
	for _, c := range coins {
		cd := r.snap.Coins[c]
		if cd == nil {
			continue
		}
		st, conf := stanceFor(cd)
		base := 0.3
		if m := r.sheets[c]; m != nil {
			base = r.f.outcomeProbs(m).PTarget
		}
		adj := (cd.Score - 50) / 500
		views = append(views, map[string]any{"coin": c, "stance": st, "confidence": conf,
			"key_points": []string{fmt.Sprintf("RSI(1h) %.1f, 4h trend %s", cd.RSI14, cd.Trend4h), fmt.Sprintf("24h change %+.2f%%", cd.Change24h)},
			"risks":      []string{fmt.Sprintf("ATR %.2f%% per hour", cd.ATRPct)}, "price_target_usdt": cd.PriceUSDT * (1 + 3*cd.ATRPct/100),
			"p_target_first": math.Max(0.02, math.Min(0.95, base+adj)), "time_exit_return_pct": cd.Change24h / 10})
	}
	return map[string]any{"summary": "Mixed tape: leaders hold trend while laggards chop.", "market_regime": "neutral", "views": views}
}

func mockSynthesis(r *cycleRun) any {
	var ideas []map[string]any
	for _, i := range r.ideas {
		ideas = append(ideas, map[string]any{"coin": i.Coin, "direction": i.Direction, "thesis": i.Coin + ": consensus edge with confirmed trend.",
			"conviction": i.Conviction, "catalysts": []string{"trend continuation"}, "invalidation": i.Invalidation,
			"target_usdt": i.TargetUSDT, "horizon_hours": i.HorizonHours, "evidence": i.Evidence})
	}
	var reviews []map[string]any
	for _, h := range r.held {
		reviews = append(reviews, map[string]any{"coin": h, "assessment": "hold", "reason": "thesis intact"})
	}
	return map[string]any{"summary": "Notes written for the consensus ideas.", "market_regime": "neutral", "ideas": ideas, "position_reviews": reviews, "rejected": []any{}}
}
