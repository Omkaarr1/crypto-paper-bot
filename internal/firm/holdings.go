package firm

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"cryptofirm/internal/market"
	"cryptofirm/internal/model"
)

// ---------- holdings valued as they stand ----------
//
// The forecast panel prices a fresh entry at the desk's template levels,
// which is the right question for an add. Whether to keep a holding is a
// different question (house rule 2): what is the remaining trade worth from
// the current price to the position's own stop and target, over the hours
// left to its time stop? The exit fee is paid either way, now or at the
// exit, so a holding is worth keeping while that trade's expected return
// before costs is positive.

func (f *Firm) holdValueOf(pos *model.Position, cd *market.CoinData, hist []market.Candle) *model.HoldValue {
	h := f.cfg.MCHorizon
	if !pos.TimeStopAt.IsZero() {
		h = int(math.Ceil(time.Until(pos.TimeStopAt).Hours()))
	}
	h = int(clampf(float64(h), 1, float64(f.cfg.MCHorizon)))
	price := cd.PriceUSDT
	hv := &model.HoldValue{Coin: pos.Coin, PriceUSDT: price, StopUSDT: pos.StopUSDT, TargetUSDT: pos.TargetUSDT, HoursLeft: h, At: time.Now()}
	if price <= 0 || pos.StopUSDT <= 0 || pos.TargetUSDT <= 0 || price <= pos.StopUSDT || price >= pos.TargetUSDT {
		hv.Verdict = "at or through one of its levels: the position monitor exits it"
		return hv
	}
	hv.ToStopPct, hv.ToTargetPct = round2((pos.StopUSDT/price-1)*100), round2((pos.TargetUSDT/price-1)*100)
	m := f.mathSheetH(cd, hist, price, pos.StopUSDT, pos.TargetUSDT, 0, 0, "position", h)
	o := f.outcomeProbs(m)
	hv.PTarget, hv.PStop, hv.PTimeExit, hv.TimeExitRetPct = o.PTarget, o.PStop, o.PTimeout, o.TimeoutRet
	cost := sheetCost(m)
	hv.ExitCostPct = round3(cost / 2)
	gross := o.PTarget*m.TargetPct - o.PStop*m.StopPct + o.PTimeout*o.TimeoutRet
	hv.GrossEVPct, hv.NetEVPct = round2(gross), round2(gross-cost/2)
	hv.Verdict = holdVerdict(hv)
	return hv
}

// tiltHold carries the forecast panel's view onto the position's levels:
// the consensus moved the base rate's target probability by some amount in
// log-odds at the template levels, and the same shift is applied here.
func tiltHold(hv *model.HoldValue, fc *model.Forecast) {
	if hv == nil || fc == nil {
		return
	}
	pooled := fc.Consensus.PTarget
	if fc.Raw != nil {
		pooled = fc.Raw.PTarget // the panel's view, before the entry recalibration
	}
	if hv.PTarget <= 0 || hv.PTarget >= 1 || fc.Base.PTarget <= 0 || fc.Base.PTarget >= 1 || pooled <= 0 || pooled >= 1 {
		return
	}
	shift := logit(pooled) - logit(fc.Base.PTarget)
	pT := sigmoid(logit(hv.PTarget) + shift)
	rest, oldRest := 1-pT, 1-hv.PTarget
	if oldRest <= 0 {
		return
	}
	g := hv.ToTargetPct
	l := -hv.ToStopPct
	hv.PStop, hv.PTimeExit = round3(hv.PStop*rest/oldRest), round3(hv.PTimeExit*rest/oldRest)
	hv.PTarget = round3(pT)
	gross := hv.PTarget*g - hv.PStop*l + hv.PTimeExit*hv.TimeExitRetPct
	hv.GrossEVPct, hv.NetEVPct = round2(gross), round2(gross-hv.ExitCostPct)
	hv.PanelTilt = true
	hv.Verdict = holdVerdict(hv)
}

