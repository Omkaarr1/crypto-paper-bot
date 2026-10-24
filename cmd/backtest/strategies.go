package main

import (
	"math"
	"sort"
)

// A strategy acts after bar t closes: stops and trailing are already applied.
type strat struct {
	name string
	init func(s *sim)
	step func(s *sim, t int)
}

type trendCfg struct {
	fast, slow, long int     // only used to pick feature sets; feats carry the EMAs
	k                float64 // chandelier multiple of daily ATR
	riskPct          float64 // equity risked per position at the stop
	maxPos           int
	maxW             float64 // cap per position as a fraction of equity
	every            int     // evaluate entries every n hours
	regime           bool    // require BTC above its slow EMA for longs
	exitOnSlow       bool    // exit when the close falls below the slow EMA
}

func btcUp(s *sim, t int) bool {
	b := s.f["BTC"]
	return b != nil && b.c[t] > b.emaS[t] && b.emaF[t] > b.emaS[t]
}

func btcDown(s *sim, t int) bool {
	b := s.f["BTC"]
	return b != nil && b.c[t] < b.emaS[t] && b.emaF[t] < b.emaS[t]
}

func ready(f *feats, t int) bool {
	return f.listedAt >= 0 && t-f.listedAt > 24*35 && f.c[t] > 0 && f.atrD[t] > 0 && !math.IsNaN(f.ret14[t]) && f.volD[t] > 0
}

func liquid(f *feats, t int) bool { return f.qv24[t] >= 5e6 }

// sizeFor returns the notional that risks riskPct of equity at a stop k ATRs away.
func sizeFor(s *sim, t int, f *feats, k, riskPct, maxW float64) float64 {
	eq, _ := s.value(t)
	stopFrac := k * f.atrD[t] / f.c[t]
	if stopFrac <= 0 {
		return 0
	}
	n := eq * riskPct / 100 / stopFrac
	return math.Min(n, eq*maxW)
}

// trendStrategy is time-series momentum: hold coins in an established uptrend
// (close > fast EMA > slow EMA, positive 14d return) with a chandelier stop that
// only ratchets up, and no profit target.
func trendStrategy(name string, c trendCfg) strat {
	return strat{name: name, step: func(s *sim, t int) {
		for _, p := range s.pos {
			f := s.f[p.coin]
			if p.side > 0 && c.exitOnSlow && f.c[t] < f.emaS[t] {
				s.close(p, t, f.c[t], "trend")
			}
		}
		if t%c.every != 0 || (c.regime && !btcUp(s, t)) {
			return
		}
		type cand struct {
			coin  string
			score float64
		}
		var cs []cand
		for _, coin := range s.d.coins {
			f := s.f[coin]
			if s.pos[coin] != nil || !ready(f, t) || !liquid(f, t) {
				continue
			}
			if f.c[t] > f.emaF[t] && f.emaF[t] > f.emaS[t] && f.ret14[t] > 0 {
				cs = append(cs, cand{coin, f.ret14[t] / 100 / (f.volD[t] * math.Sqrt(14))})
			}
		}
		sort.Slice(cs, func(i, j int) bool { return cs[i].score > cs[j].score })
		for _, x := range cs {
			if len(s.pos) >= c.maxPos {
				break
			}
			f := s.f[x.coin]
			n := sizeFor(s, t, f, c.k, c.riskPct, c.maxW)
			s.open(x.coin, 1, t, math.Min(n, s.cash), f.c[t]-c.k*f.atrD[t], 0, c.k, 0, "trend")
		}
	}}
}

// shortTrend mirrors trendStrategy on the short side (perpetual-futures proxy:
// spot prices, shorts pay funding). Only trades when BTC itself is in a downtrend.
func shortTrend(name string, c trendCfg) strat {
	return strat{name: name, step: func(s *sim, t int) {
		for _, p := range s.pos {
			f := s.f[p.coin]
			if p.side < 0 && f.c[t] > f.emaS[t] {
				s.close(p, t, f.c[t], "trend")
			}
		}
		if t%c.every != 0 || !btcDown(s, t) {
			return
		}
		type cand struct {
			coin  string
			score float64
		}
		var cs []cand
		for _, coin := range s.d.coins {
			f := s.f[coin]
			if s.pos[coin] != nil || !ready(f, t) || !liquid(f, t) {
				continue
			}
			if f.c[t] < f.emaF[t] && f.emaF[t] < f.emaS[t] && f.ret14[t] < 0 {
				cs = append(cs, cand{coin, -f.ret14[t] / 100 / (f.volD[t] * math.Sqrt(14))})
			}
		}
		sort.Slice(cs, func(i, j int) bool { return cs[i].score > cs[j].score })
		for _, x := range cs {
			if len(s.pos) >= c.maxPos {
				break
			}
			f := s.f[x.coin]
			n := sizeFor(s, t, f, c.k, c.riskPct, c.maxW)
			s.open(x.coin, -1, t, math.Min(n, s.cash), f.c[t]+c.k*f.atrD[t], 0, c.k, 0, "short")
		}
	}}
}

// combine runs several strategies on one book (they share cash and slots).
func combine(name string, parts ...strat) strat {
	return strat{name: name, step: func(s *sim, t int) {
		for _, p := range parts {
			p.step(s, t)
		}
	}}
}

