package eventbus

import (
	"strconv"
	"sync"
	"sync/atomic"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
)

type subscription struct {
	id string
	ch chan<- *v1.Event
}

func (s *subscription) ID() string { return s.id }

// Bus 全量订阅事件总线：Publish 向所有订阅者扇出。
// 慢订阅策略：发布者永不阻塞；订阅 channel 满时丢弃该事件，丢弃计数通过 Dropped 暴露。
// 需不丢事件时，订阅方应使用足够缓冲的 channel，或替换为持久化总线实现。
type Bus struct {
	mu      sync.RWMutex
	subs    map[string]*subscription
	next    int
	dropped atomic.Int64
}

func New() *Bus { return &Bus{subs: make(map[string]*subscription)} }

var _ v1.EventBus = (*Bus)(nil)

func (b *Bus) Publish(e *v1.Event) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, sub := range b.subs {
		select {
		case sub.ch <- e:
		default:
			b.dropped.Add(1)
		}
	}
}

// Dropped 返回自启动以来被慢订阅丢弃的事件总数。
func (b *Bus) Dropped() int64 { return b.dropped.Load() }

// Subscribers 返回当前已登记的订阅者数量，用于观测与测试等待订阅就绪。
func (b *Bus) Subscribers() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subs)
}

func (b *Bus) Subscribe(ch chan<- *v1.Event) v1.Subscription {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.next++
	id := strconv.Itoa(b.next)
	sub := &subscription{id: id, ch: ch}
	b.subs[id] = sub
	return sub
}

func (b *Bus) Unsubscribe(s v1.Subscription) {
	if s == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.subs, s.ID())
}
