package firm

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"cryptofirm/internal/store"
)

// ledgerWriter stores ledger snapshots outside ledgerMu. The monitor marks
// the book every pass; with the store on a network database a save is a
// round trip, and holding the ledger lock through it would stall trading and
// every view that reads the book. A snapshot is taken under the lock (CPU
// only); the writer stores the latest one and skips any it never got to.
type ledgerWriter struct {
	st     *store.Store
	onErr  func(error)
	mu     sync.Mutex
	next   []byte
	closed bool
	wake   chan struct{}
	done   chan struct{}
}

func (f *Firm) startLedgerWriter(ctx context.Context) {
	w := &ledgerWriter{st: f.store, onErr: func(err error) { f.storeErr("the ledger", err) }, wake: make(chan struct{}, 1), done: make(chan struct{})}
	f.ledgerMu.Lock()
	f.ledgerW = w
	f.ledgerMu.Unlock()
	go func() {
		defer close(w.done)
		for {
			select {
			case <-w.wake:
				w.flush(false)
			case <-ctx.Done():
				w.flush(true)
				return
			}
		}
	}()
}

// put queues a snapshot; after shutdown it stores it at once.
func (w *ledgerWriter) put(b []byte) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		w.save(b)
		return
	}
	w.next = b
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *ledgerWriter) flush(last bool) {
	w.mu.Lock()
	b := w.next
	w.next, w.closed = nil, last
	w.mu.Unlock()
	if b == nil {
		return
	}
	if err := w.save(b); err != nil && !last {
		// Keep the snapshot unless a newer one arrived, and try again shortly.
		w.mu.Lock()
		if w.next == nil {
			w.next = b
		}
		w.mu.Unlock()
		time.AfterFunc(5*time.Second, func() {
			select {
			case w.wake <- struct{}{}:
			default:
			}
		})
	}
}

// save stores a snapshot (once more on failure) and reports an error.
func (w *ledgerWriter) save(b []byte) error {
	err := w.st.SetStateJSON("ledger", b)
	if err != nil {
		err = w.st.SetStateJSON("ledger", b)
	}
	if err != nil && w.onErr != nil {
		w.onErr(err)
	}
	return err
}

// saveLedgerLocked saves the ledger; the caller holds ledgerMu. Before Start
// (and in tests) it writes inline.
func (f *Firm) saveLedgerLocked() {
	if f.ledgerW == nil {
		f.store.SetState("ledger", f.ledger)
		return
	}
	if b, err := json.Marshal(f.ledger); err == nil {
		f.ledgerW.put(b)
	}
}

// Wait blocks, after the firm's context ends, until the last ledger
// snapshot is stored (at most 10 s).
func (f *Firm) Wait() {
	f.ledgerMu.Lock()
	w := f.ledgerW
	f.ledgerMu.Unlock()
	if w == nil {
		return
	}
	select {
	case <-w.done:
	case <-time.After(10 * time.Second):
	}
}
