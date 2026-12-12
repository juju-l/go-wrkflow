package engine

import "vipex.cc/wkf/app/vipex.cc/wkf/v1"

// simpleContext 引擎内部基础上下文，包装外部 Context 并补充跨节点输出取值。
type simpleContext struct {
	base v1.Context
	inst *v1.InstanceRecord
}

func newContext(base v1.Context, inst *v1.InstanceRecord) *simpleContext {
	if base == nil {
		base = zeroContext{}
	}
	return &simpleContext{base: base, inst: inst}
}

func (c *simpleContext) Get(key string) (any, bool) { return c.base.Get(key) }

func (c *simpleContext) Input() map[string]any { return c.base.Input() }

func (c *simpleContext) Done() <-chan struct{} { return c.base.Done() }

func (c *simpleContext) Err() error { return c.base.Err() }

// NodeOutput 按节点 ID 取其 Main 动作输出；节点不存在或无输出返回 false。
func (c *simpleContext) NodeOutput(id v1.NodeID) (v1.Output, bool) {
	if c.inst == nil {
		return nil, false
	}
	for _, n := range c.inst.Nodes {
		if n.ID == id {
			return n.Output, n.Output != nil
		}
	}
	return nil, false
}

// zeroContext 无外部上下文时的空实现。
type zeroContext struct{}

func (zeroContext) Get(_ string) (any, bool)         { return nil, false }
func (zeroContext) Input() map[string]any             { return map[string]any{} }
func (zeroContext) Done() <-chan struct{}            { return nil }
func (zeroContext) Err() error                       { return nil }
func (zeroContext) NodeOutput(_ v1.NodeID) (v1.Output, bool) { return nil, false }

// recoveryContext 恢复调度专用上下文：从实例 Vars 读取运行变量，跨节点输出从实例记录取。
type recoveryContext struct {
	inst *v1.InstanceRecord
}

func (c *recoveryContext) Get(key string) (any, bool) {
	v, ok := c.inst.Vars[key]
	return v, ok
}
func (c *recoveryContext) Input() map[string]any { return c.inst.Vars }
func (c *recoveryContext) Done() <-chan struct{} { return nil }
func (c *recoveryContext) Err() error            { return nil }
func (c *recoveryContext) NodeOutput(id v1.NodeID) (v1.Output, bool) {
	for _, n := range c.inst.Nodes {
		if n.ID == id {
			return n.Output, n.Output != nil
		}
	}
	return nil, false
}
