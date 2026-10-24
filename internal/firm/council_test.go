package firm

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"cryptofirm/internal/llm"
	"cryptofirm/internal/market"
	"cryptofirm/internal/model"
	"cryptofirm/internal/strategy"
)

// Headlines count as evidence for a coin by ticker or project name, case-
// sensitively; a ticker inside another word does not.
func TestCoinPattern(t *testing.T) {
	for _, c := range []struct {
		coin, text string
		want       bool
	}{
		{"BTC", "Spot Bitcoin ETFs see record inflows", true},
		{"BTC", "$BTC slips under 80k", true},
		{"BTC", "WBTC bridge paused", false},
		{"INJ", "Injective exploited for $5M", true},
		{"COMP", "Compound governance passes proposal", true},
		{"COMP", "interest will compound over time", false},
		{"ALT", "ALT token unlock next week", true},
		{"ALT", "the alt season debate", false},
		{"FET", "Artificial Superintelligence Alliance merges treasury", true},
	} {
		if got := coinPattern(c.coin).MatchString(c.text); got != c.want {
			t.Errorf("%s in %q: got %v, want %v", c.coin, c.text, got, c.want)
		}
	}
}

// A block stands only with a category allowed for the side and a cited
// evidence item about that coin; anything else lets the rules trade.
func TestJudge(t *testing.T) {
	ev := []evidence{{ID: "E3", Coin: "INJ", Kind: "headline", Text: "CoinDesk: Injective exploited for $5M"}}
	long := checkItem{Coin: "INJ", Kind: "entry", Side: "long"}
	short := checkItem{Coin: "INJ", Kind: "entry", Side: "short"}
	pos := checkItem{Coin: "INJ", Kind: "position", Side: "short"}
	cases := []struct {
		name   string
		it     checkItem
		d      *eventDecision
		want   string
		voided bool
	}{
		{"cited exploit blocks a long", long, &eventDecision{Decision: "veto", Category: "exploit_or_hack", Evidence: []string{"e3"}}, "veto", false},
		{"an exploit may not block a short", short, &eventDecision{Decision: "veto", Category: "exploit_or_hack", Evidence: []string{"E3"}}, "allow", true},
		{"no cited evidence", long, &eventDecision{Decision: "veto", Category: "exploit_or_hack", Evidence: []string{"E9"}}, "allow", true},
		{"unknown category", long, &eventDecision{Decision: "veto", Category: "bad_vibes", Evidence: []string{"E3"}}, "allow", true},
		{"a delisting closes a short", pos, &eventDecision{Decision: "exit", Category: "delisting", Evidence: []string{"E3"}}, "exit", false},
		{"veto is not a ruling on a position", pos, &eventDecision{Decision: "veto", Category: "delisting", Evidence: []string{"E3"}}, "hold", false},
		{"allow", long, &eventDecision{Decision: "allow", Category: "none"}, "allow", false},
		{"no answer", long, nil, "allow", false},
	}
	for _, c := range cases {
		res := judge(c.it, c.d, ev)
		if res.Decision != c.want || (res.Voided != "") != c.voided {
			t.Errorf("%s: got %s (voided %q)", c.name, res.Decision, res.Voided)
		}
		if res.blocks() && (len(res.Evidence) != 1 || !strings.Contains(res.Evidence[0], "exploited")) {
			t.Errorf("%s: a block carries the cited evidence: %v", c.name, res.Evidence)
		}
	}
}

// Binance itself rules out an entry in a coin it delists or does not trade.
func TestAutoBlock(t *testing.T) {
	ev := []evidence{{ID: "E1", Kind: "headline", Text: "x"}, {ID: "E2", Kind: "pair_status", Text: "Binance exchangeInfo: ZRO status BREAK"}}
	res, ok := autoBlock(checkItem{Coin: "ZRO", Kind: "entry", Side: "short"}, ev)
	if !ok || res.Decision != "veto" || res.Category != catHalt || res.By != "rule" {
		t.Errorf("a halted pair blocks the entry: %+v", res)
	}
	if _, ok := autoBlock(checkItem{Coin: "ZRO", Kind: "position", Side: "short"}, ev); ok {
		t.Errorf("open positions go to the officer, not the automatic block")
	}
	if _, ok := autoBlock(checkItem{Coin: "ZRO", Kind: "entry", Side: "short"}, ev[:1]); ok {
		t.Errorf("a headline alone never blocks automatically")
	}
}

