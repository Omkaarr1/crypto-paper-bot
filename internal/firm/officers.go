package firm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"cryptofirm/internal/market"
	"cryptofirm/internal/model"
)

// ---------- reporting officers ----------
//
// Three officers work alongside the trading pipeline, never in its way, and
// report to every manager above them up to the Board:
//   - the Derivatives Positioning Officer reads the futures market (funding,
//     premium, open interest, long/short and taker flow) for every coin;
//   - the News & Incident Officer reads the crypto press and Binance's
//     announcements for events that move or impair the firm's coins;
//   - the Portfolio Risk Allocator hands the scarce risk capacity (stress,
//     VaR, cash, slots) to the ideas and adds with the most expected rupees
//     per rupee of stress, instead of first come, first served.

// reportUp sends an officer's report to every manager above its direct one
// (the direct manager already receives the officer's memo), up to the Board.
func (f *Firm) reportUp(agent string, cycle int64, subject, body, ref string) {
	chain := f.org.Chain(agent)
	for i := 0; i < len(chain)-2; i++ {
		f.memo(cycle, agent, chain[i], "memo", subject, truncate(body, 1200), "", ref)
	}
}

// ---------- Derivatives Positioning Officer ----------

// Positioning flags. The neutral funding rate is 0.01% per 8h (≈11% a
// year); the thresholds are the officer's heuristics, priced by the panel.
const (
	crowdedFundingPct = 0.03 // per 8h ≈ 33% a year
	hotFundingPct     = 0.05 // per 8h ≈ 55% a year
	shortsPayPct      = -0.01
	hotPremiumPct     = 0.10
	oiMovePct         = 10.0
	takerHot          = 1.10
	takerCold         = 0.90
)

func positioningFlags(p *model.Positioning) []string {
	var fl []string
	switch {
	case p.FundingPct >= hotFundingPct:
		fl = append(fl, fmt.Sprintf("hot carry: funding %.3f%%/8h ≈ %.0f%% a year; very high carry has preceded crashes and long liquidations", p.FundingPct, p.FundingAnnualPct))
	case (p.FundingPct >= crowdedFundingPct || p.PremiumPct >= hotPremiumPct) && p.OIChange24hPct >= oiMovePct:
		fl = append(fl, fmt.Sprintf("crowded longs: funding %.3f%%/8h, premium %+.2f%%, open interest %+.0f%% in 24h", p.FundingPct, p.PremiumPct, p.OIChange24hPct))
	}
	if p.FundingPct <= shortsPayPct {
		fl = append(fl, fmt.Sprintf("shorts paying: funding %.3f%%/8h, long/short %.2f; crowded shorts are squeeze fuel if price turns up", p.FundingPct, p.LongShortRatio))
	}
	if p.OIChange24hPct <= -oiMovePct {
		fl = append(fl, fmt.Sprintf("deleveraging: open interest %+.0f%% in 24h (liquidations or de-risking)", p.OIChange24hPct))
	}
	if p.TakerBuySell24h >= takerHot {
		fl = append(fl, fmt.Sprintf("aggressive buying: taker buy/sell %.2f over 24h", p.TakerBuySell24h))
	} else if p.TakerBuySell24h > 0 && p.TakerBuySell24h <= takerCold {
		fl = append(fl, fmt.Sprintf("aggressive selling: taker buy/sell %.2f over 24h", p.TakerBuySell24h))
	}
	return fl
}

func flagName(fl string) string {
	if i := strings.Index(fl, ":"); i > 0 {
		return fl[:i]
	}
	return fl
}

type positioningState struct {
	CycleID int64                         `json:"cycle_id"`
	At      time.Time                     `json:"at"`
	Coins   map[string]*model.Positioning `json:"coins"`
	NoPerp  []string                      `json:"no_perpetual"`
	Errors  int                           `json:"errors"`
}

