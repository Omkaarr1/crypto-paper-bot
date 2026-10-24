package firm

import (
	"fmt"
	"math"
	"strings"
	"time"

	"cryptofirm/internal/market"
	"cryptofirm/internal/model"
)

// computeEconomics fills reward/risk, expected value and break-even fields.
// With the math desk's statistics available, EV uses all three endings of a
// trade (target, stop, time exit): the PM's probability is the chance of the
// target, and the rest is split between stop and time exit as the
// statistics say. Without them it falls back to the two-outcome formula.
func computeEconomics(p *model.Proposal) {
	if p.Action != "BUY" || p.EntryUSDT <= 0 {
		return
	}
	gain := (p.TargetUSDT - p.EntryUSDT) / p.EntryUSDT * 100
	loss := (p.EntryUSDT - p.StopUSDT) / p.EntryUSDT * 100
	if loss > 0 {
		p.RewardRisk = round2(gain / loss)
	}
	p.RiskINR = round2(p.SizeINR * loss / 100)
	sShare, nShare, tret := 1.0, 0.0, 0.0
	if o := proposalOutcomes(p); o != nil && o.PStop+o.PTimeout > 0 {
		sShare, nShare, tret = o.PStop/(o.PStop+o.PTimeout), o.PTimeout/(o.PStop+o.PTimeout), o.TimeoutRet
	}
	rest := 1 - p.WinProb
	cost := sheetCost(p.Math)
	p.EVPct = round2(p.WinProb*gain - rest*sShare*loss + rest*nShare*tret - cost)
	p.BreakEvenProb = round2(breakEven3(gain, loss, tret, sShare, nShare, cost))
	p.BreakEvenStopOnly = round2((loss + cost) / (gain + loss))
}

// proposalOutcomes is the best three-outcome description of a proposal: the
// forecast consensus at these levels if any, else the math desk's statistics.
func proposalOutcomes(p *model.Proposal) *model.OutcomeProbs {
	if p.Consensus != nil {
		return p.Consensus
	}
	if p.Math != nil && p.Math.TargetPct > 0 {
		o := mathOutcomes(p.Math)
		return &o
	}
	return nil
}

// mathOutcomes mirrors Firm.outcomeProbs without fees for package-level use.
func mathOutcomes(m *model.MathSheet) model.OutcomeProbs {
	pT := blendProb(m.EmpProbTarget, m.SetupTargetFirst, m.SetupSamples, m.MCProbTarget)
	pS := blendProb(m.EmpProbStop, m.SetupStopFirst, m.SetupSamples, m.MCProbStop)
	pN := math.Max(0, 1-pT-pS)
	ev := blendEV(m.EVPctHist, m.SetupEVPct, m.SetupSamples, m.EVPctMC)
	r := 0.0
	if pN > 0.01 {
		r = (ev - pT*m.TargetPct + pS*m.StopPct) / pN
	}
	r = math.Max(-m.StopPct, math.Min(m.TargetPct, r))
	return model.OutcomeProbs{PTarget: pT, PStop: pS, PTimeout: pN, TimeoutRet: r, EVPct: m.OpportunityScore}
}

func round2(x float64) float64 { return math.Round(x*100) / 100 }

