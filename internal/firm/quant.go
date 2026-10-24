package firm

import (
	"fmt"
	"math"
	"math/rand"
	"sort"

	"cryptofirm/internal/market"
	"cryptofirm/internal/model"
)

// ---------- Quant: similar-setup back-test ----------

// setupState is the pattern the quant desk matches on: trend, momentum and
// RSI zone on hourly candles.
type setupState struct {
	Above50   bool
	E20Over50 bool
	MACDPos   bool
	RSIZone   int
}

func rsiZone(r float64) int {
	switch {
	case r < 30:
		return 0
	case r < 45:
		return 1
	case r <= 65:
		return 2
	case r <= 75:
		return 3
	}
	return 4
}

const setupWarmup = 60

func setupStates(cs []market.Candle) []setupState {
	closes := market.Closes(cs)
	e20, e50 := market.EMA(closes, 20), market.EMA(closes, 50)
	rsi := market.RSISeries(closes, 14)
	mh := market.MACDHistSeries(closes)
	out := make([]setupState, len(cs))
	for i := range cs {
		out[i] = setupState{closes[i] > e50[i], e20[i] > e50[i], mh[i] > 0, rsiZone(rsi[i])}
	}
	return out
}

type passageStats struct {
	N, Target, Stop int
	Indep           int // samples whose windows do not overlap
	EVSum, EVSq     float64
	FwdSum, FwdUp   float64
}

// passage scans forward from start i: did the target or the stop trade
// first within h candles? A candle that trades both counts as a stop. A trade
// that hits neither exits at the time stop, valued at the close then.
func passage(cs []market.Candle, i int, sp, tp float64, h int) (hitT, hitS bool, out float64) {
	entry := cs[i].Close
	lo, hi := entry*(1-sp), entry*(1+tp)
	end := i + h
	if end >= len(cs) {
		end = len(cs) - 1
	}
	for j := i + 1; j <= end; j++ {
		if cs[j].Low <= lo {
			return false, true, -sp
		}
		if cs[j].High >= hi {
			return true, false, tp
		}
	}
	return false, false, cs[end].Close/entry - 1
}

func collect(cs []market.Candle, states []setupState, match func(setupState) bool, sp, tp float64, h int) passageStats {
	var ps passageStats
	free := 0 // next hour whose window does not overlap a counted one
	for i := setupWarmup; i+h < len(cs) && i+24 < len(cs); i++ {
		if !match(states[i]) {
			continue
		}
		ps.N++
		if i >= free {
			ps.Indep++
			free = i + h
		}
		t, s, out := passage(cs, i, sp, tp, h)
		ps.EVSq += out * out
		if t {
			ps.Target++
		}
		if s {
			ps.Stop++
		}
		ps.EVSum += out
		fwd := cs[i+24].Close/cs[i].Close - 1
		ps.FwdSum += fwd
		if fwd > 0 {
			ps.FwdUp++
		}
	}
	return ps
}

