package eventbus

import (
	"testing"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
)

func TestPublishSubscribe(t *testing.T) {
	b := New()
	ch := make(chan *v1.Event, 2)
	sub := b.Subscribe(ch)

	b.Publish(&v1.Event{ID: "e1"})
	b.Publish(&v1.Event{ID: "e2"})

	if len(ch) != 2 {
		t.Fatalf("expected 2 events, got %d", len(ch))
	}
	b.Unsubscribe(sub)
	b.Publish(&v1.Event{ID: "e3"})
	if len(ch) != 2 {
		t.Fatalf("channel should not grow after unsubscribe, got %d", len(ch))
	}
}

func TestSubscribersCount(t *testing.T) {
	b := New()
	if b.Subscribers() != 0 {
		t.Fatal("expect 0 subscribers")
	}
	ch1 := make(chan *v1.Event, 1)
	s1 := b.Subscribe(ch1)
	if b.Subscribers() != 1 {
		t.Fatal("expect 1 subscriber")
	}
	ch2 := make(chan *v1.Event, 1)
	s2 := b.Subscribe(ch2)
	if b.Subscribers() != 2 {
		t.Fatal("expect 2 subscribers")
	}
	b.Unsubscribe(s1)
	if b.Subscribers() != 1 {
		t.Fatal("expect 1 subscriber after unsubscribe")
	}
	b.Unsubscribe(s2)
	if b.Subscribers() != 0 {
		t.Fatal("expect 0 subscribers after unsubscribe")
	}
}

func TestSlowSubscriberDrops(t *testing.T) {
	b := New()
	ch := make(chan *v1.Event, 1)
	b.Subscribe(ch)

	// 缓冲已满且消费方未读取，后续事件按慢订阅策略丢弃
	b.Publish(&v1.Event{ID: "e1"})
	b.Publish(&v1.Event{ID: "e2"})
	b.Publish(&v1.Event{ID: "e3"})

	if b.Dropped() != 2 {
		t.Fatalf("expected 2 dropped events, got %d", b.Dropped())
	}
}