// riskEngine applies the hard pre-trade limits. It may shrink a buy but
// never grow it. It returns false if the proposal is rejected. freed is the
// number of full exits already cleared this cycle: their slots go to buys,
// and execution re-checks the count at fill in case an exit does not happen.
func (f *Firm) riskEngine(p *model.Proposal, snap *market.Snapshot, l *Ledger, pending map[string]float64, freed int) bool {
	c := f.cfg
	pendingBuys, pendingPositions := 0.0, 0
	for coin, v := range pending {
		pendingBuys += v
		if l.Positions[coin] == nil {
			pendingPositions++
		}
	}
	eq := l.Equity()
	add := func(name, result, detail string) {
		p.Checks = append(p.Checks, model.Check{Agent: "risk_engine", Name: name, Result: result, Detail: detail})
	}
	fail := func(name, detail string) bool {
		add(name, "fail", detail)
		p.Status, p.StatusReason = "rejected", "Risk engine: "+detail
		return false
	}
	cd := snap.Coins[p.Coin]
	if cd == nil {
		return fail("market data", "no fresh market data for "+p.Coin)
	}
	if age := time.Since(cd.UpdatedAt); age > 15*time.Minute {
		return fail("market data", fmt.Sprintf("market data is %s old", age.Round(time.Second)))
	}
	add("market data", "pass", fmt.Sprintf("fresh data, last %.6g USDT", cd.PriceUSDT))

	if p.Action == "SELL" {
		pos := l.Positions[p.Coin]
		if pos == nil || pos.Qty <= 0 {
			return fail("position exists", "the firm holds no "+p.Coin)
		}
		if p.SellFraction <= 0 || p.SellFraction > 1 {
			p.SellFraction = 1
		}
		add("position exists", "pass", fmt.Sprintf("holding %.6g %s, selling %.0f%%", pos.Qty, p.Coin, p.SellFraction*100))
		p.CurrentINR = round2(pos.ValueINR * p.SellFraction)
		p.Risk = f.riskImpact(p, p.CurrentINR, snap, l, pending)
		add("portfolio VaR", "pass", fmt.Sprintf("selling cuts 1-day book VaR95 from ₹%.0f to ₹%.0f", p.Risk.BookVaRBeforeINR, p.Risk.BookVaRAfterINR))
		return true
	}

	// BUY checks
	if dd := l.drawdownPct(); dd >= c.MaxDrawdownPct {
		return fail("drawdown kill-switch", fmt.Sprintf("drawdown %.2f%% ≥ limit %.1f%%: new buying halted", dd, c.MaxDrawdownPct))
	}
	add("drawdown kill-switch", "pass", fmt.Sprintf("drawdown %.2f%% < %.1f%%", l.drawdownPct(), c.MaxDrawdownPct))
	if d := l.dailyPnLPct(); d <= -c.DailyLossLimitPct {
		return fail("daily loss limit", fmt.Sprintf("today's P&L %.2f%% breaches −%.1f%%", d, c.DailyLossLimitPct))
	}
	add("daily loss limit", "pass", fmt.Sprintf("today's P&L %.2f%%", l.dailyPnLPct()))
	if l.Desk[p.Coin] != nil {
		return fail("trend desk book", p.Coin+" is held by the Trend Desk; the committee does not trade the desk's coins")
	}
	if c.TrendFilter {
		if ok, detail := f.trendGate(p.Coin); !ok {
			return fail("trend filter", detail)
		} else {
			add("trend filter", "pass", detail)
		}
	}

	if !(p.StopUSDT > 0 && p.StopUSDT < p.EntryUSDT && p.TargetUSDT > p.EntryUSDT) {
		return fail("stop/target geometry", fmt.Sprintf("need stop < entry < target (stop %.6g, entry %.6g, target %.6g)", p.StopUSDT, p.EntryUSDT, p.TargetUSDT))
	}
	stopPct := (p.EntryUSDT - p.StopUSDT) / p.EntryUSDT * 100
	if stopPct < c.MinStopPct || stopPct > c.MaxStopPct {
		return fail("stop distance", fmt.Sprintf("stop distance %.2f%% outside %.1f–%.1f%%", stopPct, c.MinStopPct, c.MaxStopPct))
	}
	add("stop/target geometry", "pass", fmt.Sprintf("stop −%.2f%%, target +%.2f%%", stopPct, (p.TargetUSDT-p.EntryUSDT)/p.EntryUSDT*100))
	// Latency bandwidth: the levels must sit well outside the price noise
	// expected while the firm decides and executes.
	lat := f.expectedLatency()
	hourlyVol := cd.ATRPct / 1.25 // ATR-based fallback for hourly σ
	if p.Math != nil && p.Math.HourlyVolPct > 0 {
		hourlyVol = p.Math.HourlyVolPct
	}
	noise := hourlyVol * math.Sqrt(lat/60)
	tgtPct := (p.TargetUSDT - p.EntryUSDT) / p.EntryUSDT * 100
	if stopPct < c.LatencySigmas*noise || tgtPct < c.LatencySigmas*noise {
		return fail("latency bandwidth", fmt.Sprintf("decision-to-execution takes ~%.0f min, worth ±%.2f%% of noise (1σ); stop −%.2f%% / target +%.2f%% must both exceed %.0fσ = %.2f%%", lat, noise, stopPct, tgtPct, c.LatencySigmas, c.LatencySigmas*noise))
	}
	add("latency bandwidth", "pass", fmt.Sprintf("~%.0f min to execute ≈ ±%.2f%% noise; stop −%.2f%% and target +%.2f%% are %.1fσ and %.1fσ away", lat, noise, stopPct, tgtPct, stopPct/noise, tgtPct/noise))
	if drift := math.Abs(p.EntryUSDT-cd.PriceUSDT) / cd.PriceUSDT * 100; drift > 2 {
		return fail("entry vs market", fmt.Sprintf("entry %.6g is %.2f%% away from market %.6g", p.EntryUSDT, drift, cd.PriceUSDT))
	}
	if p.RewardRisk < c.MinRewardRisk {
		return fail("reward-to-risk", fmt.Sprintf("R:R %.2f below minimum %.2f", p.RewardRisk, c.MinRewardRisk))
	}
	add("reward-to-risk", "pass", fmt.Sprintf("R:R %.2f ≥ %.2f", p.RewardRisk, c.MinRewardRisk))
	// Expected value is judged objectively: the forecast consensus when the PM
	// trades at the desk's levels, otherwise the math desk's statistics at the
	// PM's own levels — always with all three endings (target, stop, time
	// exit) and after fees. The PM's own estimate is shown alongside.
	costPct := sheetCost(p.Math)
	if o := proposalOutcomes(p); o != nil {
		src := "math desk statistics at these levels"
		if p.Consensus != nil {
			src = "forecast consensus"
		}
		if o.EVPct <= 0 {
			return fail("expected value", fmt.Sprintf("%s gives EV %+.2f%% after %.2f%% round-trip costs (target %.0f%%, stop %.0f%%, time exit %.0f%% at %+.2f%%); PM estimate %+.2f%%",
				src, o.EVPct, costPct, o.PTarget*100, o.PStop*100, o.PTimeout*100, o.TimeoutRet, p.EVPct))
		}
		add("expected value", "pass", fmt.Sprintf("%s: EV %+.2f%% per trade after %.2f%% round-trip costs (target %.0f%%, stop %.0f%%, time exit %.0f%% at %+.2f%%); PM estimate %.0f%% target-first, EV %+.2f%%",
			src, o.EVPct, costPct, o.PTarget*100, o.PStop*100, o.PTimeout*100, o.TimeoutRet, p.WinProb*100, p.EVPct))
	} else {
		if p.EVPct <= costPct {
			return fail("expected value", fmt.Sprintf("EV %.2f%% does not cover round-trip costs of %.2f%%", p.EVPct, costPct))
		}
		add("expected value", "pass", fmt.Sprintf("EV %+.2f%% per trade (break-even win rate %.0f%%, PM estimate %.0f%%)", p.EVPct, p.BreakEvenProb*100, p.WinProb*100))
	}

	_, held := l.Positions[p.Coin]
	if open := l.openPositions() + pendingPositions - freed; !held && open >= c.MaxOpenPositions {
		detail := fmt.Sprintf("%d open positions (max %d)", open, c.MaxOpenPositions)
		if freed > 0 {
			detail += fmt.Sprintf(", counting %d full exit(s) cleared this cycle", freed)
		}
		return fail("max positions", detail)
	}

	size := p.SizeINR
	adjust := func(name string, cap float64, detail string) {
		if size > cap {
			size = math.Max(0, cap)
			add(name, "adjusted", detail+fmt.Sprintf(" → size capped to ₹%.0f", size))
		} else {
			add(name, "pass", detail)
		}
	}
	// The risk budget shrinks with the Recovery Decider's factor (never grows),
	// and an add is judged on the whole position: after it fills, everything
	// already held carries the add's stop.
	existing := 0.0
	if pos := l.Positions[p.Coin]; pos != nil {
		existing = pos.ValueINR
	}
	factor := 1.0
	if p.Sizing != nil && p.Sizing.DeciderFactor > 0 {
		factor = math.Min(1, p.Sizing.DeciderFactor)
	}
	budget := eq * c.MaxRiskPerTradePct / 100 * factor
	riskDetail := fmt.Sprintf("max loss at stop ≤ %.1f%% of equity (₹%.0f)", c.MaxRiskPerTradePct, budget)
	if factor < 1 {
		riskDetail = fmt.Sprintf("max loss at stop ≤ %.1f%% of equity × Recovery Decider %.2f (%s) = ₹%.0f", c.MaxRiskPerTradePct, factor, p.Sizing.DeciderNote, budget)
	}
	if existing > 0 {
		riskDetail += fmt.Sprintf(" for the whole position: the ₹%.0f already held takes the add's stop", existing)
	}
	// Risk is what can still be lost: measured from today's marks, because a
	// holding's unrealised profit or loss is already in equity.
	riskDetail += "; measured from the current price, not the cost basis (unrealised P&L is already in equity)"
	adjust("risk per trade", budget/(stopPct/100)-existing, riskDetail)
	adjust("position cap", eq*c.MaxPositionPct/100-existing, fmt.Sprintf("position ≤ %.0f%% of equity (₹%.0f, already ₹%.0f)", c.MaxPositionPct, eq*c.MaxPositionPct/100, existing))
	adjust("gross exposure", eq*c.MaxExposurePct/100-l.grossExposure()-pendingBuys, fmt.Sprintf("exposure ≤ %.0f%% of equity (both books, the Trend Desk's ₹%.0f included)", c.MaxExposurePct, l.deskGross()))
	adjust("cash available", (l.Cash-pendingBuys)*0.995, fmt.Sprintf("cash ₹%.0f, earmarked ₹%.0f", l.Cash, pendingBuys))
	if size < c.MinOrderINR {
		return fail("minimum order", fmt.Sprintf("size ₹%.0f below the minimum ₹%.0f", size, c.MinOrderINR))
	}

	// Portfolio-level limits: 1-day 95% VaR of the whole book after the trade
	// (historical simulation) and a BTC −10% stress scenario through betas.
	ri := f.riskImpact(p, size, snap, l, pending)
	shrunk := false
	for i := 0; i < 20 && size >= c.MinOrderINR && (ri.BookVaRAfterPct > c.MaxPortfolioVaRPct || ri.StressBTC10Pct > c.MaxStressLossPct); i++ {
		size *= 0.85
		shrunk = true
		ri = f.riskImpact(p, size, snap, l, pending)
	}
	if size < c.MinOrderINR {
		return fail("portfolio VaR / stress", fmt.Sprintf("book VaR95 %.2f%% (limit %.1f%%) or BTC −10%% stress %.2f%% (limit %.1f%%) cannot be met at the minimum size", ri.BookVaRAfterPct, c.MaxPortfolioVaRPct, ri.StressBTC10Pct, c.MaxStressLossPct))
	}
	detail := fmt.Sprintf("1-day book VaR95 ₹%.0f → ₹%.0f (%.2f%% of equity, limit %.1f%%); marginal VaR ₹%.0f; corr with book %.2f", ri.BookVaRBeforeINR, ri.BookVaRAfterINR, ri.BookVaRAfterPct, c.MaxPortfolioVaRPct, ri.MarginalVaRINR, ri.CorrWithBook)
	stress := fmt.Sprintf("BTC −10%% shock costs ₹%.0f (%.2f%% of equity, limit %.1f%%); β to BTC %.2f; all coins −20%% costs ₹%.0f", -ri.StressBTC10INR, ri.StressBTC10Pct, c.MaxStressLossPct, ri.BetaToBTC, -ri.StressCrash20INR)
	if shrunk {
		add("portfolio VaR", "adjusted", detail+fmt.Sprintf(" → size cut to ₹%.0f", size))
	} else {
		add("portfolio VaR", "pass", detail)
	}
	add("stress test", "pass", stress)
	add("loss at stop", "pass", fmt.Sprintf("₹%.0f at the stop (%.2f%% of equity) incl. fees; ₹%.0f if the stop gaps 50%% further; position VaR95 ₹%.0f / ES95 ₹%.0f", ri.LossAtStopINR, ri.LossAtStopPct, ri.GapLossINR, ri.PositionVaR95INR, ri.PositionES95INR))
	p.Risk = ri
	p.CurrentINR = round2(size)
	p.RiskINR = round2(size * stopPct / 100)
	return true
}

