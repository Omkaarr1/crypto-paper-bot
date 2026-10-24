package firm

import (
	"math"
	"testing"
	"time"

	"cryptofirm/internal/model"
)

// A tick records the marked book: P&L against the starting capital, today's
// P&L and each position's price and P&L, both books, largest moves first.
func TestRecordTick(t *testing.T) {
	f := newTestFirm(t)
	l := f.ledger
	l.Cash = 90000
	l.DayStartEquity = 100500
	l.Positions["ETH"] = &model.Position{Coin: "ETH", Qty: 2, CostBasisINR: 5000, AvgEntryUSDT: 26}
	l.Desk["XRP"] = &model.Position{Coin: "XRP", Qty: 100, CostBasisINR: 5000, AvgEntryUSDT: 0.5, Side: "short", Book: "desk"}
	l.mark(map[string]float64{"ETH": 30, "XRP": 0.45}, 100) // ETH long +1000; XRP short gains 5 USDT = +500
	f.recordTick(l)

	ticks, err := f.store.ListTicks(time.Now().Add(-time.Minute))
	if err != nil || len(ticks) != 1 {
		t.Fatalf("ticks: %v %v", ticks, err)
	}
	tk := ticks[0]
	near(t, "equity", tk.Equity, 90000+6000+5500, 0.01)
	near(t, "pnl", tk.PnL, 1500, 0.01)
	near(t, "day pnl", tk.DayPnL, 1000, 0.01)
	near(t, "unrealized", tk.Unrealized, 1500, 0.01)
	if len(tk.Marks) != 2 || tk.Marks[0].Coin != "ETH" || tk.Marks[1].Coin != "XRP" {
		t.Fatalf("marks must list both books, largest P&L first: %+v", tk.Marks)
	}
	if m := tk.Marks[1]; m.Side != "short" || m.Book != "desk" || m.Price != 0.45 || math.Abs(m.PnL-500) > 0.01 || math.Abs(m.PnLPct-10) > 0.01 {
		t.Fatalf("short mark: %+v", m)
	}
	if m := tk.Marks[0]; m.Side != "long" || m.Book != "committee" {
		t.Fatalf("long mark: %+v", m)
	}

	f.store.PruneLive(time.Now().Add(time.Second))
	if ticks, _ := f.store.ListTicks(time.Time{}); len(ticks) != 0 {
		t.Fatalf("prune must drop old ticks, %d left", len(ticks))
	}
}