// positioningOfficer reads the futures market for every coin the firm
// trades or holds.
func (r *cycleRun) positioningOfficer() string {
	f := r.f
	coins := union(r.snap.Order, f.heldCoins())
	var summary, ref string
	f.sysWork("positioning_officer", r.c.ID, "Derivatives positioning", func() (string, string, error) {
		ctx, cancel := context.WithTimeout(r.ctx, 90*time.Second)
		defer cancel()
		st := positioningState{CycleID: r.c.ID, At: time.Now(), Coins: map[string]*model.Positioning{}}
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)
		for _, c := range coins {
			wg.Add(1)
			go func(c string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				p, err := f.mkt.Positioning(ctx, c)
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err != nil:
					st.Errors++
				case p == nil:
					st.NoPerp = append(st.NoPerp, c)
				default:
					p.Flags = positioningFlags(p)
					st.Coins[c] = p
				}
			}(c)
		}
		wg.Wait()
		sort.Strings(st.NoPerp)
		r.mu.Lock()
		r.positioning = st.Coins
		r.mu.Unlock()
		f.store.SetState("positioning", st)

		held := map[string]bool{}
		for _, h := range f.heldCoins() {
			held[h] = true
		}
		var flagged, heldFlags []string
		var b strings.Builder
		b.WriteString("| Coin | Funding %/8h | ≈ % a year | Premium | Open interest | OI 24h | Long/short | Taker 1h / 24h | Flags |\n|---|---|---|---|---|---|---|---|---|\n")
		for _, c := range coins {
			p := st.Coins[c]
			if p == nil {
				continue
			}
			var names []string
			for _, fl := range p.Flags {
				names = append(names, flagName(fl))
			}
			if len(names) > 0 {
				flagged = append(flagged, c+" "+strings.Join(names, "+"))
				if held[c] {
					heldFlags = append(heldFlags, c+" "+strings.Join(names, "+"))
				}
			}
			fmt.Fprintf(&b, "| %s | %.4f | %.0f | %+.3f%% | $%.1fM | %+.1f%% | %.2f | %.2f / %.2f | %s |\n", c, p.FundingPct, p.FundingAnnualPct, p.PremiumPct, p.OIUSDT/1e6, p.OIChange24hPct, p.LongShortRatio, p.TakerBuySell1h, p.TakerBuySell24h, strings.Join(p.Flags, "; "))
		}
		summary = fmt.Sprintf("Futures positioning for %d coins (%d without a perpetual, %d fetch errors)", len(st.Coins), len(st.NoPerp), st.Errors)
		if len(heldFlags) > 0 {
			summary += "; holdings flagged: " + strings.Join(heldFlags, ", ")
		}
		if len(flagged) > 0 {
			summary += "; all flagged: " + strings.Join(flagged, ", ")
		} else {
			summary += "; nothing flagged"
		}
		return summary, b.String(), nil
	})
	if summary != "" {
		f.reportUp("positioning_officer", r.c.ID, "Derivatives positioning", summary, ref)
	}
	return summary
}

func (f *Firm) latestPositioning() *positioningState {
	var st positioningState
	if ok, _ := f.store.GetState("positioning", &st); !ok {
		return nil
	}
	return &st
}

// positioningView is the positioning shown to an agent: the coins it is
// working on, plus every flagged coin.
func (f *Firm) positioningView(focus []string) any {
	var st *positioningState
	if r := f.currentRun(); r != nil {
		r.mu.Lock()
		if r.positioning != nil {
			st = &positioningState{CycleID: r.c.ID, At: time.Now(), Coins: r.positioning}
		}
		r.mu.Unlock()
	}
	if st == nil {
		st = f.latestPositioning()
	}
	if st == nil {
		return "The Positioning Officer has not reported yet."
	}
	want := map[string]bool{}
	for _, c := range focus {
		want[c] = true
	}
	coins := map[string]*model.Positioning{}
	for c, p := range st.Coins {
		if want[c] || len(p.Flags) > 0 {
			coins[c] = p
		}
	}
	return map[string]any{"as_of": st.At.In(ist).Format("02 Jan 15:04 IST"), "coins": coins,
		"how_to_read": "Funding is what leveraged longs pay shorts every 8h (0.01% is neutral, ≈11% a year). Rich funding with rising open interest means crowded, leveraged longs: research (BIS, 'Crypto carry') finds high carry predicts crashes and long liquidations. Negative funding means shorts are crowded. These are context for your probabilities, not trade signals on their own."}
}

// ---------- News & Incident Officer ----------

type newsEvent struct {
	Coin      string `json:"coin"`
	Event     string `json:"event"`
	Direction string `json:"direction"`
	Severity  string `json:"severity"`
	Headline  string `json:"headline"`
	Source    string `json:"source"`
	Action    string `json:"action"`
	Why       string `json:"why"`
}

type marketItem struct {
	Headline string `json:"headline"`
	Source   string `json:"source"`
	Impact   string `json:"impact"`
	Severity string `json:"severity"`
	Why      string `json:"why"`
}

type newsOut struct {
	Summary    string       `json:"summary"`
	MarketWide []marketItem `json:"market_wide"`
	CoinEvents []newsEvent  `json:"coin_events"`
	Confidence int          `json:"confidence"`
}

type newsState struct {
	CycleID    int64              `json:"cycle_id"`
	At         time.Time          `json:"at"`
	Headlines  int                `json:"headlines"`
	FeedErrors []string           `json:"feed_errors,omitempty"`
	Digest     string             `json:"digest"`
	Report     *newsOut           `json:"report"`
	Delistings []market.Delisting `json:"delistings"`
}

