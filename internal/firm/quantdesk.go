package firm

import (
	"fmt"
	"math"
	"sort"

	"cryptofirm/internal/market"
	"cryptofirm/internal/model"
)

// ---------- quant desk: deterministic analytics ----------
//
// The math analysts are deterministic. From the hourly candles the firm
// already holds (about six weeks per coin) they compute evidence-based
// measures and give rule-based views in milliseconds:
//   - Probability & Expected Value: does the edge survive estimation error
//     (t-statistic of the similar-setup back-test, agreement of the EV
//     estimators)?
//   - Volatility & Tail Risk: range-based (Rogers–Satchell) volatility, an
//     EWMA forecast and the volatility regime, fat tails, downside beta and
//     the chance that noise alone touches the stop.
//   - Statistical Edge & Regime: variance ratios (trending or mean-reverting),
//     volatility-scaled momentum over 1–14 days, the one-day reversal of thin
//     coins (Amihud liquidity), MAX and futures crowding.
// The measures are kept on every math sheet and proposal, given to the
// forecasters, and fed to the outcome learner.

const ewmaLambda = 0.9715 // hourly; half-life ≈ 24 hours

func logReturns(cs []market.Candle) []float64 {
	var out []float64
	for i := 1; i < len(cs); i++ {
		if cs[i-1].Close > 0 && cs[i].Close > 0 {
			out = append(out, math.Log(cs[i].Close/cs[i-1].Close))
		}
	}
	return out
}

// rogersSatchell is the hourly volatility from each candle's open, high,
// low and close; it is drift-independent, and crypto has no overnight gaps.
func rogersSatchell(cs []market.Candle) float64 {
	sum, n := 0.0, 0
	for _, c := range cs {
		if c.Open <= 0 || c.High <= 0 || c.Low <= 0 || c.Close <= 0 {
			continue
		}
		u, d, cl := math.Log(c.High/c.Open), math.Log(c.Low/c.Open), math.Log(c.Close/c.Open)
		sum += u*(u-cl) + d*(d-cl)
		n++
	}
	if n == 0 {
		return 0
	}
	return math.Sqrt(math.Max(0, sum/float64(n)))
}

func ewmaVol(r []float64, lambda float64) float64 {
	if len(r) < 25 {
		return 0
	}
	v := 0.0
	for _, x := range r[:24] {
		v += x * x
	}
	v /= 24
	for _, x := range r[24:] {
		v = lambda*v + (1-lambda)*x*x
	}
	return math.Sqrt(v)
}

// varianceRatio is Lo and MacKinlay's VR(q) with the heteroskedasticity-
// robust z statistic: VR > 1 means returns trend, VR < 1 that they revert.
func varianceRatio(r []float64, q int) (vr, z float64) {
	n := len(r)
	if q < 2 || n < 4*q {
		return 1, 0
	}
	mu := meanOf(r)
	var s2a, den float64
	for _, x := range r {
		d := (x - mu) * (x - mu)
		s2a += d
		den += d
	}
	s2a /= float64(n - 1)
	den *= den
	var s2c float64
	for t := q - 1; t < n; t++ {
		sum := 0.0
		for j := 0; j < q; j++ {
			sum += r[t-j]
		}
		d := sum - float64(q)*mu
		s2c += d * d
	}
	m := float64(q) * float64(n-q+1) * (1 - float64(q)/float64(n))
	s2c /= m
	if s2a <= 0 || den <= 0 {
		return 1, 0
	}
	vr = s2c / s2a
	theta := 0.0
	for j := 1; j < q; j++ {
		num := 0.0
		for t := j; t < n; t++ {
			num += (r[t] - mu) * (r[t] - mu) * (r[t-j] - mu) * (r[t-j] - mu)
		}
		w := 2 * float64(q-j) / float64(q)
		theta += w * w * float64(n) * num / den
	}
	if theta > 0 { // VR's asymptotic variance is θ/N (Lo and MacKinlay 1988)
		z = (vr - 1) * math.Sqrt(float64(n)) / math.Sqrt(theta)
	}
	return round3(vr), round2(z)
}

