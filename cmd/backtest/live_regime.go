package main

import "cryptofirm/internal/strategy"

// The BTC regime switch exactly as the live firm runs it (internal/strategy),
// replayed on daily bars built from the hourly history (a UTC day closes on
// the bar that opens at 23:00 UTC), with s_regime.go's position handling.
func init() {
	register("live", "LIVE BTC regime (internal/strategy)", func(d *dataset) strat {
		dy := regimeBuildDays(d)
		days := make([]strategy.Day, len(dy.c))
		for i := range days {
			days[i] = strategy.Day{High: dy.h[i], Low: dy.l[i], Close: dy.c[i]}
		}
		sig := strategy.RegimeSeries(days, strategy.RegimeDefaults())
		return strat{name: "live-regime", step: func(s *sim, t int) {
			regimeDeleverage(s, t)
			if i := dy.dayAt[t]; i >= 0 && sig[i].Ready {
				regimeTo(s, t, sig[i].Want, sig[i].Frac)
			}
		}}
	})
}
