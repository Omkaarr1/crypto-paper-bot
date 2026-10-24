package main

// Trend family: time-series momentum / trend following on BTC, long AND
// short (a short on "BTC" is a perpetual short that receives positive
// funding), sized by volatility targeting so the one asset can use up to 100%
// of equity.
//
// Every model is evaluated on each hourly close using hourly closes only up
// to that bar; lookbacks are in days (×24 bars). The models' votes (+1 long,
// −1 short, 0 flat) are averaged into a signal in [−1, 1]; the position is
//
//	weight = signal × 40% / realised vol (90 days of daily closes),
//	capped at +100% long and −95% short,
//
// and it is only traded when the target is more than a band away from the
// current weight (Carver-style buffering), trading just the difference.
//
// Sources for the rules and parameters:
//   - Zarattini, Pagani & Barbon (2025), "Catching Crypto Trends" (SFI RP
//     25-80): ensemble of Donchian channels with lookbacks 5, 10, 20, 30, 60,
//     90, 150, 250, 360 days; enter on a close above the lookback's highest
//     close, exit on a close below a trailing stop at the channel midpoint
//     that only ratchets; positions scaled by 90-day realised volatility.
//     Long-only in the paper (BTC since 2015: CAGR 30%, Sharpe 1.56, max DD
//     19%); the short side here is its mirror image.
//   - Moskowitz, Ooi & Pedersen (2012) and Hurst, Ooi & Pedersen (2017):
//     time-series momentum = sign of the 1, 3 and 12-month return, long or
//     short, scaled to a 40% annual volatility target per asset.
//   - Detzel, Liu, Strauss, Zhou & Zhu (2021, Financial Management): price
//     relative to its 5–100 day moving averages predicts Bitcoin returns.
//   - Carver, "Systematic Trading" (2015): no-trade buffer around the target
//     position to stop cost-driven churn.
//
// Tuned on 2018–2022 only: the rebalance band (0.10/0.20/0.30/0.40, picked
// per signal set by in-sample Sharpe) and the choice of the five fastest
// Donchian lookbacks for the "fast" variant. Everything else is as published.

import "math"

// trendLookbacks are the Donchian ensemble horizons of Zarattini et al. (days).
var trendLookbacks = []int{5, 10, 20, 30, 60, 90, 150, 250, 360}

// trendFast are the five fastest of them (the down-market variant).
var trendFast = []int{5, 10, 20, 30, 60}

// trendSizing sizes a signal into a BTC weight.
type trendSizing struct {
	targetVol float64 // annualised volatility at full signal
	band      float64 // trade only when the target is this far (fraction of equity) from the current weight
	maxShort  float64 // cap on the short weight (headroom so a losing short stays under 100% gross)
}

// trendVolDaily returns, per hourly bar, BTC's annualised volatility of daily
// log returns over the last 90 daily closes (the bar opening 23:00 UTC) that
// are complete at that bar; NaN until 30 daily returns exist.
func trendVolDaily(d *dataset) []float64 {
	bs := d.bars["BTC"]
	out := make([]float64, len(bs))
	var closes []float64
	cur := math.NaN()
	for i := range bs {
		if d.times[i].UTC().Hour() == 23 && bs[i].C > 0 {
			closes = append(closes, bs[i].C)
			cur = trendStdev(closes, 90) * math.Sqrt(365)
		}
		out[i] = cur
	}
	return out
}

// trendStdev is the standard deviation of the last w log returns of c (NaN
// with fewer than 30).
func trendStdev(c []float64, w int) float64 {
	k := len(c) - 1
	lo := max(1, k-w+1)
	if k-lo+1 < 30 {
		return math.NaN()
	}
	var s, s2 float64
	for j := lo; j <= k; j++ {
		r := math.Log(c[j] / c[j-1])
		s += r
		s2 += r * r
	}
	m := float64(k - lo + 1)
	mu := s / m
	return math.Sqrt(math.Max(s2/m-mu*mu, 0))
}

// trendHourlyClose is BTC's hourly close series.
func trendHourlyClose(d *dataset) []float64 {
	bs := d.bars["BTC"]
	c := make([]float64, len(bs))
	for i, b := range bs {
		c[i] = b.C
	}
	return c
}

