package firm

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"cryptofirm/internal/market"
	"cryptofirm/internal/model"
	"cryptofirm/internal/strategy"
)

// ---------- one council: the event check on the rules book ----------
//
// The trend rules decide the rules book's trades (docs/one-council.md): a
// proof of concept showed AI take/half/skip decisions on top of the rules
// earned +27% where the rules alone earned +47%. The council keeps one job
// there, the one the rules cannot do: the Event Risk Officer may block a new
// rules trade, or close an open rules position early, only for a hard,
// checkable event it cites from numbered evidence. The code voids anything
// else. Every block is followed with the rules as a shadow trade and scored.

const (
	catDelisting  = "delisting"
	catExploit    = "exploit_or_hack"
	catRegulatory = "regulatory_action"
	catHalt       = "trading_halt"
	catUnlock     = "token_unlock"
)

// vetoCategories are the events that may block or close a rules position,
// by side. A hack or a regulatory blow helps a short, so only events that
// stop the coin trading count against one.
var vetoCategories = map[string][]string{
	"long":  {catDelisting, catExploit, catRegulatory, catHalt, catUnlock},
	"short": {catDelisting, catHalt},
}

func categoryAllowed(side, cat string) bool { return slices.Contains(vetoCategories[side], cat) }

// coinNames are the project names the crypto press uses for the universe's
// coins, so a headline that never prints the ticker still counts as evidence.
var coinNames = map[string][]string{
	"BTC": {"Bitcoin"}, "ETH": {"Ethereum", "Ether"}, "SOL": {"Solana"}, "NEAR": {"NEAR Protocol"}, "XRP": {"Ripple"},
	"WLD": {"Worldcoin", "World Network"}, "BNB": {"BNB Chain"}, "PEPE": {"Pepe"}, "SUI": {"Sui"}, "UNI": {"Uniswap"},
	"ARB": {"Arbitrum"}, "DOGE": {"Dogecoin"}, "TRX": {"Tron", "TRON"}, "AVAX": {"Avalanche"}, "LTC": {"Litecoin"},
	"AAVE": {"Aave"}, "LINK": {"Chainlink"}, "INJ": {"Injective"}, "TIA": {"Celestia"}, "ADA": {"Cardano"},
	"HBAR": {"Hedera"}, "FET": {"Fetch.ai", "Artificial Superintelligence Alliance"}, "OP": {"Optimism"}, "FIL": {"Filecoin"},
	"DOT": {"Polkadot"}, "GTC": {"Gitcoin"}, "STRK": {"Starknet"}, "ERA": {"Caldera"}, "ALT": {"AltLayer"}, "PHA": {"Phala"},
	"ZRO": {"LayerZero"}, "COMP": {"Compound"}, "PUMP": {"Pump.fun"}, "BMT": {"Bubblemaps"}, "ENA": {"Ethena"},
	"ZEC": {"Zcash"}, "QNT": {"Quant Network"}, "ONDO": {"Ondo"}, "TAO": {"Bittensor"}, "TRUMP": {"Official Trump"}, "HYPE": {"Hyperliquid"},
}

var coinRe sync.Map // coin → *regexp.Regexp

// coinPattern matches the coin's ticker (as a word, optionally $-prefixed)
// or one of its project names, case-sensitively: tickers that are ordinary
// words are left for the officer to judge by meaning.
func coinPattern(coin string) *regexp.Regexp {
	if re, ok := coinRe.Load(coin); ok {
		return re.(*regexp.Regexp)
	}
	alts := []string{regexp.QuoteMeta(coin)}
	for _, n := range coinNames[coin] {
		alts = append(alts, regexp.QuoteMeta(n))
	}
	re := regexp.MustCompile(`(^|[^A-Za-z0-9])\$?(` + strings.Join(alts, "|") + `)([^A-Za-z0-9]|$)`)
	coinRe.Store(coin, re)
	return re
}

// evidence is one numbered item the Event Risk Officer may cite.
type evidence struct {
	ID   string `json:"id"`
	Coin string `json:"coin"`
	Kind string `json:"kind"` // delisting, pair_status, binance, news_officer, headline
	Text string `json:"text"`
	Age  string `json:"age,omitempty"`
}

// newsRaw is what the News Officer fetched this cycle, kept for the check.
type newsRaw struct {
	heads  []market.Headline
	anns   []market.Announcement
	status map[string]string // coin → Binance spot status of its quote pair
}

