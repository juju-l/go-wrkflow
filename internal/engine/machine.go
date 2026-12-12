package engine

import (
	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
)

// nodeTerminal 判断节点是否进入终结态（Succeeded/Failed/Skipped）。
// Suspended 未终结，仍等待恢复。
func nodeTerminal(s v1.NodeStatus) bool {
	switch s {
	case v1.NodeSucceeded, v1.NodeFailed, v1.NodeSkipped:
		return true
	}
	return false
}

// summarize 汇总节点状态得出实例状态：
// 任一 Failed → Failed；存在 Suspended → Suspended；仍有未终结节点 → Running；否则 Completed。
func summarize(nodes []*v1.NodeRecord) v1.InstanceStatus {
	hasFailed := false
	hasSuspended := false
	active := false
	for _, n := range nodes {
		switch n.Status {
		case v1.NodeFailed:
			hasFailed = true
		case v1.NodeSuspended:
			hasSuspended = true
		}
		if !nodeTerminal(n.Status) {
			active = true
		}
	}
	switch {
	case hasFailed:
		return v1.InstanceFailed
	case hasSuspended:
		return v1.InstanceSuspended
	case active:
		return v1.InstanceRunning
	default:
		return v1.InstanceCompleted
	}
}

// depSatisfied 判断前置任务是否已成功完成。
func depSatisfied(pre *v1.NodeRecord) bool {
	return pre != nil && pre.Status == v1.NodeSucceeded
}
