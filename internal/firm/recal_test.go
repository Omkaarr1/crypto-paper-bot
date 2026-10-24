package firm

import (
	"math"
	"strings"
	"testing"
	"time"

	"cryptofirm/internal/model"
	"cryptofirm/internal/strategy"
)

// resolved builds n resolved forecasts at p(target) p in cycle, hits of them
// reaching the target.
func resolved(n, hits int, p float64, cycle int64) []model.Forecast {
	var out []model.Forecast
	for i := 0; i < n; i++ {
		fc := model.Forecast{CycleID: cycle, Resolved: true, Outcome: "stop", Consensus: model.OutcomeProbs{PTarget: p}}
		if i < hits {
			fc.Outcome = "target"
		}
		out = append(out, fc)
	}
	return out
}

// An over-confident consensus (30% forecast, 15% hit) gets a negative
// log-odds shift that brings it near the realised rate; too few forecasts
// leave it alone.
func TestRecalibrateShift(t *testing.T) {
	if s, _, _ := recalibrate(resolved(10, 1, 0.3, 5)); s != 0 {
		t.Errorf("10 forecasts are too few to recalibrate, got shift %v", s)
	}
	fcs := resolved(200, 30, 0.3, 40)
	shift, _, w := recalibrate(fcs)
	if shift >= 0 || w != 200 {
		t.Fatalf("over-confident forecasts need a negative shift: shift %v weight %v", shift, w)
	}
	if p := sigmoid(logit(0.3) + shift); math.Abs(p-0.15) > 0.01 {
		t.Errorf("recalibrated p = %.3f, want about the 15%% hit rate", p)
	}
}

// The fit uses the forecast before recalibration, so a recalibrated
// consensus does not pull the next fit back toward zero.
func TestRecalibrateNoFeedback(t *testing.T) {
	fcs := resolved(200, 30, 0.3, 40)
	want, _, _ := recalibrate(fcs)
	for i := range fcs {
		raw := fcs[i].Consensus
		fcs[i].Raw = &raw
		fcs[i].Consensus.PTarget = sigmoid(logit(0.3) + want)
	}
	if got, _, _ := recalibrate(fcs); math.Abs(got-want) > 1e-9 {
		t.Errorf("shift moved from %v to %v after recalibrated forecasts were stored", want, got)
	}
}

// Recent cycles weigh more: a hit rate that has fallen lately pulls the
// shift further than the same forecasts spread evenly would.
func TestRecalibrateRecency(t *testing.T) {
	old := resolved(100, 30, 0.3, 1) // calibrated long ago
	recent := resolved(100, 10, 0.3, 60)
	shift, _, _ := recalibrate(append(old, recent...))
	even, _, _ := recalibrate(append(resolved(100, 30, 0.3, 60), resolved(100, 10, 0.3, 60)...))
	if shift >= even {
		t.Errorf("recent misses must weigh more: shift %v vs evenly weighted %v", shift, even)
	}
}

// The time-exit bias is the (shrunk) mean error of the time-exit return.
func TestRecalibrateTimeoutBias(t *testing.T) {
	fcs := resolved(40, 6, 0.2, 10)
	for i := 0; i < 30; i++ {
		fcs = append(fcs, model.Forecast{CycleID: 10, Resolved: true, Outcome: "timeout", OutcomeRetPct: -2, Consensus: model.OutcomeProbs{PTarget: 0.2, TimeoutRet: 1}})
	}
	_, bias, _ := recalibrate(fcs)
	if want := -3 * 30.0 / 40; math.Abs(bias-want) > 0.01 {
		t.Errorf("bias %v, want %v (error −3 over 30 time exits, shrunk by 10)", bias, want)
	}
}