// setNewsRaw publishes the News Officer's raw feeds to the event check.
func (r *cycleRun) setNewsRaw(n *newsRaw) {
	r.mu.Lock()
	r.raw = n
	r.mu.Unlock()
	r.doneNewsRaw()
}

// doneNewsRaw releases the event check's wait, with or without feeds.
func (r *cycleRun) doneNewsRaw() {
	r.rawOnce.Do(func() {
		if r.newsRawDone != nil {
			close(r.newsRawDone)
		}
	})
}

func ageOf(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return time.Since(t).Round(time.Minute).String()
}

const maxEvidencePerCoin = 12

// gatherEvidence numbers what the feeds say about each coin: Binance's own
// word first (delistings, pair status, announcements), then the News
// Officer's events, then press headlines, newest first.
func (r *cycleRun) gatherEvidence(coins []string) map[string][]evidence {
	f := r.f
	r.wait(r.newsRawDone, 90*time.Second, "News feeds for the event check")
	r.mu.Lock()
	raw := r.raw
	r.mu.Unlock()
	news := f.latestNews()
	if news != nil && (news.Report == nil || time.Since(news.At) > 6*time.Hour) {
		news = nil
	}
	dels := f.activeDelistings()
	out := map[string][]evidence{}
	seen := map[string]bool{}
	n := 0
	add := func(coin, kind, text, age string) {
		for _, e := range out[coin] {
			if e.Text == text {
				return
			}
		}
		if len(out[coin]) >= maxEvidencePerCoin {
			return
		}
		n++
		out[coin] = append(out[coin], evidence{ID: fmt.Sprintf("E%d", n), Coin: coin, Kind: kind, Text: text, Age: age})
	}
	for _, c := range coins {
		if seen[c] {
			continue
		}
		seen[c] = true
		for _, d := range dels {
			if slices.Contains(d.Coins, c) {
				add(c, "delisting", fmt.Sprintf("Binance: %s (date %s)", d.Title, d.Date), ageOf(d.Announced))
			}
		}
		if raw != nil {
			if s, ok := raw.status[c]; ok && s != "TRADING" {
				add(c, "pair_status", fmt.Sprintf("Binance exchangeInfo: %s%s status %s (not trading)", c, f.cfg.QuoteAsset, s), "now")
			}
		}
		re := coinPattern(c)
		if raw != nil {
			for _, a := range raw.anns {
				if time.Since(a.Released) < 30*24*time.Hour && re.MatchString(a.Title) {
					add(c, "binance", "Binance announcement: "+a.Title, ageOf(a.Released))
				}
			}
		}
		if news != nil {
			for _, e := range news.Report.CoinEvents {
				if e.Coin == c {
					add(c, "news_officer", fmt.Sprintf("News Officer: %s, %s, severity %s (%s): %s", strings.ReplaceAll(e.Event, "_", " "), e.Direction, e.Severity, e.Source, e.Headline), ageOf(news.At))
				}
			}
		}
		if raw != nil {
			for _, h := range raw.heads {
				if re.MatchString(h.Title) || re.MatchString(h.Summary) {
					text := h.Source + ": " + h.Title
					if s := strings.TrimSpace(h.Summary); s != "" {
						text += " — " + truncate(s, 220)
					}
					add(c, "headline", text, ageOf(h.Published))
				}
			}
		}
	}
	return out
}

// checkItem is one rules trade or rules position put to the event check.
type checkItem struct {
	Coin     string  `json:"coin"`
	Kind     string  `json:"kind"` // entry (a new rules trade) or position (an open one)
	Side     string  `json:"side"` // long or short
	Strategy string  `json:"strategy"`
	SizeINR  float64 `json:"size_inr"`
	PnLINR   float64 `json:"unrealized_inr,omitempty"`
	Why      string  `json:"rule_reason,omitempty"`
}

func (it checkItem) key() string { return it.Coin + "|" + it.Kind }

// checkResult is the check's ruling on one item.
type checkResult struct {
	checkItem
	Decision string   `json:"decision"` // allow or veto (entry); hold or exit (position)
	Category string   `json:"category,omitempty"`
	Evidence []string `json:"evidence,omitempty"`
	Reason   string   `json:"reason,omitempty"`
	By       string   `json:"by"`               // rule (automatic) or event_risk_officer
	Voided   string   `json:"voided,omitempty"` // a block the code refused, and why
}

