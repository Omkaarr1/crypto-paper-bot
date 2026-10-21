package market

import (
	"context"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"
)

// CoinData is everything the desk knows about one coin at snapshot time.
type CoinData struct {
	Coin          string    `json:"coin"`
	Symbol        string    `json:"symbol"`
	PriceUSDT     float64   `json:"price_usdt"`
	PriceINR      float64   `json:"price_inr"`
	Change1h      float64   `json:"change_1h"`
	Change24h     float64   `json:"change_24h"`
	Change7d      float64   `json:"change_7d"`
	High24h       float64   `json:"high_24h"`
	Low24h        float64   `json:"low_24h"`
	QuoteVol24h   float64   `json:"quote_volume_24h"`
	RSI14         float64   `json:"rsi14_1h"`
	RSI4h         float64   `json:"rsi14_4h"`
	EMA20         float64   `json:"ema20_1h"`
	EMA50         float64   `json:"ema50_1h"`
	EMA200        float64   `json:"ema200_1h"`
	MACDHist      float64   `json:"macd_hist_1h"`
	ATRPct        float64   `json:"atr14_pct_1h"`
	Volatility    float64   `json:"volatility_24h_pct"`
	VolumeZ       float64   `json:"volume_z_1h"`
	Trend4h       string    `json:"trend_4h"`
	DistHighPct   float64   `json:"dist_from_24h_high_pct"`
	SpreadBps     float64   `json:"spread_bps"`
	BidDepth1     float64   `json:"bid_depth_1pct_usdt"`
	AskDepth1     float64   `json:"ask_depth_1pct_usdt"`
	RelStrength7d float64   `json:"rel_strength_7d"`
	Score         float64   `json:"score"`
	Signal        string    `json:"signal"`
	Reasons       []string  `json:"reasons"`
	Spark         []float64 `json:"spark"`
	Returns       []float64 `json:"-"`
	Candles       []Candle  `json:"-"`
	DataIssues    []string  `json:"data_issues,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type Snapshot struct {
	At        time.Time            `json:"at"`
	USDTINR   float64              `json:"usdt_inr"`
	FearGreed FearGreed            `json:"fear_greed"`
	Global    Global               `json:"global"`
	Coins     map[string]*CoinData `json:"coins"`
	Order     []string             `json:"order"` // coins ranked by screener score
	Issues    []string             `json:"issues"`
}

// BuildSnapshot fetches and analyses every coin in the universe.
func (c *Client) BuildSnapshot(ctx context.Context, coins []string) (*Snapshot, error) {
	snap := &Snapshot{At: time.Now(), Coins: map[string]*CoinData{}}
	snap.USDTINR = c.USDTINR(ctx)
	snap.FearGreed = c.FearGreed(ctx)
	snap.Global = c.Global(ctx)

	symbols := make([]string, len(coins))
	for i, coin := range coins {
		symbols[i] = c.Symbol(coin)
	}
	tickers, err := c.Tickers24h(ctx, symbols)
	if err != nil {
		return nil, fmt.Errorf("tickers: %w", err)
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for _, coin := range coins {
		t, ok := tickers[c.Symbol(coin)]
		if !ok {
			snap.Issues = append(snap.Issues, coin+": no ticker returned (not listed?)")
			continue
		}
		wg.Add(1)
		go func(coin string, t Ticker) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			cd, err := c.analyse(ctx, coin, t, snap.USDTINR)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				snap.Issues = append(snap.Issues, coin+": "+err.Error())
				return
			}
			snap.Coins[coin] = cd
		}(coin, t)
	}
	wg.Wait()
	if len(snap.Coins) == 0 {
		return nil, fmt.Errorf("no coin data available: %v", snap.Issues)
	}
	for coin, cd := range snap.Coins {
		score(cd, snap.Coins["BTC"])
		snap.Order = append(snap.Order, coin)
	}
	sort.Slice(snap.Order, func(i, j int) bool { return snap.Coins[snap.Order[i]].Score > snap.Coins[snap.Order[j]].Score })
	return snap, nil
}

func (c *Client) analyse(ctx context.Context, coin string, t Ticker, inr float64) (*CoinData, error) {
	sym := c.Symbol(coin)
	h1, err := c.Klines(ctx, sym, "1h", 220)
	if err != nil {
		return nil, fmt.Errorf("1h klines: %w", err)
	}
	h4, err := c.Klines(ctx, sym, "4h", 120)
	if err != nil {
		return nil, fmt.Errorf("4h klines: %w", err)
	}
	book, err := c.Depth(ctx, sym, 100)
	if err != nil {
		return nil, fmt.Errorf("depth: %w", err)
	}
	if len(h1) < 60 || len(h4) < 30 {
		return nil, fmt.Errorf("insufficient history (%d×1h, %d×4h)", len(h1), len(h4))
	}
	closes := closesOf(h1)
	closes4 := closesOf(h4)
	last := t.Last
	cd := &CoinData{
		Coin: coin, Symbol: sym, PriceUSDT: last, PriceINR: last * inr,
		Change24h: t.ChangePct, High24h: t.High, Low24h: t.Low, QuoteVol24h: t.QuoteVolume,
		UpdatedAt: time.Now(),
	}
	cd.Change1h = pctChange(closes[len(closes)-2], last)
	if m5, err := c.Klines(ctx, sym, "5m", 14); err == nil {
		if chg, ok := Change60m(m5, last, time.Now()); ok {
			cd.Change1h = chg
		}
	}
	if len(closes) > 168 {
		cd.Change7d = pctChange(closes[len(closes)-169], last)
	}
	cd.RSI14 = RSI(closes, 14)
	cd.RSI4h = RSI(closes4, 14)
	cd.EMA20 = last1(EMA(closes, 20))
	cd.EMA50 = last1(EMA(closes, 50))
	cd.EMA200 = last1(EMA(closes, 200))
	cd.MACDHist = MACDHist(closes)
	cd.ATRPct = ATR(h1, 14) / last * 100
	cd.Returns = returns(closes)
	cd.Candles = h1
	if n := len(cd.Returns); n >= 24 {
		cd.Volatility = stdev(cd.Returns[n-24:]) * 100
	}
	cd.VolumeZ = VolumeZ(h1, 48, time.Now())
	e20, e50 := last1(EMA(closes4, 20)), last1(EMA(closes4, 50))
	switch {
	case closes4[len(closes4)-1] > e20 && e20 > e50:
		cd.Trend4h = "up"
	case closes4[len(closes4)-1] < e20 && e20 < e50:
		cd.Trend4h = "down"
	default:
		cd.Trend4h = "sideways"
	}
	if t.High > 0 {
		cd.DistHighPct = (last - t.High) / t.High * 100
	}
	cd.SpreadBps = book.SpreadBps()
	cd.BidDepth1, cd.AskDepth1 = book.DepthWithin(1)
	start := len(closes) - 48
	if start < 0 {
		start = 0
	}
	cd.Spark = append([]float64{}, closes[start:]...)
	cd.DataIssues = dataQuality(h1, last)
	return cd, nil
}

// score is the quant desk's deterministic long-setup screener (0–100). It
// blends continuous, volatility-normalised features so coins are ranked
// rather than bucketed: trend strength, EMA alignment, risk-adjusted
// momentum, relative strength versus BTC, MACD, RSI positioning, volume and
// liquidity.
func score(cd *CoinData, btc *CoinData) {
	var reasons []string
	raw := 0.0
	add := func(v float64, why string) {
		if math.Abs(v) < 0.01 {
			return
		}
		raw += v
		reasons = append(reasons, fmt.Sprintf("%+.2f %s", v, why))
	}
	clamp := func(x, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, x)) }
	atr := math.Max(cd.ATRPct, 0.05)
	dailyVol := math.Max(cd.Volatility*math.Sqrt(24), 0.3)
	p := cd.PriceUSDT

	if cd.EMA50 > 0 {
		d := (p/cd.EMA50 - 1) * 100 / atr
		add(0.30*clamp(d, -4, 4), fmt.Sprintf("trend strength (%.1f ATR from 1h EMA50)", d))
		a := (cd.EMA20/cd.EMA50 - 1) * 100 / atr
		add(0.30*clamp(a, -4, 4), fmt.Sprintf("EMA20/EMA50 alignment (%.1f ATR)", a))
	}
	switch cd.Trend4h {
	case "up":
		add(0.6, "4h uptrend")
	case "down":
		add(-0.6, "4h downtrend")
	}
	m24 := cd.Change24h / dailyVol
	add(0.35*clamp(m24, -3, 3), fmt.Sprintf("risk-adjusted 24h momentum (%.1fσ)", m24))
	m7 := cd.Change7d / (dailyVol * math.Sqrt(7))
	add(0.35*clamp(m7, -3, 3), fmt.Sprintf("risk-adjusted 7d momentum (%.1fσ)", m7))
	if btc != nil && btc.Coin != cd.Coin {
		cd.RelStrength7d = cd.Change7d - btc.Change7d
		rs := cd.RelStrength7d / (dailyVol * math.Sqrt(7))
		add(0.30*clamp(rs, -3, 3), fmt.Sprintf("7d relative strength vs BTC (%+.1f%%)", cd.RelStrength7d))
	}
	md := cd.MACDHist / p * 100 / atr
	add(0.25*clamp(md*10, -2, 2), "MACD histogram")
	switch {
	case cd.RSI14 > 78:
		add(-0.7, fmt.Sprintf("RSI %.0f overbought", cd.RSI14))
	case cd.RSI14 >= 50 && cd.RSI14 <= 68:
		add(0.3, fmt.Sprintf("RSI %.0f in momentum zone", cd.RSI14))
	case cd.RSI14 < 30:
		add(0.2, fmt.Sprintf("RSI %.0f oversold (mean-reversion)", cd.RSI14))
	}
	add(0.10*clamp(cd.VolumeZ, -2, 3), fmt.Sprintf("volume z %.1f", cd.VolumeZ))
	if cd.QuoteVol24h < 5_000_000 {
		add(-1.0, "thin 24h volume")
	}
	if cd.SpreadBps > 10 {
		add(-0.3, "wide spread")
	}
	if m24 > 3 {
		add(-0.5, "extended after an outsized 24h move")
	}
	cd.Score = math.Round(1000/(1+math.Exp(-0.8*raw))) / 10
	cd.Reasons = reasons
	switch {
	case cd.Score >= 70:
		cd.Signal = "strong_long"
	case cd.Score >= 57:
		cd.Signal = "long"
	case cd.Score <= 35:
		cd.Signal = "avoid"
	default:
		cd.Signal = "neutral"
	}
}

func dataQuality(h1 []Candle, last float64) []string {
	var issues []string
	for i := 1; i < len(h1); i++ {
		if gap := h1[i].OpenTime.Sub(h1[i-1].OpenTime); gap > 61*time.Minute {
			issues = append(issues, fmt.Sprintf("gap of %s in 1h candles at %s", gap, h1[i].OpenTime.Format(time.RFC3339)))
		}
	}
	if age := time.Since(h1[len(h1)-1].OpenTime); age > 2*time.Hour {
		issues = append(issues, "latest candle is stale ("+age.Round(time.Minute).String()+")")
	}
	if c := h1[len(h1)-1].Close; c > 0 && math.Abs(last-c)/c > 0.05 {
		issues = append(issues, "ticker deviates >5% from latest candle close")
	}
	return issues
}

// Correlations returns pairwise Pearson correlations of recent 1h returns,
// matched hour for hour.
func Correlations(snap *Snapshot, coins []string, window int) map[string]map[string]float64 {
	out := map[string]map[string]float64{}
	for _, a := range coins {
		ca := snap.Coins[a]
		if ca == nil {
			continue
		}
		out[a] = map[string]float64{}
		for _, b := range coins {
			cb := snap.Coins[b]
			if cb == nil || a == b {
				continue
			}
			al := Align(map[string]map[int64]float64{a: HourlyReturns(ca.Candles), b: HourlyReturns(cb.Candles)})
			out[a][b] = math.Round(pearson(tail(al[a], window), tail(al[b], window))*100) / 100
		}
	}
	return out
}

// HourlyReturns maps each candle's open time to its close-to-close return.
func HourlyReturns(cs []Candle) map[int64]float64 {
	out := make(map[int64]float64, len(cs))
	for i := 1; i < len(cs); i++ {
		if p := cs[i-1].Close; p > 0 {
			out[cs[i].OpenTime.Unix()] = cs[i].Close/p - 1
		}
	}
	return out
}

// Align keeps only the hours every series shares, in time order. Coins whose
// candles were fetched at different moments (the risk desk refreshes the
// proposal coins) are then compared hour for hour, never one bar apart.
func Align(series map[string]map[int64]float64) map[string][]float64 {
	var common map[int64]bool
	for _, s := range series {
		if common == nil {
			common = make(map[int64]bool, len(s))
			for t := range s {
				common[t] = true
			}
			continue
		}
		for t := range common {
			if _, ok := s[t]; !ok {
				delete(common, t)
			}
		}
	}
	times := make([]int64, 0, len(common))
	for t := range common {
		times = append(times, t)
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	out := make(map[string][]float64, len(series))
	for c, s := range series {
		v := make([]float64, len(times))
		for i, t := range times {
			v[i] = s[t]
		}
		out[c] = v
	}
	return out
}

func tail(x []float64, n int) []float64 {
	if len(x) <= n {
		return x
	}
	return x[len(x)-n:]
}

// Change60m is the move over the last 60 minutes, priced from the 5-minute
// candle that opened closest to an hour ago. The previous hourly close is
// anywhere from 0 to 60 minutes old, so it is only the fallback.
func Change60m(m5 []Candle, last float64, now time.Time) (float64, bool) {
	ref := now.Add(-time.Hour)
	best := -1
	for i, k := range m5 {
		if best < 0 || k.OpenTime.Sub(ref).Abs() < m5[best].OpenTime.Sub(ref).Abs() {
			best = i
		}
	}
	if best < 0 || m5[best].Open <= 0 || m5[best].OpenTime.Sub(ref).Abs() > 5*time.Minute {
		return 0, false
	}
	return pctChange(m5[best].Open, last), true
}
