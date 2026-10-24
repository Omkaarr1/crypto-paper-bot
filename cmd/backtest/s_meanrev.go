package main

// Mean-reversion family for the BTC suite.
//
// Research behind the rules (see the tournament report for links):
//   - Connors & Alvarez (RSI(2), 200-day filter, 5/95 thresholds, exit on a
//     close across the 5-day SMA; "Double 7s": buy a 7-day closing low above
//     the 200-day, sell the 7-day closing high, and the mirror for shorts).
//   - Corbet & Katsiampa (2018, IRFA): BTC mean reversion is asymmetric —
//     falls revert faster and harder than rises, rises persist.
//   - Padysak & Vojtko (2022, Quantpedia): buying BTC at 10-day lows worked
//     in-sample but failed in the 2022-24 decline; 10-day highs trend.
//   - VanEck (2026) / K33: negative perpetual funding (crowded shorts) has
//     preceded above-average 30-day BTC returns.
//
// What the in-sample (2018-2022) event studies on this data showed: daily
// oversold/overbought extremes do NOT revert beyond ~1 day on BTC (they
// continue, i.e. momentum), dip-buying loses in every parameter set in down
// swings, while selling bear-market rallies (a 7-day closing high below the
// 50-day SMA) and covering at the 7-day closing low made money in 9-11 of the
// 13 in-sample down swings for every lookback/stop nearby. Choices tuned on
// 2018-2022 only: the 50-day regime (vs 20/100/200), the 2-ATR stop (vs 3/4),
// and the dip-buy's 20-day regime; everything else is textbook.
//
// Every decision uses data up to the close of the bar it acts on; daily
// indicators are built from the hourly bars and refreshed at the daily close
// (the bar opening 23:00 UTC), as the suite's zig-zag does.

import "math"

// meanrevDays holds BTC daily bars built from the hourly clock: day k closes
// with hourly bar idx[k]. at[t] is k when hourly bar t closes a day, else -1.
type meanrevDays struct {
	idx     []int
	c, h, l []float64
	at      []int
}

func meanrevBuildDays(d *dataset) *meanrevDays {
	bs := d.bars["BTC"]
	m := &meanrevDays{at: make([]int, len(bs))}
	for i := range bs {
		m.at[i] = -1
		if d.times[i].UTC().Hour() != 23 || bs[i].C <= 0 {
			continue
		}
		hi, lo := 0.0, math.Inf(1)
		for j := max(0, i-23); j <= i; j++ {
			if bs[j].C > 0 {
				hi = math.Max(hi, bs[j].H)
				lo = math.Min(lo, bs[j].L)
			}
		}
		m.at[i] = len(m.idx)
		m.idx = append(m.idx, i)
		m.c = append(m.c, bs[i].C)
		m.h = append(m.h, hi)
		m.l = append(m.l, lo)
	}
	return m
}

// meanrevSMA is a trailing simple moving average; while warming up it
// averages what exists once at least half the window is there (NaN before).
func meanrevSMA(x []float64, n int) []float64 {
	out := make([]float64, len(x))
	var s float64
	for i := range x {
		s += x[i]
		if i >= n {
			s -= x[i-n]
		}
		k := min(i+1, n)
		if k*2 < n || k < 2 {
			out[i] = math.NaN()
			continue
		}
		out[i] = s / float64(k)
	}
	return out
}

// meanrevRSI is Wilder's RSI of period n (50 until n changes exist).
func meanrevRSI(x []float64, n int) []float64 {
	out := make([]float64, len(x))
	var ag, al float64
	for i := range x {
		if i == 0 {
			out[i] = 50
			continue
		}
		dv := x[i] - x[i-1]
		g, l := math.Max(dv, 0), math.Max(-dv, 0)
		if i <= n {
			ag += g / float64(n)
			al += l / float64(n)
		} else {
			ag = (ag*float64(n-1) + g) / float64(n)
			al = (al*float64(n-1) + l) / float64(n)
		}
		switch {
		case i < n:
			out[i] = 50
		case al == 0:
			out[i] = 100
		default:
			out[i] = 100 - 100/(1+ag/al)
		}
	}
	return out
}

// meanrevATR is Wilder's average true range of period n on daily bars.
func meanrevATR(h, l, c []float64, n int) []float64 {
	out := make([]float64, len(c))
	var a float64
	for i := range c {
		tr := h[i] - l[i]
		if i > 0 {
			tr = math.Max(tr, math.Max(math.Abs(h[i]-c[i-1]), math.Abs(l[i]-c[i-1])))
		}
		if i < n {
			a += tr / float64(n)
			if i == n-1 {
				out[i] = a
			}
			continue
		}
		a = (a*float64(n-1) + tr) / float64(n)
		out[i] = a
	}
	return out
}