// complianceMonitor applies the firm's policy rules.
func (f *Firm) complianceMonitor(p *model.Proposal, snap *market.Snapshot, l *Ledger, cycleCoins map[string]string, fc *model.Forecast) bool {
	add := func(name, result, detail string) {
		p.Checks = append(p.Checks, model.Check{Agent: "compliance_monitor", Name: name, Result: result, Detail: detail})
	}
	fail := func(name, detail string) bool {
		add(name, "fail", detail)
		p.Status, p.StatusReason = "rejected", "Compliance: "+detail
		return false
	}
	for _, r := range f.cfg.RestrictedCoins {
		if r == p.Coin {
			return fail("restricted list", p.Coin+" is on the restricted list")
		}
	}
	add("restricted list", "pass", p.Coin+" not restricted")
	// MAX_TRADES_PER_DAY = 0 means no daily limit.
	if max := f.cfg.MaxTradesPerDay; max > 0 && l.TradesToday >= max {
		return fail("daily trade limit", fmt.Sprintf("%d trades today (max %d)", l.TradesToday, max))
	} else if max > 0 {
		add("daily trade limit", "pass", fmt.Sprintf("%d of %d trades used today", l.TradesToday, max))
	} else {
		add("daily trade limit", "pass", fmt.Sprintf("%d trades today (no daily limit)", l.TradesToday))
	}
	if prev, ok := cycleCoins[p.Coin]; ok && prev != p.Action {
		return fail("wash-trade check", "opposite-side order on "+p.Coin+" in the same cycle")
	}
	add("wash-trade check", "pass", "no opposite order this cycle")
	if p.Action == "BUY" {
		if t, ok := l.LastStopOut[p.Coin]; ok && time.Since(t) < f.cfg.StopCooldown {
			return fail("stop-out cooldown", fmt.Sprintf("%s stopped out %s ago (cooldown %s)", p.Coin, time.Since(t).Round(time.Minute), f.cfg.StopCooldown))
		}
		add("stop-out cooldown", "pass", "no recent stop-out")
		if d, ok := f.delistingOf(p.Coin); ok {
			return fail("delisting", fmt.Sprintf("Binance will delist %s from spot on %s (%q, announced %s)", p.Coin, d.Date, d.Title, d.Announced.In(ist).Format("02 Jan")))
		}
		add("delisting", "pass", "no Binance spot delisting announced for "+p.Coin)
		if cd := snap.Coins[p.Coin]; cd != nil && len(cd.DataIssues) > 0 {
			return fail("data quality", "unreliable data: "+cd.DataIssues[0])
		}
		add("data quality", "pass", "data quality checks clean")
		if cd := snap.Coins[p.Coin]; cd != nil && cd.QuoteVol24h < f.cfg.MinVolumeUSDT {
			return fail("liquidity policy", fmt.Sprintf("24h volume $%.2fM below policy minimum $%.2fM", cd.QuoteVol24h/1e6, f.cfg.MinVolumeUSDT/1e6))
		}
		add("liquidity policy", "pass", "24h volume above policy minimum")
		if panelVeto(fc) {
			return fail("panel gate", panelGateText(fc))
		}
		add("panel gate", "pass", panelGateText(fc))
	}
	return true
}