func newsSchema() js {
	return objAll(js{
		"summary": str("2-4 sentences: what in the news matters to the firm's coins and the market over the next 48 hours"),
		"market_wide": arr(objAll(js{
			"headline": str("the headline, as written"),
			"source":   str("the outlet"),
			"impact":   enum("likely effect on crypto overall", "bullish", "bearish", "neutral"),
			"severity": enum("how much it can move the market", "low", "medium", "high"),
			"why":      str("one sentence"),
		}), "at most 5 items that can move the whole crypto market (macro, regulation, ETF flows, exchange incidents); empty if none"),
		"coin_events": arr(objAll(js{
			"coin":      str("a coin in the firm's universe that the headline is clearly about"),
			"event":     enum("event type", "hack_or_exploit", "delisting_or_monitoring", "regulatory_or_legal", "supply_unlock", "listing_or_integration", "partnership_or_product", "macro_exposure", "other"),
			"direction": enum("direction for the coin", "positive", "negative", "mixed"),
			"severity":  enum("high = can move the coin 10% or impair trading", "low", "medium", "high"),
			"headline":  str("the headline, as written"),
			"source":    str("the outlet, or Binance"),
			"action":    enum("what the desk should do", "avoid_new_buys", "cut_size", "watch", "supportive"),
			"why":       str("one sentence"),
		}), "one per relevant event; empty if no headline is about the firm's coins"),
		"confidence": integer("0-100"),
	})
}

// newsOfficer gathers the news and Binance's announcements, keeps the spot
// delisting list up to date and, when the headlines changed, has the officer
// report what matters.
func (r *cycleRun) newsOfficer() (string, error) {
	f := r.f
	defer r.doneNewsRaw()
	ctx, cancel := context.WithTimeout(r.ctx, 60*time.Second)
	defer cancel()
	heads, errs := f.mkt.Headlines(ctx, time.Now().Add(-24*time.Hour))
	delist, err1 := f.mkt.BinanceAnnouncements(ctx, market.CatalogDelisting, 20)
	latest, err2 := f.mkt.BinanceAnnouncements(ctx, market.CatalogLatestNews, 20)
	for _, e := range []error{err1, err2} {
		if e != nil {
			errs = append(errs, "Binance announcements: "+e.Error())
		}
	}
	var pairNotes, unreadNotes []string
	if err1 == nil {
		ds := market.SpotDelistings(delist)
		removals, unread := f.mkt.PairRemovals(ctx, delist, 14*24*time.Hour)
		for _, d := range removals {
			pairNotes = append(pairNotes, d.Title)
		}
		unreadNotes = unread
		f.setDelistings(r.c.ID, append(ds, removals...))
	}
	// Binance's live status of the firm's pairs settles whether any of them
	// has been removed, whatever a notice says or fails to say.
	status := map[string]any{}
	pairs, perr := f.mkt.SpotStatus(ctx, union(r.snap.Order, f.markCoins()))
	r.setNewsRaw(&newsRaw{heads: heads, anns: append(append([]market.Announcement{}, delist...), latest...), status: pairs})
	if perr != nil {
		status["error"] = "Binance exchangeInfo unavailable: " + perr.Error()
	} else {
		var trading, other []string
		for c, s := range pairs {
			if s == "TRADING" {
				trading = append(trading, c)
			} else {
				other = append(other, c+" "+s)
			}
		}
		sort.Strings(trading)
		sort.Strings(other)
		status["trading"], status["not_trading"] = trading, orNone(other)
	}
	var anns []map[string]string
	for _, a := range append(delist, latest...) {
		if time.Since(a.Released) < 30*24*time.Hour {
			anns = append(anns, map[string]string{"catalog": a.Catalog, "title": a.Title, "released": a.Released.In(ist).Format("02 Jan")})
		}
	}
	h := sha256.New()
	for _, x := range heads {
		h.Write([]byte(x.Title))
	}
	for _, a := range anns {
		h.Write([]byte(a["title"]))
	}
	digest := hex.EncodeToString(h.Sum(nil))[:16]
	prev := f.latestNews()
	if len(heads) == 0 && len(anns) == 0 {
		return "", fmt.Errorf("no news source reachable: %s", strings.Join(errs, "; "))
	}
	if prev != nil && prev.Report != nil && prev.Digest == digest {
		return fmt.Sprintf("No new headlines since cycle %d: that news report stays in force", prev.CycleID), nil
	}
	var items []map[string]string
	for _, x := range heads {
		items = append(items, map[string]string{"source": x.Source, "age": time.Since(x.Published).Round(time.Minute).String(), "title": x.Title, "summary": x.Summary})
		if len(items) >= 120 {
			break
		}
	}
	universe := r.snap.Order
	held := f.heldCoins()
	var out newsOut
	_, err := f.callAgent(r.ctx, callSpec{
		Agent: "news_officer", Stage: "intel", Task: "News & incident report", CycleID: r.c.ID, Focus: held,
		Instructions: fmt.Sprintf(`Report what in the last 24 hours of news and Binance's announcements matters to the firm.
The firm's coins: %s. Held now: %s.
- A coin event needs a headline that is clearly about that token or its project. Many tickers are ordinary words (ALT, PUMP, HYPE, TRUMP, ERA, TAO, COMP, ONDO, NEAR, LINK, OP, FET): match on meaning, not on the word. Never infer an event that no headline states.
- Severity high means it can move the coin 10%% or more within 48 hours or impair trading: an exploit, a delisting or monitoring tag, regulatory or legal action against the project, a large unlock. Action: avoid_new_buys for a high-severity negative, cut_size for a medium negative, supportive for a clear positive, watch otherwise.
- Market-wide: only items that can move the whole market (macro data, regulation, ETF flows, exchange incidents), at most five.
- Most coins will have no news; an empty list is a correct answer.`, strings.Join(universe, ", "), orNone(held)),
		Schema: newsSchema(),
		Sections: func(p *Pack) {
			p.Add(ScopeMarketNews, fmt.Sprintf("Headlines from the crypto press, last 24 hours (%d)", len(items)), items)
			p.Add(ScopeMarketNews, "Binance announcements, last 30 days (delistings and exchange news)", anns)
			p.Add(ScopeMarketNews, "USDT pairs removed by Binance's pair-removal notices (read from their bodies; a removed COIN/USDT pair blocks buys like a delisting)", orNone(pairNotes))
			if len(unreadNotes) > 0 {
				p.Add(ScopeMarketNews, "Pair-removal notices whose body could not be read (the pairs they remove are unknown; use the live status below)", unreadNotes)
			}
			p.Add(ScopeMarketNews, "Binance spot status of the firm's USDT pairs now (exchangeInfo): a pair still TRADING has not been removed; report a coin as removed only if its pair is not TRADING or a notice names it", status)
		},
		Mock: func() any {
			return map[string]any{"summary": fmt.Sprintf("%d headlines read; nothing material for the firm's coins (simulated).", len(items)), "market_wide": []any{}, "coin_events": []any{}, "confidence": 50}
		},
	}, &out)
	if err != nil {
		if prev != nil {
			return "", fmt.Errorf("news report failed (%v); the report from cycle %d stays in force", err, prev.CycleID)
		}
		return "", fmt.Errorf("news report failed: %v", err)
	}
	st := &newsState{CycleID: r.c.ID, At: time.Now(), Headlines: len(heads), FeedErrors: errs, Digest: digest, Report: &out, Delistings: f.delistings()}
	f.store.SetState("news_report", st)
	var hi []string
	for _, e := range out.CoinEvents {
		if e.Severity == "high" || e.Action == "avoid_new_buys" {
			hi = append(hi, fmt.Sprintf("%s %s (%s): %s", e.Coin, strings.ReplaceAll(e.Event, "_", " "), e.Direction, e.Headline))
		}
	}
	summary := fmt.Sprintf("%d headlines and %d announcements read: %d coin event(s), %d market-wide item(s)", len(heads), len(anns), len(out.CoinEvents), len(out.MarketWide))
	if len(hi) > 0 {
		summary += "; high severity: " + strings.Join(hi, " | ")
		f.memo(r.c.ID, "news_officer", "all", "alert", "News: high-severity event", strings.Join(hi, " | "), "", "")
	}
	f.reportUp("news_officer", r.c.ID, "News & incident report", summary+". "+out.Summary, "")
	return summary, nil
}

