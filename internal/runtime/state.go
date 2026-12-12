package runtime

import (
	"errors"
	"sync"
	"time"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
)

// InstanceState 实例运行时临时态（不进入 v1 记录结构）
type InstanceState struct {
	Record   *v1.InstanceRecord
	Template *v1.FlowTpl
	done     chan struct{}
	mu       sync.Mutex
}

// NewInstanceState 构造实例运行态；done 为编排结束时关闭的通道。
func NewInstanceState(record *v1.InstanceRecord, tpl *v1.FlowTpl, done chan struct{}) *InstanceState {
	return &InstanceState{Record: record, Template: tpl, done: done}
}

// Done 返回编排结束时关闭的通道；未登记返回 nil。
func (s *InstanceState) Done() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.done
}

// Store 实例运行时态内存登记表
type Store struct {
	mu     sync.RWMutex
	states map[v1.InstanceID]*InstanceState
}

func NewStore() *Store { return &Store{states: make(map[v1.InstanceID]*InstanceState)} }

func (s *Store) Get(id v1.InstanceID) (*InstanceState, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.states[id]
	return st, ok
}

func (s *Store) Put(id v1.InstanceID, st *InstanceState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.states[id] = st
}

// Wait 阻塞等待实例编排结束；超时返回 error。实例未登记返回 nil（视为已结束）。
func (s *Store) Wait(id v1.InstanceID, timeout time.Duration) error {
	s.mu.RLock()
	st, ok := s.states[id]
	s.mu.RUnlock()
	if !ok || st.done == nil {
		return nil
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-st.done:
		return nil
	case <-timer.C:
		return errors.New("wait instance deadline exceeded")
	}
}