// meanrevMinMax returns the lowest and highest close of the last n days,
// today included.
func meanrevMinMax(x []float64, n int) (lo, hi []float64) {
	lo, hi = make([]float64, len(x)), make([]float64, len(x))
	for i := range x {
		lo[i], hi[i] = math.Inf(1), 0
		for j := max(0, i-n+1); j <= i; j++ {
			lo[i] = math.Min(lo[i], x[j])
			hi[i] = math.Max(hi[i], x[j])
		}
	}
	return
}

// meanrevFund24 is the mean of the last three funding settlements (24h)
// known at each hour, NaN before the funding history starts.
func meanrevFund24(d *dataset) []float64 {
	fr := d.funding["BTC"]
	out := make([]float64, len(d.times))
	var buf []float64
	for i := range out {
		out[i] = math.NaN()
		if fr != nil && !math.IsNaN(fr[i]) {
			buf = append(buf, fr[i])
			if len(buf) > 3 {
				buf = buf[1:]
			}
		}
		if len(buf) == 3 {
			out[i] = (buf[0] + buf[1] + buf[2]) / 3
		}
	}
	return out
}

// meanrevGuard closes a short whose gross exposure has grown past equity (a
// short sized near 100% of equity grows as the price rises against it).
func meanrevGuard(s *sim, t int) {
	eq, gross := s.value(t)
	if eq > 0 && gross > eq {
		for _, p := range s.pos {
			if p.side < 0 {
				s.close(p, t, s.price(p.coin, t), "delever")
			}
		}
	}
}

// meanrevSize is the notional for a new BTC position: w of equity, and for a
// short no more than keeps gross <= equity all the way up to its stop.
func meanrevSize(s *sim, t, side int, w, stop float64) float64 {
	eq, _ := s.value(t)
	px := s.price("BTC", t)
	if side < 0 {
		if stop <= px {
			return 0
		}
		sf := stop/px - 1
		w = math.Min(w, (1-sf)/(1+sf))
	}
	return math.Min(eq*w, s.cash)
}

// ---------- Connors RSI(2), textbook ----------

// meanrevRSI2 is Connors' RSI(2): above the 200-day SMA buy a daily close with
// RSI(2) <= 5 and sell on a close above the 5-day SMA; below it short RSI(2)
// >= 95 and cover below the 5-day SMA. Connors uses no stop on longs; shorts
// carry a 3-ATR stop here only so the position stays within 100% gross.
func meanrevRSI2(d *dataset) strat {
	m := meanrevBuildDays(d)
	rsi := meanrevRSI(m.c, 2)
	trend := meanrevSMA(m.c, 200)
	exit := meanrevSMA(m.c, 5)
	atr := meanrevATR(m.h, m.l, m.c, 14)
	return strat{name: "meanrev", step: func(s *sim, t int) {
		meanrevGuard(s, t)
		k := m.at[t]
		if k < 0 {
			return
		}
		px := m.c[k]
		if p := s.pos["BTC"]; p != nil && !math.IsNaN(exit[k]) && ((p.side > 0 && px > exit[k]) || (p.side < 0 && px < exit[k])) {
			s.close(p, t, px, "5d SMA")
		}
		if s.pos["BTC"] != nil || math.IsNaN(trend[k]) || atr[k] <= 0 {
			return
		}
		switch {
		case px > trend[k] && rsi[k] <= 5:
			s.open("BTC", 1, t, meanrevSize(s, t, 1, 1, 0), 0, 0, 0, 0, "rsi2-long")
		case px < trend[k] && rsi[k] >= 95:
			stop := px + 3*atr[k]
			s.open("BTC", -1, t, meanrevSize(s, t, -1, 1, stop), stop, 0, 0, 0, "rsi2-short")
		}
	}}
}

// ---------- Double 7s: bear-rally fade (+ optional dip-buy) ----------

type meanrevFadeCfg struct {
	n         int     // range lookback in days (Double 7s: 7)
	trend     int     // shorts only while the close is below SMA(trend days)
	stopATR   float64 // short stop in daily ATR(14) multiples
	fundGuard bool    // no new shorts, and cover, while 24h mean funding < 0 (crowded shorts)
	long      bool    // also buy n-day closing lows above SMA(longTrend), sell n-day highs
	longTrend int
	longStop  float64 // long stop in daily ATR(14) multiples
}