func (f *Firm) latestNews() *newsState {
	var st newsState
	if ok, _ := f.store.GetState("news_report", &st); !ok {
		return nil
	}
	return &st
}

// newsView is the news shown to an agent: events for the coins it works on,
// every high-severity event and the market-wide items.
func (f *Firm) newsView(focus []string) any {
	st := f.latestNews()
	if st == nil || st.Report == nil {
		return "The News Officer has not reported yet."
	}
	want := map[string]bool{}
	for _, c := range focus {
		want[c] = true
	}
	var ev []newsEvent
	for _, e := range st.Report.CoinEvents {
		if want[e.Coin] || len(focus) == 0 || e.Severity == "high" {
			ev = append(ev, e)
		}
	}
	out := map[string]any{"as_of": st.At.In(ist).Format("02 Jan 15:04 IST"), "age": time.Since(st.At).Round(time.Minute).String(),
		"summary": st.Report.Summary, "market_wide": st.Report.MarketWide, "coin_events": ev}
	if ds := f.activeDelistings(); len(ds) > 0 {
		out["binance_spot_delistings"] = ds
	}
	return out
}

// ---------- delisting guard ----------

// setDelistings records Binance's spot delistings and alerts the firm the
// first time one names a coin it trades or holds.
func (f *Firm) setDelistings(cycle int64, ds []market.Delisting) {
	universe := map[string]bool{}
	if snap := f.Snapshot(); snap != nil {
		for _, c := range snap.Order {
			universe[c] = true
		}
	}
	for _, c := range f.heldCoins() {
		universe[c] = true
	}
	prev := map[string]bool{}
	for _, d := range f.delistings() {
		prev[d.Title] = true
	}
	f.mu.Lock()
	f.delist = ds
	f.mu.Unlock()
	f.store.SetState("delistings", ds)
	for _, d := range ds {
		if prev[d.Title] {
			continue
		}
		for _, c := range d.Coins {
			if universe[c] {
				f.memo(cycle, "news_officer", "all", "alert", "Binance will delist "+c, fmt.Sprintf("%s (announced %s). New buys of %s are blocked; any holding must be sold before %s.", d.Title, d.Announced.In(ist).Format("02 Jan"), c, d.Date), c, "")
			}
		}
	}
}

