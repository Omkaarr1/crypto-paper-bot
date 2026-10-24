package main

// Proof of concept: does an AI portfolio manager, given the Trend Desk's
// calculators, improve on the desk's rules? The live rules are replayed; for
// a sample of the trades they took, the agent sees what the desk's tools
// showed at entry (anonymised: no coin name, no date, prices rescaled so the
// model cannot recall the outcome) and decides TAKE, HALF or SKIP. Its
// choices are scored on what each trade actually returned, against the
// rules (take every trade) and against random choices at the same rates.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"cryptofirm/internal/llm"
	"cryptofirm/internal/strategy"
)

type pocTrade struct {
	ID       int            `json:"id"`
	Coin     string         `json:"coin"`
	Side     int            `json:"side"`
	Entry    string         `json:"entry"`
	Exit     string         `json:"exit"`
	PnLPct   float64        `json:"pnl_pct"`
	R        float64        `json:"r"` // P&L in units of the risk taken at entry
	Reason   string         `json:"exit_reason"`
	Brief    map[string]any `json:"brief"`
	Decision string         `json:"decision,omitempty"`
	Why      string         `json:"why,omitempty"`
	Conf     int            `json:"confidence,omitempty"`
	Err      string         `json:"error,omitempty"`
}

func pctf(a, b float64) float64 { return math.Round((a/b-1)*1000) / 10 }

// path is the series' daily closes over the last n days, rescaled to 100 now.
func path(se *strategy.Series, t, n int) []float64 {
	var out []float64
	for k := n - 1; k >= 0; k-- {
		i := t - 24*k
		if i < 0 || se.Close[i] <= 0 {
			continue
		}
		out = append(out, math.Round(se.Close[i]/se.Close[t]*1000)/10)
	}
	return out
}

func daysAligned(se *strategy.Series, t int, up bool) int {
	n := 0
	for k := 0; k < 60; k++ {
		i := t - 24*k
		if i < 0 || (up && se.Fast[i] <= se.Slow[i]) || (!up && se.Fast[i] >= se.Slow[i]) {
			break
		}
		n++
	}
	return n
}

// pocBrief is what the desk's calculators show at bar t, anonymised.
func pocBrief(ser map[string]*strategy.Series, coin string, t, side int, score float64, p strategy.Params) map[string]any {
	se, btc := ser[coin], ser["BTC"]
	px := se.Close[t]
	stop := strategy.InitialStop(se, t, p)
	if side < 0 {
		stop = strategy.ShortInitialStop(se, t, p)
	}
	stopPct := math.Abs(px-stop) / px * 100
	weight := math.Min(p.RiskPct/stopPct*100, p.MaxWeight*100)
	vol30 := 0.0
	for k := 1; k <= 30; k++ {
		if i := t - 24*k; i >= 0 {
			vol30 += se.QV24[i] / 30
		}
	}
	regime := "neutral"
	if strategy.RiskOn(btc, t) {
		regime = "risk-on (uptrend)"
	} else if strategy.RiskOff(btc, t) {
		regime = "risk-off (downtrend)"
	}
	dir := map[int]string{1: "LONG (buy, profit if it rises)", -1: "SHORT (perpetual short, profit if it falls)"}[side]
	return map[string]any{
		"rule_signal": dir,
		"market_leader_btc": map[string]any{
			"regime":                  regime,
			"vs_10d_avg_pct":          pctf(btc.Close[t], btc.Fast[t]),
			"vs_30d_avg_pct":          pctf(btc.Close[t], btc.Slow[t]),
			"return_7d_pct":           pctf(btc.Close[t], btc.Close[max(0, t-168)]),
			"return_14d_pct":          pctf(btc.Close[t], btc.Close[max(0, t-336)]),
			"daily_closes_30d_now100": path(btc, t, 30),
		},
		"coin": map[string]any{
			"vs_10d_avg_pct":             pctf(px, se.Fast[t]),
			"vs_30d_avg_pct":             pctf(px, se.Slow[t]),
			"return_24h_pct":             pctf(px, se.Close[max(0, t-24)]),
			"return_7d_pct":              pctf(px, se.Close[max(0, t-168)]),
			"return_14d_pct":             math.Round(se.Ret14[t]*10) / 10,
			"trend_strength_sigma":       math.Round(score*100) / 100,
			"daily_volatility_pct":       math.Round(se.VolD[t]*1000) / 10,
			"avg_daily_range_pct":        math.Round(se.ATRD[t]/px*1000) / 10,
			"days_10d_avg_on_trend_side": daysAligned(se, t, side > 0),
			"volume_24h_vs_30d_avg":      math.Round(se.QV24[t]/math.Max(vol30, 1)*100) / 100,
			"daily_closes_30d_now100":    path(se, t, 30),
			"hourly_closes_last_48h_4h":  hourly(se, t),
		},
		"rule_plan": map[string]any{
			"initial_stop_pct_away":   math.Round(stopPct*10) / 10,
			"stop_type":               "trailing: 4× the average daily range from the best close since entry; also exits when the price crosses back over its 30-day average",
			"profit_target":           "none (rides the trend)",
			"size_pct_of_equity":      math.Round(weight*10) / 10,
			"loss_at_stop_pct_equity": p.RiskPct,
		},
		"rule_track_record": "Over a 14-month test across 41 coins, rising and falling markets: about 30% of trades win; the average winner is about 4× the average loser; most of the profit comes from a few long trends, and most trades are small losses.",
	}
}

