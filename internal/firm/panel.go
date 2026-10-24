package firm

// The forecast panel replaces bull-versus-bear debate. Every analyst gives an
// independent probability (they never see each other's), starting from the
// math desk's statistical base rate and adjusting only for evidence from their
// own discipline. The aggregator pools those forecasts in log-odds space,
// weighted by each forecaster's measured accuracy, blends them with the base
// rate, and a deterministic confirmation checklist scores the setup. Every
// forecast is later resolved against what the price actually did, so the
// weights learn who is accurate.

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"cryptofirm/internal/market"
	"cryptofirm/internal/model"
)

func logit(p float64) float64 {
	p = math.Max(0.02, math.Min(0.98, p))
	return math.Log(p / (1 - p))
}

func sigmoid(x float64) float64 { return 1 / (1 + math.Exp(-x)) }

// blendProb combines historical, similar-setup and Monte Carlo estimates with
// the same weights as blendEV.
func blendProb(hist, setup float64, setupN int, mc float64) float64 {
	if setupN >= 20 {
		return 0.25*hist + 0.35*setup + 0.40*mc
	}
	return 0.40*hist + 0.60*mc
}

// outcomeProbs is the math desk's three-outcome description of a trade: the
// probabilities of target, stop and time exit, and the time-exit return
// implied by the blended expected value (kept inside the stop/target band).
func (f *Firm) outcomeProbs(m *model.MathSheet) model.OutcomeProbs {
	if m == nil || m.TargetPct <= 0 || m.StopPct <= 0 {
		return model.OutcomeProbs{}
	}
	fees := sheetCost(m)
	g, l := m.TargetPct, m.StopPct
	pT := blendProb(m.EmpProbTarget, m.SetupTargetFirst, m.SetupSamples, m.MCProbTarget)
	pS := blendProb(m.EmpProbStop, m.SetupStopFirst, m.SetupSamples, m.MCProbStop)
	pN := math.Max(0, 1-pT-pS)
	evBefore := blendEV(m.EVPctHist, m.SetupEVPct, m.SetupSamples, m.EVPctMC)
	r := 0.0
	if pN > 0.01 {
		r = (evBefore - pT*g + pS*l) / pN
	}
	r = math.Max(-l, math.Min(g, r))
	return model.OutcomeProbs{PTarget: round3(pT), PStop: round3(pS), PTimeout: round3(pN), TimeoutRet: round2(r),
		EVPct: round3(pT*g - pS*l + pN*r - fees)}
}

// threeOutcomeEV is EV after round-trip costs for given probabilities and returns.
func threeOutcomeEV(pT, pS, pN, g, l, r, cost float64) float64 {
	return pT*g - pS*l + pN*r - cost
}

// breakEven3 is the target probability at which EV after round-trip fees is
// zero, the rest of the probability split between stop and time exit in
// ratio s:n (time exits valued at r%).
func breakEven3(g, l, r, sShare, nShare, fees float64) float64 {
	loss := sShare*l - nShare*r
	if g+loss <= 0 {
		return 0
	}
	return math.Max(0, math.Min(1, (loss+fees)/(g+loss)))
}

// roundTripFeesPct is set from the configuration when the firm starts.
var roundTripFeesPct = 0.2

// ---------- calibration ----------

type calibStat struct {
	N     int     `json:"n"`
	Brier float64 `json:"brier"`
}

type calibration struct {
	Agents     map[string]calibStat `json:"agents"`
	Base       calibStat            `json:"base_rate"`
	Panel      calibStat            `json:"panel"`
	Consensus  calibStat            `json:"consensus"`
	BaseWeight float64              `json:"base_weight"`
	Resolved   int                  `json:"resolved"`
	HitRate    float64              `json:"target_hit_rate"`
	// Recalibration of the pooled consensus, fitted on resolved forecasts.
	Shift       float64 `json:"recalibration_logit_shift"` // added to the pooled log-odds of p(target)
	TimeoutBias float64 `json:"time_exit_bias_pct"`        // added to the pooled time-exit return
	RecalWeight float64 `json:"recalibration_weight"`      // recency-weighted forecasts behind them
}

const (
	recalHalfLife = 10.0 // cycles
	recalMinW     = 20.0 // recency-weighted forecasts needed before recalibrating
)

