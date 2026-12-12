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
