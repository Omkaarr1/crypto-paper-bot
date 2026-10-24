package main

// The BTC suite: every registered strategy runs on Bitcoin's full hourly
// history (spot from 2017, the USDT perpetual and its funding from 2019) and
// is scored in every bull and bear swing, in-sample (2018–2022) and
// out-of-sample (2023 on).
//
//	go run ./cmd/backtest -cache DIR -suite btc [-offline] [-only NAME] [-regimes] [-json out.json]
//
// To add a strategy, put it in its own file and register it from init():
//
//	func init() {
//		register("meanrev", "RSI-2 with 200d filter", func(d *dataset) strat { ... })
//	}
//
// Rules every strategy follows: trade only "BTC" (spot; a short on it is a
// perpetual short and pays/receives the real funding) and "BTCPERP" (the
// perpetual itself, for hedged carry), gross exposure at most 100% of equity
// (no leverage), entries and exits at bar closes or stop levels decided from
// data up to that bar (no look-ahead), and the simulator's costs (0.1% fee +
// 5 bps slippage per side).

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"cryptofirm/internal/market"
	"cryptofirm/internal/strategy"
)

type entry struct {
	family, name string
	mk           func(d *dataset) strat
}

var registry []entry

func register(family, name string, mk func(d *dataset) strat) {
	registry = append(registry, entry{family, name, mk})
}

func init() {
	register("baseline", "hold BTC", func(d *dataset) strat { return buyHold("hold BTC", []string{"BTC"}) })
	register("baseline", "firm-like bracket (1 ATR stop, 1.5R target, 48h)", func(d *dataset) strat {
		return bracket("firm-like", 1, 1.5, false)
	})
	register("baseline", "live Trend Desk rules (1% risk, long+short)", func(d *dataset) strat {
		p := strategy.Defaults()
		return desk("live desk", deskSeries(d, p), p, true)
	})
}

// segment is one swing between zig-zag pivots of BTC's daily close.
type segment struct {
	Dir      string    `json:"dir"` // up or down
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	a, b     int
	BTCMove  float64 `json:"btc_move_pct"`
	Complete bool    `json:"complete"` // false for the last, still-running swing
}

// zigzag splits the history into alternating up and down swings of at least
// thr (fraction) on daily closes.
func zigzag(d *dataset, coin string, from int, thr float64) []segment {
	bs := d.bars[coin]
	var idx []int // daily close bars (the bar opening at 23:00 UTC)
	for i := from; i < len(bs); i++ {
		if d.times[i].UTC().Hour() == 23 && bs[i].C > 0 {
			idx = append(idx, i)
		}
	}
	if len(idx) < 2 {
		return nil
	}
	px := func(i int) float64 { return bs[i].C }
	var piv []int
	dir := 0
	ext := idx[0]
	piv = append(piv, idx[0])
	for _, i := range idx[1:] {
		switch {
		case dir >= 0 && px(i) > px(ext):
			if dir == 0 && px(i)/px(piv[0])-1 >= thr {
				dir = 1
			}
			ext = i
			if dir > 0 {
				continue
			}
		case dir <= 0 && px(i) < px(ext):
			if dir == 0 && 1-px(i)/px(piv[0]) >= thr {
				dir = -1
			}
			ext = i
			if dir < 0 {
				continue
			}
		}
		if dir > 0 && 1-px(i)/px(ext) >= thr {
			piv = append(piv, ext)
			dir, ext = -1, i
		} else if dir < 0 && px(i)/px(ext)-1 >= thr {
			piv = append(piv, ext)
			dir, ext = 1, i
		}
	}
	last := idx[len(idx)-1]
	if piv[len(piv)-1] != ext {
		piv = append(piv, ext)
	}
	if piv[len(piv)-1] != last {
		piv = append(piv, last)
	}
	var segs []segment
	for k := 1; k < len(piv); k++ {
		a, b := piv[k-1], piv[k]
		if b <= a {
			continue
		}
		mv := (px(b)/px(a) - 1) * 100
		dr := "up"
		if mv < 0 {
			dr = "down"
		}
		segs = append(segs, segment{Dir: dr, From: d.times[a], To: d.times[b], a: a, b: b, BTCMove: round1(mv), Complete: k < len(piv)-1 || math.Abs(mv) >= thr*100})
	}
	return segs
}