// recalibrate fits the pooled consensus's systematic bias on resolved
// forecasts, recent cycles weighted more (half-life recalHalfLife cycles): a
// log-odds shift for p(target), shrunk toward zero, and the mean error of the
// time-exit return, shrunk the same way. It fits the pre-recalibration
// consensus, so applying it does not feed back into the next fit. Tested on
// the firm's first 531 resolved forecasts, fitting on each cycle's past and
// scoring the next 8 cycles, it cut the consensus Brier score from 0.148 to
// 0.110 on average.
func recalibrate(fcs []model.Forecast) (shift, bias, weight float64) {
	var last int64
	for _, fc := range fcs {
		if fc.CycleID > last {
			last = fc.CycleID
		}
	}
	w := func(fc model.Forecast) float64 { return math.Pow(0.5, float64(last-fc.CycleID)/recalHalfLife) }
	raw := func(fc model.Forecast) model.OutcomeProbs {
		if fc.Raw != nil {
			return *fc.Raw
		}
		return fc.Consensus
	}
	var errSum, errW float64
	for _, fc := range fcs {
		weight += w(fc)
		if fc.Outcome == "timeout" {
			errSum += w(fc) * (fc.OutcomeRetPct - raw(fc).TimeoutRet)
			errW += w(fc)
		}
	}
	if weight < recalMinW {
		return 0, 0, round2(weight)
	}
	// Newton steps on the weighted log-likelihood with a ridge penalty (prior sd ≈ 0.7).
	const ridge = 2.0
	for i := 0; i < 50; i++ {
		g, h := ridge*shift, ridge
		for _, fc := range fcs {
			p := sigmoid(logit(raw(fc).PTarget) + shift)
			y := 0.0
			if fc.Outcome == "target" {
				y = 1
			}
			g += w(fc) * (p - y)
			h += w(fc) * p * (1 - p)
		}
		step := g / h
		shift -= step
		if math.Abs(step) < 1e-6 {
			break
		}
	}
	shift = math.Max(-2, math.Min(1, shift))
	bias = errSum / (errW + 10)
	return round3(shift), round2(bias), round2(weight)
}

func (f *Firm) calibration() calibration {
	fcs, _ := f.store.ListForecastsByResolution(true, 5000)
	c := calibration{Agents: map[string]calibStat{}, BaseWeight: 0.5}
	add := func(s calibStat, p, o float64) calibStat {
		s.Brier = (s.Brier*float64(s.N) + (p-o)*(p-o)) / float64(s.N+1)
		s.N++
		return s
	}
	hits := 0
	for _, fc := range fcs {
		o := 0.0
		if fc.Outcome == "target" {
			o, hits = 1, hits+1
		}
		c.Base = add(c.Base, fc.Base.PTarget, o)
		c.Consensus = add(c.Consensus, fc.Consensus.PTarget, o)
		if len(fc.Panel) > 0 {
			c.Panel = add(c.Panel, fc.PanelPTarget, o)
		}
		for _, e := range fc.Panel {
			c.Agents[e.AgentID] = add(c.Agents[e.AgentID], e.PTarget, o)
		}
	}
	c.Resolved = len(fcs)
	if c.Resolved > 0 {
		c.HitRate = round3(float64(hits) / float64(c.Resolved))
	}
	if c.Base.N >= 5 && c.Panel.N >= 5 {
		wb, wp := 1/(c.Base.Brier+0.02), 1/(c.Panel.Brier+0.02)
		c.BaseWeight = math.Max(0.2, math.Min(0.8, wb/(wb+wp)))
	}
	if f.cfg.ForecastRecalibrate {
		c.Shift, c.TimeoutBias, c.RecalWeight = recalibrate(fcs)
	}
	return c
}

// weight is a forecaster's pooling weight: inverse Brier once there is a
// track record, otherwise the weight of a coin-flip forecaster.
func (c calibration) weight(agent string) float64 {
	if s, ok := c.Agents[agent]; ok && s.N >= 5 {
		return 1 / (s.Brier + 0.02)
	}
	return 1 / (0.25 + 0.02)
}

// ---------- forecast brief (what analysts forecast against) ----------

