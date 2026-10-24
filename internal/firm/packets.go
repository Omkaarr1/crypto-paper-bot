package firm

import (
	"fmt"
	"math"

	"cryptofirm/internal/market"
)

func topCoins(snap *market.Snapshot, n int) []string {
	if len(snap.Order) < n {
		n = len(snap.Order)
	}
	return append([]string{}, snap.Order[:n]...)
}

func sig(x float64, digits int) float64 {
	if x == 0 || math.IsNaN(x) || math.IsInf(x, 0) {
		return 0
	}
	p := math.Pow(10, float64(digits)-math.Ceil(math.Log10(math.Abs(x))))
	return math.Round(x*p) / p
}

func overview(snap *market.Snapshot) map[string]any {
	return map[string]any{
		"usdt_inr":                  snap.USDTINR,
		"fear_greed":                snap.FearGreed.Value,
		"fear_greed_label":          snap.FearGreed.Classification,
		"btc_dominance_pct":         sig(snap.Global.BTCDominance, 4),
		"eth_dominance_pct":         sig(snap.Global.ETHDominance, 4),
		"total_mcap_change_24h_pct": sig(snap.Global.MarketCapChange24, 3),
		"universe_breadth_up_24h":   breadth(snap),
		"btc_usdt":                  btcField(snap, func(c *market.CoinData) float64 { return sig(c.PriceUSDT, 6) }),
		"btc_change_24h_pct":        btcField(snap, func(c *market.CoinData) float64 { return sig(c.Change24h, 3) }),
		"snapshot_time":             snap.At.In(ist).Format("02 Jan 15:04 IST"),
	}
}

func breadth(snap *market.Snapshot) string {
	up := 0
	for _, c := range snap.Coins {
		if c.Change24h > 0 {
			up++
		}
	}
	return fmt.Sprintf("%d/%d", up, len(snap.Coins))
}

func coinPackets(snap *market.Snapshot, coins []string) []map[string]any {
	var out []map[string]any
	for _, c := range coins {
		cd := snap.Coins[c]
		if cd == nil {
			continue
		}
		// Hourly closes every 4h over the last 48h, ending with the latest price.
		spark := make([]float64, 0, 13)
		for i := len(cd.Spark) - 1; i >= 0 && len(spark) < 12; i -= 4 {
			spark = append([]float64{sig(cd.Spark[i], 6)}, spark...)
		}
		spark = append(spark, sig(cd.PriceUSDT, 7))
		lastCandle := ""
		if n := len(cd.Candles); n > 0 {
			lastCandle = cd.Candles[n-1].OpenTime.In(ist).Format("02 Jan 15:04 IST") + " (in progress)"
		}
		out = append(out, map[string]any{
			"coin": c, "price_usdt": sig(cd.PriceUSDT, 7), "price_inr": sig(cd.PriceINR, 7),
			"chg_1h_pct": sig(cd.Change1h, 3), "chg_24h_pct": sig(cd.Change24h, 3), "chg_7d_pct": sig(cd.Change7d, 3),
			"high_24h": sig(cd.High24h, 7), "low_24h": sig(cd.Low24h, 7), "dist_from_24h_high_pct": sig(cd.DistHighPct, 3),
			"rsi14_1h": sig(cd.RSI14, 3), "rsi14_4h": sig(cd.RSI4h, 3),
			"ema20_1h": sig(cd.EMA20, 7), "ema50_1h": sig(cd.EMA50, 7), "ema200_1h": sig(cd.EMA200, 7),
			"macd_hist_1h": sig(cd.MACDHist, 3), "atr14_pct_1h": sig(cd.ATRPct, 3), "volatility_24h_pct": sig(cd.Volatility, 3),
			"volume_z_1h": sig(cd.VolumeZ, 3), "quote_volume_24h_musd": sig(cd.QuoteVol24h/1e6, 4), "trend_4h": cd.Trend4h,
			"price_series_48h_every_4h_ending_now": spark, "data_issues": cd.DataIssues,
			"as_of": cd.UpdatedAt.In(ist).Format("02 Jan 15:04:05 IST"), "current_1h_candle_open": lastCandle,
		})
	}
	return out
}

func bookPackets(snap *market.Snapshot, coins []string) []map[string]any {
	var out []map[string]any
	for _, c := range coins {
		cd := snap.Coins[c]
		if cd == nil {
			continue
		}
		out = append(out, map[string]any{
			"coin": c, "spread_bps": sig(cd.SpreadBps, 3), "bid_depth_within_1pct_usdt": math.Round(cd.BidDepth1),
			"ask_depth_within_1pct_usdt": math.Round(cd.AskDepth1), "bid_depth_within_1pct_inr": math.Round(cd.BidDepth1 * snap.USDTINR),
			"quote_volume_24h_musd": sig(cd.QuoteVol24h/1e6, 4),
		})
	}
	return out
}

func screenPackets(snap *market.Snapshot, coins []string) []map[string]any {
	var out []map[string]any
	rank := map[string]int{}
	for i, c := range snap.Order {
		rank[c] = i + 1
	}
	for _, c := range coins {
		cd := snap.Coins[c]
		if cd == nil {
			continue
		}
		out = append(out, map[string]any{"coin": c, "rank": rank[c], "of": len(snap.Order), "score": math.Round(cd.Score), "signal": cd.Signal, "reasons": cd.Reasons})
	}
	return out
}

func union(a []string, b ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, xs := range append([][]string{a}, b...) {
		for _, x := range xs {
			if !seen[x] {
				seen[x] = true
				out = append(out, x)
			}
		}
	}
	return out
}

// btcField reads a BTC figure from the snapshot, or nil when BTC is missing.
func btcField(snap *market.Snapshot, get func(*market.CoinData) float64) any {
	if c := snap.Coins["BTC"]; c != nil && c.PriceUSDT > 0 {
		return get(c)
	}
	return nil
}
