// Package events is a small in-process pub/sub used to stream live firm
// activity to dashboard clients over server-sent events.
package events

import "sync"

type Msg struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

type Bus struct {
	mu   sync.Mutex
	subs map[chan Msg]struct{}
}

func NewBus() *Bus { return &Bus{subs: map[chan Msg]struct{}{}} }

func (b *Bus) Subscribe() chan Msg {
	ch := make(chan Msg, 256)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch
}

func (b *Bus) Unsubscribe(ch chan Msg) {
	b.mu.Lock()
	delete(b.subs, ch)
	b.mu.Unlock()
	close(ch)
}

// Publish never blocks: a slow subscriber drops messages rather than
// stalling the trading pipeline.
func (b *Bus) Publish(typ string, data any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		select {
		case ch <- Msg{Type: typ, Data: data}:
		default:
		}
	}
}