// meanrevFade sells a bear-market rally — a daily close at the n-day closing
// high while below the regime SMA — and covers at the n-day closing low (or
// the stop). It is the short half of Connors' Double 7s with a faster regime.
func meanrevFade(d *dataset, c meanrevFadeCfg) strat {
	m := meanrevBuildDays(d)
	lo, hi := meanrevMinMax(m.c, c.n)
	trend := meanrevSMA(m.c, c.trend)
	ltr := meanrevSMA(m.c, max(c.longTrend, 1))
	atr := meanrevATR(m.h, m.l, m.c, 14)
	fund := meanrevFund24(d)
	return strat{name: "meanrev", step: func(s *sim, t int) {
		meanrevGuard(s, t)
		k := m.at[t]
		if k < 0 || atr[k] <= 0 || math.IsNaN(trend[k]) {
			return
		}
		px := m.c[k]
		crowded := c.fundGuard && !math.IsNaN(fund[t]) && fund[t] < 0
		if p := s.pos["BTC"]; p != nil {
			switch {
			case p.side < 0 && px <= lo[k]:
				s.close(p, t, px, "n-day low")
			case p.side < 0 && crowded:
				s.close(p, t, px, "crowded shorts")
			case p.side > 0 && px >= hi[k]:
				s.close(p, t, px, "n-day high")
			}
		}
		if s.pos["BTC"] != nil || hi[k] <= lo[k] {
			return
		}
		switch {
		case px < trend[k] && px >= hi[k] && !crowded:
			stop := px + c.stopATR*atr[k]
			s.open("BTC", -1, t, meanrevSize(s, t, -1, 1, stop), stop, 0, 0, 0, "fade-short")
		case c.long && !math.IsNaN(ltr[k]) && px > ltr[k] && px <= lo[k]:
			stop := px - c.longStop*atr[k]
			s.open("BTC", 1, t, meanrevSize(s, t, 1, 1, stop), stop, 0, 0, 0, "dip-long")
		}
	}}
}

// ---------- funding (positioning) contrarian ----------

// meanrevSqueeze fades crowded perpetual positioning. When the 24h mean
// funding is negative (shorts paying longs) it buys BTC for up to 7 days with
// a 2.5-ATR stop, expecting a squeeze. Below the 50-day SMA, while funding is
// at or above the exchange's 0.01%/8h base rate (longs paying, so not
// crowded short), it holds a short (3-ATR stop) that it covers when funding
// turns negative or the close regains the 50-day SMA. Trades only once the
// funding history exists (September 2019).
func meanrevSqueeze(d *dataset) strat {
	fund := meanrevFund24(d)
	bs := d.bars["BTC"]
	cl := make([]float64, len(bs))
	for i, b := range bs {
		cl[i] = b.C
	}
	trend := meanrevSMA(cl, 50*24)
	const base = 0.00009 // 0.01%/8h base rate, less float rounding
	return strat{name: "meanrev", step: func(s *sim, t int) {
		meanrevGuard(s, t)
		f := s.f["BTC"]
		a := fund[t]
		if math.IsNaN(a) || !ready(f, t) || math.IsNaN(trend[t]) {
			return
		}
		px := f.c[t]
		if p := s.pos["BTC"]; p != nil && p.side < 0 && (a < 0 || px > trend[t]) {
			s.close(p, t, px, "funding/regime")
		}
		if s.pos["BTC"] != nil {
			return
		}
		switch {
		case a < 0:
			stop := px - 2.5*f.atrD[t]
			s.open("BTC", 1, t, meanrevSize(s, t, 1, 1, stop), stop, 0, 0, t+168, "squeeze-long")
		case a >= base && px < trend[t]:
			stop := px + 3*f.atrD[t]
			s.open("BTC", -1, t, meanrevSize(s, t, -1, 1, stop), stop, 0, 0, 0, "bear-short")
		}
	}}
}

func init() {
	register("meanrev", "RSI-2 Connors L/S, 200d filter (5/95, 5d SMA exit)", func(d *dataset) strat {
		return meanrevRSI2(d)
	})
	register("meanrev", "bear-rally fade: short 7d high <50d SMA, cover 7d low, 2ATR stop", func(d *dataset) strat {
		return meanrevFade(d, meanrevFadeCfg{n: 7, trend: 50, stopATR: 2})
	})
	register("meanrev", "Double-7s two-sided: fade <50d + dip-buy >20d, funding guard", func(d *dataset) strat {
		return meanrevFade(d, meanrevFadeCfg{n: 7, trend: 50, stopATR: 2, fundGuard: true, long: true, longTrend: 20, longStop: 3})
	})
	register("meanrev", "funding squeeze: long when funding<0 (7d), short <50d when funding>=base", func(d *dataset) strat {
		return meanrevSqueeze(d)
	})
}
