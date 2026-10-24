package main

// Regime family: classify Bitcoin's market each day as up-trend, down-trend or
// range, and switch the book between a long (spot), a short (perpetual) and
// cash.
//
// Classifier: Wilder's ADX/DMI on daily bars. ADX at or above `in` is a
// trending market, in the direction of the stronger directional line (+DI
// over −DI = up, else down); ADX below `out` is a range (cash); in between,
// the previous state holds unless the DI lines cross against it (then cash).
// Two regime gates borrowed from the trend-timing literature: the close must
// be on the trend's side of a medium SMA (confirmation), and longs are only
// taken in a bull regime (close above the 200-day SMA). Shorts are allowed in
// any regime, because most of the money in down swings is made in the first
// leg of a crash, before the 200-day average turns.
//
// Sizing: Harvey et al. (2018) volatility targeting as Man Group applies it to
// Bitcoin: notional = equity × target vol / 30-day realised vol, capped at
// 95% of equity, set when a position opens; a short whose notional grows past
// equity is cut back to 90%, so gross exposure never exceeds 100% (no leverage).
//
// Everything is decided on the daily close (the hourly bar opening 23:00 UTC,
// the same bar the suite's zig-zag uses) from data up to and including that
// close; the optional short stop is a chandelier the simulator checks on the
// following hourly bars.
//
// Sources: Wilder (1978) ADX/DMI, 14 periods, 25 = trend / 20 = no trend;
// Faber (2007) and Grayscale (2024) moving-average regime timing;
// Moskowitz–Ooi–Pedersen (2012) time-series momentum pays most in extreme
// markets; Liu–Tsyvinski (2021) strong 1–4 week time-series momentum in
// Bitcoin; Man Group (2025) / Harvey et al. (2018) volatility scaling of
// Bitcoin to a 30% target; LeBeau's 3-ATR chandelier exit.
//
// Parameters: variants 1 and 2 use the textbook values unchanged. Variants 3
// and 4 lower the ADX thresholds to 20/15; that choice (and the SMA50
// confirmation, the 200-day long gate and the 3-ATR short stop) was picked on
// the 2018–2022 in-sample years only, and 2023-on is reported untouched.

import "math"

// regimeDays holds BTC daily bars built from the hourly bars: a day closes on
// the bar that opens at 23:00 UTC, and its high/low are the extremes of that
// bar and the 23 before it.
type regimeDays struct {
	c, h, l []float64
	dayAt   []int // hourly index → day index when that bar closes a day, else −1
}

func regimeBuildDays(d *dataset) *regimeDays {
	bs := d.bars["BTC"]
	r := &regimeDays{dayAt: make([]int, len(bs))}
	for i := range r.dayAt {
		r.dayAt[i] = -1
	}
	for i := 23; i < len(bs); i++ {
		if d.times[i].UTC().Hour() != 23 || bs[i].C <= 0 {
			continue
		}
		hi, lo := 0.0, math.Inf(1)
		for j := i - 23; j <= i; j++ {
			if bs[j].C <= 0 {
				continue
			}
			hi = math.Max(hi, bs[j].H)
			lo = math.Min(lo, bs[j].L)
		}
		r.dayAt[i] = len(r.c)
		r.c = append(r.c, bs[i].C)
		r.h = append(r.h, hi)
		r.l = append(r.l, lo)
	}
	return r
}

func regimeNaN(n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = math.NaN()
	}
	return out
}