func hourly(se *strategy.Series, t int) []float64 {
	var out []float64
	for k := 12; k >= 0; k-- {
		if i := t - 4*k; i >= 0 && se.Close[i] > 0 {
			out = append(out, math.Round(se.Close[i]/se.Close[t]*1000)/10)
		}
	}
	return out
}

const pocSystem = `You are the portfolio manager of a crypto fund. A rules-based trend-following system has signalled a trade. Its calculators' readings are below. Decide what the fund does:
- TAKE: take the trade at the rule's full size.
- HALF: take it at half size.
- SKIP: do not take it.
Judge only from the readings. Coin names and dates are hidden and prices are rescaled so 100 = now. Answer with your decision, a one-sentence reason and your confidence (0-100).`

func pocSchema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "required": []string{"decision", "reason", "confidence"},
		"properties": map[string]any{
			"decision":   map[string]any{"type": "string", "enum": []string{"TAKE", "HALF", "SKIP"}},
			"reason":     map[string]any{"type": "string"},
			"confidence": map[string]any{"type": "integer", "minimum": 0, "maximum": 100},
		}}
}

func runOverridePOC(d *dataset, f map[string]*feats, ser map[string]*strategy.Series, p strategy.Params, t0, tEnd, n int, model, effort, out string, conc int) {
	s := newSim(d, f, 100000, t0)
	st := desk("DESK long+short (live rules)", ser, p, true)
	for t := t0; t < tEnd; t++ {
		s.stepStops(t)
		s.trail(t)
		st.step(s, t)
		s.mark(t)
	}
	var all []*pocTrade
	for _, x := range s.trades {
		se := ser[x.coin]
		px := se.Close[x.entryT]
		stop := strategy.InitialStop(se, x.entryT, p)
		var score float64
		if x.side > 0 {
			_, score, _ = strategy.Entry(se, x.entryT, p)
		} else {
			stop = strategy.ShortInitialStop(se, x.entryT, p)
			_, score, _ = strategy.ShortEntry(se, x.entryT, p)
		}
		stopFrac := math.Abs(px-stop) / px
		if stopFrac <= 0 {
			continue
		}
		all = append(all, &pocTrade{Coin: x.coin, Side: x.side, Entry: d.times[x.entryT].Format("2006-01-02 15h"), Exit: d.times[x.exitT].Format("2006-01-02 15h"),
			PnLPct: math.Round(x.pnlPc*100) / 100, R: math.Round(x.pnlPc/100/stopFrac*100) / 100, Reason: x.reason,
			Brief: pocBrief(ser, x.coin, x.entryT, x.side, score, p)})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Entry < all[j].Entry })
	// An even sample across the whole period.
	var sample []*pocTrade
	if n >= len(all) {
		sample = all
	} else {
		for i := 0; i < n; i++ {
			sample = append(sample, all[i*len(all)/n])
		}
	}
	for i, x := range sample {
		x.ID = i + 1
	}
	fmt.Printf("rules took %d trades; sampling %d; model %s effort %s\n", len(all), len(sample), model, effort)

	run := &llm.ClaudeCLI{Bin: os.Getenv("CLAUDE_BIN"), WorkDir: os.TempDir() + "/poc-sandbox", Timeout: 6 * time.Minute}
	if run.Bin == "" {
		run.Bin = "claude"
	}
	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup
	var mu sync.Mutex
	done := 0
	for _, x := range sample {
		wg.Add(1)
		go func(x *pocTrade) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			b, _ := json.MarshalIndent(x.Brief, "", "  ")
			var res *llm.Result
			var err error
			for attempt := 0; attempt < 3; attempt++ {
				res, err = run.Run(context.Background(), llm.Request{AgentID: "pm", Model: model, Effort: effort, System: pocSystem,
					Prompt: "Calculator readings:\n```json\n" + string(b) + "\n```", Schema: pocSchema()})
				if err == nil {
					break
				}
			}
			var o struct {
				Decision   string `json:"decision"`
				Reason     string `json:"reason"`
				Confidence int    `json:"confidence"`
			}
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				err = json.Unmarshal(res.Output, &o)
			}
			if err != nil {
				x.Err = err.Error()
			} else {
				x.Decision, x.Why, x.Conf = o.Decision, o.Reason, o.Confidence
			}
			done++
			if done%10 == 0 {
				fmt.Printf("  %d/%d decided\n", done, len(sample))
			}
		}(x)
	}
	wg.Wait()
	if out != "" {
		fh, _ := os.Create(out)
		enc := json.NewEncoder(fh)
		for _, x := range sample {
			enc.Encode(x)
		}
		fh.Close()
	}
	pocReport(sample)
}

