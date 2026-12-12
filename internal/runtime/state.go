package runtime

import (
	"sync"
	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
)

// InstanceState 实例运行时临时态（不进入 v1 记录结构）
type InstanceState struct {
	Record   *v1.InstanceRecord
	Template *v1.FlowTpl
	mu       sync.Mutex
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
