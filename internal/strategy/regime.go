package strategy

// BTC regime switch: classify Bitcoin each day as up-trend, down-trend or
// range with Wilder's ADX/DMI and hold a spot long, a perpetual short or cash.
// It won the firm's strategy tournament (cmd/backtest -suite btc, s_regime.go):
// over 2018–2026 it returned 33% a year with a 30% max drawdown (BTC: 22%,
// 81%), made money in 14 of 18 BTC down swings of 25% or more, and survived
// doubled costs and ±25% changes to every parameter in an adversarial review.
//
//   - Trend: ADX ≥ In starts a trend in the direction of the stronger DI line;
//     ADX < Out ends it; in between the trend holds unless the DI lines cross
//     against it.
//   - Confirmation: the close must be on the trend's side of the Confirm-day
//     SMA. Longs also need the close above the BullMA-day SMA; shorts are
//     allowed in any regime (the first leg of a crash comes before the 200-day
//     average turns).
//   - Size: target volatility / VolN-day realised volatility of daily closes,
//     capped at MaxFrac of the capital (no leverage), set when a position opens.
//
// Decisions use completed daily bars only (Binance's UTC day).

import (
	"fmt"
	"math"
	"time"

	"cryptofirm/internal/market"
)

// Day is one completed daily bar.
type Day struct {
	High, Low, Close float64
}

type RegimeParams struct {
	ADXN      int     // Wilder period
	In, Out   float64 // ADX level that starts a trend / ends it
	Confirm   int     // the close must be on the trend's side of this SMA (days)
	BullMA    int     // longs only while the close is above this SMA (days)
	TargetVol float64 // annualised volatility target
	VolN      int     // realised-volatility window (days)
	MaxFrac   float64 // cap on a position as a fraction of the capital
}

// RegimeDefaults are the tournament winner's settings: Wilder's 14-day ADX
// with 20/15 thresholds (chosen on 2018–2022 only), a 50-day confirmation
// SMA, the 200-day bull gate and a 30% volatility target.
func RegimeDefaults() RegimeParams {
	return RegimeParams{ADXN: 14, In: 20, Out: 15, Confirm: 50, BullMA: 200, TargetVol: 0.30, VolN: 30, MaxFrac: 0.95}
}

// RegimeSignal is the decision at one day's close.
type RegimeSignal struct {
	Ready   bool    `json:"ready"`
	Want    int     `json:"want"`  // +1 long, −1 short, 0 cash
	Trend   int     `json:"trend"` // the ADX classifier before the gates
	Frac    float64 `json:"frac"`  // fraction of the capital for a new position
	ADX     float64 `json:"adx"`
	PlusDI  float64 `json:"plus_di"`
	MinusDI float64 `json:"minus_di"`
	SMAConf float64 `json:"sma_confirm"`
	SMABull float64 `json:"sma_bull"`
	Vol     float64 `json:"vol"`
	Close   float64 `json:"close"`
}

// Why explains the decision in a sentence.
func (s RegimeSignal) Why(p RegimeParams) string {
	if !s.Ready {
		return "not enough daily history"
	}
	trend := map[int]string{1: "up-trend", -1: "down-trend", 0: "range"}[s.Trend]
	want := map[int]string{1: "LONG", -1: "SHORT", 0: "CASH"}[s.Want]
	return fmt.Sprintf("%s → %s: ADX %.1f (+DI %.1f, −DI %.1f; trend ≥%.0f, range <%.0f), close %.6g vs %dd SMA %.6g and %dd SMA %.6g, %dd vol %.0f%% → size %.0f%% of the sleeve",
		trend, want, s.ADX, s.PlusDI, s.MinusDI, p.In, p.Out, s.Close, p.Confirm, s.SMAConf, p.BullMA, s.SMABull, p.VolN, s.Vol*100, s.Frac*100)
}

func nans(n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = math.NaN()
	}
	return out
}

func sma(x []float64, n int) []float64 {
	out := nans(len(x))
	s := 0.0
	for i, v := range x {
		s += v
		if i >= n {
			s -= x[i-n]
		}
		if i >= n-1 {
			out[i] = s / float64(n)
		}
	}
	return out
}