// trendRollExt returns, for every k >= L, the highest and lowest of the L
// values before k (c[k-L .. k-1]), using monotonic queues (O(n)).
func trendRollExt(c []float64, L int) (hi, lo []float64) {
	n := len(c)
	hi, lo = make([]float64, n), make([]float64, n)
	var qh, ql []int
	for k := range n {
		if k >= L {
			for len(qh) > 0 && qh[0] < k-L {
				qh = qh[1:]
			}
			for len(ql) > 0 && ql[0] < k-L {
				ql = ql[1:]
			}
			hi[k], lo[k] = c[qh[0]], c[ql[0]]
		}
		for len(qh) > 0 && c[qh[len(qh)-1]] <= c[k] {
			qh = qh[:len(qh)-1]
		}
		qh = append(qh, k)
		for len(ql) > 0 && c[ql[len(ql)-1]] >= c[k] {
			ql = ql[:len(ql)-1]
		}
		ql = append(ql, k)
	}
	return hi, lo
}

// trendDonchian runs one Donchian channel model of lookback L bars: long on a
// close above the highest close of the previous L bars, out on a close below a
// trailing stop at the channel midpoint (which only rises); the short side
// (when shorts) is the mirror image. Returns the state per bar: +1, −1 or 0.
func trendDonchian(c []float64, L int, shorts bool) []float64 {
	hiP, loP := trendRollExt(c, L)
	st := make([]float64, len(c))
	state, stop := 0, 0.0
	for k := range c {
		if k < L {
			continue
		}
		mid := (math.Max(hiP[k], c[k]) + math.Min(loP[k], c[k])) / 2 // channel of the last L+1 closes
		switch state {
		case 1:
			stop = math.Max(stop, mid)
			if c[k] < stop {
				state = 0
			}
		case -1:
			stop = math.Min(stop, mid)
			if c[k] > stop {
				state = 0
			}
		}
		if state == 0 {
			switch {
			case c[k] > hiP[k]:
				state, stop = 1, mid
			case shorts && c[k] < loP[k]:
				state, stop = -1, mid
			}
		}
		st[k] = float64(state)
	}
	return st
}

// trendTSMOM is the sign of the return over the last H bars (0 until H bars exist).
func trendTSMOM(c []float64, H int) []float64 {
	st := make([]float64, len(c))
	for k := H; k < len(c); k++ {
		if c[k-H] <= 0 {
			continue
		}
		switch r := c[k]/c[k-H] - 1; {
		case r > 0:
			st[k] = 1
		case r < 0:
			st[k] = -1
		}
	}
	return st
}

// trendSMA is +1 when the close is above its n-bar simple moving average and
// −1 below it (0 until n bars exist).
func trendSMA(c []float64, n int) []float64 {
	st := make([]float64, len(c))
	var s float64
	for k := range c {
		s += c[k]
		if k >= n {
			s -= c[k-n]
		}
		if k < n-1 {
			continue
		}
		switch m := s / float64(n); {
		case c[k] > m:
			st[k] = 1
		case c[k] < m:
			st[k] = -1
		}
	}
	return st
}

// trendMean averages several model states into one ensemble signal in [−1, 1].
func trendMean(models ...[]float64) []float64 {
	out := make([]float64, len(models[0]))
	for _, m := range models {
		for k, v := range m {
			out[k] += v / float64(len(models))
		}
	}
	return out
}

// trendDonchianSet is the mean vote of Donchian models over lookbacks in days.
func trendDonchianSet(c []float64, days []int, shorts bool) []float64 {
	var ms [][]float64
	for _, L := range days {
		ms = append(ms, trendDonchian(c, L*24, shorts))
	}
	return trendMean(ms...)
}

// trendCombo gives equal weight to three published trend families: the
// Donchian ensemble, 1/3/12-month time-series momentum and price vs its
// 5–100 day moving averages.
func trendCombo(c []float64) []float64 {
	var ts, ma [][]float64
	for _, days := range []int{30, 91, 365} {
		ts = append(ts, trendTSMOM(c, days*24))
	}
	for _, days := range []int{5, 10, 20, 50, 100} {
		ma = append(ma, trendSMA(c, days*24))
	}
	return trendMean(trendDonchianSet(c, trendLookbacks, true), trendMean(ts...), trendMean(ma...))
}