func (f *Firm) delistings() []market.Delisting {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return append([]market.Delisting{}, f.delist...)
}

// activeDelistings are delistings announced in the last 60 days whose date
// is at most a week past.
func (f *Firm) activeDelistings() []market.Delisting {
	var out []market.Delisting
	for _, d := range f.delistings() {
		day, err := time.ParseInLocation("2006-01-02", d.Date, time.UTC)
		if err != nil || time.Since(d.Announced) > 60*24*time.Hour || time.Since(day) > 7*24*time.Hour {
			continue
		}
		out = append(out, d)
	}
	return out
}

// delistingOf returns the active Binance spot delisting naming a coin.
func (f *Firm) delistingOf(coin string) (market.Delisting, bool) {
	for _, d := range f.activeDelistings() {
		for _, c := range d.Coins {
			if c == coin {
				return d, true
			}
		}
	}
	return market.Delisting{}, false
}

// delistNote tells the PM which holdings Binance is delisting.
func (f *Firm) delistNote() string {
	var xs []string
	for _, c := range f.heldCoins() {
		if d, ok := f.delistingOf(c); ok {
			xs = append(xs, fmt.Sprintf("%s on %s", c, d.Date))
		}
	}
	if len(xs) == 0 {
		return ""
	}
	return "\nDELISTING: Binance will delist " + strings.Join(xs, ", ") + " from spot. Propose a full SELL of each before that date; new buys are blocked."
}

// ---------- Portfolio Risk Allocator ----------

type allocLine struct {
	Coin         string  `json:"coin"`
	Kind         string  `json:"kind"` // new or add
	EVPct        float64 `json:"house_ev_pct"`
	PlannedINR   float64 `json:"planned_inr"` // calculator (after the Recovery Decider) × size multiple
	ExpectedINR  float64 `json:"expected_inr"`
	BetaToBTC    float64 `json:"beta_to_btc"`
	Efficiency   float64 `json:"expected_inr_per_100_of_binding"` // expected ₹ per ₹100 of the binding resource
	Rank         int     `json:"rank"`
	AllocatedINR float64 `json:"allocated_inr"`
	Binding      string  `json:"binding,omitempty"`
}

type swapLine struct {
	Sell            string  `json:"sell"`
	SellValueINR    float64 `json:"sell_value_inr"`
	HoldExpectedINR float64 `json:"hold_expected_inr"`
	ExitCostINR     float64 `json:"exit_cost_inr"`
	Buy             string  `json:"buy"`
	BuyINR          float64 `json:"buy_inr"`
	BuyExpectedINR  float64 `json:"buy_expected_inr"`
	GainINR         float64 `json:"gain_inr"`
}

type allocPlan struct {
	CycleID        int64       `json:"cycle_id"`
	At             time.Time   `json:"at"`
	StressNowPct   float64     `json:"stress_btc_minus10_now_pct"`
	StressLimitPct float64     `json:"stress_limit_pct"`
	VaRNowPct      float64     `json:"book_var95_now_pct"`
	VaRLimitPct    float64     `json:"var_limit_pct"`
	ExposurePct    float64     `json:"exposure_now_pct"`
	CashINR        float64     `json:"cash_inr"`
	Binding        string      `json:"binding_resource"` // the resource with the least room left
	Lines          []allocLine `json:"lines"`
	Swaps          []swapLine  `json:"swaps"`
	Summary        string      `json:"summary"`
}

