package firm

import (
	"context"
	"fmt"
	"time"

	"cryptofirm/internal/model"
	"cryptofirm/internal/strategy"
)

// The BTC regime sleeve of the Trend Desk runs internal/strategy's ADX regime
// switch, the winner of the BTC strategy tournament (cmd/backtest -suite btc):
// at each completed UTC day it decides long, short (paper perpetual) or cash
// for BTC, and sizes a new position by volatility targeting within its
// allocation of equity. It owns BTC in the desk book; the trend sleeve trades
// the other coins. Its positions carry no stop: they change only on the daily
// decision, exactly as tested.

type btcRegimeView struct {
	Signal    strategy.RegimeSignal `json:"signal"`
	Why       string                `json:"why"`
	DayClose  time.Time             `json:"day_close"`
	AllocPct  float64               `json:"alloc_pct"`
	SleeveINR float64               `json:"sleeve_inr"`
	Holding   string                `json:"holding"` // long, short or cash
	Action    string                `json:"action,omitempty"`
}

// btcRegimeSignal reads the sleeve's daily decision; applyBTCRegime trades
// it after the event check.
func (r *cycleRun) btcRegimeSignal() *btcRegimeView {
	f := r.f
	p := strategy.RegimeDefaults()
	v := &btcRegimeView{AllocPct: f.cfg.BTCRegimeAllocPct, Holding: "cash"}
	ctx, cancel := context.WithTimeout(r.ctx, time.Minute)
	defer cancel()
	ks, err := f.mkt.Klines(ctx, f.mkt.Symbol("BTC"), "1d", 400)
	if err != nil {
		v.Why = "daily history unavailable: " + err.Error()
		return v
	}
	now := time.Now()
	days := strategy.DailyBars(ks, now)
	sig := strategy.RegimeSeries(days, p)
	if len(sig) == 0 {
		v.Why = "no completed days"
		return v
	}
	last := sig[len(sig)-1]
	v.Signal, v.Why = last, last.Why(p)
	for i := len(ks) - 1; i >= 0; i-- {
		if end := ks[i].OpenTime.Add(24 * time.Hour); !end.After(now) {
			v.DayClose = end
			break
		}
	}
	return v
}

// btcRegimeEntry is the sleeve's new position for the event check, if the
// daily decision opens one.
func (r *cycleRun) btcRegimeEntry(v *btcRegimeView, l *Ledger) (checkItem, bool) {
	last := v.Signal
	if !last.Ready || last.Want == 0 || last.Frac < 0.05 {
		return checkItem{}, false
	}
	cur := 0
	if pos := l.Desk["BTC"]; pos != nil {
		if pos.Strategy != "btc_regime" {
			return checkItem{}, false
		}
		cur = 1
		if pos.Side == "short" {
			cur = -1
		}
	}
	if cur == last.Want {
		return checkItem{}, false
	}
	side := map[int]string{1: "long", -1: "short"}[last.Want]
	return checkItem{Coin: "BTC", Kind: "entry", Side: side, Strategy: "btc_regime", SizeINR: round2(l.Equity() * r.f.cfg.BTCRegimeAllocPct / 100 * last.Frac), Why: v.Why}, true
}