// setupBacktest asks "when the market looked like this before, how did the
// same stop/target trade do?" It relaxes the match until it has at least
// 20 historical examples, and compares against the unconditional baseline.
func setupBacktest(m *model.MathSheet, cs []market.Candle, sp, tp float64, h int) {
	if len(cs) < setupWarmup+h+30 {
		m.SetupMatch = "insufficient history"
		return
	}
	states := setupStates(cs)
	cur := states[len(states)-1]
	levels := []struct {
		name  string
		match func(setupState) bool
	}{
		{"trend + momentum + RSI zone", func(s setupState) bool { return s == cur }},
		{"trend + momentum", func(s setupState) bool {
			return s.Above50 == cur.Above50 && s.E20Over50 == cur.E20Over50 && s.MACDPos == cur.MACDPos
		}},
		{"trend", func(s setupState) bool { return s.Above50 == cur.Above50 && s.E20Over50 == cur.E20Over50 }},
	}
	base := collect(cs, states, func(setupState) bool { return true }, sp, tp, h)
	var ps passageStats
	for _, lv := range levels {
		ps = collect(cs, states, lv.match, sp, tp, h)
		m.SetupMatch = lv.name
		if ps.N >= 20 {
			break
		}
	}
	trend := "below"
	if cur.Above50 {
		trend = "above"
	}
	m.SetupMatch += " (price " + trend + " EMA50, EMA20" + map[bool]string{true: ">", false: "<"}[cur.E20Over50] + "EMA50, MACD " +
		map[bool]string{true: "positive", false: "negative"}[cur.MACDPos] + ", RSI zone " + []string{"<30", "30–45", "45–65", "65–75", ">75"}[cur.RSIZone] + ")"
	m.SetupSamples = ps.N
	if ps.N == 0 {
		return
	}
	n := float64(ps.N)
	m.SetupTargetFirst = round3(float64(ps.Target) / n)
	m.SetupStopFirst = round3(float64(ps.Stop) / n)
	m.SetupEVPct = round2(ps.EVSum / n * 100)
	m.SetupIndependent = ps.Indep
	if ps.N > 1 {
		mean := ps.EVSum / n
		m.SetupSDPct = round2(math.Sqrt(math.Max(0, ps.EVSq/n-mean*mean)) * 100)
	}
	m.SetupFwd24Mean = round2(ps.FwdSum / n * 100)
	m.SetupFwd24Up = round3(ps.FwdUp / n)
	if base.N > 0 {
		m.BaseFwd24Mean = round2(base.FwdSum / float64(base.N) * 100)
		m.BaseTargetFirst = round3(float64(base.Target) / float64(base.N))
		m.SetupEdgePct = round2(m.SetupFwd24Mean - m.BaseFwd24Mean)
	}
}

// ---------- Researcher: is the research target plausible? ----------

func targetCheck(m *model.MathSheet, cs []market.Candle, rets []float64, entry, target float64, h int, rng *rand.Rand) {
	if target <= entry || entry <= 0 || len(rets) < 24 {
		return
	}
	up := target/entry - 1
	m.ResearchTarget = target
	m.TargetUpsidePct = round2(up * 100)
	m.TargetHorizonHours = h
	if sd := stdOf(rets); sd > 0 {
		m.TargetSigma = round2(up / (sd * math.Sqrt(float64(h))))
	}
	const paths = 3000
	reach := 0
	lim := math.Max((1+up)/math.Exp(bgkBeta*stdOf(rets)), 1+1e-9)
	for p := 0; p < paths; p++ {
		x := 1.0
		for s := 0; s < h; s++ {
			x *= 1 + rets[rng.Intn(len(rets))]
			if x >= lim {
				reach++
				break
			}
		}
	}
	m.MCProbReachTarget = round3(float64(reach) / paths)
	n, hit := 0, 0
	for i := 0; i+h < len(cs); i++ {
		n++
		lim := cs[i].Close * (1 + up)
		for j := i + 1; j <= i+h; j++ {
			if cs[j].High >= lim {
				hit++
				break
			}
		}
	}
	if n > 0 {
		m.HistProbReachTgt = round3(float64(hit) / float64(n))
	}
}

// ---------- Portfolio manager: position-sizing calculator ----------

// sizingRef implements quantity = risk budget ÷ planned loss per unit and
// cross-checks it against half-Kelly, a volatility target and the cap.
func (f *Firm) sizingRef(equity, rate, entry, stop, halfKelly, dailyVolPct, var95Pct float64) *model.SizingRef {
	s := &model.SizingRef{EquityINR: round2(equity)}
	if entry <= 0 || stop <= 0 || stop >= entry || rate <= 0 {
		s.Binding = "invalid stop"
		return s
	}
	s.RiskBudgetINR = round2(equity * f.cfg.MaxRiskPerTradePct / 100)
	s.LossPerUnitINR = round2((entry - stop) * rate)
	s.QtyByRisk = s.RiskBudgetINR / ((entry - stop) * rate)
	s.SizeByRiskINR = round2(s.QtyByRisk * entry * rate)
	s.HalfKellyINR = round2(math.Max(0, halfKelly) * equity)
	if dailyVolPct > 0 {
		s.VolTargetINR = round2(equity * f.cfg.PositionVolTargetPct / dailyVolPct)
	}
	s.PositionCapINR = round2(equity * f.cfg.MaxPositionPct / 100)
	if var95Pct > 0 {
		// Gap-aware cap: a bad day (1-day VaR95) may cost at most this multiple of the risk budget.
		s.VaRCapINR = round2(s.RiskBudgetINR * f.cfg.VaRBudgetMultiple / (var95Pct / 100))
	}
	pickSize(s)
	return s
}