// limitsView is the risk-limit utilisation shown to entitled agents.
func (f *Firm) limitsView(l *Ledger) map[string]any {
	eq := l.Equity()
	exp := 0.0
	if eq > 0 {
		exp = l.grossExposure() / eq * 100
	}
	return map[string]any{
		"max_risk_per_trade_pct": f.cfg.MaxRiskPerTradePct,
		"max_position_pct":       f.cfg.MaxPositionPct,
		"max_exposure_pct":       f.cfg.MaxExposurePct,
		"current_exposure_pct":   round2(exp),
		"max_open_positions":     f.cfg.MaxOpenPositions,
		"open_positions":         l.openPositions(),
		"desk_positions":         len(l.Desk),
		"min_reward_risk":        f.cfg.MinRewardRisk,
		"committee_stop_distance_pct": fmt.Sprintf("%.1f–%.1f (committee proposals only; the rules book's trailing stops sit %.0f daily ranges away by design, and their size holds the loss at the stop to %.1f%% of equity)",
			f.cfg.MinStopPct, f.cfg.MaxStopPct, f.cfg.TrendATRMult, f.cfg.TrendRiskPct),
		"max_drawdown_pct":       f.cfg.MaxDrawdownPct,
		"current_drawdown_pct":   round2(l.drawdownPct()),
		"daily_loss_limit_pct":   f.cfg.DailyLossLimitPct,
		"today_pnl_pct":          round2(l.dailyPnLPct()),
		"min_order_inr":          f.cfg.MinOrderINR,
		"fee_rate_pct":           f.cfg.FeeRate * 100,
		"max_slippage_bps":       f.cfg.MaxSlippageBps,
		"trades_today":           l.TradesToday,
		"max_trades_per_day":     tradeLimit(f.cfg.MaxTradesPerDay),
		"rules_book_mandate":     f.deskMandate(),
		"rules_book_event_check": f.vetoSummary(),
		"trend_filter":           f.trendFilterView(),
	}
}