func moments(r []float64) (skew, exKurt float64) {
	if len(r) < 10 {
		return 0, 0
	}
	mu, sd := meanOf(r), stdOf(r)
	if sd == 0 {
		return 0, 0
	}
	var s3, s4 float64
	for _, x := range r {
		z := (x - mu) / sd
		s3 += z * z * z
		s4 += z * z * z * z
	}
	n := float64(len(r))
	return round2(s3 / n), round2(s4/n - 3)
}

// quantMetrics measures a coin from its hourly candles and BTC's.
func quantMetrics(cs, btc []market.Candle, quoteVol24h float64) *model.QuantMetrics {
	if len(cs) > 720 {
		cs = cs[len(cs)-720:]
	}
	q := &model.QuantMetrics{HoursUsed: len(cs)}
	r := logReturns(cs)
	if len(r) < 48 {
		return q
	}
	h := rogersSatchell(cs)
	if h <= 0 {
		h = stdOf(r)
	}
	q.HourlyVolPct, q.DailyVolPct = round3(h*100), round2(h*math.Sqrt(24)*100)
	if ev := ewmaVol(r, ewmaLambda); ev > 0 {
		q.EWMAVolDailyPct = round2(ev * math.Sqrt(24) * 100)
		q.VolRegime = round2(ev / h)
	}
	q.VR6, q.VR6Z = varianceRatio(r, 6)
	q.VR24, q.VR24Z = varianceRatio(r, 24)
	last := cs[len(cs)-1].Close
	mom := func(hours int) float64 {
		if len(cs) <= hours || cs[len(cs)-1-hours].Close <= 0 || h <= 0 {
			return 0
		}
		return round2(math.Log(last/cs[len(cs)-1-hours].Close) / (h * math.Sqrt(float64(hours))))
	}
	q.Mom1d, q.Mom3d, q.Mom7d, q.Mom14d = mom(24), mom(72), mom(168), mom(336)
	q.MomScore = round2((clampf(q.Mom1d/2, -1, 1) + clampf(q.Mom3d/2, -1, 1) + clampf(q.Mom7d/2, -1, 1) + clampf(q.Mom14d/2, -1, 1)) / 4)

	week := cs
	if len(week) > 168 {
		week = week[len(week)-168:]
	}
	sum, n := 0.0, 0
	for _, c := range week {
		if c.QuoteVolume > 0 && c.Open > 0 {
			sum += math.Abs(c.Close/c.Open-1) * 100 / (c.QuoteVolume / 1e6)
			n++
		}
	}
	if n > 0 {
		q.Amihud = round3(sum / float64(n))
	}
	switch {
	case quoteVol24h >= 300e6:
		q.Liquidity = "deep"
	case quoteVol24h >= 30e6:
		q.Liquidity = "normal"
	default:
		q.Liquidity = "thin"
	}
	for i := 0; i < 30 && len(cs)-1-24*(i+1) >= 0; i++ {
		a, b := cs[len(cs)-1-24*(i+1)].Close, cs[len(cs)-1-24*i].Close
		if a > 0 {
			q.Max30dPct = round2(math.Max(q.Max30dPct, (b/a-1)*100))
		}
	}
	wr := logReturns(week)
	q.Skew, q.ExKurt = moments(wr)
	if len(btc) > 0 {
		al := market.Align(map[string]map[int64]float64{"c": market.HourlyReturns(week), "b": market.HourlyReturns(btc)})
		x, y := al["c"], al["b"]
		if len(x) >= 48 && len(y) == len(x) {
			q.BetaBTC, q.CorrBTC = round2(beta(x, y)), round2(pearsonF(x, y))
			var dx, dy []float64
			for i := range y {
				if y[i] < 0 {
					dx, dy = append(dx, x[i]), append(dy, y[i])
				}
			}
			if len(dx) >= 24 {
				q.DownBetaBTC = round2(beta(dx, dy))
			}
		}
	}
	return q
}