type stubRunner struct{ out any }

func (s stubRunner) Run(ctx context.Context, r llm.Request) (*llm.Result, error) {
	b, _ := json.Marshal(s.out)
	return &llm.Result{Raw: string(b), Output: b, Model: r.Model}, nil
}

// The whole check with a stubbed officer: evidence is numbered per coin, a
// cited exploit blocks the long, a block citing another coin's evidence is
// voided, and a coin with no news needs no AI call.
func TestEventCheck(t *testing.T) {
	f := newTestFirm(t)
	f.cfg.NewsVeto = true
	f.runner = stubRunner{map[string]any{
		"decisions": []map[string]any{
			{"coin": "INJ", "kind": "entry", "decision": "veto", "category": "exploit_or_hack", "evidence_ids": []string{"E1"}, "reason": "Injective's bridge was exploited"},
			{"coin": "TIA", "kind": "entry", "decision": "veto", "category": "exploit_or_hack", "evidence_ids": []string{"E1"}, "reason": "contagion"},
		},
		"summary":              "One exploit.",
		"memo_to_manager":      map[string]string{"subject": "Event check", "body": "Blocked the INJ long on the reported exploit."},
		"notes_for_colleagues": []any{},
	}}
	c := &model.Cycle{StartedAt: time.Now(), Status: "running"}
	f.store.CreateCycle(c)
	r := &cycleRun{f: f, ctx: context.Background(), c: c, snap: &market.Snapshot{Coins: map[string]*market.CoinData{}}}
	r.setNewsRaw(&newsRaw{heads: []market.Headline{
		{Source: "CoinDesk", Title: "Injective bridge exploited, $5M drained", Published: time.Now()},
		{Source: "The Block", Title: "Celestia rallies 12% on new staking product", Published: time.Now()},
	}, status: map[string]string{"INJ": "TRADING", "TIA": "TRADING", "OP": "TRADING"}})
	items := []checkItem{{Coin: "INJ", Kind: "entry", Side: "long"}, {Coin: "TIA", Kind: "entry", Side: "long"}, {Coin: "OP", Kind: "entry", Side: "long"}}
	res, view := r.eventCheck(items)
	if got := res["INJ|entry"]; got.Decision != "veto" || got.Category != catExploit || got.By != "event_risk_officer" {
		t.Errorf("INJ: %+v", got)
	}
	if got := res["TIA|entry"]; got.Decision != "allow" || got.Voided == "" {
		t.Errorf("TIA's block cites INJ's evidence and must be void: %+v", got)
	}
	if got := res["OP|entry"]; got.Decision != "allow" || got.By != "rule" {
		t.Errorf("OP has no news: %+v", got)
	}
	if !view.AICalled || view.Evidence != 2 || !strings.Contains(view.Summary, "1 block") {
		t.Errorf("view: %+v", view)
	}
	f.cfg.NewsVeto = false
	if res, _ := r.eventCheck(items); len(res) != 0 {
		t.Errorf("with NEWS_VETO off nothing is ruled: %v", res)
	}
}

