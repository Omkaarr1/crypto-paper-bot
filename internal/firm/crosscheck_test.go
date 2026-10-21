package firm

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"cryptofirm/internal/market"
	"cryptofirm/internal/model"
	"cryptofirm/internal/store"
)

// TestQuantCrossCheck computes the quant desk's measures for a fixture of
// real candles so an independent implementation can be compared with them.
// It runs only when QUANT_FIXTURE and QUANT_OUT are set.
func TestQuantCrossCheck(t *testing.T) {
	in, out := os.Getenv("QUANT_FIXTURE"), os.Getenv("QUANT_OUT")
	if in == "" || out == "" {
		t.Skip("set QUANT_FIXTURE and QUANT_OUT to cross-check the quant desk")
	}
	var fx struct {
		Candles  map[string][][6]float64 `json:"candles"` // open time ms, open, high, low, close, quote volume
		QuoteVol map[string]float64      `json:"quote_vol_24h"`
	}
	b, err := os.ReadFile(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &fx); err != nil {
		t.Fatal(err)
	}
	conv := func(rows [][6]float64) []market.Candle {
		var cs []market.Candle
		for _, r := range rows {
			cs = append(cs, market.Candle{OpenTime: time.UnixMilli(int64(r[0])), Open: r[1], High: r[2], Low: r[3], Close: r[4], QuoteVolume: r[5]})
		}
		return cs
	}
	btc := conv(fx.Candles["BTC"])
	res := map[string]*model.QuantMetrics{}
	for coin, rows := range fx.Candles {
		res[coin] = quantMetrics(conv(rows), btc, fx.QuoteVol[coin])
	}
	b, _ = json.MarshalIndent(res, "", " ")
	if err := os.WriteFile(out, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestRiskDeskAgainstPreviousRuns replays the deterministic market-risk desk
// on the proposals of earlier cycles (from a copy of the firm's database) and
// writes its ratings beside the AI risk analysts' ratings of the same
// proposals. It runs only when XCHECK_DB_DIR and XCHECK_OUT are set.
func TestRiskDeskAgainstPreviousRuns(t *testing.T) {
	dir, out := os.Getenv("XCHECK_DB_DIR"), os.Getenv("XCHECK_OUT")
	if dir == "" || out == "" {
		t.Skip("set XCHECK_DB_DIR and XCHECK_OUT")
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	f := newTestFirm(t)
	f.store = st
	f.cfg.MaxStressLossPct, f.cfg.MaxPortfolioVaRPct = 15, 8
	type row struct {
		Cycle    int64   `json:"cycle"`
		Proposal int64   `json:"proposal"`
		Action   string  `json:"action"`
		Coin     string  `json:"coin"`
		Status   string  `json:"status"`
		DetLevel string  `json:"deterministic_level"`
		DetRec   string  `json:"deterministic_recommendation"`
		AILevel  string  `json:"ai_level"`
		AIRec    string  `json:"ai_recommendation"`
		AISize   float64 `json:"ai_size"`
		Size     float64 `json:"size"`
	}
	var rows []row
	for cyc := int64(1); cyc <= 30; cyc++ {
		ps, _ := st.ListProposals(cyc, "", 0)
		if len(ps) == 0 {
			continue
		}
		ai := map[int64]riskAssess{}
		calls, _ := st.ListLLMCalls(store.LLMFilter{AgentID: "market_risk", CycleID: cyc, Limit: 200})
		for _, c := range calls {
			if c.CycleID != cyc {
				continue
			}
			var o riskOut
			if json.Unmarshal(c.Output, &o) == nil {
				for _, a := range o.Assessments {
					ai[a.ProposalID] = a
				}
			}
		}
		r := &cycleRun{f: f, c: &model.Cycle{ID: cyc}}
		for i := range ps {
			p := &ps[i]
			a, ok := ai[p.ID]
			if !ok || p.Risk == nil {
				continue
			}
			d := r.marketRiskView(p)
			rows = append(rows, row{cyc, p.ID, p.Action, p.Coin, p.Status, d.RiskLevel, d.Recommendation, a.RiskLevel, a.Recommendation, a.SuggestedSize, p.CurrentINR})
		}
	}
	b, _ := json.MarshalIndent(rows, "", " ")
	os.WriteFile(out, b, 0o644)
}

// TestMathDeskAgainstPreviousRun replays the deterministic math analysts on
// an earlier cycle's ideas (its stored sheets and forecasts, and candles up
// to that moment) beside the AI math analysts' views of the same ideas.
// It runs only when XCHECK_DB_DIR, XCHECK_CYCLE, XCHECK_CANDLES and
// XCHECK_OUT are set.
func TestMathDeskAgainstPreviousRun(t *testing.T) {
	dir, cycS, candles, out := os.Getenv("XCHECK_DB_DIR"), os.Getenv("XCHECK_CYCLE"), os.Getenv("XCHECK_CANDLES"), os.Getenv("XCHECK_OUT")
	if dir == "" || cycS == "" || candles == "" || out == "" {
		t.Skip("set XCHECK_DB_DIR, XCHECK_CYCLE, XCHECK_CANDLES and XCHECK_OUT")
	}
	var cyc int64
	fmt.Sscan(cycS, &cyc)
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	f := newTestFirm(t)
	f.store = st
	c, err := st.GetCycle(cyc)
	if err != nil {
		t.Fatal(err)
	}
	var stage struct {
		Sheets map[string]*model.MathSheet `json:"sheets"`
		Views  map[string][]mathView       `json:"math_analyst_views"`
	}
	for _, s := range c.Stages {
		if s.Key == "math" {
			json.Unmarshal(s.Output, &stage)
		}
	}
	var fx struct {
		Candles map[string][][6]float64 `json:"candles"`
	}
	b, _ := os.ReadFile(candles)
	json.Unmarshal(b, &fx)
	r := &cycleRun{f: f, c: c, sheets: stage.Sheets, hist: map[string][]market.Candle{}, forecasts: map[string]*model.Forecast{},
		snap: &market.Snapshot{USDTINR: 94, Coins: map[string]*market.CoinData{}}}
	for coin, rows := range fx.Candles {
		var cs []market.Candle
		qv := 0.0
		for i, row := range rows {
			cs = append(cs, market.Candle{OpenTime: time.UnixMilli(int64(row[0])), Open: row[1], High: row[2], Low: row[3], Close: row[4], QuoteVolume: row[5]})
			if i >= len(rows)-24 {
				qv += row[5]
			}
		}
		r.hist[coin] = cs
		r.snap.Coins[coin] = &market.CoinData{Coin: coin, Candles: cs, QuoteVol24h: qv, PriceUSDT: cs[len(cs)-1].Close}
	}
	fcs, _ := st.ListForecasts(cyc, 0)
	for i := range fcs {
		r.forecasts[fcs[i].Coin] = &fcs[i]
	}
	var coins []string
	for coin := range stage.Sheets {
		coins = append(coins, coin)
	}
	r.measureSheets()
	det := r.quantViews(coins)
	res := map[string]map[string][2]string{} // coin → specialty → [AI, deterministic]
	for coin, views := range stage.Views {
		res[coin] = map[string][2]string{}
		for _, v := range views {
			for _, id := range f.org.RoleIDs("math_analyst") {
				a := f.org.Get(id)
				if len(v.Notes) > 0 && v.Notes[0] == "by "+a.Name {
					pair := [2]string{v.MechanicalView, ""}
					for _, d := range det[id].Views {
						if d.Coin == coin {
							pair[1] = d.MechanicalView + " | " + d.Notes[0]
						}
					}
					res[coin][a.Specialty] = pair
				}
			}
		}
	}
	b, _ = json.MarshalIndent(res, "", " ")
	os.WriteFile(out, b, 0o644)
}