func (r *cycleRun) forecastBrief(coins []string) []map[string]any {
	f := r.f
	var out []map[string]any
	for _, c := range coins {
		r.mu.Lock()
		m := r.sheets[c]
		r.mu.Unlock()
		if m == nil {
			continue
		}
		b := f.outcomeProbs(m)
		out = append(out, map[string]any{
			"coin": c, "entry_usdt": sig(m.EntryUSDT, 7), "stop_usdt": sig(m.StopUSDT, 7), "target_usdt": sig(m.TargetUSDT, 7),
			"loss_at_stop_pct": m.StopPct, "gain_at_target_pct": m.TargetPct, "time_stop_hours": m.HorizonHours,
			"base_rate": map[string]any{"p_target_first": b.PTarget, "p_stop_first": b.PStop, "p_time_exit": b.PTimeout,
				"avg_time_exit_return_pct": b.TimeoutRet, "ev_after_costs_pct": b.EVPct},
			"base_rate_sources": map[string]any{"historical_6w": m.EmpProbTarget, "similar_setups": m.SetupTargetFirst, "similar_setup_samples": m.SetupSamples,
				"monte_carlo_drift_shrunk": m.MCProbTarget},
			"break_even_p_target_three_outcome": round3(breakEven3(m.TargetPct, m.StopPct, b.TimeoutRet, b.PStop/math.Max(1e-9, b.PStop+b.PTimeout), b.PTimeout/math.Max(1e-9, b.PStop+b.PTimeout), sheetCost(m))),
			"break_even_p_target_stop_only":     round3((m.StopPct + sheetCost(m)) / (m.TargetPct + m.StopPct)),
			"round_trip_cost_pct":               sheetCost(m),
			"quant_desk":                        quantBrief(m.Quant),
		})
	}
	return out
}

// ---------- confirmation engine ----------

func (f *Firm) confirmations(cd *market.CoinData, m *model.MathSheet, fc *model.Forecast) []model.Check {
	var out []model.Check
	add := func(name string, ok bool, detail string) {
		res := "fail"
		if ok {
			res = "pass"
		}
		out = append(out, model.Check{Agent: "confirmation_engine", Name: name, Result: res, Detail: detail})
	}
	add("4h trend", cd.Trend4h == "up", "4h trend is "+cd.Trend4h)
	add("price above 1h EMA50", cd.PriceUSDT > cd.EMA50, fmt.Sprintf("price %.6g vs EMA50 %.6g", cd.PriceUSDT, cd.EMA50))
	add("EMA alignment", cd.EMA20 > cd.EMA50, fmt.Sprintf("EMA20 %.6g vs EMA50 %.6g", cd.EMA20, cd.EMA50))
	add("momentum", cd.MACDHist > 0, fmt.Sprintf("MACD histogram %.4g", cd.MACDHist))
	add("RSI zone", cd.RSI14 >= 45 && cd.RSI14 <= 72, fmt.Sprintf("RSI(1h) %.1f (healthy 45–72)", cd.RSI14))
	add("volume", cd.VolumeZ >= 0, fmt.Sprintf("volume z-score %.2f", cd.VolumeZ))
	add("relative strength", cd.RelStrength7d >= 0 || cd.Coin == "BTC", fmt.Sprintf("7d vs BTC %+.2f%%", cd.RelStrength7d))
	add("similar setups beat baseline", m != nil && m.SetupSamples >= 20 && m.SetupEdgePct >= 0,
		fmt.Sprintf("%d similar setups, next-24h edge vs baseline %+.2f%%", m.SetupSamples, m.SetupEdgePct))
	pooled := fc.Consensus.PTarget
	if fc.Raw != nil {
		pooled = fc.Raw.PTarget
	}
	panelOK := len(fc.Panel) >= 2 && fc.Dispersion <= 0.15 && pooled >= fc.Base.PTarget-0.03
	add("panel agreement", panelOK, fmt.Sprintf("%d forecasters, dispersion %.2f, pooled %.0f%% vs base %.0f%%", len(fc.Panel), fc.Dispersion, pooled*100, fc.Base.PTarget*100))
	add("liquidity", cd.SpreadBps <= 10 && cd.QuoteVol24h >= f.cfg.MinVolumeUSDT, fmt.Sprintf("spread %.1f bps, 24h volume $%.0fM", cd.SpreadBps, cd.QuoteVol24h/1e6))
	return out
}

