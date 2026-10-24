package market

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"cryptofirm/internal/model"
)

// ---------- derivatives positioning (Binance USDⓈ-M perpetuals) ----------

const futuresBase = "https://fapi.binance.com"

type futSym struct {
	sym string
	at  time.Time
}

func (c *Client) futures(ctx context.Context, path string, q url.Values, v any) error {
	return c.getJSON(ctx, futuresBase+path+"?"+q.Encode(), v)
}

// futuresSymbol finds the coin's perpetual (some trade per 1000 units, such
// as 1000PEPEUSDT) and remembers the answer for 12 hours.
func (c *Client) futuresSymbol(ctx context.Context, coin string) (string, error) {
	c.mu.Lock()
	if s, ok := c.futSyms[coin]; ok && time.Since(s.at) < 12*time.Hour {
		c.mu.Unlock()
		return s.sym, nil
	}
	c.mu.Unlock()
	var lastErr error
	for _, sym := range []string{coin + c.quote, "1000" + coin + c.quote} {
		var v struct {
			Symbol string `json:"symbol"`
		}
		err := c.futures(ctx, "/fapi/v1/premiumIndex", url.Values{"symbol": {sym}}, &v)
		if err == nil && v.Symbol == sym {
			c.rememberFutures(coin, sym)
			return sym, nil
		}
		if err != nil && !strings.Contains(err.Error(), "HTTP 400") {
			lastErr = err
		}
	}
	if lastErr != nil {
		return "", lastErr // a network error: try again next cycle
	}
	c.rememberFutures(coin, "")
	return "", nil
}

// FundingEvent is one funding settlement on a perpetual.
type FundingEvent struct {
	Time     time.Time
	RatePct  float64 // positive: longs pay shorts
	MarkUSDT float64 // mark price per coin at settlement (0 if Binance gave none)
}

// FundingSince returns the funding settled on the coin's perpetual after
// since, oldest first, each on the contract's own schedule (8, 4 or 1 hours).
// hasPerp is false when the coin has no perpetual.
func (c *Client) FundingSince(ctx context.Context, coin string, since time.Time) (evs []FundingEvent, hasPerp bool, err error) {
	sym, err := c.futuresSymbol(ctx, coin)
	if err != nil || sym == "" {
		return nil, false, err
	}
	var fr []struct {
		Time int64  `json:"fundingTime"`
		Rate string `json:"fundingRate"`
		Mark string `json:"markPrice"`
	}
	q := url.Values{"symbol": {sym}, "startTime": {strconv.FormatInt(since.UnixMilli()+1, 10)}, "limit": {"1000"}}
	if err := c.futures(ctx, "/fapi/v1/fundingRate", q, &fr); err != nil {
		return nil, true, err
	}
	per := 1.0
	if strings.HasPrefix(sym, "1000") {
		per = 1000 // a 1000-unit contract's mark is for 1000 coins
	}
	for _, x := range fr {
		evs = append(evs, FundingEvent{Time: time.UnixMilli(x.Time), RatePct: pf(x.Rate) * 100, MarkUSDT: pf(x.Mark) / per})
	}
	sort.Slice(evs, func(i, j int) bool { return evs[i].Time.Before(evs[j].Time) })
	return evs, true, nil
}

func (c *Client) rememberFutures(coin, sym string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.futSyms == nil {
		c.futSyms = map[string]futSym{}
	}
	c.futSyms[coin] = futSym{sym, time.Now()}
}

