package main

import (
	"fmt"
	"math"
	"sort"

	"cryptofirm/internal/market"
	"cryptofirm/internal/strategy"
)

// deskSeries computes the strategy package's series for every coin on the
// aligned clock.
func deskSeries(d *dataset, p strategy.Params) map[string]*strategy.Series {
	out := map[string]*strategy.Series{}
	for _, coin := range d.coins {
		bs := d.bars[coin]
		cs := make([]market.Candle, len(bs))
		for i, b := range bs {
			cs[i] = market.Candle{Open: b.O, High: b.H, Low: b.L, Close: b.C, QuoteVolume: b.QV, OpenTime: d.times[i]}
		}
		out[coin] = strategy.Compute(cs, p)
	}
	return out
}

// desk replays the live Trend Desk exactly as internal/firm runs it each
// hourly cycle: ratchet stops, exit broken trends, then enter in the regime's
// direction (longs when BTC is risk-on, shorts when it is risk-off).
func desk(name string, ser map[string]*strategy.Series, p strategy.Params, shorts bool) strat {
	return deskFiltered(name, ser, p, shorts, nil)
}

// deskFiltered is desk with a size multiple per entry (coin, bar): 1 takes
// the rule's trade, 0.5 halves it, 0 skips it. A nil filter takes them all.
func deskFiltered(name string, ser map[string]*strategy.Series, p strategy.Params, shorts bool, filter func(coin string, t, side int) float64) strat {
	return strat{name: name, step: func(s *sim, t int) {
		btc := ser["BTC"]
		for _, pos := range s.pos {
			se := ser[pos.coin]
			if pos.side > 0 {
				pos.extreme = math.Max(pos.extreme, se.Close[t])
				pos.stop = strategy.Trail(se, t, pos.extreme, pos.stop, p)
				if strategy.TrendBroken(se, t) {
					s.close(pos, t, se.Close[t], "trend")
				}
			} else {
				pos.extreme = math.Min(pos.extreme, se.Close[t])
				pos.stop = strategy.ShortTrail(se, t, pos.extreme, pos.stop, p)
				if strategy.TrendRecovered(se, t) {
					s.close(pos, t, se.Close[t], "trend")
				}
			}
		}
		side := 0
		switch {
		case strategy.RiskOn(btc, t):
			side = 1
		case shorts && strategy.RiskOff(btc, t):
			side = -1
		}
		if side == 0 {
			return
		}
		type cand struct {
			coin  string
			score float64
		}
		var cs []cand
		for _, coin := range s.d.coins {
			if s.pos[coin] != nil {
				continue
			}
			var ok bool
			var sc float64
			if side > 0 {
				ok, sc, _ = strategy.Entry(ser[coin], t, p)
			} else {
				ok, sc, _ = strategy.ShortEntry(ser[coin], t, p)
			}
			if ok {
				cs = append(cs, cand{coin, sc})
			}
		}
		sort.Slice(cs, func(i, j int) bool { return cs[i].score > cs[j].score })
		for _, x := range cs {
			if len(s.pos) >= p.MaxPos {
				break
			}
			se := ser[x.coin]
			eq, _ := s.value(t)
			px := se.Close[t]
			w := 1.0
			if filter != nil {
				if w = filter(x.coin, t, side); w <= 0 {
					continue
				}
			}
			if side > 0 {
				stop := strategy.InitialStop(se, t, p)
				s.open(x.coin, 1, t, math.Min(w*strategy.Size(eq, px, stop, p), s.cash), stop, 0, 0, 0, "desk-long")
			} else {
				stop := strategy.ShortInitialStop(se, t, p)
				s.open(x.coin, -1, t, math.Min(w*strategy.ShortSize(eq, px, stop, p), s.cash), stop, 0, 0, 0, "desk-short")
			}
		}
	}}
}

func printSignals(d *dataset, ser map[string]*strategy.Series, p strategy.Params) {
	t := len(d.times) - 1
	btc := ser["BTC"]
	fmt.Printf("bar %s — %s\n", d.times[t].Format("2006-01-02 15:04"), strategy.RegimeText(btc, t))
	for _, coin := range d.coins {
		se := ser[coin]
		lok, ls, lwhy := strategy.Entry(se, t, p)
		sok, _, swhy := strategy.ShortEntry(se, t, p)
		tag := "  -  "
		switch {
		case lok:
			tag = "LONG "
		case sok:
			tag = "SHORT"
		}
		why := lwhy
		if sok {
			why = swhy
		}
		fmt.Printf("  %-6s %s %+.2fσ  %s\n", coin, tag, ls, why)
	}
}