// ---------- consensus stage ----------

func (r *cycleRun) consensus(st *model.StageRecord) (string, any, error) {
	f := r.f
	cal := f.calibration()
	held := map[string]bool{}
	for _, h := range r.held {
		held[h] = true
	}
	var fcs []*model.Forecast
	err := f.sysWork("forecast_aggregator", r.c.ID, "Forecast consensus", func() (string, string, error) {
		var b strings.Builder
		b.WriteString("| Coin | Base p(target) | Panel p | Consensus p | p(stop) | p(time exit) | EV after costs | Dispersion |\n|---|---|---|---|---|---|---|---|\n")
		for _, c := range r.candidates {
			r.mu.Lock()
			m := r.sheets[c]
			r.mu.Unlock()
			cd := r.snap.Coins[c]
			if m == nil || cd == nil || m.TargetPct <= 0 {
				continue
			}
			fc := &model.Forecast{CycleID: r.c.ID, Coin: c, CreatedAt: time.Now(), HorizonHours: m.HorizonHours,
				EntryUSDT: m.EntryUSDT, StopUSDT: m.StopUSDT, TargetUSDT: m.TargetUSDT, GainPct: m.TargetPct, LossPct: m.StopPct,
				Base: f.outcomeProbs(m), BaseWeight: cal.BaseWeight, Held: held[c]}
			var sum, wsum, rsum float64
			var ps []float64
			for id, v := range r.views {
				for _, cv := range v.Views {
					if cv.Coin != c || cv.PTarget <= 0 || cv.PTarget >= 1 {
						continue
					}
					w := cal.weight(id)
					tr := math.Max(-fc.LossPct, math.Min(fc.GainPct, cv.TimeoutRet))
					fc.Panel = append(fc.Panel, model.ForecastEntry{AgentID: id, PTarget: round3(cv.PTarget), TimeoutRet: round2(tr), Stance: cv.Stance,
						Confidence: cv.Confidence, Reason: firstOf(cv.KeyPoints), Weight: round3(w)})
					sum += w * logit(cv.PTarget)
					wsum += w
					rsum += tr
					ps = append(ps, cv.PTarget)
				}
			}
			sort.Slice(fc.Panel, func(i, j int) bool { return fc.Panel[i].AgentID < fc.Panel[j].AgentID })
			pT, tret := fc.Base.PTarget, fc.Base.TimeoutRet
			if wsum > 0 {
				fc.PanelPTarget = round3(sigmoid(sum / wsum))
				pT = sigmoid(cal.BaseWeight*logit(fc.Base.PTarget) + (1-cal.BaseWeight)*sum/wsum)
				tret = cal.BaseWeight*fc.Base.TimeoutRet + (1-cal.BaseWeight)*rsum/float64(len(ps))
				fc.Dispersion = round3(stdOf(ps))
			}
			sShare, nShare := 0.5, 0.5
			if d := fc.Base.PStop + fc.Base.PTimeout; d > 0 {
				sShare, nShare = fc.Base.PStop/d, fc.Base.PTimeout/d
			}
			outcomes := func(pT, tret float64) model.OutcomeProbs {
				rest := 1 - pT
				o := model.OutcomeProbs{PTarget: round3(pT), PStop: round3(rest * sShare), PTimeout: round3(rest * nShare), TimeoutRet: round2(tret)}
				o.EVPct = round3(threeOutcomeEV(pT, rest*sShare, rest*nShare, fc.GainPct, fc.LossPct, tret, sheetCost(m)))
				return o
			}
			fc.Consensus = outcomes(pT, tret)
			if cal.Shift != 0 || cal.TimeoutBias != 0 {
				raw := fc.Consensus
				fc.Raw = &raw
				fc.Consensus = outcomes(sigmoid(logit(pT)+cal.Shift), math.Max(-fc.LossPct, math.Min(fc.GainPct, tret+cal.TimeoutBias)))
			}
			if len(ps) > 0 {
				pp := fc.PanelPTarget
				fc.PanelEVPct = round3(threeOutcomeEV(pp, (1-pp)*sShare, (1-pp)*nShare, fc.GainPct, fc.LossPct, rsum/float64(len(ps)), sheetCost(m)))
			}

			fc.Checks = f.confirmations(cd, m, fc)
			for _, ch := range fc.Checks {
				fc.ConfirmTotal++
				if ch.Result == "pass" {
					fc.ConfirmPassed++
				}
			}
			fc.ConfirmScore = round2(float64(fc.ConfirmPassed) / float64(fc.ConfirmTotal))
			// A holding is kept or exited on its value as it stands (its own
			// stop, target and time left, with this panel's view carried onto
			// those levels); the template-level numbers decide only adds.
			r.mu.Lock()
			hv := r.holdVals[c]
			r.mu.Unlock()
			if fc.Held && hv != nil {
				tiltHold(hv, fc)
			}
			switch {
			case fc.Held && hv != nil && hv.PTarget > 0 && hv.GrossEVPct <= 0:
				fc.Recommend = "exit"
			case fc.Held && hv == nil && (pooledEV(fc) < -0.25 || fc.ConfirmScore < 0.3):
				fc.Recommend = "exit"
			case fc.Held:
				// A holding that would pass as a new buy may be added to; the
				// size multiple prices the add exactly as it would an entry.
				fc.Recommend = "hold"
				if !panelVeto(fc) && fc.Consensus.EVPct >= f.cfg.ConsensusMinEV && fc.ConfirmScore >= f.cfg.MinConfirmScore {
					fc.SizeMultiple = buyMultiple(fc)
				}
			case panelVeto(fc):
				fc.Recommend = "watch"
			case fc.Consensus.EVPct >= f.cfg.ConsensusMinEV && fc.ConfirmScore >= f.cfg.MinConfirmScore:
				fc.Recommend = "buy"
				fc.SizeMultiple = buyMultiple(fc)
			case fc.Consensus.EVPct > 0:
				fc.Recommend = "watch"
			default:
				fc.Recommend = "avoid"
			}
			fc.Summary = fmt.Sprintf("Base %.0f%% → panel %.0f%% → consensus %.0f%% target-first (stop %.0f%%, time exit %.0f%% at %+.2f%%); EV %+.2f%% after costs; %d/%d confirmations → %s",
				fc.Base.PTarget*100, fc.PanelPTarget*100, fc.Consensus.PTarget*100, fc.Consensus.PStop*100, fc.Consensus.PTimeout*100, fc.Consensus.TimeoutRet,
				fc.Consensus.EVPct, fc.ConfirmPassed, fc.ConfirmTotal, strings.ToUpper(fc.Recommend))
			if !fc.Held {
				fc.Summary += " · " + panelGateText(fc)
			} else if fc.SizeMultiple > 0 {
				fc.Summary += fmt.Sprintf(" · an add at these levels qualifies at size multiple %.2f", fc.SizeMultiple)
			}
			if fc.Held && hv != nil && hv.PTarget > 0 {
				fc.Summary += fmt.Sprintf(" · as it stands (own stop %+.2f%%, target %+.2f%%, %dh left): %+.2f%% before costs", hv.ToStopPct, hv.ToTargetPct, hv.HoursLeft, hv.GrossEVPct)
			}
			fcs = append(fcs, fc)
			fmt.Fprintf(&b, "| %s | %.0f%% | %.0f%% | **%.0f%%** | %.0f%% | %.0f%% | **%+.2f%%** | %.2f |\n", c, fc.Base.PTarget*100, fc.PanelPTarget*100, fc.Consensus.PTarget*100,
				fc.Consensus.PStop*100, fc.Consensus.PTimeout*100, fc.Consensus.EVPct, fc.Dispersion)
		}
		fmt.Fprintf(&b, "\nPooling: weighted log-odds, base-rate weight %.2f (the time-exit return is pooled with the same weight); %d resolved forecasts so far, target hit rate %.0f%%.\n", cal.BaseWeight, cal.Resolved, cal.HitRate*100)
		head := fmt.Sprintf("%d coins forecast; base-rate weight %.2f", len(fcs), cal.BaseWeight)
		if cal.Shift != 0 || cal.TimeoutBias != 0 {
			fmt.Fprintf(&b, "Recalibration on the resolved record (recency-weighted, half-life %.0f cycles, weight %.0f): log-odds of p(target) %+.3f, time-exit return %+.2f%%. The consensus above is recalibrated; the pooled forecast before it is kept as raw_consensus.\n", recalHalfLife, cal.RecalWeight, cal.Shift, cal.TimeoutBias)
			head += fmt.Sprintf("; recalibrated (log-odds %+.2f, time exit %+.2f%%)", cal.Shift, cal.TimeoutBias)
		}
		return head, b.String(), nil
	})
	r.tiltHoldings()
	if err != nil {
		return "", nil, err
	}
	f.sysWork("confirmation_engine", r.c.ID, "Confirmation checklist", func() (string, string, error) {
		var b strings.Builder
		var parts []string
		for _, fc := range fcs {
			fmt.Fprintf(&b, "### %s — %d/%d → %s\n\n", fc.Coin, fc.ConfirmPassed, fc.ConfirmTotal, strings.ToUpper(fc.Recommend))
			for _, ch := range fc.Checks {
				fmt.Fprintf(&b, "- %s **%s**: %s\n", map[string]string{"pass": "✓", "fail": "✗"}[ch.Result], ch.Name, ch.Detail)
			}
			b.WriteString("\n")
			parts = append(parts, fmt.Sprintf("%s %d/%d", fc.Coin, fc.ConfirmPassed, fc.ConfirmTotal))
		}
		return strings.Join(parts, ", "), b.String(), nil
	})

	// Ideas: the best buys by consensus EV, plus exits for weak holdings.
	sort.SliceStable(fcs, func(i, j int) bool { return fcs[i].Consensus.EVPct > fcs[j].Consensus.EVPct })
	r.forecasts = map[string]*model.Forecast{}
	buys := 0
	for _, fc := range fcs {
		allowance := f.cfg.IdeasPerCycle
		if f.cfg.SystematicSleeve {
			allowance += f.cfg.SystematicMaxPerCycle
		}
		if (fc.Recommend == "buy" && buys < allowance) || fc.Recommend == "exit" {
			fc.Selected = true
			if fc.Recommend == "buy" {
				buys++
			}
			r.ideas = append(r.ideas, r.ideaFromForecast(fc))
		}
		f.store.CreateForecast(fc)
		r.forecasts[fc.Coin] = fc
		f.bus.Publish("forecast", fc)
	}
	r.mu.Lock()
	r.c.Stats.Forecasts = len(fcs)
	for _, i := range r.ideas {
		r.c.Ideas = append(r.c.Ideas, i.Coin+":"+i.Direction)
	}
	r.mu.Unlock()
	if len(r.ideas) > 0 {
		r.paDone = make(chan struct{})
		go func() {
			defer close(r.paDone)
			r.portfolioAnalysis()
		}()
	}
	var parts []string
	for _, fc := range fcs {
		parts = append(parts, fmt.Sprintf("%s %s (EV %+.2f%%, %d/%d)", fc.Coin, fc.Recommend, fc.Consensus.EVPct, fc.ConfirmPassed, fc.ConfirmTotal))
	}
	out := map[string]any{"forecasts": fcs, "calibration": cal}
	return fmt.Sprintf("Ideas: %s. %s", orNone(r.c.Ideas), strings.Join(parts, "; ")), out, nil
}