// deskMandate is the Trend Desk's standing mandate and limits.
func (f *Firm) deskMandate() any {
	c := f.cfg
	if !c.TrendDesk {
		return "off"
	}
	return map[string]any{"approval": "pre-approved rules (one council): the approval chain does not review rules trades; the Event Risk Officer checks each for hard news",
		"stops":  fmt.Sprintf("trailing (chandelier) %.0f daily ranges from the best close, often 15-40%% away; the committee's %.1f-%.1f%% stop range does not apply: each trade's size holds the loss at its initial stop to %.1f%% of equity", c.TrendATRMult, c.MinStopPct, c.MaxStopPct, c.TrendRiskPct),
		"shorts": c.TrendShorts, "risk_per_trade_pct": c.TrendRiskPct, "max_positions": c.TrendMaxPositions,
		"max_weight_pct": c.TrendMaxWeightPct, "btc_regime_sleeve": c.BTCRegime, "btc_regime_alloc_pct": c.BTCRegimeAllocPct}
}

// trendFilterView is the committee's trend filter and the BTC regime it reads now.
func (f *Firm) trendFilterView() any {
	if !f.cfg.TrendFilter {
		return "off"
	}
	f.trend.mu.Lock()
	regime := strings.ReplaceAll(f.trend.regime, "_", "-")
	f.trend.mu.Unlock()
	if regime == "" {
		regime = "unknown (no trend data yet)"
	}
	return map[string]any{"rule": "a committee BUY needs the coin above its 30-day EMA and a BTC regime (10d/30d EMA of hourly closes) that is not risk-off",
		"btc_regime_now": regime}
}