func (c checkResult) blocks() bool { return c.Decision == "veto" || c.Decision == "exit" }

func (c checkResult) line() string {
	who := "Event Risk Officer"
	if c.By == "rule" {
		who = "automatic"
	}
	ev := ""
	if len(c.Evidence) > 0 {
		ev = ": " + truncate(c.Evidence[0], 200)
	}
	return fmt.Sprintf("%s %s (%s, %s)%s", strings.ReplaceAll(c.Category, "_", " "), c.Coin, c.Side, who, ev)
}

func passWord(kind string) string {
	if kind == "entry" {
		return "allow"
	}
	return "hold"
}

// eventCheckView is the latest check, for the dashboard and the agents.
type eventCheckView struct {
	CycleID  int64         `json:"cycle_id"`
	At       time.Time     `json:"at"`
	Enabled  bool          `json:"enabled"`
	Items    int           `json:"items"`
	Evidence int           `json:"evidence_items"`
	AICalled bool          `json:"ai_called"`
	Summary  string        `json:"summary"`
	Results  []checkResult `json:"results"`
	Error    string        `json:"error,omitempty"`
}

// eventDecision is the officer's answer for one item.
type eventDecision struct {
	Coin     string   `json:"coin"`
	Kind     string   `json:"kind"`
	Decision string   `json:"decision"`
	Category string   `json:"category"`
	Evidence []string `json:"evidence_ids"`
	Reason   string   `json:"reason"`
}

// autoBlock blocks an entry Binance itself rules out: a delisting or a pair
// that is not trading. No judgment is needed for those.
func autoBlock(it checkItem, ev []evidence) (checkResult, bool) {
	if it.Kind != "entry" {
		return checkResult{}, false
	}
	for _, e := range ev {
		cat := map[string]string{"delisting": catDelisting, "pair_status": catHalt}[e.Kind]
		if cat != "" {
			return checkResult{checkItem: it, Decision: "veto", Category: cat, Evidence: []string{e.Text}, By: "rule",
				Reason: "Binance itself rules the coin out: " + e.Text}, true
		}
	}
	return checkResult{}, false
}

// judge applies the check's rules to the officer's answer for one item: a
// block stands only with a category allowed for the side and at least one
// cited evidence item about that coin.
func judge(it checkItem, d *eventDecision, ev []evidence) checkResult {
	res := checkResult{checkItem: it, Decision: passWord(it.Kind), By: "event_risk_officer"}
	if d == nil {
		res.Reason = "no answer for this item; the rules trade stands"
		return res
	}
	res.Reason = d.Reason
	want := strings.ToLower(strings.TrimSpace(d.Decision))
	if !((it.Kind == "entry" && want == "veto") || (it.Kind == "position" && want == "exit")) {
		return res
	}
	cat := strings.ToLower(strings.TrimSpace(d.Category))
	if !categoryAllowed(it.Side, cat) {
		res.Voided = fmt.Sprintf("%s of the %s %s voided: %q may not block a %s (allowed: %s)", want, it.Coin, it.Side, cat, it.Side, strings.Join(vetoCategories[it.Side], ", "))
		return res
	}
	byID := map[string]evidence{}
	for _, e := range ev {
		byID[e.ID] = e
	}
	var cited []string
	for _, id := range d.Evidence {
		if e, ok := byID[strings.ToUpper(strings.TrimSpace(id))]; ok {
			cited = append(cited, e.Text)
		}
	}
	if len(cited) == 0 {
		res.Voided = fmt.Sprintf("%s of the %s %s voided: it cites no evidence item about %s", want, it.Coin, it.Side, it.Coin)
		return res
	}
	res.Decision, res.Category, res.Evidence = want, cat, cited
	return res
}

func eventCheckSchema() js {
	cats := append([]string{"none"}, vetoCategories["long"]...)
	return objAll(js{
		"decisions": arr(objAll(js{
			"coin":         str("the item's coin"),
			"kind":         enum("the item's kind", "entry", "position"),
			"decision":     enum("allow or veto for an entry; hold or exit for a position", "allow", "veto", "hold", "exit"),
			"category":     enum("the hard event behind a veto or exit; none otherwise", cats...),
			"evidence_ids": strList("IDs of the evidence items for this coin that report the event (required for a veto or exit; empty otherwise)"),
			"reason":       str("one sentence"),
		}), "one per item"),
		"summary": str("one sentence"),
	})
}

