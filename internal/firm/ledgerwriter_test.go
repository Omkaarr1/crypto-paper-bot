package firm

import (
	"context"
	"testing"
	"time"
)

// Saves under the ledger lock are queued; the last one reaches the store,
// and shutdown flushes whatever is pending.
func TestLedgerWriterStoresLatestSnapshot(t *testing.T) {
	f := newTestFirm(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.startLedgerWriter(ctx)
	for i := 1; i <= 50; i++ {
		f.ledgerMu.Lock()
		f.ledger.Cash = float64(i)
		f.saveLedgerLocked()
		f.ledgerMu.Unlock()
	}
	cancel()
	f.Wait()
	var l Ledger
	if ok, err := f.store.GetState("ledger", &l); !ok || err != nil || l.Cash != 50 {
		t.Fatalf("stored cash %v (ok %v, err %v), want the last snapshot, 50", l.Cash, ok, err)
	}
	// After shutdown a save is stored at once.
	f.ledgerMu.Lock()
	f.ledger.Cash = 51
	f.saveLedgerLocked()
	f.ledgerMu.Unlock()
	deadline := time.Now().Add(time.Second)
	for f.store.GetState("ledger", &l); l.Cash != 51 && time.Now().Before(deadline); f.store.GetState("ledger", &l) {
		time.Sleep(10 * time.Millisecond)
	}
	if l.Cash != 51 {
		t.Fatalf("a save after shutdown must be stored, got %v", l.Cash)
	}
}
