package firm

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"cryptofirm/internal/model"
)

// ---------- outcome learner ----------
//
// The learner is a Bayesian contextual bandit. Every fully closed position
// is one episode: its context is the buy's decision-time features and its
// reward is the realised R-multiple (P&L ÷ planned loss at the stop) minus
// the R the house model expected (EV ÷ stop distance). A ridge-regularised
// linear model with exponential forgetting learns where the house model is
// too optimistic or too pessimistic, and each new buy's size multiple follows
// from the predicted correction, weighted by how certain it is. With little
// history the prior holds every multiple at 1.

var learnFeatures = []string{"baseline", "house EV %", "confirmations", "reward:risk", "extension vs EMA50", "daily volatility", "risk-on regime", "systematic sleeve", "add to a holding",
	"momentum score", "trend persistence", "volatility regime"}

const (
	learnPrior  = 4.0  // prior precision of every weight (sd 0.5R): shrinks to "the house model is right"
	learnDecay  = 0.97 // weight of an episode per later episode (memory ≈ 33 trades)
	learnNoise  = 1.2  // prior σ of one trade's R outcome (a stop is −1R, a target +2R or more)
	learnNoiseN = 8.0  // pseudo-trades behind that prior
	learnRamp   = 4.0  // confidence × n/(n+4): a handful of trades never moves size much
	learnGain   = 0.5  // size change per R of confidently predicted correction
	learnMinMul = 0.5
	learnMaxMul = 1.3
)

func clampf(x, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, x)) }

// learnX is a buy's feature vector, from what was known when it was decided.
// The quant desk's measures (nil for buys decided before it existed) add
// momentum, trend persistence (24h variance ratio) and the volatility regime.
func learnX(ev, confirm, rr, z, dailyVol float64, regime, origin string, add bool, q *model.QuantMetrics) []float64 {
	reg := 0.0
	switch regime {
	case "risk_on":
		reg = 1
	case "risk_off":
		reg = -1
	}
	b := func(v bool) float64 {
		if v {
			return 1
		}
		return 0
	}
	var mom, persist, volReg float64
	if q != nil && q.HoursUsed > 0 {
		mom, persist = q.MomScore, clampf((q.VR24-1)*2, -1, 1)
		if q.VolRegime > 0 {
			volReg = clampf(q.VolRegime-1, -1, 2)
		}
	}
	return []float64{1, clampf(ev, -3, 3), clampf(2*(confirm-0.5), -1, 1), clampf(rr-2, -2, 2), clampf(z/2, -2, 2),
		clampf((dailyVol-4)/3, -2, 2), reg, b(origin == "systematic"), b(add), mom, persist, volReg}
}

// episode is one closed position: everything sold under one entry proposal.
type episode struct {
	ProposalID int64     `json:"proposal_id"`
	Coin       string    `json:"coin"`
	Origin     string    `json:"origin"`
	OpenedAt   time.Time `json:"opened_at"`
	ClosedAt   time.Time `json:"closed_at"`
	Exit       string    `json:"exit"`
	PnLINR     float64   `json:"pnl_inr"`
	CostINR    float64   `json:"cost_inr"`
	RiskINR    float64   `json:"planned_risk_inr"`
	R          float64   `json:"realised_r"`
	ExpectedR  float64   `json:"house_expected_r"`
	Residual   float64   `json:"residual_r"`
	X          []float64 `json:"-"`
	TradeIDs   []int64   `json:"trade_ids"`
}

type learner struct {
	Mean     []float64
	Cov      [][]float64
	Noise    float64 // residual σ in R
	EffN     float64
	Episodes []episode
}

// stopPctOf is a buy's stop distance as a fraction of entry.
func stopPctOf(p *model.Proposal) float64 {
	if p.EntryUSDT <= 0 || p.StopUSDT <= 0 || p.StopUSDT >= p.EntryUSDT {
		return 0
	}
	return (p.EntryUSDT - p.StopUSDT) / p.EntryUSDT
}

// houseEV is the house-model EV % a buy was approved on.
func houseEV(p *model.Proposal) float64 {
	if o := proposalOutcomes(p); o != nil {
		return o.EVPct
	}
	return p.EVPct
}

