package firm

import (
	"fmt"
	"hash/fnv"
	"math"
	"math/rand"
	"sort"

	"cryptofirm/internal/market"
	"cryptofirm/internal/model"
)

// atrLevels returns the math desk's template stop and target: a stop two
// hourly ATRs away (clamped to policy) and a 2:1 target.
func (f *Firm) atrLevels(cd *market.CoinData) (stop, target float64) {
	stopPct := math.Max(2*cd.ATRPct, f.cfg.MinStopPct*1.2)
	stopPct = math.Min(stopPct, f.cfg.MaxStopPct*0.8)
	return cd.PriceUSDT * (1 - stopPct/100), cd.PriceUSDT * (1 + 2*stopPct/100)
}

// mathSheet is the math engine's mechanical analysis of entering at entry
// with the given stop and target. hist is the long hourly history (falls back
// to the snapshot's candles); researchTarget, when set, is checked for
// plausibility.
func (f *Firm) mathSheet(cd *market.CoinData, hist []market.Candle, entry, stop, target, researchTarget float64, researchHorizon int, basis string) *model.MathSheet {
	return f.mathSheetH(cd, hist, entry, stop, target, researchTarget, researchHorizon, basis, f.cfg.MCHorizon)
}

// mathSheetH is mathSheet over a given holding period in hours.
func (f *Firm) mathSheetH(cd *market.CoinData, hist []market.Candle, entry, stop, target, researchTarget float64, researchHorizon int, basis string, horizon int) *model.MathSheet {
	cs := hist
	if len(cs) < len(cd.Candles) {
		cs = cd.Candles
	}
	m := &model.MathSheet{Coin: cd.Coin, Basis: basis, EntryUSDT: entry, StopUSDT: stop, TargetUSDT: target,
		HorizonHours: horizon, Paths: f.cfg.MCPaths, ATRPct: round2(cd.ATRPct)}
	if entry <= 0 || stop <= 0 || target <= entry || stop >= entry {
		m.Mechanical, m.MechanicalReason = "unfavorable", "invalid stop/target geometry"
		return m
	}
	sp := (entry - stop) / entry
	tp := (target - entry) / entry
	m.StopPct, m.TargetPct = round2(sp*100), round2(tp*100)
	m.RewardRisk = round2(tp / sp)
	// Stop-only break-even after round-trip costs: the same basis as the
	// proposal's break_even_stop_only, so the firm quotes one figure.
	m.CostPct = round3(f.costPct(cd))
	m.BreakEvenProb = round3((sp*100 + m.CostPct) / ((sp + tp) * 100))
	if cd.ATRPct > 0 {
		m.StopATR = round2(sp * 100 / cd.ATRPct)
		m.TargetATR = round2(tp * 100 / cd.ATRPct)
	}
	m.HistoryHours = len(cs)
	r := market.Returns(market.Closes(cs))
	if len(r) < 48 {
		m.Mechanical, m.MechanicalReason = "marginal", "insufficient return history"
		return m
	}
	mu := meanOf(r)
	sd := stdOf(r)
	m.HourlyVolPct = round2(sd * 100)
	m.DailyVolPct = round2(sd * math.Sqrt(24) * 100)
	m.DriftPctPerDay = round2(mu * 24 * 100)

	rng := rand.New(rand.NewSource(inputSeed(cd.Coin, cs, entry, stop, target, float64(horizon))))
	m.DriftShrink = f.cfg.DriftShrink
	shrunk := shrinkDrift(r, f.cfg.DriftShrink)
	pT, pS, pN, mean, variance := simulate(rng, shrunk, sp, tp, m.HorizonHours, m.Paths)
	m.MCProbTarget, m.MCProbStop, m.MCProbNeither = round3(pT), round3(pS), round3(pN)
	m.MCExpReturnPct = round2(mean * 100)
	dT, _, _, _, _ := simulate(rng, shrinkDrift(r, 0), sp, tp, m.HorizonHours, m.Paths)
	m.MCProbDriftless = round3(dT)

	// Back-tests use history detrended to the same share of drift as the
	// simulation, so all three estimates make the same assumption.
	dcs := detrend(cs, 1-f.cfg.DriftShrink)
	eT, eS, evHist, n := firstPassage(dcs, sp, tp, m.HorizonHours)
	m.EmpProbTarget, m.EmpProbStop, m.EmpSamples = round3(eT), round3(eS), n
	m.EVPctMC = m.MCExpReturnPct
	m.EVPctHist = round2(evHist)

	m.TradeSDPct = round2(math.Sqrt(variance) * 100)
	m.VaR95Pct, m.ES95Pct = dailyVaR(cs)
	setupBacktest(m, dcs, sp, tp, m.HorizonHours)
	if researchTarget > 0 {
		if researchHorizon <= 0 || researchHorizon > 24*14 {
			researchHorizon = m.HorizonHours
		}
		targetCheck(m, cs, r, entry, researchTarget, researchHorizon, rng)
	}
	if sd > 0 && cd.EMA50 > 0 {
		m.ZScoreEMA50 = round2((cd.PriceUSDT - cd.EMA50) / (cd.PriceUSDT * sd * math.Sqrt(24)))
	}
	m.Autocorr1 = round3(autocorr(r))

	fees := m.CostPct
	blend := blendEV(m.EVPctHist, m.SetupEVPct, m.SetupSamples, m.EVPctMC) - fees
	m.OpportunityScore = round3(blend)
	// Kelly on the whole outcome distribution (targets, stops and time
	// exits): f* ≈ expected return after costs ÷ variance of the per-trade
	// return, on the desk's blended estimate rather than one leg of it.
	m.Kelly = kelly(blend, m.TradeSDPct)
	m.HalfKelly = round3(m.Kelly / 2)
	switch {
	case blend > 0.10 && m.Kelly > 0:
		m.Mechanical, m.MechanicalReason = "favorable", fmt.Sprintf("blended expected value %+.2f%% per trade after %.2f%% round-trip costs (historical %+.2f%%, similar setups %+.2f%%, Monte Carlo with %.0f%% of recent drift %+.2f%%; all with the %dh time stop); Kelly %.2f",
			blend, fees, m.EVPctHist, m.SetupEVPct, f.cfg.DriftShrink*100, m.EVPctMC, m.HorizonHours, m.Kelly)
	case blend < -0.05:
		m.Mechanical, m.MechanicalReason = "unfavorable", fmt.Sprintf("blended expected value %+.2f%% per trade after costs", blend)
	default:
		m.Mechanical, m.MechanicalReason = "marginal", fmt.Sprintf("blended expected value %+.2f%% per trade after costs is close to zero", blend)
	}
	return m
}