// Positioning returns the coin's funding, premium, open interest, long/short
// ratio and taker flow, or nil when it has no perpetual.
func (c *Client) Positioning(ctx context.Context, coin string) (*model.Positioning, error) {
	sym, err := c.futuresSymbol(ctx, coin)
	if err != nil || sym == "" {
		return nil, err
	}
	p := &model.Positioning{Coin: coin, Symbol: sym, At: time.Now()}
	q := url.Values{"symbol": {sym}}
	var prem struct {
		Mark    string `json:"markPrice"`
		Index   string `json:"indexPrice"`
		Funding string `json:"lastFundingRate"`
	}
	if err := c.futures(ctx, "/fapi/v1/premiumIndex", q, &prem); err != nil {
		return nil, err
	}
	if idx := pf(prem.Index); idx > 0 {
		p.PremiumPct = round4((pf(prem.Mark)/idx - 1) * 100)
	}
	var fr []struct {
		Rate string `json:"fundingRate"`
	}
	if err := c.futures(ctx, "/fapi/v1/fundingRate", url.Values{"symbol": {sym}, "limit": {"3"}}, &fr); err == nil && len(fr) > 0 {
		sum := 0.0
		for _, x := range fr {
			sum += pf(x.Rate)
		}
		p.FundingPct = round4(pf(fr[len(fr)-1].Rate) * 100)
		p.Funding24hPct = round4(sum / float64(len(fr)) * 100)
		p.FundingAnnualPct = round4(p.FundingPct * 3 * 365)
	}
	hourly := url.Values{"symbol": {sym}, "period": {"1h"}, "limit": {"25"}}
	var oi []struct {
		Value string `json:"sumOpenInterestValue"`
	}
	if err := c.futures(ctx, "/futures/data/openInterestHist", hourly, &oi); err == nil && len(oi) > 0 {
		p.OIUSDT = pf(oi[len(oi)-1].Value)
		if first := pf(oi[0].Value); first > 0 && len(oi) >= 24 {
			p.OIChange24hPct = round4((p.OIUSDT/first - 1) * 100)
		}
	}
	var ls []struct {
		Ratio string `json:"longShortRatio"`
	}
	if err := c.futures(ctx, "/futures/data/globalLongShortAccountRatio", url.Values{"symbol": {sym}, "period": {"1h"}, "limit": {"1"}}, &ls); err == nil && len(ls) > 0 {
		p.LongShortRatio = round4(pf(ls[0].Ratio))
	}
	var tk []struct {
		Buy  string `json:"buyVol"`
		Sell string `json:"sellVol"`
	}
	if err := c.futures(ctx, "/futures/data/takerlongshortRatio", url.Values{"symbol": {sym}, "period": {"1h"}, "limit": {"24"}}, &tk); err == nil && len(tk) > 0 {
		var b, s float64
		for _, x := range tk {
			b, s = b+pf(x.Buy), s+pf(x.Sell)
		}
		if s > 0 {
			p.TakerBuySell24h = round4(b / s)
		}
		if last := tk[len(tk)-1]; pf(last.Sell) > 0 {
			p.TakerBuySell1h = round4(pf(last.Buy) / pf(last.Sell))
		}
	}
	return p, nil
}

func round4(x float64) float64 { return math.Round(x*1e4) / 1e4 }

// ---------- news ----------

// Headline is one news item.
type Headline struct {
	Source    string    `json:"source"`
	Title     string    `json:"title"`
	Summary   string    `json:"summary,omitempty"`
	Published time.Time `json:"published"`
}

var newsFeeds = []struct{ Name, URL string }{
	{"CoinDesk", "https://www.coindesk.com/arc/outboundfeeds/rss/"},
	{"Cointelegraph", "https://cointelegraph.com/rss"},
	{"The Block", "https://www.theblock.co/rss.xml"},
	{"Decrypt", "https://decrypt.co/feed"},
}

var (
	tagRe   = regexp.MustCompile(`<[^>]+>`)
	spaceRe = regexp.MustCompile(`\s+`)
)

func (c *Client) getBody(ctx context.Context, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; cryptofirm-paper-bot/1.0)")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", rawURL, resp.StatusCode)
	}
	return body, nil
}