// rotation is cross-sectional momentum: once a day, hold the top K coins by
// risk-adjusted 14d return among those above their slow EMA; sell what drops
// out of the top 2K or breaks trend. Chandelier stop as a safety net.
func rotation(name string, k int, kATR float64, regime bool) strat {
	return strat{name: name, step: func(s *sim, t int) {
		if t%24 != 0 {
			return
		}
		type cand struct {
			coin  string
			score float64
		}
		var cs []cand
		for _, coin := range s.d.coins {
			f := s.f[coin]
			if !ready(f, t) || !liquid(f, t) {
				continue
			}
			cs = append(cs, cand{coin, f.ret14[t] / 100 / (f.volD[t] * math.Sqrt(14))})
		}
		sort.Slice(cs, func(i, j int) bool { return cs[i].score > cs[j].score })
		rank := map[string]int{}
		for i, x := range cs {
			rank[x.coin] = i
		}
		for _, p := range s.pos {
			f := s.f[p.coin]
			r, ok := rank[p.coin]
			if !ok || r >= 2*k || f.c[t] < f.emaS[t] || (regime && !btcUp(s, t)) {
				s.close(p, t, f.c[t], "rotate")
			}
		}
		if regime && !btcUp(s, t) {
			return
		}
		for _, x := range cs {
			if len(s.pos) >= k {
				break
			}
			f := s.f[x.coin]
			if s.pos[x.coin] != nil || x.score <= 0 || f.c[t] < f.emaS[t] {
				continue
			}
			eq, _ := s.value(t)
			// Inverse-volatility weight targeting ~3% daily vol per position, capped.
			w := math.Min(0.03/f.volD[t]/float64(k), 1/float64(k))
			s.open(x.coin, 1, t, math.Min(eq*w, s.cash), f.c[t]-kATR*f.atrD[t], 0, kATR, 0, "rotation")
		}
	}}
}

// breakout is a Donchian 20-day breakout with a chandelier exit.
func breakout(name string, c trendCfg) strat {
	return strat{name: name, step: func(s *sim, t int) {
		if t%c.every != 0 || (c.regime && !btcUp(s, t)) {
			return
		}
		for _, coin := range s.d.coins {
			f := s.f[coin]
			if len(s.pos) >= c.maxPos {
				break
			}
			if s.pos[coin] != nil || !ready(f, t) || !liquid(f, t) || f.hh[t] <= 0 {
				continue
			}
			if f.c[t] > f.hh[t] && f.c[t] > f.emaS[t] {
				n := sizeFor(s, t, f, c.k, c.riskPct, c.maxW)
				s.open(coin, 1, t, math.Min(n, s.cash), f.c[t]-c.k*f.atrD[t], 0, c.k, 0, "breakout")
			}
		}
	}}
}

// bracket approximates the firm's current mechanics: momentum entries with a
// fixed stop about one daily ATR away, a 1.5R fixed target and a 48h time stop.
func bracket(name string, stopATR, rr float64, regime bool) strat {
	return strat{name: name, step: func(s *sim, t int) {
		if regime && !btcUp(s, t) {
			return
		}
		type cand struct {
			coin  string
			score float64
		}
		var cs []cand
		for _, coin := range s.d.coins {
			f := s.f[coin]
			if s.pos[coin] != nil || !ready(f, t) || !liquid(f, t) {
				continue
			}
			// 1h-style momentum screen: above the fast EMA with positive 7d momentum.
			if f.c[t] > f.emaF[t] && f.ret7[t] > 0 && f.rsi[t] > 45 && f.rsi[t] < 72 {
				cs = append(cs, cand{coin, f.ret7[t] / 100 / (f.volD[t] * math.Sqrt(7))})
			}
		}
		sort.Slice(cs, func(i, j int) bool { return cs[i].score > cs[j].score })
		if len(cs) > 3 {
			cs = cs[:3]
		}
		for _, x := range cs {
			if len(s.pos) >= 20 {
				break
			}
			f := s.f[x.coin]
			d := stopATR * f.atrD[t]
			n := sizeFor(s, t, f, stopATR, 2, 0.25)
			s.open(x.coin, 1, t, math.Min(n, s.cash), f.c[t]-d, f.c[t]+rr*d, 0, t+48, "bracket")
		}
	}}
}

// meanRev buys short-term capitulation (RSI < 25 and a 24h drop of more than
// 1.5 daily sigmas) and sells into the bounce: close back above the fast EMA,
// 1.5 ATR stop, 24h time stop.
func meanRev(name string, needUptrend bool) strat {
	return strat{name: name, step: func(s *sim, t int) {
		for _, p := range s.pos {
			f := s.f[p.coin]
			if p.tag == "meanrev" && f.c[t] > f.emaF[t] {
				s.close(p, t, f.c[t], "bounce")
			}
		}
		for _, coin := range s.d.coins {
			f := s.f[coin]
			if len(s.pos) >= 10 {
				break
			}
			if s.pos[coin] != nil || !ready(f, t) || !liquid(f, t) {
				continue
			}
			if needUptrend && f.c[t] < f.emaL[t] {
				continue
			}
			if f.rsi[t] < 25 && f.ret1d[t] < -150*f.volD[t] {
				n := sizeFor(s, t, f, 1.5, 1, 0.15)
				s.open(coin, 1, t, math.Min(n, s.cash), f.c[t]-1.5*f.atrD[t], 0, 0, t+24, "meanrev")
			}
		}
	}}
}

func buyHold(name string, coins []string) strat {
	done := false
	return strat{name: name, step: func(s *sim, t int) {
		if done {
			return
		}
		var ok []string
		for _, c := range coins {
			if f := s.f[c]; f != nil && f.c[t] > 0 && f.listedAt >= 0 && f.listedAt <= t {
				ok = append(ok, c)
			}
		}
		if len(ok) == 0 {
			return
		}
		eq, _ := s.value(t)
		for _, c := range ok {
			s.open(c, 1, t, eq/float64(len(ok))*0.999, 0, 0, 0, 0, "hold")
		}
		done = true
	}}
}
