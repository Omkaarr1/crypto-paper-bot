package strategy

import (
	"math"
	"testing"
	"time"

	"cryptofirm/internal/market"
)

// path builds hourly candles that move by drift per hour plus a small
// zigzag (so volatility is not zero), with plenty of volume.
func path(n int, start, drift float64) []market.Candle {
	cs := make([]market.Candle, n)
	p := start
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range cs {
		o := p
		p *= 1 + drift + 0.002*float64(1-2*(i%2))
		cs[i] = market.Candle{Open: o, High: math.Max(o, p) * 1.004, Low: math.Min(o, p) * 0.996, Close: p, QuoteVolume: 1e6, OpenTime: t0.Add(time.Duration(i) * time.Hour)}
	}
	return cs
}

func TestUptrendIsALongAndRiskOn(t *testing.T) {
	p := Defaults()
	s := Compute(path(1500, 100, 0.0008), p)
	t0 := s.Last()
	if !RiskOn(s, t0) || RiskOff(s, t0) {
		t.Fatalf("a steady uptrend must read risk-on")
	}
	ok, score, why := Entry(s, t0, p)
	if !ok || score <= 0 {
		t.Fatalf("uptrend must be a long entry: %v %v %s", ok, score, why)
	}
	if ok, _, _ := ShortEntry(s, t0, p); ok {
		t.Fatalf("an uptrend is not a short")
	}
	if TrendBroken(s, t0) {
		t.Fatalf("trend is intact")
	}
	stop := InitialStop(s, t0, p)
	near(t, "initial stop is k ATRs under the close", s.Close[t0]-stop, p.ATRMult*s.ATRD[t0], 1e-9)
}

func TestDowntrendIsAShortAndRiskOff(t *testing.T) {
	p := Defaults()
	s := Compute(path(1500, 100, -0.0008), p)
	t0 := s.Last()
	if !RiskOff(s, t0) || RiskOn(s, t0) {
		t.Fatalf("a steady downtrend must read risk-off")
	}
	if ok, _, _ := Entry(s, t0, p); ok {
		t.Fatalf("a downtrend is not a long")
	}
	ok, score, why := ShortEntry(s, t0, p)
	if !ok || score <= 0 {
		t.Fatalf("downtrend must be a short entry: %v %v %s", ok, score, why)
	}
	stop := ShortInitialStop(s, t0, p)
	near(t, "short stop is k ATRs above the close", stop-s.Close[t0], p.ATRMult*s.ATRD[t0], 1e-9)
}

func TestTrailingStopsOnlyRatchet(t *testing.T) {
	p := Defaults()
	s := Compute(path(1500, 100, 0.0008), p)
	t0 := s.Last()
	high := s.Close[t0]
	stop := Trail(s, t0, high, 0, p)
	if Trail(s, t0, high*0.9, stop, p) != stop {
		t.Fatalf("a lower anchor must not lower the long stop")
	}
	if Trail(s, t0, high*1.1, stop, p) <= stop {
		t.Fatalf("a new high must raise the long stop")
	}
	low := s.Close[t0]
	sstop := ShortTrail(s, t0, low, 0, p)
	if ShortTrail(s, t0, low*1.1, sstop, p) != sstop {
		t.Fatalf("a higher anchor must not raise the short stop")
	}
	if ShortTrail(s, t0, low*0.9, sstop, p) >= sstop {
		t.Fatalf("a new low must lower the short stop")
	}
}

func TestSizeRisksAFixedShareOfEquity(t *testing.T) {
	p := Defaults()
	// 1% of ₹100,000 at a 10% stop = ₹10,000, under the 20% cap.
	near(t, "long size", Size(100000, 100, 90, p), 10000, 1e-9)
	near(t, "short size", ShortSize(100000, 100, 110, p), 10000, 1e-9)
	// A 2% stop would need ₹50,000; the 20% cap binds.
	near(t, "capped size", Size(100000, 100, 98, p), 20000, 1e-9)
	if Size(100000, 100, 101, p) != 0 || ShortSize(100000, 100, 99, p) != 0 {
		t.Fatalf("a stop on the wrong side sizes to zero")
	}
}

func TestThinOrNewCoinsAreNotTraded(t *testing.T) {
	p := Defaults()
	young := Compute(path(500, 100, 0.001), p) // under 35 days of history
	if ok, _, why := Entry(young, young.Last(), p); ok {
		t.Fatalf("a coin with %d hours of history must not trade: %s", 500, why)
	}
	cs := path(1500, 100, 0.0008)
	for i := range cs {
		cs[i].QuoteVolume = 1000
	}
	thin := Compute(cs, p)
	if ok, _, _ := Entry(thin, thin.Last(), p); ok {
		t.Fatalf("a coin below the volume floor must not trade")
	}
}

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}