// proposalX rebuilds the features of a buy decided before the learner
// recorded them.
func (f *Firm) proposalX(p *model.Proposal) []float64 {
	if p.Learn != nil && len(p.Learn.Features) == len(learnFeatures) {
		return p.Learn.Features
	}
	confirm := 0.5
	if p.ForecastID > 0 {
		if fc, err := f.store.GetForecast(p.ForecastID); err == nil {
			confirm = fc.ConfirmScore
		}
	}
	regime := ""
	if c, err := f.store.GetCycleSummary(p.CycleID); err == nil {
		regime = c.Regime
	}
	z, vol := 0.0, 4.0
	var q *model.QuantMetrics
	if p.Math != nil {
		z, vol, q = p.Math.ZScoreEMA50, p.Math.DailyVolPct, p.Math.Quant
	}
	return learnX(houseEV(p), confirm, p.RewardRisk, z, vol, regime, p.Origin, false, q)
}

// episodes groups closed trades by entry proposal, oldest first. Positions
// still partly open are left out until they close.
// committeeTrades drops the Trend Desk's trades: the outcome learner, the
// loss audit and the recovery plan judge the committee's process, and the
// desk's rules (a low hit rate with large winners, by design) would distort
// them.
func committeeTrades(ts []model.Trade) []model.Trade {
	out := ts[:0:0]
	for _, t := range ts {
		if t.Book != "desk" {
			out = append(out, t)
		}
	}
	return out
}

func (f *Firm) episodes() []episode {
	trades, _ := f.store.ListTrades(5000)
	trades = committeeTrades(trades)
	l := f.book()
	byProp := map[int64]*episode{}
	for i := len(trades) - 1; i >= 0; i-- {
		t := trades[i]
		if t.ProposalID == 0 {
			continue
		}
		if pos := l.Positions[t.Coin]; pos != nil && pos.ProposalID == t.ProposalID {
			continue
		}
		e := byProp[t.ProposalID]
		if e == nil {
			e = &episode{ProposalID: t.ProposalID, Coin: t.Coin, OpenedAt: t.OpenedAt}
			byProp[t.ProposalID] = e
		}
		e.PnLINR += t.PnLINR
		e.CostINR += t.CostBasisINR
		e.TradeIDs = append(e.TradeIDs, t.ID)
		if !t.ClosedAt.Before(e.ClosedAt) {
			e.ClosedAt, e.Exit = t.ClosedAt, t.ExitReason
		}
	}
	// Load the proposals, then their forecasts and cycles, in three queries
	// rather than three per episode.
	pids := make([]int64, 0, len(byProp))
	for pid := range byProp {
		pids = append(pids, pid)
	}
	f.store.Prefetch("proposals", pids)
	var fids, cids []int64
	for _, pid := range pids {
		if p, err := f.store.GetProposal(pid); err == nil {
			fids, cids = append(fids, p.ForecastID), append(cids, p.CycleID)
		}
	}
	f.store.Prefetch("forecasts", fids)
	f.store.Prefetch("cycles", cids)
	var out []episode
	for pid, e := range byProp {
		p, err := f.store.GetProposal(pid)
		if err != nil || p.Action != "BUY" {
			continue
		}
		sp := stopPctOf(p)
		if sp <= 0 || e.CostINR <= 0 {
			continue
		}
		e.Origin = p.Origin
		e.RiskINR = round2(e.CostINR * sp)
		e.R = round3(clampf(e.PnLINR/e.RiskINR, -3, 5))
		e.ExpectedR = round3(houseEV(p) / (sp * 100))
		e.Residual = round3(clampf(e.R-e.ExpectedR, -3, 3))
		e.X = f.proposalX(p)
		e.PnLINR, e.CostINR = round2(e.PnLINR), round2(e.CostINR)
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ClosedAt.Before(out[j].ClosedAt) })
	return out
}

