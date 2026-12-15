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

// ctl 控制态共享单元：同一实例的整棵上下文树共用一把锁与一个条件变量。
// 每个 AsynCtx 只保存自己的 state；父链上溯决定有效状态，从而“暂停根及其全部后代”。
type ctl struct {
	mu   sync.Mutex
	cond *sync.Cond
}

// AsynCtx 实例/节点异步生命周期上下文：
//   - 内嵌标准库 context 承载超时与取消链，Done/Err/取消传播复用标准库语义；
//   - ctl 承载挂起/恢复的阻塞等待，全树共享，任一节点状态变化即广播；
//   - parent 指向上层节点上下文，State 沿链上溯，实现“父暂停则子树全暂停”；
//   - global 承载运行期共享变量（实例级变量表，父子节点共享同一引用）。
type AsynCtx struct {
	context.Context
	cancel context.CancelFunc

	ctl    *ctl
	parent *AsynCtx
	state  State // 受 ctl.mu 保护

	gMu    sync.RWMutex
	global map[string]any
}

// New 基于 parent 构造 AsynCtx；parent 为 nil 时使用 Background。
// 新建独立控制树（新的 ctl）。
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
	c.initCtl()
	return c
}

// initCtl 初始化控制单元与监听协程。
func (c *AsynCtx) initCtl() {
	c.ctl = &ctl{}
	c.ctl.cond = sync.NewCond(&c.ctl.mu)
	go c.watchDone()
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
	c.initCtl()
	return c
}

// WithTimeout 基于当前上下文派生带超时子上下文：共享同一 global 变量表与控制单元，
// 并记录父指针，使父层暂停对本节点及其后代生效。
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
		ctl:     c.ctl,
		parent:  c,
		global:  c.global,
		state:   Running,
	}
	go child.watchDone()
	return child
}

// watchDone 监听内嵌 ctx 取消/超时，结束后广播唤醒处于 Pause 等待的协程。
func (c *AsynCtx) watchDone() {
	<-c.Done()
	c.ctl.mu.Lock()
	c.ctl.cond.Broadcast()
	c.ctl.mu.Unlock()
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

// State 返回当前控制态：沿父链上溯，任一祖先为 Paused/Cancelled 即取该态，
// 严重度 Cancelled > Paused > Running。
func (c *AsynCtx) State() State {
	c.ctl.mu.Lock()
	defer c.ctl.mu.Unlock()
	return c.effectiveLocked()
}

// effectiveLocked 在持锁状态下沿父链计算有效控制态。
func (c *AsynCtx) effectiveLocked() State {
	worst := Running
	for n := c; n != nil; n = n.parent {
		switch n.state {
		case Cancelled:
			return Cancelled
		case Paused:
			worst = Paused
		}
	}
	return worst
}

// Pause 置本节点为 Paused 并广播唤醒等待方；仅影响本节点及其后代，非 Running 忽略。
func (c *AsynCtx) Pause() {
	c.ctl.mu.Lock()
	defer c.ctl.mu.Unlock()
	if c.state != Running {
		return
	}
	c.state = Paused
	c.ctl.cond.Broadcast()
}

// Resume 清本节点 Paused → Running 并广播；仅解除本节点自身，父仍 Paused 时后代仍为 Paused。
func (c *AsynCtx) Resume() {
	c.ctl.mu.Lock()
	defer c.ctl.mu.Unlock()
	if c.state != Paused {
		return
	}
	c.state = Running
	c.ctl.cond.Broadcast()
}

// Cancel 置 Cancelled 并取消内嵌 ctx（触发 Done），广播唤醒等待方；重复调用幂等。
func (c *AsynCtx) Cancel() {
	// 先取消底层 ctx，再发布 Cancelled 并广播：保证被唤醒的 WaitPause 一定能读到
	// ctx.Err()，不会出现“状态已 Cancelled 但 Err() 仍为 nil”而返回非 context 错误。
	c.cancel()
	c.ctl.mu.Lock()
	defer c.ctl.mu.Unlock()
	if c.state == Cancelled {
		return
	}
	c.state = Cancelled
	c.ctl.cond.Broadcast()
}

// WaitPause 在有效态为 Paused 时阻塞，直到 Resume / Cancel / ctx 取消或超时。
// 返回 nil 表示已恢复 Running；返回 ctx.Err() 表示被取消/超时；返回 errors.New("cancelled") 表示控制态置 Cancelled。
func (c *AsynCtx) WaitPause() error {
	c.ctl.mu.Lock()
	defer c.ctl.mu.Unlock()
	for c.effectiveLocked() == Paused && c.Err() == nil {
		c.ctl.cond.Wait()
	}
	if err := c.Err(); err != nil {
		return err
	}
	if c.effectiveLocked() == Cancelled {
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