// applyBTCRegime moves the sleeve's BTC position to the signal in v; a new
// position the event check blocked is followed as a shadow trade instead.
func (r *cycleRun) applyBTCRegime(st *deskState, v *btcRegimeView, p strategy.RegimeParams, chk map[string]checkResult, sb *shadowBook) {
	f := r.f
	last := v.Signal
	l := f.book()
	v.SleeveINR = round2(l.Equity() * f.cfg.BTCRegimeAllocPct / 100)
	if res := chk["BTC|position"]; res.blocks() {
		v.Action, v.Holding = "closed early by the event check; no new position this cycle", "cash"
		return
	}
	pos := l.Desk["BTC"]
	cur := 0
	if pos != nil {
		if pos.Strategy != "btc_regime" {
			v.Action = "BTC is held by the trend sleeve; the regime sleeve waits for it to close"
			return
		}
		cur, v.Holding = 1, "long"
		if pos.Side == "short" {
			cur, v.Holding = -1, "short"
		}
	}
	if !last.Ready {
		return
	}
	act := func(line string) {
		v.Action = line
		st.Actions = append(st.Actions, "BTC regime: "+line)
	}
	exit := func(side, why string, frac float64) bool {
		o, tr, err := f.execute(r.ctx, execRequest{Coin: "BTC", Side: side, SellFraction: frac, Source: "regime_exit", Style: "standard",
			MaxSlippageBps: f.cfg.MaxSlippageBps, Note: why, ProposalID: pos.ProposalID, CycleID: r.c.ID, Book: "desk"})
		switch {
		case err != nil:
			st.Skipped = append(st.Skipped, "BTC regime exit failed: "+err.Error())
			return false
		case o.Status == "rejected":
			st.Skipped = append(st.Skipped, "BTC regime exit rejected: "+o.Reason)
			return false
		}
		f.announceFill(o, tr)
		line := fmt.Sprintf("%s BTC %.6g at %.6g (%s)", side, o.FilledQty, o.AvgPriceUSDT, why)
		if tr != nil {
			line += fmt.Sprintf(", realised %+.0f INR", tr.PnLINR)
		}
		act(line)
		return true
	}

	// A short whose notional outgrew the sleeve (the price rose against it)
	// is cut back to 90% of the sleeve, as in the backtest.
	if cur < 0 && cur == last.Want {
		if notional := pos.Qty * pos.LastINR; notional > v.SleeveINR && notional > 0 {
			exit("COVER", "deleverage: the short outgrew the sleeve", 1-0.9*v.SleeveINR/notional)
		}
		return
	}
	if cur == last.Want {
		return
	}
	if cur != 0 {
		side := "SELL"
		if cur < 0 {
			side = "COVER"
		}
		if !exit(side, "regime now "+map[int]string{1: "long", -1: "short", 0: "cash"}[last.Want], 1) {
			return
		}
		v.Holding = "cash"
	}
	if last.Want == 0 || last.Frac < 0.05 {
		return
	}
	cd := r.snap.Coins["BTC"]
	if cd == nil || cd.PriceUSDT <= 0 {
		st.Skipped = append(st.Skipped, "BTC regime: no live BTC price")
		return
	}
	l = f.book()
	sleeve := l.Equity() * f.cfg.BTCRegimeAllocPct / 100
	action, side := "BUY", "long"
	if last.Want < 0 {
		action, side = "SHORT", "short"
	}
	order := deskOrder{Coin: "BTC", Action: action, Price: cd.PriceUSDT, Size: sleeve * last.Frac, Why: v.Why,
		Strategy: "btc_regime", Origin: "btc_regime", Horizon: "until the daily regime changes",
		Rationale: fmt.Sprintf("BTC regime sleeve %s: %s. Size = %.0f%% sleeve (₹%.0f) × %.0f%% vol target / %.0f%% realised vol, capped at %.0f%%. No stop: the position changes only on the daily regime decision (tested 2018–2026: 33%% a year, 30%% max drawdown, 14 of 18 BTC down swings positive).",
			side, v.Why, f.cfg.BTCRegimeAllocPct, sleeve, p.TargetVol*100, last.Vol*100, p.MaxFrac*100),
		Checks: []model.Check{{Agent: "trend_trader", Name: "BTC regime", Result: "pass", Detail: v.Why}}}
	if res, ok := chk["BTC|entry"]; ok {
		if res.blocks() {
			r.vetoProposal(order, res)
			sb.add(&shadowTrade{Kind: "veto", Coin: "BTC", Side: side, Strategy: "btc_regime", Category: res.Category, Evidence: res.Evidence, By: res.By,
				CycleID: r.c.ID, OpenedAt: time.Now(), EntryUSDT: cd.PriceUSDT, SizeINR: order.Size, CostPct: f.roundTripCostPct()})
			act("veto " + res.line())
			return
		}
		order.Event = &res
	}
	if r.deskOpen(st, l, order) {
		v.Holding = side
		v.Action = st.Actions[len(st.Actions)-1]
	}
	return
}