// stanceText tallies the panel's stances as up/down/flat.
func stanceText(fc *model.Forecast) string {
	var up, down int
	for _, e := range fc.Panel {
		switch e.Stance {
		case "bullish":
			up++
		case "bearish":
			down++
		}
	}
	return fmt.Sprintf("%d↑/%d↓/%d→", up, down, len(fc.Panel)-up-down)
}

// panelVeto is the panel gate: no new long unless the analysts' own pooled
// numbers also give positive EV, so the trade never rests on the base rate
// alone.
// buyMultiple scales a calculator size by the confirmation checklist, halved
// when the panel is majority-bearish.
func buyMultiple(fc *model.Forecast) float64 {
	m := 0.5 + 0.5*fc.ConfirmScore
	if bearishMajority(fc) {
		m /= 2
	}
	return round2(m)
}

// pooledEV is the consensus EV before recalibration. Holdings are judged on
// it: the recalibration was fitted on entries, not on remaining trades.
func pooledEV(fc *model.Forecast) float64 {
	if fc.Raw != nil {
		return fc.Raw.EVPct
	}
	return fc.Consensus.EVPct
}

func panelVeto(fc *model.Forecast) bool {
	return fc != nil && len(fc.Panel) > 0 && fc.PanelEVPct <= 0
}