// regimeSMA is the simple moving average of the last n values (NaN before).
func regimeSMA(x []float64, n int) []float64 {
	out := regimeNaN(len(x))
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

// regimeVol is the annualised standard deviation of the last n daily log returns.
func regimeVol(c []float64, n int) []float64 {
	out := regimeNaN(len(c))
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

// regimeADX is Wilder's ADX with +DI and −DI over n days (Wilder smoothing).
func regimeADX(h, l, c []float64, n int) (adx, pdi, mdi []float64) {
	k := len(c)
	adx, pdi, mdi = regimeNaN(k), regimeNaN(k), regimeNaN(k)
	var trS, pS, mS, dxS float64
	cnt := 0
	for i := 1; i < k; i++ {
		up, dn := h[i]-h[i-1], l[i-1]-l[i]
		pdm, mdm := 0.0, 0.0
		if up > dn && up > 0 {
			pdm = up
		}
		if dn > up && dn > 0 {
			mdm = dn
		}
		tr := math.Max(h[i], c[i-1]) - math.Min(l[i], c[i-1])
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

// regimeMaxFrac caps a new position at 95% of equity, leaving room for fees
// and for a short's notional to grow as the price rises against it.
const regimeMaxFrac = 0.95

// regimeSize is the volatility-target fraction of equity: tv / realised vol,
// capped at regimeMaxFrac (no leverage).
func regimeSize(tv, rv float64) float64 {
	if math.IsNaN(rv) || rv <= 0 {
		return 0
	}
	return math.Min(regimeMaxFrac, tv/rv)
}

// regimeDeleverage keeps gross exposure within equity: a short whose notional
// has grown past equity (the price rose against it) is cut back to 90%.
func regimeDeleverage(s *sim, t int) {
	p := s.pos["BTC"]
	if p == nil || p.side > 0 {
		return
	}
	eq, gross := s.value(t)
	if gross <= eq {
		return
	}
	px := s.price("BTC", t)
	s.close(p, t, px, "deleverage")
	eq, _ = s.value(t)
	s.open("BTC", -1, t, math.Min(0.9*eq, s.cash), p.stop, 0, p.kATR, 0, p.tag)
	if q := s.pos["BTC"]; q != nil {
		q.extreme = math.Min(p.extreme, px)
	}
}

// regimeTo moves the single BTC position to side (+1 spot long, −1 perpetual
// short, 0 cash). A position already on that side is kept as it is.
func regimeTo(s *sim, t, side int, frac float64) {
	p := s.pos["BTC"]
	if p != nil && p.side == side {
		return
	}
	px := s.price("BTC", t)
	if p != nil {
		s.close(p, t, px, "regime")
	}
	if side == 0 || frac < 0.05 {
		return
	}
	eq, _ := s.value(t)
	tag := "regime-long"
	if side < 0 {
		tag = "regime-short"
	}
	s.open("BTC", side, t, math.Min(eq*math.Min(frac, 1), s.cash), 0, 0, 0, 0, tag)
}

type regimeCfg struct {
	adxN    int     // Wilder period
	in, out float64 // ADX level that starts a trend / ends it
	confirm int     // >0: the close must be on the trend's side of SMA(confirm)
	bullMA  int     // >0: longs only while the close is above SMA(bullMA)
	tv      float64 // annualised volatility target
	volN    int     // realised-volatility window, days
	shortK  float64 // >0: chandelier stop on shorts, shortK daily ATRs above the lowest close
}

// regimeStrat trades the ADX regime: long in a confirmed bull up-trend, short
// in a confirmed down-trend, cash in a range.
func regimeStrat(name string, d *dataset, c regimeCfg) strat {
	dy := regimeBuildDays(d)
	adx, pdi, mdi := regimeADX(dy.h, dy.l, dy.c, c.adxN)
	rv := regimeVol(dy.c, c.volN)
	var conf, bull []float64
	if c.confirm > 0 {
		conf = regimeSMA(dy.c, c.confirm)
	}
	if c.bullMA > 0 {
		bull = regimeSMA(dy.c, c.bullMA)
	}
	trend := 0            // ADX state: +1 up-trend, −1 down-trend, 0 range
	held, blocked := 0, 0 // side held after the last decision; side stopped out of
	return strat{name: name, step: func(s *sim, t int) {
		regimeDeleverage(s, t)
		i := dy.dayAt[t]
		if i < 1 || math.IsNaN(adx[i]) || math.IsNaN(rv[i]) {
			return
		}
		if held != 0 && s.pos["BTC"] == nil {
			blocked = held // stopped out intrabar: stay out until the regime changes
		}
		px := dy.c[i]
		dir := 1
		if mdi[i] > pdi[i] {
			dir = -1
		}
		switch {
		case adx[i] >= c.in:
			trend = dir
		case adx[i] < c.out:
			trend = 0
		case trend != 0 && dir != trend:
			trend = 0
		}
		want := trend
		if conf != nil && (math.IsNaN(conf[i]) || want > 0 && px < conf[i] || want < 0 && px > conf[i]) {
			want = 0
		}
		if want > 0 && bull != nil && (math.IsNaN(bull[i]) || px < bull[i]) {
			want = 0
		}
		if want != blocked {
			blocked = 0
		} else {
			want = 0
		}
		regimeTo(s, t, want, regimeSize(c.tv, rv[i]))
		held = 0
		if p := s.pos["BTC"]; p != nil {
			held = p.side
			if atr := s.f["BTC"].atrD[t]; p.side < 0 && c.shortK > 0 && p.kATR == 0 && atr > 0 {
				p.kATR = c.shortK
				p.stop = px + c.shortK*atr
			}
		}
	}}
}

func init() {
	register("regime", "ADX 14 25/20 L/S switch, vol 30%", func(d *dataset) strat {
		return regimeStrat("adx-textbook", d, regimeCfg{adxN: 14, in: 25, out: 20, tv: 0.3, volN: 30})
	})
	register("regime", "ADX 25/20 + SMA50 confirm + SMA200 long gate", func(d *dataset) strat {
		return regimeStrat("adx-gated", d, regimeCfg{adxN: 14, in: 25, out: 20, confirm: 50, bullMA: 200, tv: 0.3, volN: 30})
	})
	register("regime", "ADX 20/15 + SMA50 confirm + SMA200 long gate", func(d *dataset) strat {
		return regimeStrat("adx-gated-20", d, regimeCfg{adxN: 14, in: 20, out: 15, confirm: 50, bullMA: 200, tv: 0.3, volN: 30})
	})
	register("regime", "ADX 20/15 gated + 3-ATR short-squeeze stop", func(d *dataset) strat {
		return regimeStrat("adx-gated-20-stop", d, regimeCfg{adxN: 14, in: 20, out: 15, confirm: 50, bullMA: 200, tv: 0.3, volN: 30, shortK: 3})
	})
}