const eventCheckRules = `The rules book's trades are decided by fixed, backtested rules (a test showed AI second-guessing of their entries cost about 40%% of the profit). Your only job is to check them for hard news. For each item answer:
- entry (a new rules trade): "allow" or "veto";
- position (an open rules position): "hold" or "exit".
Block (veto or exit) ONLY when an evidence item listed for that coin clearly reports, about this coin's own project or token, one of these hard events:
- delisting: Binance will delist the coin or remove its %s pair;
- exploit_or_hack: funds stolen or the protocol exploited;
- regulatory_action: a regulator, prosecutor or court acting against this project or its token (charges, a lawsuit, a ban), not general regulation news;
- trading_halt: trading, deposits or withdrawals of the token suspended;
- token_unlock: a large, dated token unlock or emission (several %% of supply) within the next 7 days.
For a SHORT only delisting and trading_halt count: other bad news helps a short.
Never block on price moves, charts, sentiment, opinions, forecasts, ETF or market-wide news, or a headline whose only link to the coin is a word that equals its ticker. When in doubt, allow or hold: the rules' stops limit the loss. Cite the evidence IDs (E1, E2, ...) that report the event: a block without a cited item for that coin is void. Every block is scored against what the rules would have made.`

// eventCheck rules on the items: automatic blocks first, then the Event
// Risk Officer for items whose coin is in the news. A failed check lets the
// rules trade go ahead. With NEWS_VETO off it allows everything.
func (r *cycleRun) eventCheck(items []checkItem) (map[string]checkResult, *eventCheckView) {
	f := r.f
	out := map[string]checkResult{}
	view := &eventCheckView{CycleID: r.c.ID, At: time.Now(), Enabled: f.cfg.NewsVeto, Items: len(items), Results: []checkResult{}}
	if !f.cfg.NewsVeto || len(items) == 0 {
		view.Summary = map[bool]string{true: "nothing to check", false: "event check off (NEWS_VETO=false)"}[f.cfg.NewsVeto]
		return out, view
	}
	var coins []string
	for _, it := range items {
		if !slices.Contains(coins, it.Coin) {
			coins = append(coins, it.Coin)
		}
	}
	ev := r.gatherEvidence(coins)
	var ask []checkItem
	asked := map[string][]evidence{}
	for _, it := range items {
		view.Evidence += len(ev[it.Coin])
		if res, ok := autoBlock(it, ev[it.Coin]); ok {
			out[it.key()] = res
			continue
		}
		if len(ev[it.Coin]) == 0 {
			out[it.key()] = checkResult{checkItem: it, Decision: passWord(it.Kind), By: "rule", Reason: "no news about the coin"}
			continue
		}
		ask = append(ask, it)
		asked[it.Coin] = ev[it.Coin]
	}
	if len(ask) > 0 {
		view.AICalled = true
		var got struct {
			Decisions []eventDecision `json:"decisions"`
			Summary   string          `json:"summary"`
		}
		var focus []string
		for c := range asked {
			focus = append(focus, c)
		}
		sort.Strings(focus)
		_, err := f.callAgent(r.ctx, callSpec{
			Agent: "event_risk_officer", Stage: "trend_desk", Task: "Event check on the rules book", CycleID: r.c.ID, Focus: focus,
			Instructions: fmt.Sprintf(eventCheckRules, f.cfg.QuoteAsset),
			Schema:       eventCheckSchema(),
			Sections: func(p *Pack) {
				p.Add("", "Rules trades and positions to check", ask)
				p.Add("", "Evidence by coin (numbered; cite the IDs)", asked)
			},
			Mock: func() any {
				var ds []map[string]any
				for _, it := range ask {
					ds = append(ds, map[string]any{"coin": it.Coin, "kind": it.Kind, "decision": passWord(it.Kind), "category": "none", "evidence_ids": []string{}, "reason": "no hard event in the evidence (simulated)"})
				}
				return map[string]any{"decisions": ds, "summary": "No hard events (simulated)."}
			},
		}, &got)
		byKey := map[string]*eventDecision{}
		for i := range got.Decisions {
			d := &got.Decisions[i]
			k := strings.ToUpper(strings.TrimSpace(d.Coin)) + "|" + strings.ToLower(strings.TrimSpace(d.Kind))
			if _, dup := byKey[k]; !dup {
				byKey[k] = d
			}
		}
		for _, it := range ask {
			if err != nil {
				out[it.key()] = checkResult{checkItem: it, Decision: passWord(it.Kind), By: "event_risk_officer", Reason: "event check failed; the rules trade stands"}
				continue
			}
			out[it.key()] = judge(it, byKey[it.key()], asked[it.Coin])
		}
		if err != nil {
			view.Error = err.Error()
			f.log("warn", "risk", "event_risk_officer", r.c.ID, "Event check failed; rules trades go ahead: "+err.Error(), nil)
		}
	}
	var blocks, voided []string
	for _, it := range items {
		res := out[it.key()]
		view.Results = append(view.Results, res)
		if res.blocks() {
			blocks = append(blocks, res.Decision+" "+res.line())
		}
		if res.Voided != "" {
			voided = append(voided, res.Voided)
			f.log("warn", "risk", "event_risk_officer", r.c.ID, "Event check: "+res.Voided, nil)
		}
	}
	view.Summary = fmt.Sprintf("%d rules item(s) checked, %d evidence item(s), %d block(s)", len(items), view.Evidence, len(blocks))
	if len(blocks) > 0 {
		view.Summary += ": " + strings.Join(blocks, "; ")
	}
	if len(voided) > 0 {
		view.Summary += fmt.Sprintf("; %d void block(s) ignored", len(voided))
	}
	return out, view
}

