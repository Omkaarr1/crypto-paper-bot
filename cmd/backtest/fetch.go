package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"cryptofirm/internal/market"
)

// offline makes every fetch use the cache as it is, however old.
var offline bool

// fetchHistory returns hourly candles from start to now for a coin, cached as
// JSON under dir so repeated runs do not hit Binance again.
func fetchHistory(ctx context.Context, cl *market.Client, dir, coin string, start time.Time) ([]market.Candle, error) {
	path := filepath.Join(dir, coin+"-1h.json")
	if b, err := os.ReadFile(path); err == nil {
		var cs []market.Candle
		if json.Unmarshal(b, &cs) == nil && len(cs) > 0 && (offline || time.Since(cs[len(cs)-1].OpenTime) < 6*time.Hour) {
			return cs, nil
		}
	}
	var out []market.Candle
	from := start
	for {
		cs, err := cl.KlinesFrom(ctx, cl.Symbol(coin), "1h", from, 1000)
		if err != nil {
			return nil, err
		}
		if len(cs) == 0 {
			break
		}
		out = append(out, cs...)
		last := cs[len(cs)-1].OpenTime
		if len(cs) < 1000 || time.Since(last) < 2*time.Hour {
			break
		}
		from = last.Add(time.Hour)
		time.Sleep(150 * time.Millisecond)
	}
	// Drop the still-open candle.
	if n := len(out); n > 0 && time.Since(out[n-1].OpenTime) < time.Hour {
		out = out[:n-1]
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: no candles", coin)
	}
	b, _ := json.Marshal(out)
	os.MkdirAll(dir, 0o755)
	return out, os.WriteFile(path, b, 0o644)
}

const futuresBase = "https://fapi.binance.com"

func getJSON(ctx context.Context, u string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d: %.200s", u, resp.StatusCode, b)
	}
	return json.Unmarshal(b, v)
}

// fetchPerp returns hourly candles of the coin's USDT perpetual from start,
// cached as <coin>PERP-1h.json.
func fetchPerp(ctx context.Context, dir, coin string, start time.Time) ([]market.Candle, error) {
	path := filepath.Join(dir, coin+"PERP-1h.json")
	if b, err := os.ReadFile(path); err == nil {
		var cs []market.Candle
		if json.Unmarshal(b, &cs) == nil && len(cs) > 0 && (offline || time.Since(cs[len(cs)-1].OpenTime) < 6*time.Hour) {
			return cs, nil
		}
	}
	var out []market.Candle
	from := start
	for {
		q := url.Values{"symbol": {coin + "USDT"}, "interval": {"1h"}, "startTime": {strconv.FormatInt(from.UnixMilli(), 10)}, "limit": {"1500"}}
		var raw [][]any
		if err := getJSON(ctx, futuresBase+"/fapi/v1/klines?"+q.Encode(), &raw); err != nil {
			return nil, err
		}
		for _, k := range raw {
			f := func(i int) float64 { v, _ := strconv.ParseFloat(k[i].(string), 64); return v }
			out = append(out, market.Candle{OpenTime: time.UnixMilli(int64(k[0].(float64))), Open: f(1), High: f(2), Low: f(3), Close: f(4), Volume: f(5), QuoteVolume: f(7)})
		}
		if len(raw) < 1500 {
			break
		}
		from = out[len(out)-1].OpenTime.Add(time.Hour)
		time.Sleep(150 * time.Millisecond)
	}
	if n := len(out); n > 0 && time.Since(out[n-1].OpenTime) < time.Hour {
		out = out[:n-1]
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s perp: no candles", coin)
	}
	b, _ := json.Marshal(out)
	return out, os.WriteFile(path, b, 0o644)
}

// fundingPoint is one settled perpetual funding rate (fraction per 8h).
type fundingPoint struct {
	Time time.Time `json:"time"`
	Rate float64   `json:"rate"`
}

// fetchFunding returns the coin perpetual's funding history from start,
// cached as <coin>-funding.json.
func fetchFunding(ctx context.Context, dir, coin string, start time.Time) ([]fundingPoint, error) {
	path := filepath.Join(dir, coin+"-funding.json")
	if b, err := os.ReadFile(path); err == nil {
		var fs []fundingPoint
		if json.Unmarshal(b, &fs) == nil && len(fs) > 0 && (offline || time.Since(fs[len(fs)-1].Time) < 12*time.Hour) {
			return fs, nil
		}
	}
	var out []fundingPoint
	from := start
	for {
		q := url.Values{"symbol": {coin + "USDT"}, "startTime": {strconv.FormatInt(from.UnixMilli(), 10)}, "limit": {"1000"}}
		var raw []struct {
			Time int64  `json:"fundingTime"`
			Rate string `json:"fundingRate"`
		}
		if err := getJSON(ctx, futuresBase+"/fapi/v1/fundingRate?"+q.Encode(), &raw); err != nil {
			return nil, err
		}
		for _, r := range raw {
			v, _ := strconv.ParseFloat(r.Rate, 64)
			out = append(out, fundingPoint{Time: time.UnixMilli(r.Time), Rate: v})
		}
		if len(raw) < 1000 {
			break
		}
		from = out[len(out)-1].Time.Add(time.Minute)
		time.Sleep(150 * time.Millisecond)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: no funding history", coin)
	}
	b, _ := json.Marshal(out)
	return out, os.WriteFile(path, b, 0o644)
}
