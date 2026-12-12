package ext

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// State 异步上下文的内存控制态。
// 与持久化记录态分层：控制态 Paused 对应记录态 Suspended，Cancelled 对应记录态 Terminated（或后续新增 Cancelled）。
type State int32

const (
	Running State = iota
	Paused
	Cancelled
)

// AsynCtx 实例/节点异步生命周期上下文：
//   - 内嵌标准库 context 承载超时与取消链，Done/Err/取消传播复用标准库语义；
//   - 条件变量承载挂起/恢复的阻塞等待；
//   - global 承载运行期共享变量（实例级变量表，父子节点共享同一引用）。
type AsynCtx struct {
	context.Context
	cancel context.CancelFunc

	gMu    sync.RWMutex
	global map[string]any

	s     sync.Mutex
	cond  *sync.Cond
	state State
}

// New 基于 parent 构造 AsynCtx；parent 为 nil 时使用 Background。
func New(parent context.Context) *AsynCtx {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	c := &AsynCtx{
		Context: ctx,
		cancel:  cancel,
		global:  make(map[string]any),
		state:   Running,
	}
	c.cond = sync.NewCond(&c.s)
	go c.watchDone()
	return c
}

// WithTimeout 基于 parent 派生带超时的 AsynCtx（用于实例根上下文）；d<=0 不限制，等价 WithCancel。
func WithTimeout(parent context.Context, d time.Duration) *AsynCtx {
	if parent == nil {
		parent = context.Background()
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if d > 0 {
		ctx, cancel = context.WithTimeout(parent, d)
	} else {
		ctx, cancel = context.WithCancel(parent)
	}
	c := &AsynCtx{
		Context: ctx,
		cancel:  cancel,
		global:  make(map[string]any),
		state:   Running,
	}
	c.cond = sync.NewCond(&c.s)
	go c.watchDone()
	return c
}

// WithTimeout 基于当前上下文派生带超时子上下文，共享同一 global 变量表（用于节点级超时）。
func (c *AsynCtx) WithTimeout(d time.Duration) *AsynCtx {
	var ctx context.Context
	var cancel context.CancelFunc
	if d > 0 {
		ctx, cancel = context.WithTimeout(c.Context, d)
	} else {
		ctx, cancel = context.WithCancel(c.Context)
	}
	child := &AsynCtx{
		Context: ctx,
		cancel:  cancel,
		global:  c.global,
		state:   Running,
	}
	child.cond = sync.NewCond(&child.s)
	go child.watchDone()
	return child
}

// watchDone 监听内嵌 ctx 取消/超时，结束后广播唤醒处于 Pause 等待的协程。
func (c *AsynCtx) watchDone() {
	<-c.Done()
	c.cond.Broadcast()
}

// SetGlobal 写入共享变量。
func (c *AsynCtx) SetGlobal(k string, v any) {
	c.gMu.Lock()
	defer c.gMu.Unlock()
	c.global[k] = v
}

// GetGlobal 读取共享变量。
func (c *AsynCtx) GetGlobal(k string) (any, bool) {
	c.gMu.RLock()
	defer c.gMu.RUnlock()
	v, ok := c.global[k]
	return v, ok
}

// Global 返回共享变量快照（拷贝），调用方修改不影响内部变量表。
func (c *AsynCtx) Global() map[string]any {
	c.gMu.RLock()
	defer c.gMu.RUnlock()
	out := make(map[string]any, len(c.global))
	for k, v := range c.global {
		out[k] = v
	}
	return out
}

// State 返回当前控制态。
func (c *AsynCtx) State() State {
	c.s.Lock()
	defer c.s.Unlock()
	return c.state
}

// Pause Running → Paused 并广播唤醒等待方；非 Running 忽略。
func (c *AsynCtx) Pause() {
	c.s.Lock()
	defer c.s.Unlock()
	if c.state != Running {
		return
	}
	c.state = Paused
	c.cond.Broadcast()
}

// Resume Paused → Running 并广播唤醒等待方；非 Paused 忽略。
func (c *AsynCtx) Resume() {
	c.s.Lock()
	defer c.s.Unlock()
	if c.state != Paused {
		return
	}
	c.state = Running
	c.cond.Broadcast()
}

// Cancel 置 Cancelled 并取消内嵌 ctx（触发 Done），广播唤醒等待方；重复调用幂等。
func (c *AsynCtx) Cancel() {
	c.s.Lock()
	if c.state == Cancelled {
		c.s.Unlock()
		return
	}
	c.state = Cancelled
	c.s.Unlock()
	c.cancel()
	c.cond.Broadcast()
}

// WaitPause 在 Paused 态阻塞，直到 Resume / Cancel / ctx 取消或超时。
// 返回 nil 表示已恢复 Running；返回 ctx.Err() 表示被取消/超时；返回 errors.New("cancelled") 表示控制态置 Cancelled。
func (c *AsynCtx) WaitPause() error {
	c.s.Lock()
	defer c.s.Unlock()
	for c.state == Paused && c.Err() == nil {
		c.cond.Wait()
	}
	if err := c.Err(); err != nil {
		return err
	}
	if c.state == Cancelled {
		return errors.New("cancelled")
	}
	return nil
}

// Async 后台执行 fn；panic 被 recover 并转为 error 写入返回通道，通道关闭后无更多值。
func (c *AsynCtx) Async(fn func(*AsynCtx) error) <-chan error {
	out := make(chan error, 1)
	go func() {
		defer close(out)
		defer func() {
			if r := recover(); r != nil {
				out <- fmt.Errorf("panic in async: %v", r)
			}
		}()
		out <- fn(c)
	}()
	return out
}
