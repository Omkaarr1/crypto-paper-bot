package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"cryptofirm/internal/market"
)

// fetchHistory returns hourly candles from start to now for a coin, cached as
// JSON under dir so repeated runs do not hit Binance again.
func fetchHistory(ctx context.Context, cl *market.Client, dir, coin string, start time.Time) ([]market.Candle, error) {
	path := filepath.Join(dir, coin+"-1h.json")
	if b, err := os.ReadFile(path); err == nil {
		var cs []market.Candle
		if json.Unmarshal(b, &cs) == nil && len(cs) > 0 && time.Since(cs[len(cs)-1].OpenTime) < 6*time.Hour {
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
