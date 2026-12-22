package events

import "sync"

type Event struct {
	Topic string
	Data  string
}

type Bus struct {
	mu          sync.Mutex
	subscribers map[chan Event]struct{}
}

func (b *Bus) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 8)
	b.mu.Lock()
	if b.subscribers == nil {
		b.subscribers = make(map[chan Event]struct{})
	}
	b.subscribers[ch] = struct{}{}
	b.mu.Unlock()

	return ch, func() {
		b.mu.Lock()
		if _, ok := b.subscribers[ch]; ok {
			delete(b.subscribers, ch)
			close(ch)
		}
		b.mu.Unlock()
	}
}

func (b *Bus) Publish(event Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subscribers {
		select {
		case ch <- event:
		default:
			// Disconnect lagging consumers so they can resync on reconnect.
			delete(b.subscribers, ch)
			close(ch)
		}
	}
}
