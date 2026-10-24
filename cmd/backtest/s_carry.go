package main

// Carry family: market-neutral BTC funding carry, long spot "BTC" against an
// equal-notional short of the USDT perpetual "BTCPERP", collecting the
// perpetual's funding (shorts receive a positive rate). With both legs the
// book has no net BTC exposure, so its income does not depend on direction.
//
// Research the rules come from:
//   - Schmeling, Schrimpf & Todorov, "Crypto carry" (BIS WP 1087, 2023/2025):
//     BTC/ETH futures carry averages above 10% a year and can reach 60%; the
//     cash-and-carry trade's risk is margin spikes and liquidations in
//     drawdowns.
//   - He, Manela, Ross & von Wachter, "Fundamentals of Perpetual Futures"
//     (arXiv 2212.06888): a spot-vs-perpetual arbitrage on BTC earned Sharpe
//     1.8 (6.4% a year, max drawdown 4.4%) at retail Binance fees, 2020–2024;
//     its weakest year was 2022 (Sharpe 0.7, about 0.3% return).
//   - Borri, Liu, Tsyvinski & Wu (arXiv 2510.14435): the short-perp/long-spot
//     carry had Sharpe 6.45 from 2020 to mid-2025, compressing sharply from
//     2024 and turning negative in 2025.
//   - K33 Research (The Block, Sep 2024): a 30-day average funding rate
//     below zero has been rare (7 times since 2018) and has marked bottoms
//     (average 90-day BTC return after the flip 79%, median 55%).
//   - Axel Adler Jr, "Bitcoin funding rate cash-and-carry strategy":
//     practitioner rule, exit after 3 straight days of negative funding and
//     re-enter after 3 straight positive days.
//
// Mechanics shared by every variant:
//   - Perpetual and funding history start in September 2019; before the
//     first settlement (and before a variant's lookback is filled) the book
//     is flat.
//   - Each hedged leg targets 49% of equity, so gross exposure stays below
//     100% (no leverage). When a price rise lifts either leg more than 2%
//     above target, both legs are trimmed back together so the hedge stays
//     matched. Legs are not topped up after falls (that costs more in fees
//     than the extra funding earns at these levels).
//   - Partial trims and adds are booked with the simulator's own fee and
//     slippage formulas (identical to s.close / s.open on that slice).
//   - Signals use only funding settled at or before bar t and closes up to
//     bar t. Thresholds are the published values above, not fitted.

import "math"

// carryFund is BTC perpetual funding as rolling statistics known at the close
// of each bar (settlements at or before bar t only).
type carryFund struct {
	start int       // first bar with a settlement (len(times) if none)
	k     []int     // settlements up to and including bar t
	cum   []float64 // cum[i] = sum of the first i settlements
	day   []float64 // per bar: sum of the current UTC day's settlements so far
	dayN  []int     // per bar: settlements in that sum
}

func carryNewFund(d *dataset) *carryFund {
	n := len(d.times)
	f := &carryFund{start: n, k: make([]int, n), cum: []float64{0}, day: make([]float64, n), dayN: make([]int, n)}
	fr := d.funding["BTCPERP"]
	if fr == nil {
		return f
	}
	f.start = d.fundStart["BTCPERP"]
	cnt, dn := 0, 0
	var ds float64
	for t := 0; t < n; t++ {
		if d.times[t].UTC().Hour() == 0 {
			ds, dn = 0, 0
		}
		if t >= f.start && !math.IsNaN(fr[t]) {
			cnt++
			f.cum = append(f.cum, f.cum[len(f.cum)-1]+fr[t])
			ds += fr[t]
			dn++
		}
		f.k[t] = cnt
		f.day[t], f.dayN[t] = ds, dn
	}
	return f
}

// mean returns the average of the last m settlements known at bar t.
func (f *carryFund) mean(t, m int) (float64, bool) {
	k := f.k[t]
	if m <= 0 || k < m {
		return 0, false
	}
	return (f.cum[k] - f.cum[k-m]) / float64(m), true
}