func pocWeight(dec string) float64 {
	switch dec {
	case "TAKE":
		return 1
	case "HALF":
		return 0.5
	}
	return 0
}

func pocReport(sample []*pocTrade) {
	var xs []*pocTrade
	for _, x := range sample {
		if x.Decision != "" {
			xs = append(xs, x)
		}
	}
	if len(xs) == 0 {
		fmt.Println("no decisions")
		return
	}
	n := len(xs)
	ruleR, aiR := 0.0, 0.0
	group := map[string][]float64{}
	var ws []float64
	for _, x := range xs {
		w := pocWeight(x.Decision)
		ruleR += x.R
		aiR += w * x.R
		group[x.Decision] = append(group[x.Decision], x.R)
		ws = append(ws, w)
	}
	fmt.Printf("\n%d trades decided (%d errors)\n", n, len(sample)-n)
	for _, k := range []string{"TAKE", "HALF", "SKIP"} {
		g := group[k]
		if len(g) == 0 {
			fmt.Printf("  %-4s   0\n", k)
			continue
		}
		sum, win := 0.0, 0
		for _, r := range g {
			sum += r
			if r > 0 {
				win++
			}
		}
		fmt.Printf("  %-4s %3d  mean %+.2fR  total %+.1fR  win %2.0f%%\n", k, len(g), sum/float64(len(g)), sum, float64(win)/float64(len(g))*100)
	}
	// Random choices at the same rates: how often do they do as well as the agent?
	rng := rand.New(rand.NewSource(1))
	better := 0
	const sims = 20000
	for i := 0; i < sims; i++ {
		perm := rng.Perm(n)
		s := 0.0
		for j, x := range xs {
			s += ws[perm[j]] * x.R
		}
		if s >= aiR {
			better++
		}
	}
	capital := 0.0
	for _, w := range ws {
		capital += w
	}
	fmt.Printf("\nrules (take all):      total %+.1fR over %d trades (%+.3fR per trade)\n", ruleR, n, ruleR/float64(n))
	fmt.Printf("agent (weighted):      total %+.1fR using %.0f%% of the rules' risk (%+.3fR per unit of risk)\n", aiR, capital/float64(n)*100, aiR/math.Max(capital, 1e-9))
	fmt.Printf("random at same rates:  beat or matched the agent in %.1f%% of %d draws\n", float64(better)/sims*100, sims)
	sort.Slice(xs, func(i, j int) bool { return xs[i].R > xs[j].R })
	var top []string
	for _, x := range xs[:min(10, n)] {
		top = append(top, fmt.Sprintf("%+.1fR:%s", x.R, x.Decision))
	}
	fmt.Printf("10 best trades:        %s\n", strings.Join(top, " "))
	for _, side := range []int{1, -1} {
		r, a, c := 0.0, 0.0, 0
		for _, x := range xs {
			if x.Side == side {
				r += x.R
				a += pocWeight(x.Decision) * x.R
				c++
			}
		}
		fmt.Printf("%-6s %3d trades: rules %+.1fR, agent %+.1fR\n", map[int]string{1: "longs", -1: "shorts"}[side], c, r, a)
	}
}