// kelly is the Kelly fraction for a trade whose expected return after costs
// is evPct with a per-trade standard deviation of sdPct, capped at ±1.
func kelly(evPct, sdPct float64) float64 {
	if sdPct <= 0 {
		return 0
	}
	sd := sdPct / 100
	return round3(math.Max(-1, math.Min(1, evPct/100/(sd*sd))))
}

// houseHalfKelly is half-Kelly on the house EV (house rule 2: one yardstick
// for the decision and the size), using the sheet's outcome dispersion.
func houseHalfKelly(m *model.MathSheet, evPct float64) float64 {
	if m == nil {
		return 0
	}
	if m.TradeSDPct <= 0 {
		return m.HalfKelly
	}
	return round3(kelly(evPct, m.TradeSDPct) / 2)
}

// costPct is a trade's round-trip cost in %: the fee on both legs plus the
// quoted bid-ask spread, half of which a market order pays on each leg.
func (f *Firm) costPct(cd *market.CoinData) float64 {
	c := 2 * f.cfg.FeeRate * 100
	if cd != nil && cd.SpreadBps > 0 {
		c += cd.SpreadBps / 100
	}
	return c
}

// sheetCost is the round-trip cost a math sheet was priced with.
func sheetCost(m *model.MathSheet) float64 {
	if m != nil && m.CostPct > 0 {
		return m.CostPct
	}
	return roundTripFeesPct
}

// bgkBeta is the Broadie–Glasserman–Kou continuity correction, ζ(1/2)/√(2π).
// A simulated path is seen only at hourly closes, while the firm watches its
// stops and targets continuously (the back-tests use intrabar highs and
// lows). Detecting each level β·σ closer to the price reproduces continuous
// monitoring; without it, valuing exits at the level drops the overshoot and
// overstates EV by about β·σ·(p(stop) − p(target)).
const bgkBeta = 0.5826