// carryCfg describes one carry variant.
type carryCfg struct {
	leg     float64 // hedged notional per leg, fraction of equity
	band    float64 // trim both legs when one is above target*(1+band)
	timing  string  // "" always on; "mean": average-funding gate; "streak": 3-day rule
	look    int     // settlements in the gate's average (3 per day)
	negLong float64 // while the gate's average is below zero, hold this much spot unhedged (0 = flat)
	negStop float64 // chandelier stop in daily ATRs on that unhedged spot (0 = none)
}

// carryResize changes an open position to a new notional at bar t's close,
// booking the closed or added slice with the simulator's own fee and slippage
// formulas (exactly what s.close/s.open would charge on that slice).
func carryResize(s *sim, p *position, t int, notional float64, reason string) {
	px := s.price(p.coin, t)
	if px <= 0 {
		return
	}
	cur := p.qty * px
	switch {
	case notional < 100:
		s.close(p, t, px, reason)
	case notional < cur:
		frac := 1 - notional/cur
		q, m := p.qty*frac, p.margin*frac
		fill := px * (1 - float64(p.side)*s.slipBps/1e4)
		gross := m + float64(p.side)*q*(fill-p.entry)
		fee := q * fill * s.feeRate
		s.cash += gross - fee
		cost := m / (1 - s.feeRate)
		pnl := gross - fee - cost
		s.trades = append(s.trades, tradeRec{coin: p.coin, side: p.side, entryT: p.entryT, exitT: t, pnl: pnl, pnlPc: pnl / cost * 100, reason: reason, tag: p.tag})
		p.qty -= q
		p.margin -= m
	case notional > cur:
		add := math.Min(notional-cur, s.cash)
		if add < 100 {
			return
		}
		fill := px * (1 + float64(p.side)*s.slipBps/1e4)
		q := (add - add*s.feeRate) / fill
		s.cash -= add
		p.entry = (p.qty*p.entry + q*fill) / (p.qty + q)
		p.qty += q
		p.margin += q * fill
	}
}

// carryLeg is one leg's target: weight w of equity on coin, side +1/-1, and
// an optional chandelier stop of k daily ATRs (directional legs only).
type carryLeg struct {
	coin string
	side int
	w    float64
	k    float64
}

// carryBook moves the legs toward their targets. Legs move as a pair so the
// hedge stays matched: when either leg drifts above its band both are
// trimmed, and new or re-sized legs are funded pro rata from cash.
func carryBook(s *sim, t int, legs []carryLeg, c carryCfg, force bool) {
	eq, _ := s.value(t)
	if eq <= 0 {
		return
	}
	cur := func(l carryLeg) float64 {
		if p := s.pos[l.coin]; p != nil {
			return p.qty * s.price(l.coin, t)
		}
		return 0
	}
	// Close legs that should be flat or are on the wrong side; arm or
	// disarm the chandelier stop of a directional leg.
	for _, l := range legs {
		p := s.pos[l.coin]
		if p == nil {
			continue
		}
		if l.w <= 0 || p.side != l.side {
			s.close(p, t, s.price(l.coin, t), "carry-off")
			continue
		}
		if l.k > 0 && p.kATR == 0 {
			px := s.price(l.coin, t)
			p.kATR, p.extreme, p.stop = l.k, px, px-float64(l.side)*l.k*s.f[l.coin].atrD[t]
		} else if l.k == 0 && p.kATR > 0 {
			p.kATR, p.stop = 0, 0
		}
	}
	over, missing := false, false
	for _, l := range legs {
		if l.w <= 0 {
			continue
		}
		x := cur(l)
		if x == 0 {
			missing = true
		} else if x > l.w*eq*(1+c.band) {
			over = true
		}
	}
	if over || force {
		for _, l := range legs {
			if p := s.pos[l.coin]; p != nil && l.w > 0 && cur(l) > l.w*eq {
				carryResize(s, p, t, l.w*eq, "carry-trim")
			}
		}
	}
	if !missing && !force {
		return
	}
	need := 0.0
	for _, l := range legs {
		if l.w > 0 {
			need += math.Max(0, l.w*eq-cur(l))
		}
	}
	scale := 1.0
	if need > s.cash && need > 0 {
		scale = s.cash / need // never leave one leg funded and the other not
	}
	for _, l := range legs {
		if l.w <= 0 {
			continue
		}
		add := math.Max(0, l.w*eq-cur(l)) * scale
		if add < 100 {
			continue
		}
		if p := s.pos[l.coin]; p != nil {
			carryResize(s, p, t, cur(l)+add, "carry-add")
			continue
		}
		var stop float64
		if l.k > 0 {
			stop = s.price(l.coin, t) - float64(l.side)*l.k*s.f[l.coin].atrD[t]
		}
		s.open(l.coin, l.side, t, math.Min(add, s.cash), stop, 0, l.k, 0, "carry")
	}
}

