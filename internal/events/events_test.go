package events

import (
	"sync"
	"testing"
)

func TestBusFansOutAndUnsubscribes(t *testing.T) {
	var bus Bus
	first, stopFirst := bus.Subscribe()
	second, stopSecond := bus.Subscribe()
	want := Event{Topic: "chat", Data: "hello"}
	bus.Publish(want)
	for _, ch := range []<-chan Event{first, second} {
		if got := <-ch; got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	}
	stopFirst()
	stopFirst()
	if _, ok := <-first; ok {
		t.Fatal("unsubscribed channel remains open")
	}
	bus.Publish(want)
	if got := <-second; got != want {
		t.Fatalf("remaining subscriber got %+v, want %+v", got, want)
	}
	stopSecond()
}

func TestBusDoesNotBlockOnFullSubscriber(t *testing.T) {
	var bus Bus
	ch, stop := bus.Subscribe()
	defer stop()
	for i := 0; i < cap(ch)+1; i++ {
		bus.Publish(Event{Data: "message"})
	}
	if got := len(ch); got != cap(ch) {
		t.Fatalf("queued %d events, want %d", got, cap(ch))
	}
}

func TestBusConcurrentPublishAndUnsubscribe(t *testing.T) {
	var bus Bus
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ch, stop := bus.Subscribe()
			bus.Publish(Event{Topic: "chat"})
			stop()
			stop()
			for range ch {
			}
		}()
	}
	wg.Wait()
}

func TestFullSubscriberDisconnectsForResync(t *testing.T) {
	var bus Bus
	slow, stop := bus.Subscribe()
	defer stop()
	for range cap(slow) + 1 {
		bus.Publish(Event{Topic: "chat"})
	}
	for range cap(slow) {
		<-slow
	}
	select {
	case _, ok := <-slow:
		if ok {
			t.Fatal("subscriber still receiving after overflow")
		}
	default:
		t.Fatal("subscriber cannot detect a missed update")
	}
}