// allocate ranks the cycle's buy candidates (new ideas and qualifying adds)
// by expected rupees per rupee of stress and fills the remaining risk
// capacity in that order, sizing each to fit; when capacity runs out it
// lists the swaps out of weaker holdings that would gain.
func (r *cycleRun) allocate(coins []string, sizing map[string]*model.SizingRef) *allocPlan {
	f, c := r.f, r.f.cfg
	l := f.book()
	eq := l.Equity()
	held := map[string]bool{}
	for _, h := range r.held {
		held[h] = true
	}
	plan := &allocPlan{CycleID: r.c.ID, At: time.Now(), StressLimitPct: c.MaxStressLossPct, VaRLimitPct: c.MaxPortfolioVaRPct, CashINR: round2(l.Cash)}
	if eq > 0 {
		plan.ExposurePct = round2(l.grossExposure() / eq * 100)
	}
	probe := func(coin string, size float64, pending map[string]float64) *model.RiskImpact {
		p := &model.Proposal{Coin: coin, Action: "BUY"}
		if fc := r.forecasts[coin]; fc != nil {
			p.EntryUSDT, p.StopUSDT = fc.EntryUSDT, fc.StopUSDT
		}
		return f.riskImpact(p, size, r.snap, l, pending)
	}
	if len(coins) > 0 {
		now := probe(coins[0], 0, nil)
		plan.StressNowPct, plan.VaRNowPct = now.StressBTC10Pct, now.BookVaRAfterPct
	}
	// The binding resource is the one with the smallest share of its limit
	// left; with more than half of everything left, nothing binds and the
	// ranking is by expected rupees per rupee of capital.
	room := map[string]float64{
		"stress": 1 - plan.StressNowPct/math.Max(c.MaxStressLossPct, 0.01),
		"VaR":    1 - plan.VaRNowPct/math.Max(c.MaxPortfolioVaRPct, 0.01),
		"cash":   l.Cash / math.Max(eq, 1),
	}
	if c.MaxExposurePct > 0 {
		room["exposure"] = 1 - plan.ExposurePct/c.MaxExposurePct
	}
	plan.Binding = "none"
	least := 0.5
	for _, k := range []string{"stress", "VaR", "exposure", "cash"} {
		if v, ok := room[k]; ok && v < least {
			plan.Binding, least = k, v
		}
	}
	// use is how many rupees of the binding resource one rupee of a coin
	// uses. Betas are floored at 0.25: in a crash, alts fall with BTC even
	// when their hourly returns look unrelated.
	uses := map[string]float64{}
	betaOf := map[string]float64{}
	use := func(coin string) float64 {
		if u, ok := uses[coin]; ok {
			return u
		}
		pr := probe(coin, 10000, nil)
		betaOf[coin] = pr.BetaToBTC
		u := 1.0
		switch plan.Binding {
		case "stress":
			u = math.Max(0.25, pr.BetaToBTC) * 0.10
		case "VaR":
			u = math.Max(0.0025, pr.MarginalVaRINR/10000)
		}
		uses[coin] = u
		return u
	}
	for _, coin := range coins {
		sz, fc := sizing[coin], r.forecasts[coin]
		if sz == nil || fc == nil || sz.RecommendedINR <= 0 {
			continue
		}
		mult := fc.SizeMultiple
		if mult <= 0 {
			mult = 1
		}
		ln := allocLine{Coin: coin, Kind: map[bool]string{true: "add", false: "new"}[held[coin]], EVPct: round2(r.ideaEV(coin, r.sheets[coin])), PlannedINR: round2(sz.RecommendedINR * mult)}
		if held[coin] {
			ln.EVPct = round2(fc.Consensus.EVPct)
		}
		ln.ExpectedINR = round2(ln.EVPct / 100 * ln.PlannedINR)
		u := use(coin)
		ln.BetaToBTC = round2(betaOf[coin])
		ln.Efficiency = round2(ln.EVPct / 100 / u * 100)
		plan.Lines = append(plan.Lines, ln)
	}
	sort.SliceStable(plan.Lines, func(i, j int) bool { return plan.Lines[i].Efficiency > plan.Lines[j].Efficiency })

	pending := map[string]float64{}
	slots := c.MaxOpenPositions - l.openPositions()
	spent := 0.0
	for i := range plan.Lines {
		ln := &plan.Lines[i]
		ln.Rank = i + 1
		size := ln.PlannedINR
		bind := ""
		capTo := func(v float64, why string) {
			if size > v {
				size, bind = math.Max(0, v), why
			}
		}
		existing := 0.0
		if pos := l.Positions[ln.Coin]; pos != nil {
			existing = pos.ValueINR
		}
		capTo(eq*c.MaxPositionPct/100-existing, "position cap")
		capTo(eq*c.MaxExposurePct/100-l.grossExposure()-spent, "gross exposure")
		capTo((l.Cash-spent)*0.995, "cash")
		if ln.Kind == "new" && slots <= 0 {
			size, bind = 0, "position slots"
		}
		for k := 0; k < 20 && size >= c.MinOrderINR; k++ {
			ri := probe(ln.Coin, size, pending)
			if ri.BookVaRAfterPct <= c.MaxPortfolioVaRPct && ri.StressBTC10Pct <= c.MaxStressLossPct {
				break
			}
			size *= 0.85
			bind = "stress / VaR capacity"
		}
		if size < c.MinOrderINR {
			if bind == "" {
				bind = "below the minimum order"
			}
			ln.AllocatedINR, ln.Binding = 0, "no room: "+bind
			continue
		}
		ln.AllocatedINR, ln.Binding = round2(size), bind
		pending[ln.Coin] += size
		spent += size
		if ln.Kind == "new" {
			slots--
		}
	}

	// Swaps: when a candidate was squeezed, sell part or all of a weaker
	// holding that is not itself a candidate. What the sale frees of the
	// binding resource decides how much of the candidate it funds; the swap
	// is listed when the candidate's expected rupees beat the holding's
	// expected rupees plus the exit fee (house rule 2).
	candidate := map[string]bool{}
	for _, ln := range plan.Lines {
		candidate[ln.Coin] = true
	}
	for _, ln := range plan.Lines {
		// Selling another coin frees stress, VaR, exposure, cash or a slot,
		// but not room under this coin's own position cap.
		short := ln.PlannedINR - ln.AllocatedINR
		if short < c.MinOrderINR || ln.EVPct <= 0 || strings.Contains(ln.Binding, "position cap") {
			continue
		}
		for _, pos := range l.sortedPositions() {
			fc := r.forecasts[pos.Coin]
			if fc == nil || candidate[pos.Coin] || pos.ValueINR <= 0 {
				continue
			}
			uBuy, uSell := use(ln.Coin), use(pos.Coin)
			sold := math.Min(pos.ValueINR, short*uBuy/uSell)
			bought := math.Min(short, sold*uSell/uBuy)
			if bought < c.MinOrderINR {
				continue
			}
			holdEV := fc.Consensus.EVPct + c.FeeRate*100 // the entry fee is already paid
			sw := swapLine{Sell: pos.Coin, SellValueINR: round2(sold), HoldExpectedINR: round2(holdEV / 100 * sold),
				ExitCostINR: round2(c.FeeRate * sold), Buy: ln.Coin, BuyINR: round2(bought), BuyExpectedINR: round2(ln.EVPct / 100 * bought)}
			sw.GainINR = round2(sw.BuyExpectedINR - sw.HoldExpectedINR - sw.ExitCostINR)
			if sw.GainINR > 1 {
				plan.Swaps = append(plan.Swaps, sw)
			}
		}
	}
	// One swap per holding (its best use), best first.
	sort.SliceStable(plan.Swaps, func(i, j int) bool { return plan.Swaps[i].GainINR > plan.Swaps[j].GainINR })
	var best []swapLine
	sold := map[string]bool{}
	for _, sw := range plan.Swaps {
		if !sold[sw.Sell] && len(best) < 3 {
			sold[sw.Sell] = true
			best = append(best, sw)
		}
	}
	plan.Swaps = best

	var parts []string
	for _, ln := range plan.Lines {
		if ln.AllocatedINR > 0 {
			parts = append(parts, fmt.Sprintf("#%d %s ₹%.0f (%s, EV %+.2f%%, β %.1f)", ln.Rank, ln.Coin, ln.AllocatedINR, ln.Kind, ln.EVPct, ln.BetaToBTC))
		} else {
			parts = append(parts, fmt.Sprintf("#%d %s none (%s)", ln.Rank, ln.Coin, ln.Binding))
		}
	}
	by := "expected ₹ per ₹ of capital (no limit is binding)"
	if plan.Binding != "none" {
		by = "expected ₹ per ₹ of " + plan.Binding + " (the binding limit)"
	}
	plan.Summary = fmt.Sprintf("Stress %.1f%% of %.0f%%, VaR %.1f%% of %.0f%%, exposure %.0f%%. Ranked by %s: %s", plan.StressNowPct, plan.StressLimitPct, plan.VaRNowPct, plan.VaRLimitPct, plan.ExposurePct, by, orNone(parts))
	for _, s := range plan.Swaps {
		plan.Summary += fmt.Sprintf("; swap: sell ₹%.0f of %s to buy ₹%.0f of %s, gaining ≈₹%.0f expected", s.SellValueINR, s.Sell, s.BuyINR, s.Buy, s.GainINR)
	}
	return plan
}