// trainLearner fits the Bayesian linear model of residual R, discounting
// older episodes, and estimates the residual noise with a 1.2R prior.
func trainLearner(eps []episode) *learner {
	d := len(learnFeatures)
	L := &learner{Episodes: eps, Noise: learnNoise}
	w := make([]float64, len(eps))
	for i := range eps {
		w[i] = math.Pow(learnDecay, float64(len(eps)-1-i))
		L.EffN += w[i]
	}
	for iter := 0; iter < 3; iter++ {
		s2 := L.Noise * L.Noise
		A := make([][]float64, d)
		b := make([]float64, d)
		for j := range A {
			A[j] = make([]float64, d)
			A[j][j] = learnPrior
		}
		for i, e := range eps {
			for j := 0; j < d; j++ {
				b[j] += w[i] * e.X[j] * e.Residual / s2
				for k := 0; k < d; k++ {
					A[j][k] += w[i] * e.X[j] * e.X[k] / s2
				}
			}
		}
		L.Cov = invert(A)
		L.Mean = matVec(L.Cov, b)
		ss, sw := 0.0, 0.0
		for i, e := range eps {
			r := e.Residual - dot(L.Mean, e.X)
			ss += w[i] * r * r
			sw += w[i]
		}
		L.Noise = math.Sqrt((ss + learnNoiseN*learnNoise*learnNoise) / (sw + learnNoiseN))
	}
	return L
}

// score is the learner's view of one buy with features x.
func (L *learner) score(x []float64, expectedR float64) *model.LearnScore {
	m := dot(L.Mean, x)
	v := dot(x, matVec(L.Cov, x))
	conf := 0.0
	if m*m+v > 0 {
		conf = m * m / (m*m + v) * L.EffN / (L.EffN + learnRamp)
	}
	s := &model.LearnScore{Features: x, ExpectedR: round3(expectedR), ResidualR: round3(m), SDR: round3(math.Sqrt(v)),
		Confidence: round2(conf), Multiple: round2(clampf(1+learnGain*conf*m, learnMinMul, learnMaxMul)), Trades: len(L.Episodes)}
	type contrib struct {
		name string
		v    float64
	}
	var cs []contrib
	for j, name := range learnFeatures {
		if c := L.Mean[j] * x[j]; math.Abs(c) >= 0.02 {
			cs = append(cs, contrib{name, c})
		}
	}
	sort.Slice(cs, func(i, j int) bool { return math.Abs(cs[i].v) > math.Abs(cs[j].v) })
	for i, c := range cs {
		if i >= 3 {
			break
		}
		s.Drivers = append(s.Drivers, fmt.Sprintf("%s %+.2fR", c.name, c.v))
	}
	if len(s.Drivers) == 0 {
		s.Drivers = []string{fmt.Sprintf("no learned correction yet (%d closed trades; the prior keeps the multiple at 1)", len(L.Episodes))}
	}
	return s
}

// weights describes what the learner has learned, feature by feature.
func (L *learner) weights() []map[string]any {
	var out []map[string]any
	for j, name := range learnFeatures {
		sd := math.Sqrt(L.Cov[j][j])
		out = append(out, map[string]any{"feature": name, "weight_r": round3(L.Mean[j]), "sd_r": round3(sd), "z": round2(L.Mean[j] / sd)})
	}
	return out
}

func (L *learner) headline() string {
	if len(L.Episodes) == 0 {
		return "No closed positions to learn from yet: every learned size multiple is 1"
	}
	sumR, sumRes, wins := 0.0, 0.0, 0
	for _, e := range L.Episodes {
		sumR += e.R
		sumRes += e.Residual
		if e.PnLINR > 0 {
			wins++
		}
	}
	n := float64(len(L.Episodes))
	return fmt.Sprintf("Learned from %d closed position(s) (effective %.1f): %d won, mean realised %+.2fR vs house model %+.2fR (residual %+.2fR, noise σ %.2fR)",
		len(L.Episodes), L.EffN, wins, sumR/n, (sumR-sumRes)/n, sumRes/n, L.Noise)
}

func (L *learner) evidence() string {
	var b strings.Builder
	b.WriteString("Reward = realised R − house-model expected R. Weights are posterior means ± sd (R per unit of feature).\n\n| Feature | Weight | ± sd | z |\n|---|---|---|---|\n")
	for _, w := range L.weights() {
		fmt.Fprintf(&b, "| %s | %+.3f | %.3f | %+.2f |\n", w["feature"], w["weight_r"], w["sd_r"], w["z"])
	}
	b.WriteString("\n| Coin | Closed | Exit | P&L ₹ | Realised R | Expected R | Residual |\n|---|---|---|---|---|---|---|\n")
	for i := len(L.Episodes) - 1; i >= 0 && i >= len(L.Episodes)-15; i-- {
		e := L.Episodes[i]
		fmt.Fprintf(&b, "| %s | %s | %s | %+.0f | %+.2f | %+.2f | %+.2f |\n", e.Coin, e.ClosedAt.In(ist).Format("02 Jan 15:04"), e.Exit, e.PnLINR, e.R, e.ExpectedR, e.Residual)
	}
	return b.String()
}

