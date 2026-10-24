// Package strategy holds the firm's rules-based trend strategy. The same code
// drives the live Trend Desk and the backtester (cmd/backtest), so what was
// tested is what trades.
//
// The strategy is time-series momentum with a market regime filter:
//
//   - Regime: BTC's close is above its slow EMA and its fast EMA is above
//     the slow one. Outside that regime the desk opens nothing (cash is a
//     position), so it does not fight a falling market.
//   - Entry: a coin in its own uptrend (close > fast EMA > slow EMA) with a
//     positive 14-day return, ranked by 14-day return per unit of volatility.
//   - Exit: a chandelier stop k daily ATRs under the highest close since entry
//     (it only ratchets up), or a close back under the slow EMA. There is no
//     profit target and no time stop, so winners run.
//   - Size: the loss at the initial stop is a fixed share of equity, so a
//     volatile coin gets a smaller position than a calm one.
package strategy

import (
	"fmt"
	"math"

	"cryptofirm/internal/market"
)

// Params are the strategy's settings. Defaults were chosen from textbook
// values (10/30-day EMAs, a 3–5 ATR chandelier) and checked with the backtester
// against neighbouring values, not fitted to one window.
type Params struct {
	FastHours  int     // fast EMA span on hourly closes (240 = 10 days)
	SlowHours  int     // slow EMA span (720 = 30 days)
	ATRMult    float64 // chandelier distance in daily ATRs
	RiskPct    float64 // equity lost at the initial stop, percent
	MaxWeight  float64 // position cap as a fraction of equity
	MaxPos     int     // positions the desk may hold
	MinQuoteV  float64 // minimum 24h quote volume (USDT)
	MinHistory int     // hours of listed history required before trading a coin
}

func Defaults() Params {
	return Params{FastHours: 240, SlowHours: 720, ATRMult: 4, RiskPct: 1, MaxWeight: 0.2, MaxPos: 10, MinQuoteV: 5e6, MinHistory: 24 * 35}
}

// Series are a coin's indicator values at every hourly bar.
type Series struct {
	Close      []float64
	High, Low  []float64
	Fast, Slow []float64 // EMAs of closes
	ATRD       []float64 // mean of rolling 24h true range over the last 14 days (price units)
	Ret14      []float64 // 14-day return, percent (NaN when unknown)
	VolD       []float64 // daily-equivalent stdev of hourly log returns over 7 days (fraction)
	QV24       []float64 // quote volume over the last 24 bars
	ListedAt   int       // first bar with a real candle, -1 if none
}

func ema(x []float64, n int) []float64 {
	out := make([]float64, len(x))
	k := 2 / float64(n+1)
	var e float64
	started := false
	for i, v := range x {
		if v <= 0 {
			out[i] = e
			continue
		}
		if !started {
			e, started = v, true
		} else {
			e = v*k + e*(1-k)
		}
		out[i] = e
	}
	return out
}