// trendStrat turns an hourly ensemble signal into a volatility-targeted BTC
// position and keeps it there.
func trendStrat(name string, sig, vol []float64, c trendSizing) strat {
	return strat{name: name, step: func(s *sim, t int) {
		// A short that moves against us grows relative to equity: trim it
		// back under 100% gross before anything else.
		if p := s.pos["BTC"]; p != nil && p.side < 0 {
			if eq, gross := s.value(t); eq > 0 && gross > eq {
				trendResize(s, t, p, 0.95*eq/gross)
			}
		}
		if math.IsNaN(vol[t]) || vol[t] <= 0 {
			return
		}
		w := sig[t] * c.targetVol / vol[t]
		w = math.Max(-c.maxShort, math.Min(1, w))
		trendSetWeight(s, t, w, c)
	}}
}

// trendSetWeight moves the BTC position to the target signed weight of
// equity with a no-trade buffer: nothing is traded while the current weight is
// within band of the target; otherwise the position goes exactly to the
// target. A zero signal always closes.
func trendSetWeight(s *sim, t int, w float64, c trendSizing) {
	eq, _ := s.value(t)
	if eq <= 0 {
		return
	}
	px := s.price("BTC", t)
	side := 1
	if w < 0 {
		side = -1
	}
	p := s.pos["BTC"]
	cur := 0.0
	if p != nil {
		cur = float64(p.side) * p.qty * px / eq
	}
	if math.Abs(w-cur) < c.band && !(w == 0 && p != nil) {
		return
	}
	if p != nil {
		if w != 0 && side == p.side {
			// Trade only the difference, unless adding would need nearly all
			// free cash (a profitable short keeps its gain in margin, not
			// cash): then close and reopen, which releases it.
			ratio := math.Abs(w) * eq / (p.qty * px)
			if ratio <= 1 || (ratio-1)*p.qty*px <= 0.98*s.cash {
				trendResize(s, t, p, ratio)
				return
			}
		}
		s.close(p, t, px, "rebalance")
		eq, _ = s.value(t)
	}
	if n := math.Min(math.Abs(w)*eq, s.cash); w != 0 && n >= 100 {
		s.open("BTC", side, t, n, 0, 0, 0, 0, "trend")
	}
}

// trendResize scales an open position to ratio × its current size, trading
// only the difference at the bar's close with the simulator's fee and
// slippage charged on that slice: the same arithmetic as sim.open and
// sim.close, applied pro rata (with zero costs it is identical to closing and
// reopening at the new size).
func trendResize(s *sim, t int, p *position, ratio float64) {
	px := s.price(p.coin, t)
	if px <= 0 {
		return
	}
	if ratio <= 0 {
		s.close(p, t, px, "rebalance")
		return
	}
	if ratio < 1 {
		f := 1 - ratio
		q, m := p.qty*f, p.margin*f
		if q*px < 100 {
			return
		}
		fill := px * (1 - float64(p.side)*s.slipBps/1e4)
		gross := m + float64(p.side)*q*(fill-p.entry)
		fee := q * fill * s.feeRate
		s.cash += gross - fee
		cost := m / (1 - s.feeRate)
		pnl := gross - fee - cost
		s.trades = append(s.trades, tradeRec{coin: p.coin, side: p.side, entryT: p.entryT, exitT: t, pnl: pnl, pnlPc: pnl / cost * 100, reason: "trim", tag: p.tag})
		p.qty -= q
		p.margin -= m
		return
	}
	n := math.Min((ratio-1)*p.qty*px, s.cash)
	if n < 100 {
		return
	}
	fill := px * (1 + float64(p.side)*s.slipBps/1e4)
	q := (n - n*s.feeRate) / fill
	s.cash -= n
	p.qty += q
	p.margin += q * fill
	p.entry = p.margin / p.qty
}

func init() {
	cfg := func(band float64) trendSizing { return trendSizing{targetVol: 0.40, band: band, maxShort: 0.95} }
	variants := []struct {
		name string
		sig  func(c []float64) []float64
		cfg  trendSizing
	}{
		{"combo L/S: donchian9+tsmom+sma, vol40", trendCombo, cfg(0.30)},
		{"donchian9 L/S, vol40", func(c []float64) []float64 { return trendDonchianSet(c, trendLookbacks, true) }, cfg(0.20)},
		{"donchian fast5 L/S, vol40", func(c []float64) []float64 { return trendDonchianSet(c, trendFast, true) }, cfg(0.20)},
		{"donchian9 long-only, vol40 (published rule)", func(c []float64) []float64 { return trendDonchianSet(c, trendLookbacks, false) }, cfg(0.10)},
	}
	for _, v := range variants {
		register("trend", v.name, func(d *dataset) strat {
			return trendStrat(v.name, v.sig(trendHourlyClose(d)), trendVolDaily(d), v.cfg)
		})
	}
}