// confirm is the trade-confirmation analyst's arithmetic check of an
// execution record.
func (f *Firm) confirm(o *model.Order) (bool, string) {
	if o.Status == "rejected" {
		return true, "rejected order: nothing to settle"
	}
	var issues []string
	if o.FilledQty <= 0 || o.AvgPriceUSDT <= 0 || o.AvgPriceINR <= 0 {
		issues = append(issues, "missing quantity or price")
	}
	if math.Abs(o.FilledQty*o.AvgPriceINR-o.NotionalINR) > 0.01+1e-9*o.NotionalINR {
		issues = append(issues, fmt.Sprintf("qty × price %.4f ≠ notional %.4f", o.FilledQty*o.AvgPriceINR, o.NotionalINR))
	}
	if math.Abs(o.NotionalINR*f.cfg.FeeRate-o.FeeINR) > 0.01 {
		issues = append(issues, fmt.Sprintf("fee %.4f ≠ %.2f%% × notional", o.FeeINR, f.cfg.FeeRate*100))
	}
	if o.USDTINR > 0 && math.Abs(o.AvgPriceUSDT*o.USDTINR-o.AvgPriceINR) > 1e-6*o.AvgPriceINR {
		issues = append(issues, "INR price ≠ USDT price × FX rate")
	}
	if o.SlippageBps > o.MaxSlippageBps+1e-6 {
		issues = append(issues, fmt.Sprintf("slippage %.2f bps beyond limit %.0f", o.SlippageBps, o.MaxSlippageBps))
	}
	if math.Abs(o.DelayCostINR+o.SlipCostINR+o.FeeINR-o.ImplShortfall) > 0.01 {
		issues = append(issues, "implementation shortfall components do not add up")
	}
	if len(issues) > 0 {
		return false, strings.Join(issues, "; ")
	}
	return true, "qty × price = notional ✓ · fee = rate × notional ✓ · INR = USDT × FX ✓ · slippage within limit ✓ · shortfall adds up ✓"
}

func (f *Firm) unsettledOrders() []model.Order {
	all, _ := f.store.ListOrders(0, 1000)
	var out []model.Order
	for _, o := range all {
		if !o.Settled && o.Status != "rejected" {
			out = append(out, o)
		}
	}
	return out
}