// riskAllocator runs the allocator for the PM and reports it up the chain.
func (r *cycleRun) riskAllocator(coins []string, sizing map[string]*model.SizingRef) {
	f := r.f
	var plan *allocPlan
	f.sysWork("risk_allocator", r.c.ID, "Risk allocation plan", func() (string, string, error) {
		plan = r.allocate(coins, sizing)
		r.mu.Lock()
		r.alloc = plan
		r.mu.Unlock()
		f.store.SetState("allocation_plan", plan)
		var b strings.Builder
		fmt.Fprintf(&b, "Stress (BTC −10%%) %.2f%% of equity, limit %.0f%%; book VaR95 %.2f%%, limit %.0f%%; exposure %.0f%%; cash ₹%.0f. Binding resource: %s.\n\n| Rank | Coin | Kind | House EV | Planned ₹ | Expected ₹ | β | Expected ₹ per ₹100 of %s | Allocated ₹ | Limited by |\n|---|---|---|---|---|---|---|---|---|---|\n",
			plan.StressNowPct, plan.StressLimitPct, plan.VaRNowPct, plan.VaRLimitPct, plan.ExposurePct, plan.CashINR, plan.Binding, map[bool]string{true: "capital", false: plan.Binding}[plan.Binding == "none"])
		for _, ln := range plan.Lines {
			fmt.Fprintf(&b, "| %d | %s | %s | %+.2f%% | %.0f | %.1f | %.2f | %.2f | %.0f | %s |\n", ln.Rank, ln.Coin, ln.Kind, ln.EVPct, ln.PlannedINR, ln.ExpectedINR, ln.BetaToBTC, ln.Efficiency, ln.AllocatedINR, ln.Binding)
		}
		if len(plan.Swaps) > 0 {
			b.WriteString("\n| Sell | Sold ₹ | Hold expected ₹ | Exit cost ₹ | Buy | Bought ₹ | Buy expected ₹ | Gain ₹ |\n|---|---|---|---|---|---|---|---|\n")
			for _, s := range plan.Swaps {
				fmt.Fprintf(&b, "| %s | %.0f | %.1f | %.1f | %s | %.0f | %.1f | %.1f |\n", s.Sell, s.SellValueINR, s.HoldExpectedINR, s.ExitCostINR, s.Buy, s.BuyINR, s.BuyExpectedINR, s.GainINR)
			}
		}
		return plan.Summary, b.String(), nil
	})
	if plan != nil {
		f.reportUp("risk_allocator", r.c.ID, "Risk allocation plan", plan.Summary, "")
	}
}