// forTrade completes the measures that depend on a trade's levels.
func forTrade(q *model.QuantMetrics, m *model.MathSheet) *model.QuantMetrics {
	if q == nil || m == nil {
		return q
	}
	cp := *q
	if cp.DailyVolPct > 0 && m.StopPct > 0 {
		cp.StopSigma = round2(m.StopPct / cp.DailyVolPct)
		cp.NoiseStopProb = round3(math.Min(1, math.Erfc(cp.StopSigma/math.Sqrt2))) // driftless: P(touch within a day) = 2Φ(−d)
	}
	// The edge after costs, tested on the back-test's independent samples:
	// overlapping windows from consecutive hours are not separate evidence.
	if m.SetupIndependent >= 5 && m.SetupSDPct > 0 {
		cp.EdgeT = round2((m.SetupEVPct - sheetCost(m)) / (m.SetupSDPct / math.Sqrt(float64(m.SetupIndependent))))
		cp.ProbEdge = round3(0.5 * math.Erfc(-cp.EdgeT/math.Sqrt2))
	}
	evs := []float64{m.EVPctHist, m.EVPctMC}
	if m.SetupSamples >= 10 {
		evs = append(evs, m.SetupEVPct)
	}
	sort.Float64s(evs)
	cp.EstimatorSpread = round2(evs[len(evs)-1] - evs[0])
	return &cp
}

// measureSheets attaches the quant desk's measures to every sheet.
func (r *cycleRun) measureSheets() {
	r.mu.Lock()
	defer r.mu.Unlock()
	btc := r.hist["BTC"]
	for c, m := range r.sheets {
		cd := r.snap.Coins[c]
		if m == nil || cd == nil {
			continue
		}
		hist := r.hist[c]
		if len(hist) < len(cd.Candles) {
			hist = cd.Candles
		}
		m.Quant = forTrade(quantMetrics(hist, btc, cd.QuoteVol24h), m)
	}
}

