package events

import (
	"sync"
	"testing"
	"time"
)

func TestHubFanout(t *testing.T) {
	h := NewHub()
	a, ca := h.Subscribe()
	b, cb := h.Subscribe()
	defer ca()
	defer cb()
	h.Publish(Event{Type: "x"})
	for _, ch := range []<-chan Event{a, b} {
		select {
		case e := <-ch:
			if e.Type != "x" {
				t.Fatal(e)
			}
		case <-time.After(time.Second):
			t.Fatal("timeout")
		}
	}
}

func TestHubSlowSubscriberDoesNotBlock(t *testing.T) {
	h := NewHub()
	_, c := h.Subscribe()
	defer c()
	done := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ {
			h.Publish(Event{Type: "x"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Publish blocked")
	}
}

func TestHubCancelTwiceAndClosed(t *testing.T) {
	h := NewHub()
	ch, c := h.Subscribe()
	c()
	c()
	if _, ok := <-ch; ok {
		t.Fatal("channel not closed")
	}
	h.Publish(Event{Type: "x"})
}

func TestHubConcurrentPublishCancel(t *testing.T) {
	h := NewHub()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		_, c := h.Subscribe()
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				h.Publish(Event{Type: "x"})
			}
		}()
		go func() { defer wg.Done(); c(); c() }()
	}
	wg.Wait()
}