// The buy gate keeps the PM and the systematic sleeve from offering buys
// the trend filter rejects: all of them while BTC is risk-off.
func TestBuyGate(t *testing.T) {
	f := newTestFirm(t)
	f.cfg.TrendFilter = true
	p := strategy.Defaults()
	up, down := trend(1500, 0.0008, 0.002, 1), trend(1500, -0.0008, 0.002, 2)
	f.trend.ser = map[string]*strategy.Series{"BTC": strategy.Compute(up, p), "SOL": strategy.Compute(up, p), "ADA": strategy.Compute(down, p)}
	r := &cycleRun{f: f, candidates: []string{"SOL", "ADA"}}
	g := r.buyGate()
	if !g.ok("SOL") || g.ok("ADA") || g.riskOff != "" {
		t.Fatalf("risk-on: SOL passes, ADA is under its EMA: %+v", g)
	}
	if !strings.Contains(g.instruction(), "ADA") || strings.Contains(g.instruction(), "SOL") {
		t.Errorf("the PM is told only about ADA: %s", g.instruction())
	}
	f.trend.ser["BTC"] = strategy.Compute(down, p)
	g = r.buyGate()
	if g.ok("SOL") || g.riskOff == "" || !strings.HasPrefix(g.instruction(), "No BUY can pass") {
		t.Errorf("risk-off blocks every buy: %+v %s", g, g.instruction())
	}
	f.cfg.TrendFilter = false
	if g := r.buyGate(); !g.ok("ADA") {
		t.Errorf("with the filter off nothing is blocked")
	}
}

// The BTC regime sleeve's position does not take one of the alt trend
// sleeve's slots.
func TestTrendPositionsExcludeBTCRegime(t *testing.T) {
	l := newLedger(100000)
	l.Desk = map[string]*model.Position{"BTC": {Coin: "BTC", Strategy: "btc_regime"}, "ADA": {Coin: "ADA", Strategy: "trend"}, "XRP": {Coin: "XRP"}}
	if n := l.trendPositions(); n != 2 {
		t.Errorf("trend sleeve positions = %d, want 2", n)
	}
}

// Reports catch up when the cycle that was due for them was interrupted.
func TestReportsOverdue(t *testing.T) {
	f := newTestFirm(t)
	f.cfg.ReportEvery = 4
	for _, k := range []string{"performance", "audit", "investor", "ceo", "board"} {
		f.store.CreateReport(&model.Report{TS: time.Now(), CycleID: 80, Kind: k, Title: k})
	}
	if s := f.reportsOverdue(83); s != "" {
		t.Errorf("3 cycles after the last reports none is overdue: %s", s)
	}
	f.store.CreateReport(&model.Report{TS: time.Now(), CycleID: 88, Kind: "performance", Title: "p"})
	s := f.reportsOverdue(89)
	if !strings.Contains(s, "ceo (last at cycle 80)") || strings.Contains(s, "performance") {
		t.Errorf("ceo, board, audit and investor are overdue at cycle 89, performance is not: %s", s)
	}
}

// Follow-up tasks a restart left queued are re-queued; stale ones expire.
func TestRestoreFollowUps(t *testing.T) {
	f := newTestFirm(t)
	fresh := &model.Task{CycleID: 90, CreatedAt: time.Now().Add(-time.Hour), From: "ceo", To: "cro", Origin: "follow_up", Instruction: "check", Status: "queued"}
	stale := &model.Task{CycleID: 70, CreatedAt: time.Now().Add(-20 * time.Hour), From: "ceo", To: "cro", Origin: "follow_up", Instruction: "old", Status: "queued"}
	running := &model.Task{CycleID: 90, CreatedAt: time.Now().Add(-time.Minute), From: "ceo", To: "cro", Origin: "follow_up", Instruction: "cut off", Status: "running"}
	for _, tk := range []*model.Task{fresh, stale, running} {
		f.store.CreateTask(tk)
	}
	f.restoreFollowUps()
	if len(f.followUps) != 2 || f.followUps[0].ID != fresh.ID || f.followUps[1].Status != "queued" {
		t.Fatalf("fresh and interrupted tasks re-queued in order: %+v", f.followUps)
	}
	if ts, _ := f.store.ListTasks("", "expired", 0, 10); len(ts) != 1 || ts[0].ID != stale.ID {
		t.Errorf("the stale task expires: %+v", ts)
	}
}