// Headlines returns the news published since the given time from every
// feed, newest first, with one error line per feed that failed.
func (c *Client) Headlines(ctx context.Context, since time.Time) ([]Headline, []string) {
	var mu sync.Mutex
	var out []Headline
	var errs []string
	var wg sync.WaitGroup
	for _, fd := range newsFeeds {
		wg.Add(1)
		go func(name, u string) {
			defer wg.Done()
			hs, err := c.feed(ctx, name, u)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, name+": "+err.Error())
				return
			}
			for _, h := range hs {
				if h.Published.After(since) {
					out = append(out, h)
				}
			}
		}(fd.Name, fd.URL)
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Published.After(out[j].Published) })
	return out, errs
}

func (c *Client) feed(ctx context.Context, name, u string) ([]Headline, error) {
	body, err := c.getBody(ctx, u)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Items []struct {
			Title string `xml:"title"`
			Date  string `xml:"pubDate"`
			Desc  string `xml:"description"`
		} `xml:"channel>item"`
	}
	if err := xml.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	var out []Headline
	for _, it := range doc.Items {
		t := parseFeedTime(it.Date)
		if t.IsZero() || strings.TrimSpace(it.Title) == "" {
			continue
		}
		out = append(out, Headline{Source: name, Title: clean(it.Title, 200), Summary: clean(it.Desc, 220), Published: t})
	}
	return out, nil
}

func clean(s string, n int) string {
	s = html.UnescapeString(tagRe.ReplaceAllString(html.UnescapeString(s), " "))
	return truncate(strings.TrimSpace(spaceRe.ReplaceAllString(s, " ")), n)
}