// ---------- shadow trades and the veto scorecard ----------

// shadowTrade follows a blocked rules entry, or a rules position closed early,
// with the exact rules and no money, until the rules would have closed it.
type shadowTrade struct {
	ID        int64      `json:"id"`
	Kind      string     `json:"kind"` // veto (entry not taken) or exit (position closed early)
	Coin      string     `json:"coin"`
	Side      string     `json:"side"`
	Strategy  string     `json:"strategy"` // trend or btc_regime
	Category  string     `json:"category"`
	Evidence  []string   `json:"evidence"`
	By        string     `json:"by"`
	CycleID   int64      `json:"cycle_id"`
	OpenedAt  time.Time  `json:"opened_at"`
	EntryUSDT float64    `json:"entry_usdt"`
	StopUSDT  float64    `json:"stop_usdt,omitempty"`
	BestUSDT  float64    `json:"best_close_usdt,omitempty"`
	SizeINR   float64    `json:"size_inr"`
	CostPct   float64    `json:"cost_pct"` // round-trip costs charged on the shadow's result
	CheckedAt time.Time  `json:"checked_at"`
	LastUSDT  float64    `json:"last_usdt"`
	ClosedAt  *time.Time `json:"closed_at,omitempty"`
	ExitUSDT  float64    `json:"exit_usdt,omitempty"`
	ExitWhy   string     `json:"exit_why,omitempty"`
	PnLINR    float64    `json:"pnl_inr"` // what the rules trade made (closed) or makes now (open), after costs
}

func (s *shadowTrade) dir() float64 {
	if s.Side == "short" {
		return -1
	}
	return 1
}

func (s *shadowTrade) pnlAt(px float64) float64 {
	if s.EntryUSDT <= 0 || px <= 0 {
		return 0
	}
	return round2(s.SizeINR * (s.dir()*(px/s.EntryUSDT-1) - s.CostPct/100))
}

func (s *shadowTrade) close(px float64, why string, at time.Time) {
	s.ExitUSDT, s.ExitWhy, s.LastUSDT = px, why, px
	s.ClosedAt = &at
	s.PnLINR = s.pnlAt(px)
}

type shadowBook struct {
	NextID int64          `json:"next_id"`
	Open   []*shadowTrade `json:"open"`
	Closed []*shadowTrade `json:"closed"`
}

// vetoScore is the scorecard: what the blocks saved (+) or cost (−) against
// the rules.
type vetoScore struct {
	Enabled  bool    `json:"enabled"`
	Vetoes   int     `json:"vetoes"`
	Exits    int     `json:"early_exits"`
	Open     int     `json:"open"`
	Closed   int     `json:"closed"`
	SavedINR float64 `json:"saved_inr"`      // closed shadows: −(what the rules would have made)
	OpenINR  float64 `json:"open_saved_inr"` // open shadows, marked now
	Verdict  string  `json:"verdict"`
}

const shadowKeep = 200

func (f *Firm) loadShadows() *shadowBook {
	b := &shadowBook{}
	f.store.GetState("council_shadows", b)
	return b
}