// panelGateText explains the panel gate's ruling for a new long.
func panelGateText(fc *model.Forecast) string {
	switch {
	case fc == nil || len(fc.Panel) == 0:
		return "panel gate: no panel forecasts"
	case panelVeto(fc):
		return fmt.Sprintf("panel gate: the analysts' own numbers give EV %+.2f%% (%s), so no new long", fc.PanelEVPct, stanceText(fc))
	case bearishMajority(fc):
		return fmt.Sprintf("panel gate: analysts' own EV %+.2f%%, but %s is majority-bearish, so the size multiple is halved", fc.PanelEVPct, stanceText(fc))
	default:
		return fmt.Sprintf("panel gate: analysts' own EV %+.2f%% (%s) agrees", fc.PanelEVPct, stanceText(fc))
	}
}

// bearishMajority reports a panel where more than half are bearish; such a
// long trades at half the size multiple.
func bearishMajority(fc *model.Forecast) bool {
	if fc == nil {
		return false
	}
	down := 0
	for _, e := range fc.Panel {
		if e.Stance == "bearish" {
			down++
		}
	}
	return 2*down > len(fc.Panel)
}

func firstOf(xs []string) string {
	if len(xs) == 0 {
		return ""
	}
	return xs[0]
}

// ideaFromForecast turns a selected forecast into a research idea, with the
// analysts' median price target and their strongest evidence.
func (r *cycleRun) ideaFromForecast(fc *model.Forecast) ideaOut {
	dir := "long"
	if fc.Recommend == "exit" {
		dir = "exit"
	}
	var targets []float64
	var evidence []string
	for id, v := range r.views {
		for _, cv := range v.Views {
			if cv.Coin == fc.Coin {
				if cv.PriceTarget > 0 {
					targets = append(targets, cv.PriceTarget)
				}
				if len(cv.KeyPoints) > 0 && len(evidence) < 4 {
					evidence = append(evidence, r.f.agentName(id)+": "+cv.KeyPoints[0])
				}
			}
		}
	}
	target := fc.TargetUSDT
	if len(targets) > 0 {
		sort.Float64s(targets)
		if med := targets[len(targets)/2]; med > fc.EntryUSDT {
			target = med
		}
	}
	return ideaOut{Coin: fc.Coin, Direction: dir, Thesis: fc.Summary, Conviction: int(math.Round(fc.ConfirmScore * 100)),
		TargetUSDT: target, HorizonHours: fc.HorizonHours, Evidence: evidence,
		Invalidation: fmt.Sprintf("a trade below the stop %.6g, or the time stop after %dh", fc.StopUSDT, fc.HorizonHours)}
}