// pickSize sets the recommendation to the smallest of the calculator's sizes.
func pickSize(s *model.SizingRef) {
	type c struct {
		name string
		v    float64
	}
	cands := []c{{"risk budget ÷ loss per unit", s.SizeByRiskINR}, {"position cap", s.PositionCapINR}}
	if s.VolTargetINR > 0 {
		cands = append(cands, c{"volatility target", s.VolTargetINR})
	}
	if s.VaRCapINR > 0 {
		cands = append(cands, c{"gap risk (1-day VaR) cap", s.VaRCapINR})
	}
	cands = append(cands, c{"half-Kelly", s.HalfKellyINR})
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].v < cands[j].v })
	s.RecommendedINR, s.Binding = math.Max(0, cands[0].v), cands[0].name
	if s.HalfKellyINR == 0 {
		s.Binding = "half-Kelly is zero: no positive expected value at these levels"
	}
}

// roomAfterHolding turns the calculator's whole-position sizes into the
// size of an add: each one is a size for the whole position, so what is
// already held comes off every one of them.
func roomAfterHolding(s *model.SizingRef, held float64) {
	if held <= 0 || s.RecommendedINR <= 0 {
		return
	}
	s.HeldINR = round2(held)
	for _, v := range []*float64{&s.SizeByRiskINR, &s.PositionCapINR, &s.VolTargetINR, &s.VaRCapINR, &s.HalfKellyINR} {
		if *v > 0 {
			*v = round2(math.Max(0, *v-held))
		}
	}
	kellyZero := s.HalfKellyINR == 0
	pickSize(s)
	if kellyZero && s.Binding != "" {
		s.Binding = "half-Kelly room used up by the holding"
	}
	s.Binding += fmt.Sprintf(" (after the ₹%.0f already held)", held)
}

// ---------- Risk analyst: possible loss and portfolio impact ----------

// rolling24 returns overlapping 24h returns from hourly candles.
// rolling24 maps each candle's open time to the 24h return ending there.
func rolling24(cs []market.Candle) map[int64]float64 {
	out := map[int64]float64{}
	for i := 0; i+24 < len(cs); i++ {
		if cs[i].Close > 0 {
			out[cs[i+24].OpenTime.Unix()] = cs[i+24].Close/cs[i].Close - 1
		}
	}
	return out
}

// varES returns 95% VaR and expected shortfall (as positive losses) of a P&L series.
func varES(pnl []float64) (float64, float64) {
	if len(pnl) < 20 {
		return 0, 0
	}
	s := append([]float64{}, pnl...)
	sort.Float64s(s)
	k := int(float64(len(s)) * 0.05)
	if k < 1 {
		k = 1
	}
	tail := 0.0
	for _, v := range s[:k] {
		tail += v
	}
	return math.Max(0, -s[k]), math.Max(0, -tail/float64(k))
}

func beta(r, m []float64) float64 {
	n := len(r)
	if len(m) < n {
		n = len(m)
	}
	if n < 24 {
		return 1
	}
	r, m = r[len(r)-n:], m[len(m)-n:]
	mr, mm := meanOf(r), meanOf(m)
	var cov, vm float64
	for i := 0; i < n; i++ {
		cov += (r[i] - mr) * (m[i] - mm)
		vm += (m[i] - mm) * (m[i] - mm)
	}
	if vm == 0 {
		return 1
	}
	return cov / vm
}

// bookPnL is the historical-simulation P&L series of holdings (₹ per coin).
func bookPnL(values map[string]float64, rets map[string][]float64, n int) []float64 {
	out := make([]float64, n)
	for c, v := range values {
		r := rets[c]
		if v == 0 || len(r) < n {
			continue
		}
		r = r[len(r)-n:]
		for t := 0; t < n; t++ {
			out[t] += v * r[t]
		}
	}
	return out
}