func parseFeedTime(s string) time.Time {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST", time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// ---------- Binance announcements ----------

// Announcement is one Binance announcement.
type Announcement struct {
	Catalog  string    `json:"catalog"`
	Title    string    `json:"title"`
	Code     string    `json:"code"`
	Released time.Time `json:"released"`
}

// Binance announcement catalogs.
const (
	CatalogDelisting  = 161
	CatalogLatestNews = 49
)

// BinanceAnnouncements returns the newest n announcements in a catalog.
func (c *Client) BinanceAnnouncements(ctx context.Context, catalog, n int) ([]Announcement, error) {
	var v struct {
		Data struct {
			Catalogs []struct {
				Name     string `json:"catalogName"`
				Articles []struct {
					Title    string `json:"title"`
					Code     string `json:"code"`
					Released int64  `json:"releaseDate"`
				} `json:"articles"`
			} `json:"catalogs"`
		} `json:"data"`
	}
	u := "https://www.binance.com/bapi/composite/v1/public/cms/article/list/query?type=1&pageNo=1&pageSize=" + strconv.Itoa(n) + "&catalogId=" + strconv.Itoa(catalog)
	if err := c.getJSON(ctx, u, &v); err != nil {
		return nil, err
	}
	var out []Announcement
	for _, cat := range v.Data.Catalogs {
		for _, a := range cat.Articles {
			out = append(out, Announcement{Catalog: cat.Name, Title: a.Title, Code: a.Code, Released: time.UnixMilli(a.Released)})
		}
	}
	return out, nil
}

// Delisting is a Binance spot delisting of one or more tokens.
type Delisting struct {
	Coins     []string  `json:"coins"`
	Date      string    `json:"date"`
	Title     string    `json:"title"`
	Announced time.Time `json:"announced"`
}

var (
	delistRe   = regexp.MustCompile(`^Binance Will Delist (.+?) on (\d{4}-\d{2}-\d{2})`)
	delistSep  = regexp.MustCompile(`\s*(?:,|&|\band\b)\s*`)
	delistCoin = regexp.MustCompile(`^[A-Z0-9]{2,12}$`)
)

// SpotDelistings picks the spot token delistings ("Binance Will Delist X, Y
// on DATE") out of the announcements. Futures, margin and Alpha removals
// and pair removals do not delist the token from spot and are left out.
func SpotDelistings(anns []Announcement) []Delisting {
	var out []Delisting
	for _, a := range anns {
		m := delistRe.FindStringSubmatch(strings.TrimSpace(a.Title))
		if m == nil {
			continue
		}
		d := Delisting{Date: m[2], Title: a.Title, Announced: a.Released}
		for _, part := range delistSep.Split(m[1], -1) {
			if f := strings.Fields(part); len(f) > 0 && delistCoin.MatchString(f[0]) {
				d.Coins = append(d.Coins, f[0])
			}
		}
		if len(d.Coins) > 0 {
			out = append(out, d)
		}
	}
	return out
}

// ---------- spot pair removals ----------

var (
	pairNoticeRe = regexp.MustCompile(`^Notice of Removal of Spot Trading Pairs\D*(\d{4}-\d{2}-\d{2})`)
	pairRe       = regexp.MustCompile(`\b([A-Z0-9]{2,15})/([A-Z]{3,5})\b`)
)

// PairRemovals reads the bodies of recent "Notice of Removal of Spot Trading
// Pairs" announcements: their titles name no coins. A removed COIN/quote
// pair (the pair the firm trades) is returned as a delisting for the firm.
// Notices whose body could not be read are returned in unread, so a failed
// fetch is not mistaken for a notice that removes none of the firm's pairs.
func (c *Client) PairRemovals(ctx context.Context, anns []Announcement, within time.Duration) (out []Delisting, unread []string) {
	for _, a := range anns {
		m := pairNoticeRe.FindStringSubmatch(a.Title)
		if m == nil || a.Code == "" || time.Since(a.Released) > within {
			continue
		}
		var v struct {
			Data struct {
				Body string `json:"body"`
			} `json:"data"`
		}
		if err := c.getJSON(ctx, "https://www.binance.com/bapi/composite/v1/public/cms/article/detail/query?articleCode="+url.QueryEscape(a.Code), &v); err != nil || strings.TrimSpace(v.Data.Body) == "" {
			why := "empty body"
			if err != nil {
				why = truncate(err.Error(), 120)
			}
			unread = append(unread, fmt.Sprintf("%s (released %s): body could not be read (%s)", a.Title, a.Released.Format("2006-01-02"), why))
			continue
		}
		if d := ParsePairRemoval(a, m[1], v.Data.Body, c.quote); d != nil {
			out = append(out, *d)
		}
	}
	return out, unread
}

// SpotStatus is Binance's trading status for each coin's pair against the
// quote: TRADING, BREAK (halted or removed) and so on, or "not listed".
func (c *Client) SpotStatus(ctx context.Context, coins []string) (map[string]string, error) {
	if len(coins) == 0 {
		return map[string]string{}, nil
	}
	syms := make([]string, len(coins))
	for i, coin := range coins {
		syms[i] = c.Symbol(coin)
	}
	list, _ := json.Marshal(syms)
	var v struct {
		Symbols []struct {
			Symbol string `json:"symbol"`
			Status string `json:"status"`
		} `json:"symbols"`
	}
	if err := c.binance(ctx, "/api/v3/exchangeInfo", url.Values{"symbols": {string(list)}}, &v); err != nil {
		return nil, err
	}
	bySym := map[string]string{}
	for _, s := range v.Symbols {
		bySym[s.Symbol] = s.Status
	}
	out := map[string]string{}
	for _, coin := range coins {
		out[coin] = "not listed"
		if st, ok := bySym[c.Symbol(coin)]; ok {
			out[coin] = st
		}
	}
	return out, nil
}

// ParsePairRemoval picks the COIN/quote pairs out of a pair-removal notice.
func ParsePairRemoval(a Announcement, date, body, quote string) *Delisting {
	seen := map[string]bool{}
	d := &Delisting{Date: date, Announced: a.Released}
	for _, m := range pairRe.FindAllStringSubmatch(tagRe.ReplaceAllString(body, " "), -1) {
		if m[2] == quote && !seen[m[1]] {
			seen[m[1]] = true
			d.Coins = append(d.Coins, m[1])
		}
	}
	if len(d.Coins) == 0 {
		return nil
	}
	d.Title = fmt.Sprintf("%s: removes %s/%s", a.Title, strings.Join(d.Coins, "/"+quote+", "), quote)
	return d
}
