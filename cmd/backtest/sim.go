package main

import (
	"math"
	"sort"
	"time"

	"cryptofirm/internal/market"
)

// Aligned hourly bars for every coin on one shared clock. ok=false means the
// coin had no candle that hour (not listed yet, or a data gap).
type bar struct {
	O, H, L, C, QV float64
	ok             bool
}

type dataset struct {
	times []time.Time
	coins []string
	bars  map[string][]bar
	// Perpetual funding per bar (fraction per 8h, NaN when no settlement
	// that hour), keyed by the spot coin and by its perpetual (e.g. "BTC"
	// and "BTCPERP"). Shorts receive a positive rate; perpetual longs pay it.
	funding   map[string][]float64
	fundStart map[string]int
	perp      map[string]bool // coins that are perpetuals (their longs pay funding)
}

func align(hist map[string][]market.Candle) *dataset {
	var first, last time.Time
	for _, cs := range hist {
		if len(cs) == 0 {
			continue
		}
		if first.IsZero() || cs[0].OpenTime.Before(first) {
			first = cs[0].OpenTime
		}
		if t := cs[len(cs)-1].OpenTime; t.After(last) {
			last = t
		}
	}
	d := &dataset{bars: map[string][]bar{}, funding: map[string][]float64{}, fundStart: map[string]int{}, perp: map[string]bool{}}
	for t := first; !t.After(last); t = t.Add(time.Hour) {
		d.times = append(d.times, t)
	}
	idx := func(t time.Time) int { return int(t.Sub(first) / time.Hour) }
	for coin, cs := range hist {
		bs := make([]bar, len(d.times))
		for _, c := range cs {
			if i := idx(c.OpenTime); i >= 0 && i < len(bs) {
				bs[i] = bar{O: c.Open, H: c.High, L: c.Low, C: c.Close, QV: c.QuoteVolume, ok: c.Close > 0}
			}
		}
		// Forward-fill isolated gaps after listing so indicators stay continuous.
		listed := false
		for i := range bs {
			if bs[i].ok {
				listed = true
				continue
			}
			if listed && i > 0 && bs[i-1].C > 0 {
				p := bs[i-1].C
				bs[i] = bar{O: p, H: p, L: p, C: p, ok: false}
			}
		}
		d.bars[coin] = bs
		d.coins = append(d.coins, coin)
	}
	sort.Strings(d.coins)
	return d
}

// Precomputed indicator series for one coin.
type feats struct {
	c                  []float64
	emaF, emaS, emaL   []float64 // fast / slow / long EMAs of hourly closes
	atrD               []float64 // 14-day average of rolling 24h true range, as a price
	ret7, ret14, ret1d []float64 // percent returns over 7d, 14d, 24h
	volD               []float64 // daily-equivalent volatility of hourly returns over 7 days (fraction)
	rsi                []float64 // RSI(14) on hourly closes
	hh                 []float64 // highest high of the last 20 days (Donchian)
	listedAt           int
	qv24               []float64
}

func ema(x []float64, n int) []float64 {
	out := make([]float64, len(x))
	k := 2 / float64(n+1)
	var e float64
	started := false
	for i, v := range x {
		if v <= 0 {
			out[i] = e
			continue
		}
		if !started {
			e, started = v, true
		} else {
			e = v*k + e*(1-k)
		}
		out[i] = e
	}
	return out
}

