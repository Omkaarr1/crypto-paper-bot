package strategy

import (
	"math"
	"testing"
	"time"

	"cryptofirm/internal/market"
)

// days builds daily bars that drift by drift per day with a ±1.5% zigzag
// and a high/low range around the close.
func days(n int, drift float64) []Day {
	out := make([]Day, n)
	p := 100.0
	for i := range out {
		p *= 1 + drift + 0.015*float64(1-2*(i%2))
		out[i] = Day{High: p * 1.02, Low: p * 0.98, Close: p}
	}
	return out
}

func TestRegimeLongInABullTrendShortInABearCashBeforeReady(t *testing.T) {
	p := RegimeDefaults()
	up := RegimeSeries(days(300, 0.01), p)
	if up[100].Ready && up[100].Want > 0 {
		t.Errorf("no long before the 200-day gate has data")
	}
	last := up[len(up)-1]
	if !last.Ready || last.Want != 1 || last.Trend != 1 {
		t.Fatalf("a strong uptrend above its 200d SMA must be long: %+v", last)
	}
	if last.Frac <= 0 || last.Frac > p.MaxFrac {
		t.Errorf("size must be positive and capped at %.2f: %.3f", p.MaxFrac, last.Frac)
	}
	down := RegimeSeries(days(300, -0.01), p)
	if l := down[len(down)-1]; l.Want != -1 {
		t.Fatalf("a strong downtrend below its 50d SMA must be short: %+v", l)
	}
	// Shorts do not wait for the 200-day average.
	early := RegimeSeries(days(120, -0.01), p)
	if l := early[len(early)-1]; l.Want != -1 {
		t.Errorf("a downtrend is shorted before the 200d SMA exists: %+v", l)
	}
}

func TestRegimeVolatilityTargetSizing(t *testing.T) {
	p := RegimeDefaults()
	calm := RegimeSeries(days(300, 0.01), p)
	l := calm[len(calm)-1]
	want := math.Min(p.MaxFrac, p.TargetVol/l.Vol)
	if math.Abs(l.Frac-want) > 1e-12 {
		t.Errorf("frac = %.4f, want target/realised = %.4f", l.Frac, want)
	}
}

func TestDailyBarsDropTheFormingDay(t *testing.T) {
	t0 := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)
	var ks []market.Candle
	for i := 0; i < 5; i++ {
		ks = append(ks, market.Candle{OpenTime: t0.Add(time.Duration(i) * 24 * time.Hour), High: 2, Low: 1, Close: 1.5})
	}
	now := t0.Add(4*24*time.Hour + 3*time.Hour) // the fifth day is still forming
	if got := DailyBars(ks, now); len(got) != 4 {
		t.Errorf("want 4 completed days, got %d", len(got))
	}
}