// replayOverridePOC re-runs the whole desk with the agent's decisions from a
// -poc-out file: skipped entries are not taken and halves are half size, so
// freed slots, compounding and drawdown are counted. An entry the agent was
// not asked about (one that only exists because a slot was freed) follows
// the rule.
func replayOverridePOC(d *dataset, f map[string]*feats, ser map[string]*strategy.Series, p strategy.Params, t0, tEnd int, file string, wins []window) {
	fh, err := os.Open(file)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer fh.Close()
	dec := map[string]float64{}
	asked, unasked := 0, 0
	jd := json.NewDecoder(fh)
	for {
		var x pocTrade
		if jd.Decode(&x) != nil {
			break
		}
		if x.Decision != "" {
			dec[fmt.Sprintf("%s|%s|%d", x.Coin, x.Entry, x.Side)] = pocWeight(x.Decision)
		}
	}
	filter := func(coin string, t, side int) float64 {
		if w, ok := dec[fmt.Sprintf("%s|%s|%d", coin, d.times[t].Format("2006-01-02 15h"), side)]; ok {
			asked++
			return w
		}
		unasked++
		return 1
	}
	for _, st := range []strat{desk("rules alone (live desk)", ser, p, true), deskFiltered("rules + AI take/half/skip", ser, p, true, filter)} {
		s := newSim(d, f, 100000, t0)
		for t := t0; t < tEnd; t++ {
			s.stepStops(t)
			s.trail(t)
			st.step(s, t)
			s.mark(t)
		}
		for _, w := range wins {
			a, b := t0, tEnd
			if !w.from.IsZero() {
				a = max(t0, int(w.from.Sub(d.times[0])/time.Hour))
				b = min(tEnd, int(w.to.Sub(d.times[0])/time.Hour)+1)
			}
			var tr []tradeRec
			for _, x := range s.trades {
				if x.exitT >= a && x.exitT < b {
					tr = append(tr, x)
				}
			}
			x := summarize(st.name, s.equity[a-t0:b-t0], s.expo[a-t0:min(b-t0, len(s.expo))], tr)
			fmt.Printf("%-28s %-10s return %+6.1f%%  maxDD %5.1f%%  Sharpe %5.2f  trades %3d  win %3.0f%%\n", st.name, w.name, x.Ret, x.MaxDD, x.Sharp, x.Trades, x.WinRate)
		}
	}
	fmt.Printf("entries decided by the agent: %d; entries it was not asked about (followed the rule): %d\n", asked, unasked)
}