func computeFeats(bs []bar, fast, slow, long int) *feats {
	n := len(bs)
	f := &feats{c: make([]float64, n), atrD: make([]float64, n), ret7: make([]float64, n), ret14: make([]float64, n),
		ret1d: make([]float64, n), volD: make([]float64, n), rsi: make([]float64, n), hh: make([]float64, n), qv24: make([]float64, n), listedAt: -1}
	for i, b := range bs {
		f.c[i] = b.C
		if f.listedAt < 0 && b.ok {
			f.listedAt = i
		}
	}
	f.emaF, f.emaS, f.emaL = ema(f.c, fast), ema(f.c, slow), ema(f.c, long)
	// Rolling 24h true range, then a 14-day mean sampled every 24h.
	tr24 := make([]float64, n)
	for i := 24; i < n; i++ {
		hi, lo := 0.0, math.Inf(1)
		for j := i - 23; j <= i; j++ {
			if bs[j].C <= 0 {
				continue
			}
			hi = math.Max(hi, bs[j].H)
			lo = math.Min(lo, bs[j].L)
		}
		pc := bs[i-24].C
		if pc <= 0 || math.IsInf(lo, 1) {
			continue
		}
		tr24[i] = math.Max(hi, pc) - math.Min(lo, pc)
	}
	for i := range bs {
		s, k := 0.0, 0
		for j := i; j >= 0 && k < 14; j -= 24 {
			if tr24[j] > 0 {
				s += tr24[j]
				k++
			}
		}
		if k >= 5 {
			f.atrD[i] = s / float64(k)
		}
	}
	pct := func(i, back int) float64 {
		if i-back < 0 || f.c[i-back] <= 0 || f.c[i] <= 0 {
			return math.NaN()
		}
		return (f.c[i]/f.c[i-back] - 1) * 100
	}
	for i := range bs {
		f.ret7[i], f.ret14[i], f.ret1d[i] = pct(i, 168), pct(i, 336), pct(i, 24)
	}
	// 7-day hourly-return volatility scaled to a day.
	r := make([]float64, n)
	for i := 1; i < n; i++ {
		if f.c[i-1] > 0 && f.c[i] > 0 {
			r[i] = math.Log(f.c[i] / f.c[i-1])
		}
	}
	var s, s2 float64
	w := 168
	for i := 1; i < n; i++ {
		s += r[i]
		s2 += r[i] * r[i]
		if i > w {
			s -= r[i-w]
			s2 -= r[i-w] * r[i-w]
		}
		if i >= w {
			m := s / float64(w)
			f.volD[i] = math.Sqrt(math.Max(s2/float64(w)-m*m, 0)) * math.Sqrt(24)
		}
	}
	// RSI(14), Wilder.
	var ag, al float64
	for i := 1; i < n; i++ {
		d := f.c[i] - f.c[i-1]
		g, l := math.Max(d, 0), math.Max(-d, 0)
		if i <= 14 {
			ag += g / 14
			al += l / 14
		} else {
			ag = (ag*13 + g) / 14
			al = (al*13 + l) / 14
		}
		if al == 0 {
			f.rsi[i] = 100
		} else {
			f.rsi[i] = 100 - 100/(1+ag/al)
		}
	}
	// 20-day highest high (excluding the current bar) and 24h quote volume.
	for i := range bs {
		hi := 0.0
		for j := i - 1; j >= 0 && j >= i-480; j-- {
			hi = math.Max(hi, bs[j].H)
		}
		f.hh[i] = hi
		qv := 0.0
		for j := i; j >= 0 && j > i-24; j-- {
			qv += bs[j].QV
		}
		f.qv24[i] = qv
	}
	return f
}

// ---------- portfolio simulator ----------

type position struct {
	coin    string
	side    int // +1 long, -1 short
	qty     float64
	entry   float64
	margin  float64 // cash set aside (notional at entry)
	stop    float64
	target  float64
	extreme float64 // highest close (long) / lowest close (short) since entry
	entryT  int
	until   int // time stop (bar index), 0 = none
	kATR    float64
	tag     string
}

type tradeRec struct {
	coin       string
	side       int
	entryT     int
	exitT      int
	pnl, pnlPc float64
	reason     string
	tag        string
}

type sim struct {
	d        *dataset
	f        map[string]*feats
	cash     float64
	pos      map[string]*position
	trades   []tradeRec
	equity   []float64
	expo     []float64
	feeRate  float64 // per side
	slipBps  float64 // per side
	fundHour float64 // short funding cost per hour as a fraction of notional
	start    int
	funded   float64 // net funding received (+) or paid (−)
}

