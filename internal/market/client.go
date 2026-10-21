// Package market fetches public crypto market data (Binance spot, CoinGecko,
// alternative.me) and derives the indicators the research desk works from.
package market

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

var binanceBases = []string{"https://api.binance.com", "https://data-api.binance.vision"}

type Client struct {
	http  *http.Client
	quote string

	mu        sync.Mutex
	inrRate   float64
	inrAt     time.Time
	fng       FearGreed
	fngAt     time.Time
	global    Global
	globalAt  time.Time
	baseIndex int
	futSyms   map[string]futSym // coin → perpetual symbol ("" = none)
}

func NewClient(quote string) *Client {
	return &Client{http: &http.Client{Timeout: 15 * time.Second}, quote: quote, inrRate: 0}
}

func (c *Client) Symbol(coin string) string { return coin + c.quote }

func (c *Client) getJSON(ctx context.Context, rawURL string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "cryptofirm-paper-bot/1.0")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d: %s", rawURL, resp.StatusCode, truncate(string(body), 200))
	}
	return json.Unmarshal(body, v)
}

// binance tries each Binance base URL in turn, remembering the one that works.
func (c *Client) binance(ctx context.Context, path string, q url.Values, v any) error {
	c.mu.Lock()
	start := c.baseIndex
	c.mu.Unlock()
	var lastErr error
	for i := 0; i < len(binanceBases); i++ {
		idx := (start + i) % len(binanceBases)
		u := binanceBases[idx] + path
		if len(q) > 0 {
			u += "?" + q.Encode()
		}
		if err := c.getJSON(ctx, u, v); err != nil {
			lastErr = err
			if strings.Contains(err.Error(), "HTTP 400") {
				return err // a bad request will not succeed on the mirror either
			}
			continue
		}
		c.mu.Lock()
		c.baseIndex = idx
		c.mu.Unlock()
		return nil
	}
	return lastErr
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func pf(s string) float64 {
	f, _ := strconv.ParseFloat(s, 64)
	return f
}

// ---------- tickers ----------

type Ticker struct {
	Symbol      string  `json:"symbol"`
	Last        float64 `json:"last"`
	ChangePct   float64 `json:"change_pct"`
	High        float64 `json:"high"`
	Low         float64 `json:"low"`
	QuoteVolume float64 `json:"quote_volume"`
	Bid         float64 `json:"bid"`
	Ask         float64 `json:"ask"`
}

type rawTicker struct {
	Symbol             string `json:"symbol"`
	LastPrice          string `json:"lastPrice"`
	PriceChangePercent string `json:"priceChangePercent"`
	HighPrice          string `json:"highPrice"`
	LowPrice           string `json:"lowPrice"`
	QuoteVolume        string `json:"quoteVolume"`
	BidPrice           string `json:"bidPrice"`
	AskPrice           string `json:"askPrice"`
}

func (r rawTicker) parse() Ticker {
	return Ticker{Symbol: r.Symbol, Last: pf(r.LastPrice), ChangePct: pf(r.PriceChangePercent), High: pf(r.HighPrice),
		Low: pf(r.LowPrice), QuoteVolume: pf(r.QuoteVolume), Bid: pf(r.BidPrice), Ask: pf(r.AskPrice)}
}

func symbolsParam(symbols []string) string {
	b, _ := json.Marshal(symbols)
	return string(b)
}

// Tickers24h returns 24h statistics keyed by symbol. If the batch request
// fails (for example one symbol is not listed) it falls back to per-symbol
// requests so a single bad coin cannot blind the desk.
func (c *Client) Tickers24h(ctx context.Context, symbols []string) (map[string]Ticker, error) {
	out := map[string]Ticker{}
	var raw []rawTicker
	if err := c.binance(ctx, "/api/v3/ticker/24hr", url.Values{"symbols": {symbolsParam(symbols)}}, &raw); err == nil {
		for _, r := range raw {
			out[r.Symbol] = r.parse()
		}
		return out, nil
	}
	var lastErr error
	for _, s := range symbols {
		var r rawTicker
		if err := c.binance(ctx, "/api/v3/ticker/24hr", url.Values{"symbol": {s}}, &r); err != nil {
			lastErr = err
			continue
		}
		out[s] = r.parse()
	}
	if len(out) == 0 {
		return nil, lastErr
	}
	return out, nil
}

// Prices returns last trade prices keyed by symbol.
func (c *Client) Prices(ctx context.Context, symbols []string) (map[string]float64, error) {
	var raw []struct {
		Symbol string `json:"symbol"`
		Price  string `json:"price"`
	}
	if err := c.binance(ctx, "/api/v3/ticker/price", url.Values{"symbols": {symbolsParam(symbols)}}, &raw); err != nil {
		return nil, err
	}
	out := map[string]float64{}
	for _, r := range raw {
		out[r.Symbol] = pf(r.Price)
	}
	return out, nil
}

// ---------- klines ----------

type Candle struct {
	Open, High, Low, Close, Volume, QuoteVolume float64
	OpenTime                                    time.Time
}

func (c *Client) Klines(ctx context.Context, symbol, interval string, limit int) ([]Candle, error) {
	var raw [][]any
	q := url.Values{"symbol": {symbol}, "interval": {interval}, "limit": {strconv.Itoa(limit)}}
	if err := c.binance(ctx, "/api/v3/klines", q, &raw); err != nil {
		return nil, err
	}
	out := make([]Candle, 0, len(raw))
	for _, k := range raw {
		if len(k) < 8 {
			continue
		}
		s := func(i int) float64 {
			if v, ok := k[i].(string); ok {
				return pf(v)
			}
			return 0
		}
		ot, _ := k[0].(float64)
		out = append(out, Candle{OpenTime: time.UnixMilli(int64(ot)), Open: s(1), High: s(2), Low: s(3), Close: s(4), Volume: s(5), QuoteVolume: s(7)})
	}
	return out, nil
}

// KlinesFrom returns candles opening at or after start.
func (c *Client) KlinesFrom(ctx context.Context, symbol, interval string, start time.Time, limit int) ([]Candle, error) {
	var raw [][]any
	q := url.Values{"symbol": {symbol}, "interval": {interval}, "startTime": {strconv.FormatInt(start.UnixMilli(), 10)}, "limit": {strconv.Itoa(limit)}}
	if err := c.binance(ctx, "/api/v3/klines", q, &raw); err != nil {
		return nil, err
	}
	out := make([]Candle, 0, len(raw))
	for _, k := range raw {
		if len(k) < 8 {
			continue
		}
		s := func(i int) float64 {
			if v, ok := k[i].(string); ok {
				return pf(v)
			}
			return 0
		}
		ot, _ := k[0].(float64)
		out = append(out, Candle{OpenTime: time.UnixMilli(int64(ot)), Open: s(1), High: s(2), Low: s(3), Close: s(4), Volume: s(5), QuoteVolume: s(7)})
	}
	return out, nil
}

// ---------- order book ----------

type Level struct{ Price, Qty float64 }

type Book struct {
	Bids []Level `json:"bids"`
	Asks []Level `json:"asks"`
	At   time.Time
}

func (b Book) Mid() float64 {
	if len(b.Bids) == 0 || len(b.Asks) == 0 {
		return 0
	}
	return (b.Bids[0].Price + b.Asks[0].Price) / 2
}

func (b Book) SpreadBps() float64 {
	m := b.Mid()
	if m == 0 {
		return 0
	}
	return (b.Asks[0].Price - b.Bids[0].Price) / m * 1e4
}

// DepthWithin returns quote-currency liquidity within pct% of mid on each side.
func (b Book) DepthWithin(pct float64) (bid, ask float64) {
	m := b.Mid()
	for _, l := range b.Bids {
		if l.Price < m*(1-pct/100) {
			break
		}
		bid += l.Price * l.Qty
	}
	for _, l := range b.Asks {
		if l.Price > m*(1+pct/100) {
			break
		}
		ask += l.Price * l.Qty
	}
	return
}

func (c *Client) Depth(ctx context.Context, symbol string, limit int) (Book, error) {
	var raw struct {
		Bids [][]string `json:"bids"`
		Asks [][]string `json:"asks"`
	}
	q := url.Values{"symbol": {symbol}, "limit": {strconv.Itoa(limit)}}
	if err := c.binance(ctx, "/api/v3/depth", q, &raw); err != nil {
		return Book{}, err
	}
	conv := func(in [][]string) []Level {
		out := make([]Level, 0, len(in))
		for _, l := range in {
			if len(l) >= 2 {
				out = append(out, Level{Price: pf(l[0]), Qty: pf(l[1])})
			}
		}
		return out
	}
	return Book{Bids: conv(raw.Bids), Asks: conv(raw.Asks), At: time.Now()}, nil
}

// ---------- FX, sentiment, global ----------

// USDTINR returns the USDT→INR conversion rate, cached for 10 minutes. On
// failure it keeps the last known rate (or a conservative default).
func (c *Client) USDTINR(ctx context.Context) float64 {
	c.mu.Lock()
	if c.inrRate > 0 && time.Since(c.inrAt) < 10*time.Minute {
		r := c.inrRate
		c.mu.Unlock()
		return r
	}
	c.mu.Unlock()
	var raw struct {
		Tether struct {
			INR float64 `json:"inr"`
		} `json:"tether"`
	}
	err := c.getJSON(ctx, "https://api.coingecko.com/api/v3/simple/price?ids=tether&vs_currencies=inr", &raw)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil && raw.Tether.INR > 10 {
		c.inrRate, c.inrAt = raw.Tether.INR, time.Now()
	} else if c.inrRate == 0 {
		c.inrRate, c.inrAt = 88.0, time.Now().Add(-9*time.Minute) // retry soon
	}
	return c.inrRate
}

type FearGreed struct {
	Value          int    `json:"value"`
	Classification string `json:"classification"`
}

func (c *Client) FearGreed(ctx context.Context) FearGreed {
	c.mu.Lock()
	if time.Since(c.fngAt) < 30*time.Minute && c.fng.Value > 0 {
		f := c.fng
		c.mu.Unlock()
		return f
	}
	c.mu.Unlock()
	var raw struct {
		Data []struct {
			Value string `json:"value"`
			Class string `json:"value_classification"`
		} `json:"data"`
	}
	if err := c.getJSON(ctx, "https://api.alternative.me/fng/?limit=1", &raw); err == nil && len(raw.Data) > 0 {
		v, _ := strconv.Atoi(raw.Data[0].Value)
		c.mu.Lock()
		c.fng, c.fngAt = FearGreed{Value: v, Classification: raw.Data[0].Class}, time.Now()
		c.mu.Unlock()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fng
}

type Global struct {
	BTCDominance      float64 `json:"btc_dominance"`
	ETHDominance      float64 `json:"eth_dominance"`
	MarketCapChange24 float64 `json:"market_cap_change_24h"`
	TotalMarketCapUSD float64 `json:"total_market_cap_usd"`
}

func (c *Client) Global(ctx context.Context) Global {
	c.mu.Lock()
	if time.Since(c.globalAt) < 30*time.Minute && c.global.BTCDominance > 0 {
		g := c.global
		c.mu.Unlock()
		return g
	}
	c.mu.Unlock()
	var raw struct {
		Data struct {
			Pct    map[string]float64 `json:"market_cap_percentage"`
			Change float64            `json:"market_cap_change_percentage_24h_usd"`
			Total  map[string]float64 `json:"total_market_cap"`
		} `json:"data"`
	}
	if err := c.getJSON(ctx, "https://api.coingecko.com/api/v3/global", &raw); err == nil {
		c.mu.Lock()
		c.global = Global{BTCDominance: raw.Data.Pct["btc"], ETHDominance: raw.Data.Pct["eth"],
			MarketCapChange24: raw.Data.Change, TotalMarketCapUSD: raw.Data.Total["usd"]}
		c.globalAt = time.Now()
		c.mu.Unlock()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.global
}