// stats summarises realised R by a grouping key.
func (L *learner) stats(key func(episode) string) []map[string]any {
	type agg struct {
		n, wins  int
		r, pnl   float64
		residual float64
	}
	m := map[string]*agg{}
	for _, e := range L.Episodes {
		k := key(e)
		a := m[k]
		if a == nil {
			a = &agg{}
			m[k] = a
		}
		a.n++
		a.r += e.R
		a.residual += e.Residual
		a.pnl += e.PnLINR
		if e.PnLINR > 0 {
			a.wins++
		}
	}
	var out []map[string]any
	for k, a := range m {
		out = append(out, map[string]any{"group": k, "positions": a.n, "won": a.wins, "mean_r": round2(a.r / float64(a.n)), "mean_residual_r": round2(a.residual / float64(a.n)), "pnl_inr": round2(a.pnl)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["positions"].(int) > out[j]["positions"].(int) })
	return out
}

// summary is the learner's state for agents and the dashboard.
func (L *learner) summary() map[string]any {
	var recent []map[string]any
	for i := len(L.Episodes) - 1; i >= 0 && i >= len(L.Episodes)-12; i-- {
		recent = append(recent, map[string]any{"coin": L.Episodes[i].Coin, "closed": L.Episodes[i].ClosedAt.In(ist).Format("02 Jan 15:04"), "exit": L.Episodes[i].Exit,
			"pnl_inr": L.Episodes[i].PnLINR, "realised_r": L.Episodes[i].R, "house_expected_r": L.Episodes[i].ExpectedR, "residual_r": L.Episodes[i].Residual, "origin": L.Episodes[i].Origin})
	}
	return map[string]any{
		"method":         "Bayesian contextual bandit: reward = realised R − house-model expected R per closed position; ridge prior (shrinks to the house model), exponential forgetting (×0.97 per later trade). Size multiple = 1 + 0.5 × confidence × predicted correction, bounded 0.5–1.3; confidence = signal²/(signal² + variance) × n/(n+4), so a few trades barely move size.",
		"headline":       L.headline(),
		"positions":      len(L.Episodes),
		"effective_n":    round2(L.EffN),
		"noise_sd_r":     round3(L.Noise),
		"weights":        L.weights(),
		"by_exit":        L.stats(func(e episode) string { return e.Exit }),
		"by_origin":      L.stats(func(e episode) string { return e.Origin }),
		"recent_closed":  recent,
		"multiple_range": []float64{learnMinMul, learnMaxMul},
	}
}

func dot(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func matVec(m [][]float64, v []float64) []float64 {
	out := make([]float64, len(m))
	for i := range m {
		out[i] = dot(m[i], v)
	}
	return out
}

// invert inverts a small symmetric positive-definite matrix (Gauss–Jordan).
func invert(a [][]float64) [][]float64 {
	n := len(a)
	m := make([][]float64, n)
	inv := make([][]float64, n)
	for i := range a {
		m[i] = append([]float64{}, a[i]...)
		inv[i] = make([]float64, n)
		inv[i][i] = 1
	}
	for c := 0; c < n; c++ {
		p := c
		for r := c + 1; r < n; r++ {
			if math.Abs(m[r][c]) > math.Abs(m[p][c]) {
				p = r
			}
		}
		m[c], m[p] = m[p], m[c]
		inv[c], inv[p] = inv[p], inv[c]
		d := m[c][c]
		if math.Abs(d) < 1e-12 {
			continue
		}
		for k := 0; k < n; k++ {
			m[c][k] /= d
			inv[c][k] /= d
		}
		for r := 0; r < n; r++ {
			if r == c || m[r][c] == 0 {
				continue
			}
			x := m[r][c]
			for k := 0; k < n; k++ {
				m[r][k] -= x * m[c][k]
				inv[r][k] -= x * inv[c][k]
			}
		}
	}
	return inv
}

// ---------- recovery decider ----------
//
// The Recovery Decider balances losses without forcing a recovery: after a
// drawdown, a losing streak or a bad day it scales every buy down smoothly
// (never up because of a loss), keeps the firm adding positive-EV trades
// every cycle, and tells the desk how far the loss is and how it will close.

type loserView struct {
	Coin          string  `json:"coin"`
	UnrealizedINR float64 `json:"unrealized_inr"`
	UnrealizedPct float64 `json:"unrealized_pct"`
	ToStopPct     float64 `json:"to_stop_pct"`
	ToTargetPct   float64 `json:"to_target_pct"`
	HeldFor       string  `json:"held_for"`
	HoldEVPct     float64 `json:"remaining_trade_ev_pct"` // before costs, at the position's own levels and time left
	HoursLeft     int     `json:"hours_left,omitempty"`
	PanelEVPct    float64 `json:"panel_ev_pct_round_trip"`
	HoldCall      string  `json:"latest_hold_call"`
	Verdict       string  `json:"verdict"`
}

type recoveryPlan struct {
	At                  time.Time          `json:"at"`
	Mode                string             `json:"mode"` // normal, recovering, defensive, halted
	Scale               float64            `json:"risk_scale"`
	Components          map[string]float64 `json:"components"`
	EquityINR           float64            `json:"equity_inr"`
	PeakEquityINR       float64            `json:"peak_equity_inr"`
	DrawdownPct         float64            `json:"drawdown_pct"`
	DayPnLPct           float64            `json:"today_pnl_pct"`
	LossToRecoverINR    float64            `json:"loss_to_recover_inr"`
	LossStreak          int                `json:"loss_streak"`
	ExpectedPerTradeINR float64            `json:"expected_inr_per_trade"`          // at full size
	ExpectedAtScaleINR  float64            `json:"expected_inr_per_trade_at_scale"` // × risk_scale; what trades_to_recover divides by
	TradesToRecover     float64            `json:"trades_to_recover,omitempty"`
	OpenLosers          []loserView        `json:"open_losers"`
	Reasons             []string           `json:"reasons"`
	Rules               []string           `json:"rules"`
}

// recoveryScale is the size scale for a drawdown (from peak), today's P&L
// and the current losing streak. It is 1 when the firm is near its peak and
// falls smoothly to 0.35; a loss never raises it.
func recoveryScale(ddPct, dayPct float64, streak int, maxDD, dailyLimit float64) (float64, map[string]float64) {
	sDD := 1.0
	if maxDD > 1 {
		sDD = 1 - 0.5*clampf((ddPct-1)/(maxDD-1), 0, 1)
	}
	sDay := 1.0
	if dailyLimit > 0 {
		sDay = 1 - 0.4*clampf((-dayPct-dailyLimit/2)/(dailyLimit/2), 0, 1)
	}
	sStreak := math.Max(0.7, math.Pow(0.9, math.Max(0, float64(streak-2))))
	return round2(math.Max(0.35, sDD*sDay*sStreak)), map[string]float64{"drawdown": round3(sDD), "today": round3(sDay), "losing_streak": round3(sStreak)}
}

func (f *Firm) recoveryPlan() *recoveryPlan {
	c := f.cfg
	l := f.book()
	eq := l.Equity()
	plan := &recoveryPlan{At: time.Now(), EquityINR: round2(eq), PeakEquityINR: round2(l.PeakEquity), DrawdownPct: round2(l.drawdownPct()),
		DayPnLPct: round2(l.dailyPnLPct()), LossToRecoverINR: round2(math.Max(0, l.PeakEquity-eq)), OpenLosers: []loserView{}}
	trades, _ := f.store.ListTrades(200)
	trades = committeeTrades(trades)
	if len(trades) > 50 {
		trades = trades[:50]
	}
	for _, t := range trades {
		if t.PnLINR > 0 {
			break
		}
		plan.LossStreak++
	}
	plan.Scale, plan.Components = recoveryScale(plan.DrawdownPct, plan.DayPnLPct, plan.LossStreak, c.MaxDrawdownPct, c.DailyLossLimitPct)

	// Expected rupees per trade: the house EV of recent executed buys at their size.
	if ps, _ := f.store.ListProposals(0, "executed", 12); len(ps) > 0 {
		sum, n := 0.0, 0
		for _, p := range ps {
			if p.Action == "BUY" && p.FinalINR > 0 {
				sum += houseEV(&p) / 100 * p.FinalINR
				n++
			}
		}
		if n > 0 {
			plan.ExpectedPerTradeINR = round2(sum / float64(n))
		}
	}
	plan.ExpectedAtScaleINR = round2(plan.ExpectedPerTradeINR * plan.Scale)
	if plan.ExpectedAtScaleINR > 0 && plan.LossToRecoverINR > 0 {
		plan.TradesToRecover = math.Ceil(plan.LossToRecoverINR / plan.ExpectedAtScaleINR)
	}

	latest := map[string]model.Forecast{}
	if fcs, _ := f.store.ListForecasts(0, 300); len(fcs) > 0 {
		for _, fc := range fcs {
			if _, ok := latest[fc.Coin]; !ok && fc.Held {
				latest[fc.Coin] = fc
			}
		}
	}
	for _, p := range l.sortedPositions() {
		if p.UnrealizedPct >= 0 || p.LastUSDT <= 0 {
			continue
		}
		lv := loserView{Coin: p.Coin, UnrealizedINR: round2(p.UnrealizedINR), UnrealizedPct: round2(p.UnrealizedPct), HeldFor: time.Since(p.OpenedAt).Round(time.Minute).String()}
		if p.StopUSDT > 0 {
			lv.ToStopPct = round2((p.StopUSDT/p.LastUSDT - 1) * 100)
		}
		if p.TargetUSDT > 0 {
			lv.ToTargetPct = round2((p.TargetUSDT/p.LastUSDT - 1) * 100)
		}
		lv.Verdict = fmt.Sprintf("hold: the stop (%+.2f%% away) and the time stop manage it", lv.ToStopPct)
		if hv := f.holdValue(p.Coin); hv != nil && hv.PTarget > 0 {
			lv.HoldEVPct, lv.HoursLeft, lv.Verdict = hv.GrossEVPct, hv.HoursLeft, hv.Verdict
			if fc, ok := latest[p.Coin]; ok {
				lv.PanelEVPct, lv.HoldCall = round2(fc.Consensus.EVPct), fc.Recommend
			}
		} else if fc, ok := latest[p.Coin]; ok {
			// The panel's EV charges both legs; the entry leg of a holding is
			// already paid, and exiting now costs the exit leg.
			fee := c.FeeRate * 100
			lv.PanelEVPct, lv.HoldEVPct, lv.HoldCall = round2(fc.Consensus.EVPct), round2(pooledEV(&fc)+fee), fc.Recommend
			switch {
			case fc.Recommend == "exit":
				lv.Verdict = fmt.Sprintf("exit candidate: the forecast panel calls exit (remaining-trade EV %+.2f%%, %.0f%% confirmations; house rule 2)", lv.HoldEVPct, fc.ConfirmScore*100)
			case lv.HoldEVPct < -fee:
				lv.Verdict = fmt.Sprintf("exit candidate: remaining-trade EV %+.2f%% is worse than the ≈%.2f%% an exit costs now (house rule 2)", lv.HoldEVPct, fee)
			case lv.HoldEVPct < 0:
				lv.Verdict = fmt.Sprintf("hold: remaining-trade EV %+.2f%% beats exiting now (≈−%.2f%% fee plus spread); the stop (%+.2f%% away) and the time stop manage it", lv.HoldEVPct, fee, lv.ToStopPct)
			}
		}
		plan.OpenLosers = append(plan.OpenLosers, lv)
	}

	switch {
	case plan.DrawdownPct >= c.MaxDrawdownPct || plan.DayPnLPct <= -c.DailyLossLimitPct:
		plan.Mode = "halted"
	case plan.Scale < 0.7:
		plan.Mode = "defensive"
	case plan.Scale < 0.999 || plan.LossToRecoverINR >= 0.005*l.PeakEquity:
		plan.Mode = "recovering"
	default:
		plan.Mode = "normal"
	}
	if plan.DrawdownPct > 0 {
		plan.Reasons = append(plan.Reasons, fmt.Sprintf("drawdown %.2f%% from the ₹%.0f peak (₹%.0f to recover) → ×%.2f", plan.DrawdownPct, l.PeakEquity, plan.LossToRecoverINR, plan.Components["drawdown"]))
	}
	if plan.DayPnLPct < 0 {
		plan.Reasons = append(plan.Reasons, fmt.Sprintf("today %+.2f%% (daily kill switch at −%.1f%%) → ×%.2f", plan.DayPnLPct, c.DailyLossLimitPct, plan.Components["today"]))
	}
	if plan.LossStreak > 0 {
		plan.Reasons = append(plan.Reasons, fmt.Sprintf("%d losing exit(s) in a row → ×%.2f", plan.LossStreak, plan.Components["losing_streak"]))
	}
	if len(plan.Reasons) == 0 {
		plan.Reasons = []string{"at peak equity with no losing streak: full size"}
	}
	plan.Rules = []string{
		fmt.Sprintf("Recover by process, never by force (house rule 8): every buy's calculator size is scaled ×%.2f for the current drawdown, day and streak, then by its learned multiple. A loss never raises size, and no trade is chosen or sized to win a loss back.", plan.Scale),
		"Keep adding new positive-EV trades every cycle: idle cash cannot recover a loss. Breadth (more independent positive-EV trades) closes the gap; size does not.",
		"Rank ideas and adds by expected rupees after the learned multiple; prefer setups the outcome learner scores at or above 1.",
		"Averaging down is an add like any other: it must qualify on its own at fresh consensus levels, and the whole position then carries the add's stop, so the risk engine caps the whole position's loss at that stop.",
		"Cut a losing position only on negative house hold EV or a quantified risk (house rule 2), never to lock in a loss or to fund a revenge trade.",
	}
	if plan.Mode == "halted" {
		plan.Rules = append([]string{"A kill switch is active: new buying is halted by the risk engine until it clears (the daily limit clears at midnight IST; the drawdown limit when equity climbs back). Manage open positions only."}, plan.Rules...)
	}
	return plan
}

// headline is the decider's one-line summary.
func (p *recoveryPlan) headline() string {
	s := fmt.Sprintf("Mode %s, size scale ×%.2f (%s)", p.Mode, p.Scale, strings.Join(p.Reasons, "; "))
	if p.TradesToRecover > 0 {
		s += fmt.Sprintf("; ≈%.0f positive-EV trades at ₹%.0f expected each close the gap", p.TradesToRecover, p.ExpectedPerTradeINR*p.Scale)
	}
	return s
}

// ---------- decider: learned and recovery size together ----------

// decide applies the recovery scale and the learned multiple of one buy to
// its calculator size and returns the learner's score. The result never
// exceeds the risk budget or the position cap.
func (r *cycleRun) decide(sz *model.SizingRef, coin, origin string, ev, rr, stopPct float64, m *model.MathSheet) *model.LearnScore {
	L, plan := r.learning()
	confirm := 0.5
	if fc := r.forecasts[coin]; fc != nil {
		confirm = fc.ConfirmScore
	}
	z, vol := 0.0, 4.0
	var q *model.QuantMetrics
	if m != nil {
		z, vol, q = m.ZScoreEMA50, m.DailyVolPct, m.Quant
	}
	held := false
	for _, h := range r.held {
		held = held || h == coin
	}
	expR := 0.0
	if stopPct > 0 {
		expR = ev / stopPct
	}
	ls := L.score(learnX(ev, confirm, rr, z, vol, r.c.Regime, origin, held, q), expR)
	if pos := r.f.book().Positions[coin]; pos != nil && sz != nil && sz.HeldINR == 0 {
		roomAfterHolding(sz, pos.ValueINR)
	}
	if sz != nil && sz.RecommendedINR > 0 {
		sz.BaseINR, sz.RecoveryScale, sz.LearnedMultiple = sz.RecommendedINR, plan.Scale, ls.Multiple
		sz.DeciderFactor = round2(plan.Scale * ls.Multiple)
		rec := sz.BaseINR * sz.DeciderFactor
		lim := math.Min(sz.SizeByRiskINR, sz.PositionCapINR)
		if sz.VaRCapINR > 0 {
			lim = math.Min(lim, sz.VaRCapINR)
		}
		if rec > sz.BaseINR && rec > lim {
			rec = math.Max(sz.BaseINR, lim)
		}
		sz.RecommendedINR = round2(rec)
		sz.DeciderNote = fmt.Sprintf("₹%.0f × recovery ×%.2f × learned ×%.2f", sz.BaseINR, plan.Scale, ls.Multiple)
	}
	return ls
}

// learning returns this cycle's learner and recovery plan, computing them
// if the learning stage has not yet.
func (r *cycleRun) learning() (*learner, *recoveryPlan) {
	r.mu.Lock()
	L, plan := r.learner, r.recovery
	r.mu.Unlock()
	if L == nil {
		L = trainLearner(nil)
	}
	if plan == nil {
		plan = r.f.recoveryPlan()
	}
	return L, plan
}
