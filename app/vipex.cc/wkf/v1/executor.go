package v1

import "vipex.cc/wkf/util/ext"

// FuncExecutor 函数式执行器骨架：业务只填 Run，无需重复实现 Name/SetName。
// Execute 入口先检查上下文：已取消/到期则直接返回 ctx.Err()，不再进入业务。
// 长任务仍需在 Run 内部的循环/IO 间隙监听 ctx.Done()（见契约约定）。
// log 由引擎注入，供业务代码使用统一日志出口。
type FuncExecutor struct {
	Action ActionName
	Run    func(ctx *ext.AsynCtx, act Act, log Logger) (Output, error)
}

func (f *FuncExecutor) Name() ActionName { return f.Action }

func (f *FuncExecutor) SetName(n ActionName) { f.Action = n }

func (f *FuncExecutor) Execute(ctx *ext.AsynCtx, act Act, log Logger) (Output, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if f.Run == nil {
		return nil, ErrExecutorRunNil
	}
	return f.Run(ctx, act, log)
}

// interruptExecutor 对已有执行器补一层入口中断检查：上下文已取消/到期时
// 不再调用内部执行器。配合 WrapInterrupt 使用，不改变内部执行器行为。
type interruptExecutor struct {
	inner Executor
}

// WrapInterrupt 包装一个已有执行器，返回带入口中断检查的 Executor。
func WrapInterrupt(exec Executor) Executor {
	return &interruptExecutor{inner: exec}
}

func (w *interruptExecutor) Name() ActionName { return w.inner.Name() }

func (w *interruptExecutor) SetName(n ActionName) { w.inner.SetName(n) }

func (w *interruptExecutor) Execute(ctx *ext.AsynCtx, act Act, log Logger) (Output, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return w.inner.Execute(ctx, act, log)
}