func round1(x float64) float64 { return math.Round(x*10) / 10 }

type segResult struct {
	Dir     string  `json:"dir"`
	From    string  `json:"from"`
	To      string  `json:"to"`
	BTC     float64 `json:"btc_move_pct"`
	Ret     float64 `json:"strategy_return_pct"`
	Trades  int     `json:"trades"`
	MaxDD   float64 `json:"max_dd_pct"`
	Partial bool    `json:"partial,omitempty"`
}

type suiteResult struct {
	Family     string      `json:"family"`
	Name       string      `json:"name"`
	Full       stats       `json:"full"`
	InSample   stats       `json:"in_sample_2018_2022"`
	OutSample  stats       `json:"out_of_sample_2023_on"`
	DownAvg    float64     `json:"down_swings_avg_return_pct"`
	DownWins   int         `json:"down_swings_positive"`
	DownN      int         `json:"down_swings"`
	UpAvg      float64     `json:"up_swings_avg_return_pct"`
	UpWins     int         `json:"up_swings_positive"`
	UpN        int         `json:"up_swings"`
	Worst      float64     `json:"worst_swing_return_pct"`
	FundingINR float64     `json:"net_funding_inr"`
	Segments   []segResult `json:"segments"`
}

func runSuite(cacheDir, only, jsonOut string, thr float64, showRegimes bool, feeRate, slip float64) {
	ctx := context.Background()
	cl := market.NewClient("USDT")
	spot, err := fetchHistory(ctx, cl, cacheDir, "BTC", time.Date(2017, 8, 17, 0, 0, 0, 0, time.UTC))
	if err != nil {
		log.Fatal(err)
	}
	hist := map[string][]market.Candle{"BTC": spot}
	perpStart := time.Date(2019, 9, 8, 0, 0, 0, 0, time.UTC)
	if pc, err := fetchPerp(ctx, cacheDir, "BTC", perpStart); err == nil {
		hist["BTCPERP"] = pc
	} else {
		log.Printf("perp history unavailable: %v", err)
	}
	d := align(hist)
	d.coins = []string{"BTC"} // strategies that scan the universe see spot BTC only
	if _, ok := hist["BTCPERP"]; ok {
		d.perp["BTCPERP"] = true
	}
	if fs, err := fetchFunding(ctx, cacheDir, "BTC", perpStart); err == nil {
		d.addFunding(fs, "BTC", "BTCPERP")
	} else {
		log.Printf("funding history unavailable: %v", err)
	}
	f := map[string]*feats{}
	for c := range d.bars {
		f[c] = computeFeats(d.bars[c], 240, 720, 2400)
	}
	at := func(t time.Time) int { return max(0, min(len(d.times)-1, int(t.Sub(d.times[0])/time.Hour))) }
	t0 := at(time.Date(2018, 1, 1, 0, 0, 0, 0, time.UTC))
	tSplit := at(time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC))
	tEnd := len(d.times)
	segs := zigzag(d, "BTC", t0, thr)
	fmt.Printf("BTC suite: %s → %s, test from %s; in-sample to %s; %d swings of ≥%.0f%% (zig-zag on daily closes)\n",
		d.times[0].Format("2006-01-02"), d.times[tEnd-1].Format("2006-01-02"), d.times[t0].Format("2006-01-02"), d.times[tSplit].Format("2006-01-02"), len(segs), thr*100)
	if showRegimes {
		for i, sg := range segs {
			fmt.Printf("  %2d %-4s %s → %s  BTC %+.1f%%\n", i+1, sg.Dir, sg.From.Format("2006-01-02"), sg.To.Format("2006-01-02"), sg.BTCMove)
		}
	}
	fmt.Println()

	var results []suiteResult
	for _, e := range registry {
		if only != "" && !strings.Contains(strings.ToLower(e.family+" "+e.name), strings.ToLower(only)) {
			continue
		}
		st := e.mk(d)
		s := newSim(d, f, 100000, t0)
		s.feeRate, s.slipBps = feeRate, slip
		for t := t0; t < tEnd; t++ {
			s.stepStops(t)
			s.trail(t)
			st.step(s, t)
			s.mark(t)
		}
		slice := func(a, b int) stats {
			var tr []tradeRec
			for _, x := range s.trades {
				if x.exitT >= a && x.exitT < b {
					tr = append(tr, x)
				}
			}
			return summarize(e.name, s.equity[a-t0:b-t0], s.expo[a-t0:min(b-t0, len(s.expo))], tr)
		}
		r := suiteResult{Family: e.family, Name: e.name, Full: slice(t0, tEnd), InSample: slice(t0, tSplit), OutSample: slice(tSplit, tEnd), Worst: math.Inf(1), FundingINR: math.Round(s.funded)}
		for _, sg := range segs {
			a, b := max(sg.a, t0), min(sg.b+1, tEnd)
			if b-a < 48 {
				continue
			}
			x := slice(a, b)
			sr := segResult{Dir: sg.Dir, From: sg.From.Format("2006-01-02"), To: sg.To.Format("2006-01-02"), BTC: sg.BTCMove, Ret: round1(x.Ret), Trades: x.Trades, MaxDD: round1(x.MaxDD), Partial: !sg.Complete}
			r.Segments = append(r.Segments, sr)
			r.Worst = math.Min(r.Worst, x.Ret)
			if sg.Dir == "down" {
				r.DownN++
				r.DownAvg += x.Ret
				if x.Ret > 0 {
					r.DownWins++
				}
			} else {
				r.UpN++
				r.UpAvg += x.Ret
				if x.Ret > 0 {
					r.UpWins++
				}
			}
		}
		if r.DownN > 0 {
			r.DownAvg = round1(r.DownAvg / float64(r.DownN))
		}
		if r.UpN > 0 {
			r.UpAvg = round1(r.UpAvg / float64(r.UpN))
		}
		if math.IsInf(r.Worst, 1) {
			r.Worst = 0
		}
		r.Worst = round1(r.Worst)
		results = append(results, r)
	}

	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "family\tstrategy\tCAGR%\tmaxDD%\tSharpe\tCalmar\ttrades\texpo%\tIS CAGR%\tIS DD%\tOOS CAGR%\tOOS DD%\tdown avg%\tdown +\tup avg%\tup +\tworst%\tfunding₹\t")
	for _, r := range results {
		fmt.Fprintf(tw, "%s\t%s\t%.1f\t%.1f\t%.2f\t%.2f\t%d\t%.0f\t%.1f\t%.1f\t%.1f\t%.1f\t%+.1f\t%d/%d\t%+.1f\t%d/%d\t%.1f\t%.0f\t\n",
			r.Family, r.Name, r.Full.CAGR, r.Full.MaxDD, r.Full.Sharp, r.Full.Calmar, r.Full.Trades, r.Full.Expo,
			r.InSample.CAGR, r.InSample.MaxDD, r.OutSample.CAGR, r.OutSample.MaxDD, r.DownAvg, r.DownWins, r.DownN, r.UpAvg, r.UpWins, r.UpN, r.Worst, r.FundingINR)
	}
	tw.Flush()
	if showRegimes {
		for _, r := range results {
			fmt.Printf("\n%s — per swing (strategy vs BTC):\n", r.Name)
			sort.SliceStable(r.Segments, func(i, j int) bool { return r.Segments[i].From < r.Segments[j].From })
			for _, sg := range r.Segments {
				fmt.Printf("  %-4s %s → %s  BTC %+7.1f%%  strategy %+7.1f%%  (maxDD %.1f%%, %d trades)\n", sg.Dir, sg.From, sg.To, sg.BTC, sg.Ret, sg.MaxDD, sg.Trades)
			}
		}
	}
	if jsonOut != "" {
		b, _ := json.MarshalIndent(results, "", "  ")
		if err := os.WriteFile(jsonOut, b, 0o644); err != nil {
			log.Fatal(err)
		}
	}
}