// quantViews are the three deterministic math analysts' views of the ideas.
func (r *cycleRun) quantViews(coins []string) map[string]*mathOut {
	f := r.f
	eq := f.book().Equity()
	out := map[string]*mathOut{}
	team := f.org.RoleIDs("math_analyst")
	for _, id := range team {
		out[id] = &mathOut{}
	}
	for _, c := range coins {
		r.mu.Lock()
		m := r.sheets[c]
		r.mu.Unlock()
		if m == nil || m.Quant == nil {
			continue
		}
		q := m.Quant
		ev := r.ideaEV(c, m)
		pT := f.outcomeProbs(m).PTarget
		size := 0.0
		if sz := f.sizingRef(eq, 1, m.EntryUSDT, m.StopUSDT, r.halfKelly(c, m), sizingVol(m), m.VaR95Pct); eq > 0 {
			r.decide(sz, c, "pm", ev, m.RewardRisk, m.StopPct, m)
			size = round2(sz.RecommendedINR / eq * 100)
		}
		view := func(signal string, notes ...string) mathView {
			return mathView{Coin: c, MechanicalView: signal, FairWinProb: round3(pT), StopUSDT: m.StopUSDT, TargetUSDT: m.TargetUSDT, MaxSizePct: size, Notes: notes}
		}
		for _, id := range team {
			a := f.org.Get(id)
			var v mathView
			switch a.Specialty {
			case "Probability & Expected Value":
				sig := "marginal"
				switch {
				case ev <= 0:
					sig = "unfavorable"
				case q.EdgeT >= 1 || (q.EdgeT == 0 && q.EstimatorSpread < math.Abs(ev)):
					sig = "favorable"
				}
				edge := fmt.Sprintf("similar-setup edge after costs t = %.2f (P(edge > 0) %.0f%%, %d independent of %d matches)", q.EdgeT, q.ProbEdge*100, m.SetupIndependent, m.SetupSamples)
				if m.SetupIndependent < 5 || m.SetupSDPct <= 0 {
					edge = fmt.Sprintf("similar-setup edge not testable: %d independent samples (at least 5 needed)", m.SetupIndependent)
				}
				v = view(sig, fmt.Sprintf("house EV %+.2f%% after costs; %s", ev, edge),
					fmt.Sprintf("EV estimators disagree by %.2f pp (historical %+.2f%%, simulated %+.2f%%, similar setups %+.2f%%)", q.EstimatorSpread, m.EVPctHist, m.EVPctMC, m.SetupEVPct))
			case "Volatility & Tail Risk":
				sig := "favorable"
				switch {
				case q.VolRegime > 1.8 || (q.ExKurt > 15 && q.Skew < -1):
					sig = "unfavorable"
				case q.VolRegime > 1.35 || q.ExKurt > 10 || (q.StopSigma > 0 && q.StopSigma < 0.25):
					sig = "marginal"
				}
				v = view(sig, fmt.Sprintf("Rogers–Satchell vol %.2f%%/day, EWMA forecast %.2f%%/day (regime ×%.2f; the calculator sizes on the forecast)", q.DailyVolPct, q.EWMAVolDailyPct, q.VolRegime),
					fmt.Sprintf("stop %.2f daily σ away (context only: a driftless day touches it %.0f%% of the time)", q.StopSigma, q.NoiseStopProb*100),
					fmt.Sprintf("tails: skew %+.2f, excess kurtosis %.1f; β to BTC %.2f (down-market β %.2f)", q.Skew, q.ExKurt, q.BetaBTC, q.DownBetaBTC))
			default: // Statistical Edge & Regime
				sig := "marginal"
				why := "no clear regime"
				switch {
				case q.MomScore >= 0.25 && q.VR24 >= 0.95:
					sig, why = "favorable", "uptrend with persistent returns"
				case q.MomScore <= -0.25 && q.VR24 >= 1:
					sig, why = "unfavorable", "downtrend with persistent returns"
				case q.Liquidity == "thin" && q.Mom1d <= -1.5:
					sig, why = "favorable", "thin coin after a sharp one-day fall (short-term reversal)"
				}
				if p := r.positioningOf(c); p != nil {
					for _, fl := range p.Flags {
						if n := flagName(fl); n == "crowded longs" || n == "hot carry" {
							if sig == "favorable" {
								sig = "marginal"
							}
							why += "; futures longs crowded (" + n + ")"
						}
					}
				}
				v = view(sig, why, fmt.Sprintf("variance ratio 6h %.2f (z %+.1f), 24h %.2f (z %+.1f): %s", q.VR6, q.VR6Z, q.VR24, q.VR24Z, map[bool]string{true: "trending", false: "mean-reverting"}[q.VR24 >= 1]),
					fmt.Sprintf("vol-scaled momentum 1d %+.1f, 3d %+.1f, 7d %+.1f, 14d %+.1f (score %+.2f)", q.Mom1d, q.Mom3d, q.Mom7d, q.Mom14d, q.MomScore),
					fmt.Sprintf("liquidity %s (Amihud %.3f%% per $1M); MAX 30d %+.1f%%", q.Liquidity, q.Amihud, q.Max30dPct))
			}
			out[id].Views = append(out[id].Views, v)
		}
	}
	for _, id := range team {
		var parts []string
		for _, v := range out[id].Views {
			parts = append(parts, v.Coin+" "+v.MechanicalView)
		}
		out[id].Summary = f.org.Get(id).Specialty + ": " + orNone(parts)
	}
	return out
}

// quantBrief is the compact view the forecasters get per coin.
func quantBrief(q *model.QuantMetrics) map[string]any {
	if q == nil {
		return nil
	}
	return map[string]any{"vol_daily_pct": q.DailyVolPct, "vol_regime": q.VolRegime, "variance_ratio_24h": q.VR24, "variance_ratio_24h_z": q.VR24Z,
		"momentum_score": q.MomScore, "momentum_7d_z": q.Mom7d, "liquidity": q.Liquidity, "max_30d_pct": q.Max30dPct, "beta_btc": q.BetaBTC,
		"stop_in_daily_sigmas": q.StopSigma, "edge_t_stat_after_costs": q.EdgeT}
}

// sizingVol is the daily volatility the calculator targets: the quant
// desk's EWMA forecast when there is one, else the sheet's history.
func sizingVol(m *model.MathSheet) float64 {
	if m == nil {
		return 0
	}
	if m.Quant != nil && m.Quant.EWMAVolDailyPct > 0 {
		return m.Quant.EWMAVolDailyPct
	}
	return m.DailyVolPct
}