// riskImpact measures a proposal's standalone loss and its effect on the
// portfolio. pending holds buys already earmarked earlier in this cycle.
func (f *Firm) riskImpact(p *model.Proposal, size float64, snap *market.Snapshot, l *Ledger, pending map[string]float64) *model.RiskImpact {
	eq := l.Equity()
	ri := &model.RiskImpact{SizeINR: round2(size)}
	before := map[string]float64{}
	for c, pos := range l.Positions {
		before[c] = pos.ValueINR
	}
	// The Trend Desk's book at market, shorts as negative exposure (they hedge).
	for c, pos := range l.Desk {
		v := pos.Qty * pos.LastINR
		if pos.Side == "short" {
			v = -v
		}
		before[c] += v
	}
	for c, v := range pending {
		before[c] += v
	}
	after := map[string]float64{}
	for c, v := range before {
		after[c] = v
	}
	switch p.Action {
	case "BUY":
		after[p.Coin] += size
	case "SHORT":
		after[p.Coin] -= size
	default:
		after[p.Coin] -= before[p.Coin] * p.SellFraction
	}

	// Every coin's series is matched hour for hour (coins refreshed for the
	// risk desk can be a candle ahead of the rest of the snapshot).
	series := map[string]map[int64]float64{}
	for c := range after {
		if cd := snap.Coins[c]; cd != nil {
			series[c] = rolling24(cd.Candles)
		}
	}
	rets := market.Align(series)
	n := 0
	for _, r := range rets {
		n = len(r)
		break
	}
	if n < 20 {
		n = 0
	}
	ri.Observations = n
	fees := size * 2 * f.cfg.FeeRate
	if (p.Action == "BUY" || p.Action == "SHORT") && p.EntryUSDT > 0 {
		stopPct := math.Abs(p.EntryUSDT-p.StopUSDT) / p.EntryUSDT
		ri.LossAtStopINR = round2(size*stopPct + fees)
		ri.GapLossINR = round2(size*stopPct*1.5 + fees)
		if eq > 0 {
			ri.LossAtStopPct = round2(ri.LossAtStopINR / eq * 100)
		}
	}
	if n > 0 {
		if r := rets[p.Coin]; len(r) >= n {
			signed := size
			if p.Action == "SHORT" {
				signed = -size
			}
			pos := make([]float64, n)
			for t, v := range r[len(r)-n:] {
				pos[t] = signed * v
			}
			ri.PositionVaR95INR, ri.PositionES95INR = varES(pos)
			ri.PositionVaR95INR, ri.PositionES95INR = round2(ri.PositionVaR95INR), round2(ri.PositionES95INR)
		}
		bPnL := bookPnL(before, rets, n)
		aPnL := bookPnL(after, rets, n)
		vb, _ := varES(bPnL)
		va, ea := varES(aPnL)
		ri.BookVaRBeforeINR, ri.BookVaRAfterINR, ri.BookESAfterINR = round2(vb), round2(va), round2(ea)
		ri.MarginalVaRINR = round2(va - vb)
		if eq > 0 {
			ri.BookVaRAfterPct = round2(va / eq * 100)
		}
		if r := rets[p.Coin]; len(r) >= n {
			ri.CorrWithBook = round3(pearsonF(r[len(r)-n:], bPnL))
		}
	}
	var btc map[int64]float64
	if cd := snap.Coins["BTC"]; cd != nil {
		btc = market.HourlyReturns(cd.Candles)
	}
	betas := map[string]float64{}
	for c := range after {
		betas[c] = 1
		if cd := snap.Coins[c]; cd != nil && btc != nil && c != "BTC" {
			al := market.Align(map[string]map[int64]float64{c: market.HourlyReturns(cd.Candles), "BTC": btc})
			betas[c] = beta(al[c], al["BTC"])
		}
	}
	ri.BetaToBTC = round2(betas[p.Coin])
	var stress, gross float64
	for c, v := range after {
		stress += v * betas[c] * -0.10
		gross += math.Abs(v)
	}
	ri.StressBTC10INR = round2(stress)
	net := 0.0
	for _, v := range after {
		net += v
	}
	ri.StressCrash20INR = round2(-0.20 * net)
	if eq > 0 {
		ri.StressBTC10Pct = round2(-stress / eq * 100)
		ri.WeightAfterPct = round2(after[p.Coin] / eq * 100)
		ri.ExposureAfterPct = round2(gross / eq * 100)
	}
	return ri
}