// simulate bootstraps hourly returns. Each path ends at the target, the
// stop, or the time stop at the horizon (valued at its return then), exactly
// as the firm trades. It returns outcome probabilities and the mean and
// variance of the per-trade return.
func simulate(rng *rand.Rand, r []float64, sp, tp float64, horizon, paths int) (pT, pS, pN, mean, variance float64) {
	if paths <= 0 {
		paths = 2000
	}
	shift := math.Exp(bgkBeta * stdOf(r))
	lo, hi := math.Min((1-sp)*shift, 1-1e-9), math.Max((1+tp)/shift, 1+1e-9)
	var nT, nS int
	var sum, sum2 float64
	for p := 0; p < paths; p++ {
		x := 1.0
		out := 0.0
		hit := false
		for s := 0; s < horizon; s++ {
			x *= 1 + r[rng.Intn(len(r))]
			if x <= lo {
				nS++
				out, hit = -sp, true
				break
			}
			if x >= hi {
				nT++
				out, hit = tp, true
				break
			}
		}
		if !hit {
			out = x - 1
		}
		sum += out
		sum2 += out * out
	}
	n := float64(paths)
	mean = sum / n
	variance = math.Max(sum2/n-mean*mean, 1e-12)
	return float64(nT) / n, float64(nS) / n, float64(paths-nT-nS) / n, mean, variance
}

// shrinkDrift keeps only a fraction λ of the sample's mean return, so a few
// weeks of trend are not extrapolated at full strength.
func shrinkDrift(r []float64, lambda float64) []float64 {
	mu := meanOf(r)
	out := make([]float64, len(r))
	for i, v := range r {
		out[i] = v - (1-lambda)*mu
	}
	return out
}

// firstPassage back-tests the stop/target pair from every historical hourly
// start, with the same time stop the firm uses: trades that hit neither level
// exit at the horizon at the price then. Candles that trade both levels count
// as stops (conservative). It returns hit rates and the expected value in %.
func firstPassage(cs []market.Candle, sp, tp float64, horizon int) (pT, pS, evPct float64, n int) {
	if len(cs) < horizon+10 {
		return 0, 0, 0, 0
	}
	var nT, nS int
	var sum float64
	for i := 0; i+horizon < len(cs); i++ {
		t, s, out := passage(cs, i, sp, tp, horizon)
		n++
		if t {
			nT++
		}
		if s {
			nS++
		}
		sum += out
	}
	if n == 0 {
		return 0, 0, 0, 0
	}
	return float64(nT) / float64(n), float64(nS) / float64(n), sum / float64(n) * 100, n
}

func dailyVaR(cs []market.Candle) (varPct, esPct float64) {
	var rets []float64
	for i := 0; i+24 < len(cs); i++ {
		if cs[i].Close > 0 {
			rets = append(rets, cs[i+24].Close/cs[i].Close-1)
		}
	}
	if len(rets) < 20 {
		return 0, 0
	}
	sort.Float64s(rets)
	k := int(float64(len(rets)) * 0.05)
	if k < 1 {
		k = 1
	}
	tail := 0.0
	for _, v := range rets[:k] {
		tail += v
	}
	return round2(-rets[k] * 100), round2(-tail / float64(k) * 100)
}

func autocorr(r []float64) float64 {
	if len(r) < 10 {
		return 0
	}
	m := meanOf(r)
	var num, den float64
	for i := range r {
		d := r[i] - m
		den += d * d
		if i > 0 {
			num += d * (r[i-1] - m)
		}
	}
	if den == 0 {
		return 0
	}
	return num / den
}

func meanOf(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	s := 0.0
	for _, v := range x {
		s += v
	}
	return s / float64(len(x))
}

func stdOf(x []float64) float64 {
	if len(x) < 2 {
		return 0
	}
	m := meanOf(x)
	s := 0.0
	for _, v := range x {
		s += (v - m) * (v - m)
	}
	return math.Sqrt(s / float64(len(x)-1))
}

func round3(x float64) float64 { return math.Round(x*1000) / 1000 }

// blendEV combines the three expected-value estimates (all with the time
// stop): historical back-test, similar-setup back-test and drift-shrunk
// Monte Carlo. Similar setups get the most weight when there are enough.
func blendEV(hist, setup float64, setupN int, mc float64) float64 {
	if setupN >= 20 {
		return 0.25*hist + 0.35*setup + 0.40*mc
	}
	return 0.40*hist + 0.60*mc
}

// inputSeed seeds a simulation from its inputs alone (the coin, its latest
// candle and the trade's parameters), so the same data always gives the
// same numbers and every figure can be reproduced in an audit.
func inputSeed(coin string, cs []market.Candle, params ...float64) int64 {
	h := fnv.New64a()
	h.Write([]byte(coin))
	var b [8]byte
	put := func(x uint64) {
		for i := range b {
			b[i] = byte(x >> (8 * i))
		}
		h.Write(b[:])
	}
	if n := len(cs); n > 0 {
		put(uint64(cs[n-1].OpenTime.Unix()))
		put(math.Float64bits(cs[n-1].Close))
		put(uint64(n))
	}
	for _, p := range params {
		put(math.Float64bits(p))
	}
	return int64(h.Sum64())
}