// pnlCheck is the P&L controller's independent verification of the book.
func (f *Firm) pnlCheck() map[string]any {
	l := f.book()
	trades, _ := f.store.ListTrades(100000)
	sum, attrGap := 0.0, 0.0
	for _, t := range trades {
		sum += t.PnLINR
		attrGap += math.Abs(t.MarketPnLINR - t.ExecCostINR - t.FeesINR + t.FundingINR - t.PnLINR)
	}
	// Funding on open shorts is realised when paid but joins a trade only
	// when the short is covered.
	openFunding := 0.0
	for _, p := range l.Desk {
		openFunding += p.FundingINR
	}
	identity := l.Equity() - l.StartingCapital - l.RealizedINR - l.unrealized()
	var breaks []string
	if math.Abs(identity) > 0.05 {
		breaks = append(breaks, fmt.Sprintf("equity − capital − realised − unrealised = ₹%.4f", identity))
	}
	if math.Abs(sum+openFunding-l.RealizedINR) > 0.05 {
		breaks = append(breaks, fmt.Sprintf("closed trades sum ₹%.2f + funding on open shorts ₹%.2f vs book realised ₹%.2f", sum, openFunding, l.RealizedINR))
	}
	if attrGap > 0.05 {
		breaks = append(breaks, fmt.Sprintf("P&L attribution off by ₹%.4f", attrGap))
	}
	return map[string]any{
		"equity_inr": round2(l.Equity()), "starting_capital_inr": l.StartingCapital, "realized_inr": round2(l.RealizedINR),
		"unrealized_inr": round2(l.unrealized()), "identity_gap_inr": round2(identity), "closed_trades_sum_inr": round2(sum),
		"attribution_gap_inr": round2(attrGap), "open_short_funding_inr": round2(openFunding), "breaks": len(breaks), "details": breaks,
	}
}

// freshnessGate re-prices a CIO-approved order against the live market just
// before it is sent. Analysis takes minutes; an order whose premise has
// already played out ("a trade in the past") must not be executed.
func (f *Firm) freshnessGate(p *model.Proposal, live float64) (bool, string) {
	age := time.Since(p.CreatedAt)
	if age > f.cfg.OrderTTL {
		return false, fmt.Sprintf("decision is %s old (time-to-live %s)", age.Round(time.Second), f.cfg.OrderTTL)
	}
	if p.Action == "SELL" {
		return true, fmt.Sprintf("exit approved %s ago; live price %.6g", age.Round(time.Second), live)
	}
	if live <= p.StopUSDT {
		return false, fmt.Sprintf("live price %.6g is already through the stop %.6g: the trade is in the past", live, p.StopUSDT)
	}
	if live >= p.TargetUSDT {
		return false, fmt.Sprintf("live price %.6g already reached the target %.6g: the opportunity is in the past", live, p.TargetUSDT)
	}
	stopDist := p.EntryUSDT - p.StopUSDT
	drift := live - p.EntryUSDT
	if drift > f.cfg.MaxDriftOfStop*stopDist {
		return false, fmt.Sprintf("price ran %+.3f%% since the decision, more than %.0f%% of the stop distance: chasing is not allowed", drift/p.EntryUSDT*100, f.cfg.MaxDriftOfStop*100)
	}
	gain := (p.TargetUSDT - live) / live * 100
	loss := (live - p.StopUSDT) / live * 100
	rr := gain / loss
	ev := 0.0
	if o := proposalOutcomes(p); o != nil {
		ev = o.PTarget*gain - o.PStop*loss + o.PTimeout*o.TimeoutRet
	} else {
		ev = p.WinProb*gain - (1-p.WinProb)*loss
	}
	if rr < f.cfg.MinRewardRisk*0.9 {
		return false, fmt.Sprintf("live reward-to-risk %.2f fell below %.2f", rr, f.cfg.MinRewardRisk*0.9)
	}
	ev -= sheetCost(p.Math)
	if ev <= 0 {
		return false, fmt.Sprintf("live expected value %+.2f%% after costs is no longer positive", ev)
	}
	return true, fmt.Sprintf("decided %s ago; live %.6g vs decision %.6g (%+.3f%%); live R:R %.2f, EV %+.2f%%", age.Round(time.Second), live, p.EntryUSDT, drift/p.EntryUSDT*100, rr, ev)
}

// edgeProb is the objective probability that the target trades first
// (unconditional: the time exit is a third outcome), from the consensus or the
// math desk's statistics; the PM's estimate only when neither exists.
func edgeProb(p *model.Proposal) float64 {
	if o := proposalOutcomes(p); o != nil {
		return o.PTarget
	}
	return p.WinProb
}

// tradeLimit shows the daily trade limit to agents; 0 means none.
func tradeLimit(n int) any {
	if n <= 0 {
		return "no limit"
	}
	return n
}
