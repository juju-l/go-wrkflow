package runtime

import (
	"errors"
	"sync"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
	"go-wrkflow/util/ext"
)

// InstanceState 实例运行时临时态（不进入 v1 记录结构）。
// done 标识当前编排轮次是否结束（WaitInstance 等待信号）；
// Async 为实例生命周期上下文，承载超时与取消/挂起/恢复控制；
// ctxs 登记存活节点上下文，支持按节点 ID 定位并暂停/恢复该子树。
type InstanceState struct {
	Record   *v1.InstanceRecord
	Template *v1.FlowTpl
	Async    *ext.AsynCtx
	done     chan struct{}
	mu       sync.Mutex
	ctxs     map[v1.NodeID]*ext.AsynCtx
}

// NewInstanceState 构造实例运行态；async 为实例生命周期上下文。
func NewInstanceState(record *v1.InstanceRecord, tpl *v1.FlowTpl, async *ext.AsynCtx) *InstanceState {
	return &InstanceState{
		Record:   record,
		Template: tpl,
		Async:    async,
		done:     make(chan struct{}),
		ctxs:     make(map[v1.NodeID]*ext.AsynCtx),
	}
}

// RegisterCtx 登记存活节点上下文；实例根使用空 ID。
func (s *InstanceState) RegisterCtx(id v1.NodeID, ctx *ext.AsynCtx) {
	if s == nil || ctx == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ctxs[id] = ctx
}

// UnregisterCtx 注销节点上下文，节点结束后调用。
func (s *InstanceState) UnregisterCtx(id v1.NodeID) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.ctxs, id)
}

// Ctx 按节点 ID 取存活上下文；实例根传空 ID。
func (s *InstanceState) Ctx(id v1.NodeID) (*ext.AsynCtx, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.ctxs[id]
	return c, ok
}

// Done 返回编排轮次结束时关闭的通道；未登记返回 nil。
func (s *InstanceState) Done() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.done
}

// Close 标记编排轮次结束并关闭 done 信号，幂等。
func (s *InstanceState) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.done:
	default:
		close(s.done)
	}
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

// Wait 阻塞等待实例编排轮次结束；超时返回 error。实例未登记返回 nil（视为已结束）。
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