func holdVerdict(hv *model.HoldValue) string {
	if hv.GrossEVPct > 0 {
		return fmt.Sprintf("hold: the remaining trade (stop %+.2f%%, target %+.2f%%, %dh left) is expected to return %+.2f%% before costs; the exit fee is paid either way", hv.ToStopPct, hv.ToTargetPct, hv.HoursLeft, hv.GrossEVPct)
	}
	return fmt.Sprintf("exit candidate: the remaining trade (stop %+.2f%%, target %+.2f%%, %dh left) is expected to return %+.2f%% before costs (house rule 2)", hv.ToStopPct, hv.ToTargetPct, hv.HoursLeft, hv.GrossEVPct)
}

type holdState struct {
	CycleID int64                       `json:"cycle_id"`
	At      time.Time                   `json:"at"`
	Coins   map[string]*model.HoldValue `json:"coins"`
}

// valueHoldings values every holding as it stands (screening), and again
// with the panel's view once the forecasts exist (consensus).
func (r *cycleRun) valueHoldings() {
	f := r.f
	l := f.book()
	f.sysWork("math_engine", r.c.ID, "Holdings valued as they stand", func() (string, string, error) {
		vals := map[string]*model.HoldValue{}
		var parts []string
		var b strings.Builder
		b.WriteString("Each holding's remaining trade: from the current price to its own stop and target over the hours left to its time stop.\n\n| Coin | Stop | Target | Hours left | p(target) | p(stop) | p(time exit) | Expected before costs | Verdict |\n|---|---|---|---|---|---|---|---|---|\n")
		coins := append([]string{}, r.held...)
		sort.Strings(coins)
		for _, c := range coins {
			pos, cd := l.Positions[c], r.snap.Coins[c]
			if pos == nil || cd == nil {
				continue
			}
			r.mu.Lock()
			hist := r.hist[c]
			r.mu.Unlock()
			hv := f.holdValueOf(pos, cd, hist)
			vals[c] = hv
			parts = append(parts, fmt.Sprintf("%s %+.2f%% (%dh)", c, hv.GrossEVPct, hv.HoursLeft))
			fmt.Fprintf(&b, "| %s | %+.2f%% | %+.2f%% | %d | %.0f%% | %.0f%% | %.0f%% | %+.2f%% | %s |\n", c, hv.ToStopPct, hv.ToTargetPct, hv.HoursLeft, hv.PTarget*100, hv.PStop*100, hv.PTimeExit*100, hv.GrossEVPct, hv.Verdict)
		}
		r.mu.Lock()
		r.holdVals = vals
		r.mu.Unlock()
		f.store.SetState("hold_values", holdState{CycleID: r.c.ID, At: time.Now(), Coins: vals})
		return "Holdings as they stand, expected return before costs: " + orNone(parts), b.String(), nil
	})
}

// tiltHoldings saves the holdings' values once the consensus has carried
// the panel's view onto them.
func (r *cycleRun) tiltHoldings() {
	r.mu.Lock()
	vals := r.holdVals
	r.mu.Unlock()
	r.f.store.SetState("hold_values", holdState{CycleID: r.c.ID, At: time.Now(), Coins: vals})
}

// holdValue is the latest value of a holding, from this cycle or the last.
func (f *Firm) holdValue(coin string) *model.HoldValue {
	if r := f.currentRun(); r != nil {
		r.mu.Lock()
		hv := r.holdVals[coin]
		r.mu.Unlock()
		if hv != nil {
			return hv
		}
	}
	var st holdState
	if ok, _ := f.store.GetState("hold_values", &st); ok && time.Since(st.At) < 3*time.Hour {
		return st.Coins[coin]
	}
	return nil
}

// holdingsView is every holding valued as it stands, for the briefings.
func (f *Firm) holdingsAsTheyStand() any {
	out := map[string]*model.HoldValue{}
	for _, c := range f.heldCoins() {
		if hv := f.holdValue(c); hv != nil {
			out[c] = hv
		}
	}
	if len(out) == 0 {
		return "No holdings, or not valued yet this cycle."
	}
	return map[string]any{"holdings": out,
		"how_to_read": "Each holding's remaining trade from the current price to its own stop and target over the hours left to its time stop, with the forecast panel's view carried onto those levels. The exit fee is paid either way, so a holding is kept while expected_return_before_costs_pct is positive (house rule 2). The panel's numbers for a held coin price a fresh entry at the desk's levels: they decide adds, not holds."}
}
