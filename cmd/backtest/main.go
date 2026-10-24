// Command backtest replays candidate trading strategies over hourly Binance
// history for the firm's universe, with fees, slippage and intrabar stops.
//
//	go run ./cmd/backtest -cache /tmp/bt -days 480
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"cryptofirm/internal/market"
	"cryptofirm/internal/strategy"
)

const defaultUniverse = "BTC,ETH,SOL,NEAR,XRP,WLD,BNB,PEPE,SUI,UNI,ARB,DOGE,TRX,AVAX,LTC,AAVE,LINK,INJ,TIA,ADA,HBAR,FET,OP,FIL,DOT,GTC,STRK,ERA,ALT,PHA,ZRO,COMP,PUMP,BMT,ENA,ZEC,QNT,ONDO,TAO,TRUMP,HYPE"

type window struct {
	name     string
	from, to time.Time
}

func main() {
	cache := flag.String("cache", "", "directory for cached candles (required)")
	days := flag.Int("days", 480, "days of hourly history to load")
	coins := flag.String("coins", defaultUniverse, "comma-separated coins")
	only := flag.String("only", "", "run only strategies whose name contains this")
	warm := flag.Int("warmup", 60, "warm-up days before the test starts")
	split := flag.String("windows", "", "extra report windows: name:YYYY-MM-DD:YYYY-MM-DD,...")
	feeRate := flag.Float64("fee", 0.001, "fee per side as a fraction of notional")
	slip := flag.Float64("slip", 5, "slippage per side in basis points")
	now := flag.Bool("now", false, "print the Trend Desk's signals at the latest bar and exit")
	since := flag.String("since", "", "load history from this date (YYYY-MM-DD) instead of -days")
	from := flag.String("from", "", "start the test with fresh capital on this date (YYYY-MM-DD); earlier data only warms the indicators")
	to := flag.String("to", "", "end the test on this date (YYYY-MM-DD)")
	suite := flag.String("suite", "", `"btc" runs every registered strategy on Bitcoin's full history, scored per bull/bear swing`)
	swing := flag.Float64("swing", 0.25, "suite: minimum swing (fraction) that starts a new bull or bear segment")
	regimes := flag.Bool("regimes", false, "suite: print every swing and each strategy's return in it")
	jsonOut := flag.String("json", "", "suite: also write the results as JSON to this file")
	flag.BoolVar(&offline, "offline", false, "use cached candles however old (no network)")
	poc := flag.Int("poc", 0, "proof of concept: ask the AI to take/half/skip this many of the desk's trades (anonymised) and score its choices")
	pocModel := flag.String("poc-model", "claude-haiku-5-5", "poc: model")
	pocEffort := flag.String("poc-effort", "high", "poc: effort")
	pocOut := flag.String("poc-out", "", "poc: write each trade, briefing and decision as JSON lines to this file")
	pocConc := flag.Int("poc-conc", 4, "poc: concurrent AI calls")
	pocReplay := flag.String("poc-replay", "", "poc: replay the whole desk with the decisions in this -poc-out file")
	flag.Parse()
	if *cache == "" {
		log.Fatal("-cache is required")
	}
	if *suite == "btc" {
		runSuite(*cache, *only, *jsonOut, *swing, *regimes, *feeRate, *slip)
		return
	}
	ctx := context.Background()
	cl := market.NewClient("USDT")
	start := time.Now().UTC().Truncate(time.Hour).Add(-time.Duration(*days) * 24 * time.Hour)
	if *since != "" {
		t, err := time.Parse("2006-01-02", *since)
		if err != nil {
			log.Fatal(err)
		}
		start = t
	}
	hist := map[string][]market.Candle{}
	for _, c := range strings.Split(*coins, ",") {
		cs, err := fetchHistory(ctx, cl, *cache, c, start)
		if err != nil {
			log.Printf("skip %s: %v", c, err)
			continue
		}
		hist[c] = cs
	}
	d := align(hist)
	t0, tEnd := *warm*24, len(d.times)
	at := func(day string) int {
		t, err := time.Parse("2006-01-02", day)
		if err != nil {
			log.Fatal(err)
		}
		return int(t.Sub(d.times[0]) / time.Hour)
	}
	if *from != "" {
		t0 = max(t0, at(*from))
	}
	if *to != "" {
		tEnd = min(tEnd, at(*to)+24)
	}
	if t0 >= tEnd {
		log.Fatal("not enough history")
	}
	fmt.Printf("%d coins, %d hours (%s → %s), test %s → %s\n\n", len(d.coins), len(d.times),
		d.times[0].Format("2006-01-02"), d.times[len(d.times)-1].Format("2006-01-02"), d.times[t0].Format("2006-01-02 15h"), d.times[tEnd-1].Format("2006-01-02 15h"))

	featCache := map[[3]int]map[string]*feats{}
	featsFor := func(fast, slow, long int) map[string]*feats {
		key := [3]int{fast, slow, long}
		if m, ok := featCache[key]; ok {
			return m
		}
		m := map[string]*feats{}
		for _, c := range d.coins {
			m[c] = computeFeats(d.bars[c], fast, slow, long)
		}
		featCache[key] = m
		return m
	}

	base := trendCfg{k: 3, riskPct: 1, maxPos: 10, maxW: 0.2, every: 4, regime: true, exitOnSlow: true}
	type run struct {
		st               strat
		fast, slow, long int
	}
	with := func(c trendCfg, mod func(*trendCfg)) trendCfg { mod(&c); return c }
	runs := []run{
		{buyHold("hold BTC", []string{"BTC"}), 240, 720, 2400},
		{buyHold("hold equal-weight", d.coins), 240, 720, 2400},
		{bracket("bracket 1ATR/1.5R/48h (firm-like)", 1, 1.5, false), 20, 50, 200},
		{bracket("bracket 1ATR/1.5R/48h +BTC regime", 1, 1.5, true), 20, 50, 200},
		{trendStrategy("trend 10d/30d k3 +regime", base), 240, 720, 2400},
		{trendStrategy("trend 10d/30d k3 no regime", with(base, func(c *trendCfg) { c.regime = false })), 240, 720, 2400},
		{trendStrategy("trend 10d/30d k2", with(base, func(c *trendCfg) { c.k = 2 })), 240, 720, 2400},
		{trendStrategy("trend 10d/30d k4", with(base, func(c *trendCfg) { c.k = 4 })), 240, 720, 2400},
		{trendStrategy("trend 5d/20d k3", base), 120, 480, 2400},
		{trendStrategy("trend 20d/50d k3", base), 480, 1200, 2400},
		{trendStrategy("trend 10d/30d k3 risk2%", with(base, func(c *trendCfg) { c.riskPct = 2 })), 240, 720, 2400},
		{trendStrategy("trend 10d/30d k3 no slow-exit", with(base, func(c *trendCfg) { c.exitOnSlow = false })), 240, 720, 2400},
		{rotation("rotation top5 +regime", 5, 3, true), 240, 720, 2400},
		{rotation("rotation top5 no regime", 5, 3, false), 240, 720, 2400},
		{breakout("breakout 20d k3 +regime", base), 240, 720, 2400},
		{meanRev("meanrev capitulation", false), 20, 720, 2400},
		{meanRev("meanrev capitulation in uptrend", true), 20, 720, 2400},
		{shortTrend("SHORT trend 10d/30d k3 (perp proxy)", base), 240, 720, 2400},
		{combine("LONG trend + SHORT trend", trendStrategy("", base), shortTrend("", base)), 240, 720, 2400},
		{trendStrategy("trend 10d/30d k3.5", with(base, func(c *trendCfg) { c.k = 3.5 })), 240, 720, 2400},
		{trendStrategy("trend 10d/30d k5", with(base, func(c *trendCfg) { c.k = 5 })), 240, 720, 2400},
		{trendStrategy("trend 5d/20d k4", with(base, func(c *trendCfg) { c.k = 4 })), 120, 480, 2400},
		{trendStrategy("trend 20d/50d k4", with(base, func(c *trendCfg) { c.k = 4 })), 480, 1200, 2400},
		{trendStrategy("trend 10d/30d k4 no regime", with(base, func(c *trendCfg) { c.k, c.regime = 4, false })), 240, 720, 2400},
		{trendStrategy("trend 10d/30d k4 maxPos6", with(base, func(c *trendCfg) { c.k, c.maxPos = 4, 6 })), 240, 720, 2400},
		{trendStrategy("trend 10d/30d k4 risk1.5%", with(base, func(c *trendCfg) { c.k, c.riskPct = 4, 1.5 })), 240, 720, 2400},
		{trendStrategy("trend 10d/30d k4 every1h", with(base, func(c *trendCfg) { c.k, c.every = 4, 1 })), 240, 720, 2400},
		{shortTrend("SHORT trend k4", with(base, func(c *trendCfg) { c.k = 4 })), 240, 720, 2400},
		{combine("LONG k4 + SHORT k4", trendStrategy("", with(base, func(c *trendCfg) { c.k = 4 })), shortTrend("", with(base, func(c *trendCfg) { c.k = 4 }))), 240, 720, 2400},
		{combine("LONG k4 + SHORT k3", trendStrategy("", with(base, func(c *trendCfg) { c.k = 4 })), shortTrend("", base)), 240, 720, 2400},
	}

	dp := strategy.Defaults()
	ser := deskSeries(d, dp)
	if *now {
		printSignals(d, ser, dp)
		return
	}
	if *pocReplay != "" {
		last := d.times[tEnd-1]
		replayOverridePOC(d, featsFor(240, 720, 2400), ser, dp, t0, tEnd, *pocReplay, []window{{name: "full"}, {"last 90d", last.Add(-90 * 24 * time.Hour), last}, {"last 30d", last.Add(-30 * 24 * time.Hour), last}})
		return
	}
	if *poc > 0 {
		runOverridePOC(d, featsFor(240, 720, 2400), ser, dp, t0, tEnd, *poc, *pocModel, *pocEffort, *pocOut, *pocConc)
		return
	}
	runs = append(runs,
		run{desk("DESK long+short (live rules)", ser, dp, true), 240, 720, 2400},
		run{desk("DESK long only (live rules)", ser, dp, false), 240, 720, 2400},
	)
	for _, k := range []float64{3, 3.5, 4.5, 5} {
		q := dp
		q.ATRMult = k
		runs = append(runs, run{desk(fmt.Sprintf("DESK long+short k%.1f", k), ser, q, true), 240, 720, 2400})
	}
	for _, mp := range []int{6, 15} {
		q := dp
		q.MaxPos = mp
		runs = append(runs, run{desk(fmt.Sprintf("DESK long+short maxPos%d", mp), ser, q, true), 240, 720, 2400})
	}
	for _, fs := range [][2]int{{120, 480}, {480, 1200}} {
		q := dp
		q.FastHours, q.SlowHours = fs[0], fs[1]
		runs = append(runs, run{desk(fmt.Sprintf("DESK long+short %dd/%dd", fs[0]/24, fs[1]/24), deskSeries(d, q), q, true), 240, 720, 2400})
	}
	wins := []window{{name: "full test"}}
	last := d.times[tEnd-1]
	wins = append(wins, window{"last 90d", last.Add(-90 * 24 * time.Hour), last}, window{"last 30d", last.Add(-30 * 24 * time.Hour), last})
	if *split != "" {
		for _, w := range strings.Split(*split, ",") {
			p := strings.Split(w, ":")
			if len(p) != 3 {
				continue
			}
			a, _ := time.Parse("2006-01-02", p[1])
			b, _ := time.Parse("2006-01-02", p[2])
			wins = append(wins, window{p[0], a, b})
		}
	}

	results := map[string][]stats{}
	for _, r := range runs {
		if *only != "" && !strings.Contains(r.st.name, *only) {
			continue
		}
		f := featsFor(r.fast, r.slow, r.long)
		s := newSim(d, f, 100000, t0)
		s.feeRate, s.slipBps = *feeRate, *slip
		for t := t0; t < tEnd; t++ {
			s.stepStops(t)
			s.trail(t)
			r.st.step(s, t)
			s.mark(t)
		}
		for _, w := range wins {
			a, b := t0, tEnd
			if !w.from.IsZero() {
				a = max(t0, int(w.from.Sub(d.times[0])/time.Hour))
				b = min(tEnd, int(w.to.Sub(d.times[0])/time.Hour)+1)
			}
			if b-a < 48 {
				continue
			}
			var tr []tradeRec
			for _, x := range s.trades {
				if x.exitT >= a && x.exitT < b {
					tr = append(tr, x)
				}
			}
			results[w.name] = append(results[w.name], summarize(r.st.name, s.equity[a-t0:b-t0], s.expo[a-t0:min(b-t0, len(s.expo))], tr))
		}
		if os.Getenv("BT_TRADES") != "" && strings.Contains(r.st.name, os.Getenv("BT_TRADES")) {
			for _, x := range s.trades {
				fmt.Printf("  %s %-6s %+d %s → %s %8.0f %6.2f%% %s\n", x.tag, x.coin, x.side, d.times[x.entryT].Format("01-02 15h"), d.times[x.exitT].Format("01-02 15h"), x.pnl, x.pnlPc, x.reason)
			}
		}
	}
	for _, w := range wins {
		rs := results[w.name]
		if len(rs) == 0 {
			continue
		}
		label := w.name
		if !w.from.IsZero() {
			label += fmt.Sprintf(" (%s → %s)", w.from.Format("2006-01-02"), w.to.Format("2006-01-02"))
		}
		fmt.Println("== " + label)
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
		fmt.Fprintln(tw, "strategy\treturn%\tCAGR%\tmaxDD%\tSharpe\tCalmar\ttrades\twin%\tPF\tavgWin\tavgLoss\texpo%\t")
		for _, x := range rs {
			fmt.Fprintf(tw, "%s\t%.1f\t%.1f\t%.1f\t%.2f\t%.2f\t%d\t%.0f\t%.2f\t%.0f\t%.0f\t%.0f\t\n", x.Name, x.Ret, x.CAGR, x.MaxDD, x.Sharp, x.Calmar, x.Trades, x.WinRate, x.PF, x.AvgWin, x.AvgLoss, x.Expo)
		}
		tw.Flush()
		fmt.Println()
	}
}