// realisedVol is the annualised standard deviation of the last n daily log returns.
func realisedVol(c []float64, n int) []float64 {
	out := nans(len(c))
	for i := n; i < len(c); i++ {
		var s, s2 float64
		for j := i - n + 1; j <= i; j++ {
			r := math.Log(c[j] / c[j-1])
			s += r
			s2 += r * r
		}
		m := s / float64(n)
		out[i] = math.Sqrt(math.Max(s2/float64(n)-m*m, 0)) * math.Sqrt(365)
	}
	return out
}

// adxDMI is Wilder's ADX with +DI and −DI over n days (Wilder smoothing).
func adxDMI(days []Day, n int) (adx, pdi, mdi []float64) {
	k := len(days)
	adx, pdi, mdi = nans(k), nans(k), nans(k)
	var trS, pS, mS, dxS float64
	cnt := 0
	for i := 1; i < k; i++ {
		h, l, pc := days[i].High, days[i].Low, days[i-1].Close
		up, dn := h-days[i-1].High, days[i-1].Low-l
		pdm, mdm := 0.0, 0.0
		if up > dn && up > 0 {
			pdm = up
		}
		if dn > up && dn > 0 {
			mdm = dn
		}
		tr := math.Max(h, pc) - math.Min(l, pc)
		if i <= n {
			trS += tr
			pS += pdm
			mS += mdm
			if i < n {
				continue
			}
		} else {
			trS = trS - trS/float64(n) + tr
			pS = pS - pS/float64(n) + pdm
			mS = mS - mS/float64(n) + mdm
		}
		if trS <= 0 {
			continue
		}
		pdi[i], mdi[i] = 100*pS/trS, 100*mS/trS
		dx := 0.0
		if pdi[i]+mdi[i] > 0 {
			dx = 100 * math.Abs(pdi[i]-mdi[i]) / (pdi[i] + mdi[i])
		}
		cnt++
		if cnt <= n {
			dxS += dx / float64(n)
			if cnt == n {
				adx[i] = dxS
			}
		} else {
			dxS = (dxS*float64(n-1) + dx) / float64(n)
			adx[i] = dxS
		}
	}
	return
}

// RegimeSeries replays the classifier over the days and returns the decision
// at each day's close. The trend state carries from day to day, so feed it
// the whole available history (at least BullMA days to be ready).
func RegimeSeries(days []Day, p RegimeParams) []RegimeSignal {
	n := len(days)
	c := make([]float64, n)
	for i, d := range days {
		c[i] = d.Close
	}
	adx, pdi, mdi := adxDMI(days, p.ADXN)
	rv := realisedVol(c, p.VolN)
	conf, bull := sma(c, p.Confirm), sma(c, p.BullMA)
	out := make([]RegimeSignal, n)
	trend := 0
	for i := range days {
		s := RegimeSignal{ADX: adx[i], PlusDI: pdi[i], MinusDI: mdi[i], SMAConf: conf[i], SMABull: bull[i], Vol: rv[i], Close: c[i]}
		if i < 1 || math.IsNaN(adx[i]) || math.IsNaN(rv[i]) {
			out[i] = s
			continue
		}
		dir := 1
		if mdi[i] > pdi[i] {
			dir = -1
		}
		switch {
		case adx[i] >= p.In:
			trend = dir
		case adx[i] < p.Out:
			trend = 0
		case trend != 0 && dir != trend:
			trend = 0
		}
		want := trend
		if math.IsNaN(conf[i]) || want > 0 && c[i] < conf[i] || want < 0 && c[i] > conf[i] {
			want = 0
		}
		if want > 0 && (math.IsNaN(bull[i]) || c[i] < bull[i]) {
			want = 0
		}
		s.Ready, s.Trend, s.Want = true, trend, want
		if rv[i] > 0 {
			s.Frac = math.Min(p.MaxFrac, p.TargetVol/rv[i])
		}
		out[i] = s
	}
	return out
}

// DailyBars turns Binance daily klines into completed days, dropping the day
// still forming at now.
func DailyBars(cs []market.Candle, now time.Time) []Day {
	var out []Day
	for _, k := range cs {
		if !k.OpenTime.Add(24*time.Hour).After(now) && k.Close > 0 {
			out = append(out, Day{High: k.High, Low: k.Low, Close: k.Close})
		}
	}
	return out
}