func (r *cycleRun) consensusDigest(coins []string) []map[string]any {
	var out []map[string]any
	for _, c := range coins {
		fc := r.forecasts[c]
		if fc == nil {
			continue
		}
		var checks []string
		for _, ch := range fc.Checks {
			checks = append(checks, fmt.Sprintf("[%s] %s: %s", strings.ToUpper(ch.Result), ch.Name, ch.Detail))
		}
		var panel []string
		for _, e := range fc.Panel {
			panel = append(panel, fmt.Sprintf("%s %.0f%% (%s)", r.f.agentName(e.AgentID), e.PTarget*100, e.Reason))
		}
		out = append(out, map[string]any{"coin": c, "forecast_id": fc.ID, "levels": map[string]any{"entry": fc.EntryUSDT, "stop": fc.StopUSDT, "target": fc.TargetUSDT, "time_stop_hours": fc.HorizonHours},
			"base_rate": fc.Base, "consensus": fc.Consensus, "dispersion": fc.Dispersion, "panel": panel,
			"confirmations": fmt.Sprintf("%d/%d", fc.ConfirmPassed, fc.ConfirmTotal), "checks": checks,
			"recommendation": fc.Recommend, "size_multiple": fc.SizeMultiple})
	}
	return out
}

// ---------- resolution ----------