// Compute builds the series from consecutive hourly candles. Bars with a
// zero close (gaps before listing) are skipped by every indicator.
func Compute(cs []market.Candle, p Params) *Series {
	n := len(cs)
	s := &Series{Close: make([]float64, n), High: make([]float64, n), Low: make([]float64, n), ATRD: make([]float64, n),
		Ret14: make([]float64, n), VolD: make([]float64, n), QV24: make([]float64, n), ListedAt: -1}
	for i, c := range cs {
		s.Close[i], s.High[i], s.Low[i] = c.Close, c.High, c.Low
		if s.ListedAt < 0 && c.Close > 0 {
			s.ListedAt = i
		}
	}
	s.Fast, s.Slow = ema(s.Close, p.FastHours), ema(s.Close, p.SlowHours)

	// Rolling 24h true range at each bar, then its mean over the last 14 days
	// (one sample per day, so the days do not overlap).
	tr24 := make([]float64, n)
	for i := 24; i < n; i++ {
		hi, lo := 0.0, math.Inf(1)
		for j := i - 23; j <= i; j++ {
			if s.Close[j] <= 0 {
				continue
			}
			hi = math.Max(hi, s.High[j])
			lo = math.Min(lo, s.Low[j])
		}
		if pc := s.Close[i-24]; pc > 0 && !math.IsInf(lo, 1) {
			tr24[i] = math.Max(hi, pc) - math.Min(lo, pc)
		}
	}
	for i := range cs {
		sum, k := 0.0, 0
		for j := i; j >= 0 && k < 14; j -= 24 {
			if tr24[j] > 0 {
				sum += tr24[j]
				k++
			}
		}
		if k >= 5 {
			s.ATRD[i] = sum / float64(k)
		}
	}
	for i := range cs {
		s.Ret14[i] = math.NaN()
		if j := i - 336; j >= 0 && s.Close[j] > 0 && s.Close[i] > 0 {
			s.Ret14[i] = (s.Close[i]/s.Close[j] - 1) * 100
		}
	}
	r := make([]float64, n)
	for i := 1; i < n; i++ {
		if s.Close[i-1] > 0 && s.Close[i] > 0 {
			r[i] = math.Log(s.Close[i] / s.Close[i-1])
		}
	}
	var sum, sum2 float64
	const w = 168
	for i := 1; i < n; i++ {
		sum += r[i]
		sum2 += r[i] * r[i]
		if i > w {
			sum -= r[i-w]
			sum2 -= r[i-w] * r[i-w]
		}
		if i >= w {
			m := sum / w
			s.VolD[i] = math.Sqrt(math.Max(sum2/w-m*m, 0)) * math.Sqrt(24)
		}
	}
	qv := 0.0
	for i, c := range cs {
		qv += c.QuoteVolume
		if i >= 24 {
			qv -= cs[i-24].QuoteVolume
		}
		s.QV24[i] = qv
	}
	return s
}

// Last is the index of the most recent bar.
func (s *Series) Last() int { return len(s.Close) - 1 }

// Ready reports whether bar t has enough history for every indicator.
func (s *Series) Ready(t int, p Params) bool {
	return t >= 0 && t < len(s.Close) && s.ListedAt >= 0 && t-s.ListedAt >= p.MinHistory && s.Close[t] > 0 &&
		s.ATRD[t] > 0 && s.VolD[t] > 0 && !math.IsNaN(s.Ret14[t])
}

// RiskOn is the market regime: BTC above its slow EMA with the fast EMA above
// the slow one.
func RiskOn(btc *Series, t int) bool {
	return btc != nil && t >= 0 && t < len(btc.Close) && btc.Close[t] > btc.Slow[t] && btc.Fast[t] > btc.Slow[t]
}

// RegimeText describes BTC's position against its EMAs.
func RegimeText(btc *Series, t int) string {
	if btc == nil || t < 0 || t >= len(btc.Close) || btc.Slow[t] <= 0 {
		return "BTC history unavailable"
	}
	state := "risk-off"
	if RiskOn(btc, t) {
		state = "risk-on"
	}
	return fmt.Sprintf("%s: BTC %.6g vs 10d EMA %.6g and 30d EMA %.6g (%+.1f%% from the 30d EMA)",
		state, btc.Close[t], btc.Fast[t], btc.Slow[t], (btc.Close[t]/btc.Slow[t]-1)*100)
}

// Entry reports whether the coin is a trend entry at bar t and its rank
// score (14-day return per unit of 14-day volatility).
func Entry(s *Series, t int, p Params) (ok bool, score float64, why string) {
	if !s.Ready(t, p) {
		return false, 0, "not enough history"
	}
	if s.QV24[t] < p.MinQuoteV {
		return false, 0, fmt.Sprintf("24h volume %.1fM USDT below %.0fM", s.QV24[t]/1e6, p.MinQuoteV/1e6)
	}
	c, f, sl := s.Close[t], s.Fast[t], s.Slow[t]
	score = s.Ret14[t] / 100 / (s.VolD[t] * math.Sqrt(14))
	switch {
	case c <= f:
		return false, score, fmt.Sprintf("close %.6g below the 10d EMA %.6g", c, f)
	case f <= sl:
		return false, score, fmt.Sprintf("10d EMA %.6g below the 30d EMA %.6g", f, sl)
	case s.Ret14[t] <= 0:
		return false, score, fmt.Sprintf("14d return %+.1f%%", s.Ret14[t])
	}
	return true, score, fmt.Sprintf("uptrend: close %.6g > 10d EMA %.6g > 30d EMA %.6g, 14d %+.1f%% (%.2fσ)", c, f, sl, s.Ret14[t], score)
}