func (f *Firm) latestAllocation() *allocPlan {
	var p allocPlan
	if ok, _ := f.store.GetState("allocation_plan", &p); !ok {
		return nil
	}
	return &p
}

func (f *Firm) allocationView() any {
	p := f.latestAllocation()
	if p == nil {
		return "The Risk Allocator has not run yet."
	}
	return map[string]any{"cycle": p.CycleID, "as_of": p.At.In(ist).Format("02 Jan 15:04 IST"), "plan": p,
		"how_to_read": "Candidates are ranked by expected rupees per rupee of the binding resource (the limit with the least room left: BTC −10% stress, VaR, exposure or cash; plain expected rupees when none binds) and sized to fit the remaining stress, VaR, exposure, cash and slots in that order. A swap sells a weaker holding to fund a squeezed candidate when the candidate's expected rupees beat the holding's expected rupees plus the exit fee (house rule 2); the sell's freed capacity counts for the buy in the same cycle."}
}

// allocFor is the allocator's line for a coin this cycle.
func (r *cycleRun) allocFor(coin string) *allocLine {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.alloc == nil {
		return nil
	}
	for i := range r.alloc.Lines {
		if r.alloc.Lines[i].Coin == coin {
			return &r.alloc.Lines[i]
		}
	}
	return nil
}

// ---------- the officers' stage ----------

// startIntel runs the reporting officers in the background: positioning
// (research waits a few seconds for it) and news (the PM and the approvers
// wait for it).
func (r *cycleRun) startIntel(i int) {
	f, c := r.f, r.c
	r.mu.Lock()
	now := time.Now()
	c.Stages[i].Status, c.Stages[i].StartedAt = "running", &now
	r.posDone, r.newsDone, r.newsRawDone = make(chan struct{}), make(chan struct{}), make(chan struct{})
	r.mu.Unlock()
	r.publish()
	f.log("info", "stage", stageDefs[i].Lead, c.ID, "Stage started: "+c.Stages[i].Name, nil)
	go func() {
		var wg sync.WaitGroup
		var pos, news string
		var newsErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			defer close(r.posDone)
			defer func() {
				if p := recover(); p != nil {
					pos = fmt.Sprintf("positioning officer crashed: %v", p)
				}
			}()
			pos = r.positioningOfficer()
		}()
		go func() {
			defer wg.Done()
			defer close(r.newsDone)
			defer func() {
				if p := recover(); p != nil {
					newsErr = fmt.Errorf("news officer crashed: %v", p)
				}
			}()
			news, newsErr = r.newsOfficer()
		}()
		wg.Wait()
		sum := pos
		if news != "" {
			sum += " · " + news
		}
		if newsErr != nil {
			f.log("warn", "stage", "news_officer", c.ID, newsErr.Error(), nil)
			sum += " · " + newsErr.Error()
		}
		r.finishStage(i, sum, nil, nil)
	}()
}

// wait blocks until ch closes, at most d.
func (r *cycleRun) wait(ch chan struct{}, d time.Duration, what string) {
	if ch == nil {
		return
	}
	select {
	case <-ch:
	case <-time.After(d):
		r.f.log("warn", "stage", "head_research", r.c.ID, what+" still running: deciding with the previous report", nil)
	case <-r.ctx.Done():
	}
}

// OfficersView is the reporting officers' latest work for the dashboard.
func (f *Firm) OfficersView() map[string]any {
	chain := func(id string) []string {
		c := f.org.Chain(id)
		var out []string
		for i := len(c) - 2; i >= 0; i-- {
			out = append(out, c[i])
		}
		return out
	}
	out := map[string]any{
		"reports_to": map[string][]string{
			"positioning_officer": chain("positioning_officer"),
			"news_officer":        chain("news_officer"),
			"risk_allocator":      chain("risk_allocator"),
		},
		"delistings": f.activeDelistings(),
		"held":       f.heldCoins(),
	}
	if st := f.latestPositioning(); st != nil {
		out["positioning"] = st
	}
	if st := f.latestNews(); st != nil {
		out["news"] = st
	}
	if p := f.latestAllocation(); p != nil {
		out["allocation"] = p
	}
	return out
}
