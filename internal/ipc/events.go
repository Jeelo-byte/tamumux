package ipc

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
)

// EventBus broadcasts redacted control events to all subscribed GUI, TUI, and CLI listeners.
type EventBus struct {
	mu          sync.RWMutex
	seq         atomic.Int64
	subscribers map[uint64]chan api.ControlEvent
	nextID      uint64
}

func NewEventBus() *EventBus {
	return &EventBus{
		subscribers: make(map[uint64]chan api.ControlEvent),
	}
}

func (b *EventBus) Publish(eventType string, summary string, payload interface{}) api.ControlEvent {
	ev := api.ControlEvent{
		Sequence:  b.seq.Add(1),
		Type:      eventType,
		Timestamp: time.Now().UTC(),
		Summary:   summary,
		Payload:   payload,
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, ch := range b.subscribers {
		select {
		case ch <- ev:
		default:
			// Slow subscriber: drop oldest and enqueue newest so control plane never blocks.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- ev:
			default:
			}
		}
	}
	return ev
}

func (b *EventBus) Subscribe() (<-chan api.ControlEvent, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	id := b.nextID
	ch := make(chan api.ControlEvent, 64)
	b.subscribers[id] = ch
	unsub := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if c, ok := b.subscribers[id]; ok {
			delete(b.subscribers, id)
			close(c)
		}
	}
	return ch, unsub
}