// InitialStop is the chandelier stop at entry.
func InitialStop(s *Series, t int, p Params) float64 {
	return s.Close[t] - p.ATRMult*s.ATRD[t]
}

// Trail returns the ratcheted stop given the highest close since entry. It
// never lowers the stop.
func Trail(s *Series, t int, highClose, stop float64, p Params) float64 {
	if s.ATRD[t] <= 0 {
		return stop
	}
	return math.Max(stop, highClose-p.ATRMult*s.ATRD[t])
}

// TrendBroken is the signal exit: the close is back under the slow EMA.
func TrendBroken(s *Series, t int) bool {
	return s.Slow[t] > 0 && s.Close[t] < s.Slow[t]
}

// Size is the position notional that loses RiskPct of equity at the initial
// stop, capped at MaxWeight of equity.
func Size(equity, price, stop float64, p Params) float64 {
	if price <= 0 || stop <= 0 || stop >= price {
		return 0
	}
	return math.Min(equity*p.RiskPct/100/((price-stop)/price), equity*p.MaxWeight)
}

// ---------- short side (perpetual futures, paper) ----------
//
// In a falling market the same rules run in mirror image: BTC below its slow
// EMA with the fast EMA below it, a coin in its own downtrend with a negative
// 14-day return, a chandelier stop k ATRs above the lowest close, and a cover
// when the close is back above the slow EMA.

// RiskOff is the mirror of RiskOn: BTC below its slow EMA with the fast EMA
// below the slow one.
func RiskOff(btc *Series, t int) bool {
	return btc != nil && t >= 0 && t < len(btc.Close) && btc.Slow[t] > 0 && btc.Close[t] < btc.Slow[t] && btc.Fast[t] < btc.Slow[t]
}

// ShortEntry reports whether the coin is a short entry at bar t and its rank
// score (the size of the 14-day fall per unit of volatility).
func ShortEntry(s *Series, t int, p Params) (ok bool, score float64, why string) {
	if !s.Ready(t, p) {
		return false, 0, "not enough history"
	}
	if s.QV24[t] < p.MinQuoteV {
		return false, 0, fmt.Sprintf("24h volume %.1fM USDT below %.0fM", s.QV24[t]/1e6, p.MinQuoteV/1e6)
	}
	c, f, sl := s.Close[t], s.Fast[t], s.Slow[t]
	score = -s.Ret14[t] / 100 / (s.VolD[t] * math.Sqrt(14))
	switch {
	case c >= f:
		return false, score, fmt.Sprintf("close %.6g above the 10d EMA %.6g", c, f)
	case f >= sl:
		return false, score, fmt.Sprintf("10d EMA %.6g above the 30d EMA %.6g", f, sl)
	case s.Ret14[t] >= 0:
		return false, score, fmt.Sprintf("14d return %+.1f%%", s.Ret14[t])
	}
	return true, score, fmt.Sprintf("downtrend: close %.6g < 10d EMA %.6g < 30d EMA %.6g, 14d %+.1f%% (%.2fσ)", c, f, sl, s.Ret14[t], score)
}

// ShortInitialStop is the chandelier stop above the entry.
func ShortInitialStop(s *Series, t int, p Params) float64 {
	return s.Close[t] + p.ATRMult*s.ATRD[t]
}

// ShortTrail returns the ratcheted stop given the lowest close since entry.
// It never raises the stop.
func ShortTrail(s *Series, t int, lowClose, stop float64, p Params) float64 {
	if s.ATRD[t] <= 0 {
		return stop
	}
	st := lowClose + p.ATRMult*s.ATRD[t]
	if stop <= 0 {
		return st
	}
	return math.Min(stop, st)
}

// TrendRecovered is the short's signal exit: the close is back above the
// slow EMA.
func TrendRecovered(s *Series, t int) bool {
	return s.Slow[t] > 0 && s.Close[t] > s.Slow[t]
}

// ShortSize is the notional that loses RiskPct of equity at the initial stop.
func ShortSize(equity, price, stop float64, p Params) float64 {
	if price <= 0 || stop <= price {
		return 0
	}
	return math.Min(equity*p.RiskPct/100/((stop-price)/price), equity*p.MaxWeight)
}