// A vetoed long is followed with the live rules: its stop only rises, it
// closes at the stop or on a broken trend, and its result is charged costs.
func TestShadowLong(t *testing.T) {
	p := strategy.Defaults()
	cs := append(trend(1200, 0.0015, 0.004, 7), trend(400, -0.004, 0.004, 8)...)
	for i := 1200; i < len(cs); i++ { // continue the price path and the clock
		k := cs[1199].Close / cs[1200].Open
		cs[i].Open, cs[i].High, cs[i].Low, cs[i].Close = cs[i].Open*k, cs[i].High*k, cs[i].Low*k, cs[i].Close*k
		cs[i].OpenTime = cs[1199].OpenTime.Add(time.Duration(i-1199) * time.Hour)
	}
	k0 := 1000
	ser0 := strategy.Compute(cs[:k0+1], p)
	entry := cs[k0].Close
	s := &shadowTrade{Kind: "veto", Coin: "SOL", Side: "long", Strategy: "trend", OpenedAt: cs[k0].OpenTime.Add(time.Hour),
		EntryUSDT: entry, StopUSDT: strategy.InitialStop(ser0, k0, p), BestUSDT: entry, SizeINR: 10000, CostPct: 0.3}
	b := &shadowBook{}
	b.add(s)
	prev := s.StopUSDT
	var settled []*shadowTrade
	for i := k0 + 2; i <= len(cs) && len(settled) == 0; i++ {
		ser := map[string]*strategy.Series{"SOL": strategy.Compute(cs[:i], p)}
		settled = b.update(ser, map[string][]market.Candle{"SOL": cs[:i]}, p, nil, 0, cs[i-1].OpenTime.Add(time.Hour))
		if len(settled) == 0 && s.StopUSDT < prev-1e-9 {
			t.Fatalf("a long shadow's stop fell: %.6g → %.6g", prev, s.StopUSDT)
		}
		prev = s.StopUSDT
	}
	if len(settled) != 1 || s.ClosedAt == nil || len(b.Open) != 0 || len(b.Closed) != 1 {
		t.Fatalf("the shadow must settle in the downtrend: open %d closed %d", len(b.Open), len(b.Closed))
	}
	want := 10000 * (s.ExitUSDT/entry - 1 - 0.003)
	if math.Abs(s.PnLINR-want) > 0.01 {
		t.Errorf("P&L %.2f, want %.2f (exit %.6g, %s)", s.PnLINR, want, s.ExitUSDT, s.ExitWhy)
	}
	sc := b.score(true)
	if sc.Closed != 1 || sc.Vetoes != 1 || math.Abs(sc.SavedINR+s.PnLINR) > 0.01 {
		t.Errorf("scorecard: saved must be minus what the rules made: %+v vs %.2f", sc, s.PnLINR)
	}
}

// A bar that gaps through a short's stop fills at the open, as the live
// desk's stop would.
func TestShadowShortGap(t *testing.T) {
	p := strategy.Defaults()
	cs := trend(900, -0.001, 0.003, 3)
	ser := strategy.Compute(cs, p)
	k0 := 880
	entry := cs[k0].Close
	stop := strategy.ShortInitialStop(ser, k0, p)
	gap := cs[k0+1]
	gap.Open, gap.High, gap.Low, gap.Close = stop*1.05, stop*1.08, stop*1.03, stop*1.06
	cs[k0+1] = gap
	ser = strategy.Compute(cs[:k0+2], p)
	b := &shadowBook{}
	b.add(&shadowTrade{Kind: "veto", Coin: "ADA", Side: "short", Strategy: "trend", OpenedAt: cs[k0].OpenTime.Add(time.Hour),
		EntryUSDT: entry, StopUSDT: stop, BestUSDT: entry, SizeINR: 5000})
	got := b.update(map[string]*strategy.Series{"ADA": ser}, map[string][]market.Candle{"ADA": cs[:k0+2]}, p, nil, 0, time.Now())
	if len(got) != 1 || math.Abs(got[0].ExitUSDT-gap.Open) > 1e-9 || got[0].PnLINR >= 0 {
		t.Fatalf("gap through a short's stop fills at the open with a loss: %+v", got)
	}
}

// A BTC regime shadow closes when the daily regime stops wanting its side.
func TestShadowRegime(t *testing.T) {
	b := &shadowBook{}
	b.add(&shadowTrade{Kind: "veto", Coin: "BTC", Side: "short", Strategy: "btc_regime", OpenedAt: time.Now(), EntryUSDT: 80000, SizeINR: 20000})
	short, cash := -1, 0
	if got := b.update(nil, nil, strategy.Defaults(), &short, 78000, time.Now()); len(got) != 0 || b.Open[0].PnLINR <= 0 {
		t.Fatalf("still short: stays open, marked in profit: %+v", b.Open[0])
	}
	if got := b.update(nil, nil, strategy.Defaults(), nil, 76000, time.Now()); len(got) != 0 {
		t.Fatalf("an unknown regime keeps the shadow open")
	}
	got := b.update(nil, nil, strategy.Defaults(), &cash, 76000, time.Now())
	if len(got) != 1 || math.Abs(got[0].PnLINR-1000) > 0.01 {
		t.Fatalf("closes at 76000 for +₹1000: %+v", got)
	}
	if sc := b.score(true); sc.SavedINR != -1000 || !strings.Contains(sc.Verdict, "cost ₹1000") {
		t.Errorf("blocking a winning short cost ₹1000: %+v", sc)
	}
}