func (f *Firm) saveShadows(b *shadowBook) {
	if len(b.Closed) > shadowKeep {
		b.Closed = b.Closed[len(b.Closed)-shadowKeep:]
	}
	f.storeErr("the veto scorecard", f.store.SetState("council_shadows", b))
}

func (b *shadowBook) add(s *shadowTrade) {
	b.NextID++
	s.ID = b.NextID
	if s.CheckedAt.IsZero() {
		s.CheckedAt = s.OpenedAt
	}
	s.LastUSDT = s.EntryUSDT
	b.Open = append(b.Open, s)
}

func (b *shadowBook) score(enabled bool) vetoScore {
	sc := vetoScore{Enabled: enabled, Open: len(b.Open), Closed: len(b.Closed)}
	count := func(s *shadowTrade) {
		if s.Kind == "exit" {
			sc.Exits++
		} else {
			sc.Vetoes++
		}
	}
	for _, s := range b.Closed {
		count(s)
		sc.SavedINR -= s.PnLINR
	}
	for _, s := range b.Open {
		count(s)
		sc.OpenINR -= s.PnLINR
	}
	sc.SavedINR, sc.OpenINR = round2(sc.SavedINR), round2(sc.OpenINR)
	money := func(v float64) string {
		if v >= 0 {
			return fmt.Sprintf("saved ₹%.0f", v)
		}
		return fmt.Sprintf("cost ₹%.0f", -v)
	}
	switch {
	case sc.Vetoes+sc.Exits == 0:
		sc.Verdict = "no block yet: the rules book has traded exactly as the rules say"
	case sc.Closed == 0:
		sc.Verdict = fmt.Sprintf("%d block(s), none settled yet; marked now they have %s", sc.Vetoes+sc.Exits, money(sc.OpenINR))
	default:
		sc.Verdict = fmt.Sprintf("settled blocks have %s over %d shadow trade(s); open ones have %s so far", money(sc.SavedINR), sc.Closed, money(sc.OpenINR))
		if sc.Closed >= 10 && sc.SavedINR < 0 {
			sc.Verdict += "; switch-off rule met: the blocks have cost money, set NEWS_VETO=false"
		}
	}
	return sc
}

// updateShadows walks every open shadow over the hourly bars closed since it
// was last checked, with the live rules: a trend shadow trails its stop from
// the best close and closes at the stop (or the bar's open if it gapped
// through) or when the trend breaks; a BTC regime shadow closes when the
// daily regime no longer wants its side (want nil: the regime is unknown).
func (b *shadowBook) update(ser map[string]*strategy.Series, closed map[string][]market.Candle, p strategy.Params, want *int, btcPx float64, now time.Time) (settled []*shadowTrade) {
	var keep []*shadowTrade
	for _, s := range b.Open {
		if s.Strategy == "btc_regime" {
			if btcPx > 0 {
				s.LastUSDT = btcPx
			}
			if want != nil && *want != int(s.dir()) && btcPx > 0 {
				s.close(btcPx, "the daily regime no longer wants a "+s.Side, now)
				b.Closed, settled = append(b.Closed, s), append(settled, s)
				continue
			}
			s.PnLINR = s.pnlAt(s.LastUSDT)
			keep = append(keep, s)
			continue
		}
		se, cs := ser[s.Coin], closed[s.Coin]
		done := false
		if se != nil && len(cs) == len(se.Close) {
			for i, c := range cs {
				end := c.OpenTime.Add(time.Hour)
				if !end.After(s.CheckedAt) {
					continue
				}
				s.CheckedAt, s.LastUSDT = end, c.Close
				if s.Side == "short" {
					if c.High >= s.StopUSDT {
						s.close(max(c.Open, s.StopUSDT), "the rule's trailing stop", end)
						done = true
						break
					}
					if strategy.TrendRecovered(se, i) {
						s.close(c.Close, "the downtrend ended (close back above the 30-day average)", end)
						done = true
						break
					}
					s.BestUSDT = min(s.BestUSDT, c.Close)
					s.StopUSDT = strategy.ShortTrail(se, i, s.BestUSDT, s.StopUSDT, p)
				} else {
					if c.Low <= s.StopUSDT {
						s.close(min(c.Open, s.StopUSDT), "the rule's trailing stop", end)
						done = true
						break
					}
					if strategy.TrendBroken(se, i) {
						s.close(c.Close, "the trend broke (close back below the 30-day average)", end)
						done = true
						break
					}
					s.BestUSDT = max(s.BestUSDT, c.Close)
					s.StopUSDT = strategy.Trail(se, i, s.BestUSDT, s.StopUSDT, p)
				}
			}
		}
		if done {
			b.Closed, settled = append(b.Closed, s), append(settled, s)
			continue
		}
		s.PnLINR = s.pnlAt(s.LastUSDT)
		keep = append(keep, s)
	}
	b.Open = keep
	return settled
}

