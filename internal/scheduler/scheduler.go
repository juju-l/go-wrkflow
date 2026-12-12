// Package scheduler 调度器占位：负责计划注册、cron/延迟/周期触发、
// misfire 补偿与多例防重；到点调用 engine.Run 拉起实例，本身不做编排。
// 当前不实现具体调度逻辑。能力草案见 docs/scheduler-design.md；
// 待触发场景明确后按顺序落地：计划模型 → 持久化/防重 → 调度器轮询/定时器。
package scheduler

// Scheduler 调度器占位结构
type Scheduler struct{}

func New() *Scheduler {
	return &Scheduler{}
}