func pearsonF(a, b []float64) float64 {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	if n < 3 {
		return 0
	}
	a, b = a[len(a)-n:], b[len(b)-n:]
	ma, mb := meanOf(a), meanOf(b)
	var num, da, db float64
	for i := 0; i < n; i++ {
		num += (a[i] - ma) * (b[i] - mb)
		da += (a[i] - ma) * (a[i] - ma)
		db += (b[i] - mb) * (b[i] - mb)
	}
	if da == 0 || db == 0 {
		return 0
	}
	return num / math.Sqrt(da*db)
}

// ---------- Profit engine: geometry optimiser ----------

// matchIndices returns the historical start indices whose setup matches the
// current one (relaxing the pattern until at least 20 examples exist).
func matchIndices(cs []market.Candle, h int) ([]int, string) {
	if len(cs) < setupWarmup+h+30 {
		return nil, "insufficient history"
	}
	states := setupStates(cs)
	cur := states[len(states)-1]
	levels := []struct {
		name  string
		match func(setupState) bool
	}{
		{"trend + momentum + RSI zone", func(s setupState) bool { return s == cur }},
		{"trend + momentum", func(s setupState) bool {
			return s.Above50 == cur.Above50 && s.E20Over50 == cur.E20Over50 && s.MACDPos == cur.MACDPos
		}},
		{"trend", func(s setupState) bool { return s.Above50 == cur.Above50 && s.E20Over50 == cur.E20Over50 }},
	}
	var idx []int
	name := ""
	for _, lv := range levels {
		idx = idx[:0]
		for i := setupWarmup; i+h < len(cs) && i+24 < len(cs); i++ {
			if lv.match(states[i]) {
				idx = append(idx, i)
			}
		}
		name = lv.name
		if len(idx) >= 20 {
			break
		}
	}
	return append([]int{}, idx...), name
}

// evOver measures a stop/target pair's expected value (% per trade, before
// fees, time stop included) over the given start indices.
func evOver(cs []market.Candle, idx []int, sp, tp float64, h int) float64 {
	if len(idx) == 0 {
		return 0
	}
	sum := 0.0
	for _, i := range idx {
		_, _, out := passage(cs, i, sp, tp, h)
		sum += out
	}
	return sum / float64(len(idx)) * 100
}