// vetoProposal records a blocked rules entry as a rejected proposal, so it
// shows in the approvals log with its reason and evidence.
func (r *cycleRun) vetoProposal(d deskOrder, res checkResult) {
	f := r.f
	who := map[string]string{"rule": "automatic (Binance)", "event_risk_officer": "Event Risk Officer"}[res.By]
	prop := &model.Proposal{CycleID: r.c.ID, CreatedAt: time.Now(), Coin: d.Coin, Action: d.Action, Origin: d.Origin, SizeINR: round2(d.Size),
		EntryUSDT: d.Price, StopUSDT: d.Stop, Horizon: d.Horizon, Rationale: d.Rationale, Status: "rejected",
		StatusReason: fmt.Sprintf("Event check veto (%s): %s — %s", who, strings.ReplaceAll(res.Category, "_", " "), truncate(strings.Join(res.Evidence, " | "), 300)),
		Checks: append(append([]model.Check{}, d.Checks...), model.Check{Agent: "event_risk_officer", Name: "event check", Result: "fail",
			Detail: fmt.Sprintf("%s: %s", strings.ReplaceAll(res.Category, "_", " "), res.Reason)}),
		Approvals: []model.Approval{{Step: 1, AgentID: "trend_trader", Role: "Trend Rules (pre-approved rules)", Model: "deterministic", Decision: "approve", SizeINR: round2(d.Size), TS: time.Now(), Comment: "Rules entry"},
			{Step: 2, AgentID: "event_risk_officer", Role: "Event check (" + who + ")", Model: map[bool]string{true: "deterministic", false: "AI"}[res.By == "rule"], Decision: "reject", TS: time.Now(),
				Comment: res.Reason}},
		RiskNotes: []string{}}
	f.store.CreateProposal(prop)
	f.bus.Publish("proposal", prop)
}

// eventApproval is the event check's step on an allowed rules entry.
func eventApproval(res checkResult, size float64) (model.Check, model.Approval) {
	reason := res.Reason
	if reason == "" {
		reason = "no hard event in the evidence"
	}
	if res.Voided != "" {
		reason += " (" + res.Voided + ")"
	}
	who := map[string]string{"rule": "automatic", "event_risk_officer": "Event Risk Officer"}[res.By]
	if who == "" {
		who = "off"
	}
	return model.Check{Agent: "event_risk_officer", Name: "event check", Result: "pass", Detail: reason},
		model.Approval{Step: 2, AgentID: "event_risk_officer", Role: "Event check (" + who + ")", Model: map[bool]string{true: "deterministic", false: "AI"}[res.By != "event_risk_officer"],
			Decision: "approve", SizeINR: round2(size), TS: time.Now(), Comment: reason}
}

// councilView is the event check and the scorecard for the dashboard and
// the senior agents.
func (f *Firm) councilView() map[string]any {
	var st deskState
	f.store.GetState("trend_desk", &st)
	b := f.loadShadows()
	recent := b.Closed
	if len(recent) > 10 {
		recent = recent[len(recent)-10:]
	}
	return map[string]any{"enabled": f.cfg.NewsVeto, "last_check": st.Check, "scorecard": b.score(f.cfg.NewsVeto), "open_shadows": b.Open, "recent_settled": recent,
		"rule": "The rules decide the rules book's trades; the Event Risk Officer may block an entry or close a position early only for a cited hard event (long: delisting, exploit or hack, regulatory action, trading halt, token unlock; short: delisting or trading halt). Every block is followed with the rules and scored."}
}

// vetoSummary is the event check's rule and scorecard for agents' briefings.
func (f *Firm) vetoSummary() any {
	if !f.cfg.NewsVeto {
		return "off (NEWS_VETO=false): the rules book trades exactly as the rules say"
	}
	return map[string]any{"rule": "the Event Risk Officer may block a rules entry or close a rules position early only for a cited hard event (long: delisting, exploit or hack, regulatory action, trading halt, token unlock; short: delisting or trading halt)",
		"scorecard": f.loadShadows().score(true)}
}