// carryStrat builds a variant. Each bar it decides from funding settled so
// far whether the hedged carry is on, then rebalances the book.
func carryStrat(d *dataset, name string, c carryCfg) strat {
	fd := carryNewFund(d)
	perp := d.bars["BTCPERP"]
	on := false
	negDays, posDays := 0, 0
	contraHeld, contraBlocked := false, false
	var pl, ps float64 // last targets, to rebalance at once when they change
	return strat{name: name, step: func(s *sim, t int) {
		ready := perp != nil && t >= fd.start && perp[t].C > 0 && s.price("BTC", t) > 0
		switch {
		case !ready:
			on = false
		case c.timing == "mean":
			// On while the average funding is positive (the carry earns),
			// off while it is negative (the short would pay).
			m, ok := fd.mean(t, c.look)
			on = ok && m > 0
		case c.timing == "streak":
			// Leave after 3 straight UTC days of negative daily funding, come
			// back after 3 straight positive days. A day is complete once its
			// third settlement (16:00 UTC) is known.
			if d.times[t].UTC().Hour() == 16 && fd.dayN[t] == 3 {
				if fd.day[t] < 0 {
					negDays, posDays = negDays+1, 0
				} else {
					posDays, negDays = posDays+1, 0
				}
				if on && negDays >= 3 {
					on = false
				} else if !on && posDays >= 3 {
					on = true
				}
			}
		default:
			on = true
		}
		var wl, ws, ks float64
		if on {
			wl, ws = c.leg, c.leg
		}
		// Contrarian overlay: negative average funding has marked bottoms
		// (K33), so instead of going flat keep the spot leg unhedged, behind
		// a chandelier stop. After a stop-out stay out until the episode ends.
		if ready && c.negLong > 0 && c.timing == "mean" {
			m, ok := fd.mean(t, c.look)
			neg := ok && m < 0
			if contraHeld && s.pos["BTC"] == nil {
				contraBlocked = true
			}
			if !neg {
				contraBlocked = false
			}
			contraHeld = false
			if neg && !contraBlocked {
				wl, ws, ks = c.negLong, 0, c.negStop
				contraHeld = true
			}
		}
		force := wl != pl || ws != ps
		pl, ps = wl, ws
		carryBook(s, t, []carryLeg{{"BTC", 1, wl, ks}, {"BTCPERP", -1, ws, 0}}, c, force)
	}}
}

func init() {
	reg := func(name string, c carryCfg) {
		register("carry", name, func(d *dataset) strat { return carryStrat(d, name, c) })
	}
	base := carryCfg{leg: 0.49, band: 0.02}
	reg("cash-and-carry always on (long spot, short perp)", base)

	gated := base
	gated.timing, gated.look = "mean", 90 // 90 settlements = 30 days (K33)
	reg("carry only while 30d avg funding > 0", gated)

	streak := base
	streak.timing = "streak"
	reg("carry with 3-day funding streak rule", streak)

	contra := gated
	contra.negLong, contra.negStop = 0.49, 3
	reg("30d-gated carry, unhedged spot when funding < 0 (3 ATR stop)", contra)
}
