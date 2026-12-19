package agent

import (
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestBroker_FanOut(t *testing.T) {
	b := NewBroker(8)
	const n = 5
	chans := make([]<-chan Event, n)
	cancels := make([]func(), n)
	for i := range chans {
		chans[i], cancels[i] = b.Subscribe()
	}
	defer func() {
		for _, c := range cancels {
			c()
		}
	}()

	b.Publish(Event{Kind: EventFinal, Text: "hi"})
	for i, ch := range chans {
		select {
		case ev := <-ch:
			if ev.Kind != EventFinal || ev.Text != "hi" {
				t.Fatalf("sub %d: got %+v", i, ev)
			}
		case <-time.After(time.Second):
			t.Fatalf("sub %d: no event", i)
		}
	}
}

func TestBroker_SlowSubscriberDropsWithoutBlocking(t *testing.T) {
	b := NewBroker(2)
	_, cancelSlow := b.Subscribe()
	fast, cancelFast := b.Subscribe()
	defer cancelSlow()
	defer cancelFast()

	const total = 50
	done := make(chan struct{})
	go func() {
		for i := 0; i < total; i++ {
			b.Publish(Event{Kind: EventToken, Iter: i})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Publish blocked on a slow subscriber")
	}

	got := 0
	for {
		select {
		case <-fast:
			got++
			if got >= 2 {
				return
			}
		case <-time.After(time.Second):
			t.Fatalf("fast subscriber starved: got %d", got)
		}
	}
}

func TestBroker_CancelStopsDelivery(t *testing.T) {
	b := NewBroker(4)
	ch, cancel := b.Subscribe()

	b.Publish(Event{Kind: EventTurnStart})
	cancel()

	closed := false
	for !closed {
		select {
		case _, ok := <-ch:
			if !ok {
				closed = true
			}
		case <-time.After(time.Second):
			t.Fatal("channel not closed after cancel")
		}
	}
	b.Publish(Event{Kind: EventToken})
}

func TestBroker_CancelIdempotent(t *testing.T) {
	b := NewBroker(1)
	_, cancel := b.Subscribe()
	cancel()
	cancel()
}

func TestBroker_NoGoroutineLeak(t *testing.T) {
	b := NewBroker(4)
	before := runtime.NumGoroutine()
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ch, cancel := b.Subscribe()
			go func() {
				for range ch {
				}
			}()
			b.Publish(Event{Kind: EventToken})
			cancel()
		}()
	}
	wg.Wait()

	b.mu.Lock()
	n := len(b.subs)
	b.mu.Unlock()
	if n != 0 {
		t.Fatalf("subscribers leaked: %d still registered", n)
	}
	time.Sleep(50 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > before+5 {
		t.Fatalf("goroutine leak: before=%d after=%d", before, after)
	}
}