func newSim(d *dataset, f map[string]*feats, capital float64, start int) *sim {
	return &sim{d: d, f: f, cash: capital, pos: map[string]*position{}, feeRate: 0.001, slipBps: 5, fundHour: 0.0001 / 8, start: start}
}

func (s *sim) price(coin string, t int) float64 { return s.d.bars[coin][t].C }

func (s *sim) value(t int) (eq, gross float64) {
	eq = s.cash
	for _, p := range s.pos {
		px := s.price(p.coin, t)
		eq += p.margin + float64(p.side)*p.qty*(px-p.entry)
		gross += p.qty * px
	}
	return
}

func (s *sim) open(coin string, side int, t int, notional, stop, target, kATR float64, until int, tag string) {
	px := s.price(coin, t)
	if px <= 0 || notional < 100 || notional > s.cash {
		return
	}
	fill := px * (1 + float64(side)*s.slipBps/1e4)
	fee := notional * s.feeRate
	qty := (notional - fee) / fill
	s.cash -= notional
	s.pos[coin] = &position{coin: coin, side: side, qty: qty, entry: fill, margin: qty * fill, stop: stop, target: target,
		extreme: px, entryT: t, until: until, kATR: kATR, tag: tag}
	_ = fee
}

func (s *sim) close(p *position, t int, px float64, reason string) {
	fill := px * (1 - float64(p.side)*s.slipBps/1e4)
	gross := p.margin + float64(p.side)*p.qty*(fill-p.entry)
	fee := p.qty * fill * s.feeRate
	s.cash += gross - fee
	cost := p.margin / (1 - s.feeRate) // notional committed at entry
	pnl := gross - fee - cost
	s.trades = append(s.trades, tradeRec{coin: p.coin, side: p.side, entryT: p.entryT, exitT: t, pnl: pnl, pnlPc: pnl / cost * 100, reason: reason, tag: p.tag})
	delete(s.pos, p.coin)
}

// stepStops applies stops and targets inside bar t (intrabar, worst case first).
func (s *sim) stepStops(t int) {
	for _, p := range s.pos {
		b := s.d.bars[p.coin][t]
		if b.C <= 0 {
			continue
		}
		if p.side > 0 {
			if p.stop > 0 && b.L <= p.stop {
				s.close(p, t, math.Min(b.O, p.stop), "stop")
				continue
			}
			if p.target > 0 && b.H >= p.target {
				s.close(p, t, math.Max(b.O, p.target), "target")
				continue
			}
		} else {
			if p.stop > 0 && b.H >= p.stop {
				s.close(p, t, math.Max(b.O, p.stop), "stop")
				continue
			}
			if p.target > 0 && b.L <= p.target {
				s.close(p, t, math.Min(b.O, p.target), "target")
				continue
			}
		}
		if p.until > 0 && t >= p.until {
			s.close(p, t, b.C, "time")
			continue
		}
		s.payFunding(p, t, b.C)
	}
}

// payFunding settles perpetual funding for a position over bar t: the real
// settled rate when the coin has a funding history (shorts receive a positive
// rate, perpetual longs pay it, spot longs pay nothing), otherwise shorts pay
// the 0.01%/8h baseline spread hourly.
func (s *sim) payFunding(p *position, t int, px float64) {
	fr := s.d.funding[p.coin]
	if fr != nil && t >= s.d.fundStart[p.coin] {
		rate := fr[t]
		if math.IsNaN(rate) {
			return
		}
		amt := p.qty * px * rate
		switch {
		case p.side < 0:
			s.cash += amt
			s.funded += amt
		case s.d.perp[p.coin]:
			s.cash -= amt
			s.funded -= amt
		}
		return
	}
	if p.side < 0 {
		s.cash -= p.qty * px * s.fundHour
		s.funded -= p.qty * px * s.fundHour
	}
}

