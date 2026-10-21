package firm

import (
	"fmt"
	"math"
	"strings"

	"cryptofirm/internal/model"
)

// ---------- risk desk: deterministic ----------
//
// The market and liquidity risk analysts read numbers the firm has already
// computed (the risk engine's fitted impact, the order book, the quant desk's
// measures) and classify each proposal by rule. Nobody recomputes them, and
// the CRO has their views as soon as the hard checks pass.

// marketRiskView rates a proposal's price, volatility and correlation risk.
func (r *cycleRun) marketRiskView(p *model.Proposal) riskAssess {
	c := r.f.cfg
	as := riskAssess{ProposalID: p.ID, RiskLevel: "low", Recommendation: "approve", SuggestedSize: p.CurrentINR}
	ri := p.Risk
	if ri == nil {
		as.Notes = []string{"no risk impact computed"}
		return as
	}
	if p.Action == "SELL" {
		as.SuggestedSize = 0
		as.Notes = []string{fmt.Sprintf("selling cuts book VaR95 from ₹%.0f to ₹%.0f", ri.BookVaRBeforeINR, ri.BookVaRAfterINR)}
		return as
	}
	stressUse, varUse := ri.StressBTC10Pct/math.Max(c.MaxStressLossPct, 0.01), ri.BookVaRAfterPct/math.Max(c.MaxPortfolioVaRPct, 0.01)
	var volRegime, downBeta, kurt float64
	if p.Math != nil && p.Math.Quant != nil {
		volRegime, downBeta, kurt = p.Math.Quant.VolRegime, p.Math.Quant.DownBetaBTC, p.Math.Quant.ExKurt
	}
	switch {
	case stressUse >= 0.9 || varUse >= 0.9 || (ri.CorrWithBook >= 0.85 && volRegime >= 1.35):
		as.RiskLevel = "high"
	case stressUse >= 0.75 || varUse >= 0.75 || ri.CorrWithBook >= 0.75 || volRegime >= 1.35 || downBeta >= 2.5:
		as.RiskLevel = "medium"
	}
	as.Notes = []string{
		fmt.Sprintf("loss at stop ₹%.0f (%.2f%% of equity), ₹%.0f if the stop gaps 50%%", ri.LossAtStopINR, ri.LossAtStopPct, ri.GapLossINR),
		fmt.Sprintf("book VaR95 ₹%.0f → ₹%.0f (%.2f%% of equity, %.0f%% of its limit); BTC −10%% stress %.2f%% of equity (%.0f%% of its limit)", ri.BookVaRBeforeINR, ri.BookVaRAfterINR, ri.BookVaRAfterPct, varUse*100, ri.StressBTC10Pct, stressUse*100),
		fmt.Sprintf("correlation with the book %.2f, β to BTC %.2f (down-market β %.2f), volatility regime ×%.2f, excess kurtosis %.1f", ri.CorrWithBook, ri.BetaToBTC, downBeta, volRegime, kurt),
		"the risk engine has already fitted this size to every hard limit",
	}
	return as
}

// liquidityRiskView rates whether the position can be entered and exited.
func (r *cycleRun) liquidityRiskView(p *model.Proposal) riskAssess {
	f := r.f
	as := riskAssess{ProposalID: p.ID, RiskLevel: "low", Recommendation: "approve", SuggestedSize: p.CurrentINR}
	cd := r.snap.Coins[p.Coin]
	if cd == nil {
		as.Notes = []string{"no order-book data"}
		return as
	}
	size := p.CurrentINR
	if p.Action == "SELL" {
		as.SuggestedSize = 0
	}
	exitDepth := cd.BidDepth1 * r.snap.USDTINR // what can be sold within 1% of mid
	ratio := 0.0
	if exitDepth > 0 {
		ratio = size / exitDepth
	}
	impact := 0.0
	if p.Math != nil && p.Math.Quant != nil && r.snap.USDTINR > 0 {
		impact = p.Math.Quant.Amihud * size / r.snap.USDTINR / 1e6
	}
	switch {
	case ratio >= 0.5:
		as.RiskLevel = "unacceptable"
	case ratio >= 0.2:
		as.RiskLevel = "high"
	case ratio >= 0.05 || cd.SpreadBps > 20:
		as.RiskLevel = "medium"
	}
	if p.Action == "BUY" && ratio > 0.2 {
		as.SuggestedSize = round2(0.2 * exitDepth)
		as.Recommendation = "reduce"
		if as.SuggestedSize < f.cfg.MinOrderINR {
			as.Recommendation = "reject"
		}
	}
	as.Notes = []string{fmt.Sprintf("size ₹%.0f is %.2f%% of the ₹%.0f bid depth within 1%% of mid; spread %.1f bps; estimated price impact %.4f%% (Amihud)", size, ratio*100, exitDepth, cd.SpreadBps, impact)}
	return as
}

// riskDesk has the risk analysts rate every proposal that passed the hard
// checks, by rule, and records their views for the approvers.
func (r *cycleRun) riskDesk(live []*model.Proposal) {
	f := r.f
	for _, id := range append(f.org.RoleIDs("market_risk"), f.org.RoleIDs("liquidity_risk")...) {
		out := &riskOut{}
		view := r.marketRiskView
		if strings.HasPrefix(id, "liquidity_risk") {
			view = r.liquidityRiskView
		}
		f.sysWork(id, r.c.ID, "Risk assessment", func() (string, string, error) {
			var b strings.Builder
			b.WriteString("| Proposal | Risk | Recommendation | Size ₹ | Notes |\n|---|---|---|---|---|\n")
			levels := map[string]int{}
			for _, p := range live {
				as := view(p)
				out.Assessments = append(out.Assessments, as)
				levels[as.RiskLevel]++
				p.RiskNotes = append(p.RiskNotes, fmt.Sprintf("%s: %s risk, %s (₹%.0f) — %s", f.agentName(id), as.RiskLevel, as.Recommendation, as.SuggestedSize, strings.Join(as.Notes, "; ")))
				fmt.Fprintf(&b, "| #%d %s %s | %s | %s | %.0f | %s |\n", p.ID, p.Action, p.Coin, as.RiskLevel, as.Recommendation, as.SuggestedSize, strings.Join(as.Notes, "; "))
			}
			var parts []string
			for _, lv := range []string{"unacceptable", "high", "medium", "low"} {
				if levels[lv] > 0 {
					parts = append(parts, fmt.Sprintf("%d %s", levels[lv], lv))
				}
			}
			out.Summary = fmt.Sprintf("%d proposal(s) rated: %s", len(live), strings.Join(parts, ", "))
			return out.Summary, b.String(), nil
		})
		r.riskViews[id] = out
	}
}
