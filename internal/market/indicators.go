package market

import (
	"math"
	"time"
)

func closesOf(cs []Candle) []float64 {
	out := make([]float64, len(cs))
	for i, c := range cs {
		out[i] = c.Close
	}
	return out
}

func last1(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	return x[len(x)-1]
}

func pctChange(from, to float64) float64 {
	if from == 0 {
		return 0
	}
	return (to - from) / from * 100
}

func EMA(x []float64, n int) []float64 {
	if len(x) == 0 {
		return nil
	}
	k := 2.0 / float64(n+1)
	out := make([]float64, len(x))
	out[0] = x[0]
	for i := 1; i < len(x); i++ {
		out[i] = x[i]*k + out[i-1]*(1-k)
	}
	return out
}

// RSI uses Wilder's smoothing.
func RSI(x []float64, n int) float64 {
	if len(x) <= n {
		return 50
	}
	var gain, loss float64
	for i := 1; i <= n; i++ {
		d := x[i] - x[i-1]
		if d > 0 {
			gain += d
		} else {
			loss -= d
		}
	}
	gain /= float64(n)
	loss /= float64(n)
	for i := n + 1; i < len(x); i++ {
		d := x[i] - x[i-1]
		g, l := 0.0, 0.0
		if d > 0 {
			g = d
		} else {
			l = -d
		}
		gain = (gain*float64(n-1) + g) / float64(n)
		loss = (loss*float64(n-1) + l) / float64(n)
	}
	if loss == 0 {
		return 100
	}
	return 100 - 100/(1+gain/loss)
}

func MACDHist(x []float64) float64 {
	e12, e26 := EMA(x, 12), EMA(x, 26)
	macd := make([]float64, len(x))
	for i := range x {
		macd[i] = e12[i] - e26[i]
	}
	sig := EMA(macd, 9)
	return macd[len(macd)-1] - sig[len(sig)-1]
}

func ATR(cs []Candle, n int) float64 {
	if len(cs) <= n {
		return 0
	}
	trs := make([]float64, 0, len(cs)-1)
	for i := 1; i < len(cs); i++ {
		h, l, pc := cs[i].High, cs[i].Low, cs[i-1].Close
		trs = append(trs, math.Max(h-l, math.Max(math.Abs(h-pc), math.Abs(l-pc))))
	}
	atr := 0.0
	for i := 0; i < n; i++ {
		atr += trs[i]
	}
	atr /= float64(n)
	for i := n; i < len(trs); i++ {
		atr = (atr*float64(n-1) + trs[i]) / float64(n)
	}
	return atr
}

func returns(x []float64) []float64 {
	out := make([]float64, 0, len(x))
	for i := 1; i < len(x); i++ {
		if x[i-1] != 0 {
			out = append(out, x[i]/x[i-1]-1)
		}
	}
	return out
}

func mean(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	s := 0.0
	for _, v := range x {
		s += v
	}
	return s / float64(len(x))
}

func stdev(x []float64) float64 {
	if len(x) < 2 {
		return 0
	}
	m := mean(x)
	s := 0.0
	for _, v := range x {
		s += (v - m) * (v - m)
	}
	return math.Sqrt(s / float64(len(x)-1))
}

// VolumeZ is the z-score of the latest hour's quote volume against the n
// hours before it. The candle still forming is projected to a full hour
// (from its tenth minute; before that the last closed hour is used):
// compared raw, a partial hour always reads as unusually quiet.
func VolumeZ(cs []Candle, n int, now time.Time) float64 {
	last := len(cs) - 1
	if last < 0 {
		return 0
	}
	cur := cs[last].QuoteVolume
	if el := now.Sub(cs[last].OpenTime); el >= 0 && el < time.Hour {
		if el < 10*time.Minute {
			last--
			if last < 0 {
				return 0
			}
			cur = cs[last].QuoteVolume
		} else {
			cur *= float64(time.Hour) / float64(el)
		}
	}
	if last < n {
		return 0
	}
	vols := make([]float64, 0, n)
	for _, c := range cs[last-n : last] {
		vols = append(vols, c.QuoteVolume)
	}
	sd := stdev(vols)
	if sd == 0 {
		return 0
	}
	return (cur - mean(vols)) / sd
}

func pearson(a, b []float64) float64 {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	if n < 3 {
		return 0
	}
	a, b = a[len(a)-n:], b[len(b)-n:]
	ma, mb := mean(a), mean(b)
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

// RSISeries returns Wilder's RSI at every index (50 until enough history).
func RSISeries(x []float64, n int) []float64 {
	out := make([]float64, len(x))
	for i := range out {
		out[i] = 50
	}
	if len(x) <= n {
		return out
	}
	var gain, loss float64
	for i := 1; i <= n; i++ {
		d := x[i] - x[i-1]
		if d > 0 {
			gain += d
		} else {
			loss -= d
		}
	}
	gain /= float64(n)
	loss /= float64(n)
	rsi := func() float64 {
		if loss == 0 {
			return 100
		}
		return 100 - 100/(1+gain/loss)
	}
	out[n] = rsi()
	for i := n + 1; i < len(x); i++ {
		d := x[i] - x[i-1]
		g, l := 0.0, 0.0
		if d > 0 {
			g = d
		} else {
			l = -d
		}
		gain = (gain*float64(n-1) + g) / float64(n)
		loss = (loss*float64(n-1) + l) / float64(n)
		out[i] = rsi()
	}
	return out
}

// MACDHistSeries returns the MACD(12,26,9) histogram at every index.
func MACDHistSeries(x []float64) []float64 {
	if len(x) == 0 {
		return nil
	}
	e12, e26 := EMA(x, 12), EMA(x, 26)
	macd := make([]float64, len(x))
	for i := range x {
		macd[i] = e12[i] - e26[i]
	}
	sig := EMA(macd, 9)
	out := make([]float64, len(x))
	for i := range x {
		out[i] = macd[i] - sig[i]
	}
	return out
}

// Closes returns the close prices of candles.
func Closes(cs []Candle) []float64 { return closesOf(cs) }

// Returns returns simple returns of a price series.
func Returns(x []float64) []float64 { return returns(x) }