// addFunding attaches a funding history to coins (the spot coin and its perp).
func (d *dataset) addFunding(fs []fundingPoint, coins ...string) {
	if len(fs) == 0 || len(d.times) == 0 {
		return
	}
	arr := make([]float64, len(d.times))
	for i := range arr {
		arr[i] = math.NaN()
	}
	first := len(arr)
	for _, f := range fs {
		i := int(f.Time.Truncate(time.Hour).Sub(d.times[0]) / time.Hour)
		if i >= 0 && i < len(arr) {
			arr[i] = f.Rate
			first = min(first, i)
		}
	}
	for _, c := range coins {
		d.funding[c] = arr
		d.fundStart[c] = first
	}
}

// trail ratchets chandelier stops after bar t closes.
func (s *sim) trail(t int) {
	for _, p := range s.pos {
		f := s.f[p.coin]
		if f == nil || p.kATR <= 0 || f.atrD[t] <= 0 {
			continue
		}
		px := f.c[t]
		if p.side > 0 {
			p.extreme = math.Max(p.extreme, px)
			if st := p.extreme - p.kATR*f.atrD[t]; st > p.stop {
				p.stop = st
			}
		} else {
			p.extreme = math.Min(p.extreme, px)
			if st := p.extreme + p.kATR*f.atrD[t]; p.stop == 0 || st < p.stop {
				p.stop = st
			}
		}
	}
}

func (s *sim) mark(t int) {
	eq, gross := s.value(t)
	s.equity = append(s.equity, eq)
	if eq > 0 {
		s.expo = append(s.expo, gross/eq)
	}
}

// ---------- statistics ----------

type stats struct {
	Name                    string
	Ret, CAGR, MaxDD, Sharp float64
	Trades                  int
	WinRate, PF, AvgWin     float64
	AvgLoss, Expo, Calmar   float64
	FeesPaidPct             float64
}

func summarize(name string, eq []float64, expo []float64, tr []tradeRec) stats {
	st := stats{Name: name, Trades: len(tr)}
	if len(eq) < 2 {
		return st
	}
	st.Ret = (eq[len(eq)-1]/eq[0] - 1) * 100
	years := float64(len(eq)) / 8760
	st.CAGR = (math.Pow(eq[len(eq)-1]/eq[0], 1/years) - 1) * 100
	peak := eq[0]
	var rs []float64
	for i, v := range eq {
		peak = math.Max(peak, v)
		st.MaxDD = math.Max(st.MaxDD, (1-v/peak)*100)
		if i > 0 {
			rs = append(rs, v/eq[i-1]-1)
		}
	}
	m, sd := meanSD(rs)
	if sd > 0 {
		st.Sharp = m / sd * math.Sqrt(8760)
	}
	if st.MaxDD > 0 {
		st.Calmar = st.CAGR / st.MaxDD
	}
	var gw, gl float64
	var nw int
	for _, x := range tr {
		if x.pnl > 0 {
			gw += x.pnl
			nw++
		} else {
			gl -= x.pnl
		}
	}
	if len(tr) > 0 {
		st.WinRate = float64(nw) / float64(len(tr)) * 100
	}
	if gl > 0 {
		st.PF = gw / gl
	}
	if nw > 0 {
		st.AvgWin = gw / float64(nw)
	}
	if len(tr)-nw > 0 {
		st.AvgLoss = gl / float64(len(tr)-nw)
	}
	if len(expo) > 0 {
		e, _ := meanSD(expo)
		st.Expo = e * 100
	}
	return st
}

func meanSD(x []float64) (float64, float64) {
	if len(x) == 0 {
		return 0, 0
	}
	var s float64
	for _, v := range x {
		s += v
	}
	m := s / float64(len(x))
	var v float64
	for _, y := range x {
		v += (y - m) * (y - m)
	}
	return m, math.Sqrt(v / float64(len(x)))
}