// resolveForecasts settles every forecast whose horizon has passed against
// the actual hourly price path: target first, stop first, or time exit.
func (f *Firm) resolveForecasts(ctx context.Context, max int) (int, error) {
	open, err := f.store.ListForecastsByResolution(false, 2000)
	if err != nil {
		return 0, err
	}
	n := 0
	for i := len(open) - 1; i >= 0 && n < max; i-- {
		fc := &open[i]
		if time.Since(fc.CreatedAt) < time.Duration(fc.HorizonHours)*time.Hour+10*time.Minute {
			continue
		}
		cs, err := f.mkt.KlinesFrom(ctx, f.mkt.Symbol(fc.Coin), "1h", fc.CreatedAt, fc.HorizonHours+1)
		if err != nil || len(cs) < fc.HorizonHours/2 {
			continue
		}
		outcome, ret := resolvePath(cs, fc.EntryUSDT, fc.StopUSDT, fc.TargetUSDT, fc.HorizonHours)
		now := time.Now()
		fc.Resolved, fc.Outcome, fc.OutcomeRetPct, fc.ResolvedAt = true, outcome, round2(ret*100), &now
		f.store.SaveForecast(fc)
		f.bus.Publish("forecast", fc)
		n++
	}
	return n, nil
}

// resolvePath walks candles: a candle that trades both levels counts as the
// stop (conservative), matching the back-tests.
func resolvePath(cs []market.Candle, entry, stop, target float64, h int) (string, float64) {
	if len(cs) > h {
		cs = cs[:h]
	}
	for _, c := range cs {
		if c.Low <= stop {
			return "stop", stop/entry - 1
		}
		if c.High >= target {
			return "target", target/entry - 1
		}
	}
	return "timeout", cs[len(cs)-1].Close/entry - 1
}

// forecastHistory is the forecast track record shown to entitled agents.
func (f *Firm) forecastHistory(n int) any {
	cal := f.calibration()
	if cal.Resolved == 0 {
		return "No forecasts resolved yet; forecasts resolve when their time stop passes. Until then, stay close to the base rates."
	}
	agents := map[string]string{}
	for id, s := range cal.Agents {
		agents[f.agentName(id)] = fmt.Sprintf("Brier %.3f over %d", s.Brier, s.N)
	}
	recent, _ := f.store.ListForecastsByResolution(true, n)
	var lines []string
	for _, fc := range recent {
		lines = append(lines, fmt.Sprintf("%s %s: consensus %.0f%% target-first → %s (%+.2f%%)", fc.CreatedAt.In(ist).Format("02 Jan 15:04"), fc.Coin, fc.Consensus.PTarget*100, fc.Outcome, fc.OutcomeRetPct))
	}
	return map[string]any{
		"resolved": cal.Resolved, "actual_target_hit_rate": cal.HitRate,
		"brier_base_rate": cal.Base, "brier_panel": cal.Panel, "brier_consensus": cal.Consensus,
		"brier_by_forecaster": agents, "recent": lines,
		"consensus_recalibration": map[string]any{"logit_shift": cal.Shift, "time_exit_bias_pct": cal.TimeoutBias, "weight": cal.RecalWeight},
		"note":                    "Brier score: lower is better; 0.25 is a coin flip. Forecasters with better scores get more weight. The consensus is recalibrated on the resolved record: a negative log-odds shift means the panel and base rates have forecast the target more often than it was hit.",
	}
}

// CalibrationView is the calibration report for the dashboard.
func (f *Firm) CalibrationView() map[string]any {
	cal := f.calibration()
	type row struct {
		Agent  string  `json:"agent"`
		N      int     `json:"n"`
		Brier  float64 `json:"brier"`
		Weight float64 `json:"weight"`
	}
	rows := []row{}
	for id, s := range cal.Agents {
		rows = append(rows, row{id, s.N, round3(s.Brier), round3(cal.weight(id))})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Brier < rows[j].Brier })
	return map[string]any{"calibration": cal, "forecasters": rows}
}