// optimizeLevels searches stop/target geometries for the one with the best
// blended expected value after fees (historical back-test, similar-setup
// back-test and Monte Carlo), within the firm's limits and latency floor.
func (f *Firm) optimizeLevels(cd *market.CoinData, hist []market.Candle) *model.MathSheet {
	cs := hist
	if len(cs) < len(cd.Candles) {
		cs = cd.Candles
	}
	r := market.Returns(market.Closes(cs))
	if len(r) < 100 || cd.ATRPct <= 0 {
		stop, target := f.atrLevels(cd)
		return f.mathSheet(cd, hist, cd.PriceUSDT, stop, target, 0, 0, "atr_template")
	}
	h := f.cfg.MCHorizon
	hourly := stdOf(r) * 100
	floor := math.Max(f.cfg.MinStopPct, f.cfg.LatencySigmas*hourly*math.Sqrt(f.expectedLatency()/60)*1.05)
	all := make([]int, 0, len(cs))
	for i := 0; i+h < len(cs) && i+24 < len(cs); i++ {
		all = append(all, i)
	}
	// Back-tests run on a detrended copy of history (keeping the same share of
	// the recent drift as the simulation), so no geometry wins merely by
	// riding the last few weeks' trend.
	dcs := detrend(cs, 1-f.cfg.DriftShrink)
	setupIdx, _ := matchIndices(dcs, h)
	rng := rand.New(rand.NewSource(inputSeed(cd.Coin, cs, float64(h))))
	fees := f.costPct(cd)
	sigmaH := hourly * math.Sqrt(float64(h)) // % move of one σ over the holding period
	var cells, loose []model.GridCell
	shrunk := shrinkDrift(r, f.cfg.DriftShrink)
	for _, sm := range []float64{1, 1.5, 2, 2.5, 3, 4} {
		stopPct := sm * cd.ATRPct
		if stopPct < floor || stopPct > f.cfg.MaxStopPct {
			continue
		}
		for _, rr := range []float64{1, 1.25, 1.5, 2, 2.5, 3} {
			if rr < f.cfg.MinRewardRisk {
				continue
			}
			sp, tp := stopPct/100, stopPct*rr/100
			c := model.GridCell{StopATR: sm, RR: rr, StopPct: round2(stopPct), TargetPct: round2(stopPct * rr), SetupN: len(setupIdx)}
			c.HistEV = round3(evOver(dcs, all, sp, tp, h))
			if len(setupIdx) >= 20 {
				c.SetupEV = round3(evOver(dcs, setupIdx, sp, tp, h))
			}
			pT, _, pN, mc, _ := simulate(rng, shrunk, sp, tp, h, 1500)
			hT, _, _, _ := firstPassage(dcs, sp, tp, h)
			c.MCEV = round3(mc * 100)
			c.Score = round3(blendEV(c.HistEV, c.SetupEV, len(setupIdx), c.MCEV) - fees)
			loose = append(loose, c)
			// Realistic trades only: the target must be reachable (a real chance of
			// trading first, within MaxTargetSigma σ of the holding-period move) and
			// the trade must usually resolve rather than drift to the time stop.
			if pT < f.cfg.MinTargetProb || hT < f.cfg.MinTargetProb || pN > f.cfg.MaxTimeoutProb || c.TargetPct > f.cfg.MaxTargetSigma*sigmaH {
				continue
			}
			cells = append(cells, c)
		}
	}
	if len(cells) == 0 {
		// No realistic geometry: report the best one so the desk sees why, but it
		// is marked unfavourable and cannot become an idea.
		if len(loose) == 0 {
			stop, target := f.atrLevels(cd)
			return f.mathSheet(cd, hist, cd.PriceUSDT, stop, target, 0, 0, "atr_template")
		}
		sort.Slice(loose, func(i, j int) bool { return loose[i].Score > loose[j].Score })
		b := loose[0]
		m := f.mathSheet(cd, hist, cd.PriceUSDT, cd.PriceUSDT*(1-b.StopPct/100), cd.PriceUSDT*(1+b.TargetPct/100), 0, 0, "no_realistic_geometry")
		m.Mechanical, m.MechanicalReason = "unfavorable", fmt.Sprintf("no stop/target pair passes the realism tests (target-first ≥ %.0f%%, time exit ≤ %.0f%%, target ≤ %.1fσ of the %dh move)", f.cfg.MinTargetProb*100, f.cfg.MaxTimeoutProb*100, f.cfg.MaxTargetSigma, h)
		m.OpportunityScore = math.Min(m.OpportunityScore, -0.01)
		return m
	}
	sort.Slice(cells, func(i, j int) bool { return cells[i].Score > cells[j].Score })
	best := cells[0]
	entry := cd.PriceUSDT
	m := f.mathSheet(cd, hist, entry, entry*(1-best.StopPct/100), entry*(1+best.TargetPct/100), 0, 0, "optimized")
	m.Optimized = true
	m.GridTested = len(cells)
	top := cells
	if len(top) > 5 {
		top = top[:5]
	}
	m.Grid = append([]model.GridCell{}, top...)
	m.OpportunityScore = best.Score
	return m
}

// detrend removes a fraction of the window's average hourly drift from a
// price history, scaling every candle consistently.
func detrend(cs []market.Candle, frac float64) []market.Candle {
	if len(cs) < 2 || frac == 0 {
		return cs
	}
	var mu float64
	for i := 1; i < len(cs); i++ {
		if cs[i-1].Close > 0 && cs[i].Close > 0 {
			mu += math.Log(cs[i].Close / cs[i-1].Close)
		}
	}
	mu /= float64(len(cs) - 1)
	out := make([]market.Candle, len(cs))
	for i, c := range cs {
		k := math.Exp(-frac * mu * float64(i))
		out[i] = market.Candle{OpenTime: c.OpenTime, Open: c.Open * k, High: c.High * k, Low: c.Low * k, Close: c.Close * k, Volume: c.Volume, QuoteVolume: c.QuoteVolume}
	}
	return out
}
