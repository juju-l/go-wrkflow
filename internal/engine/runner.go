package engine

import (
	"time"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
)

// runStage 调度 Stage：新建 Stage 节点后进入子树调度。
func (e *Engine) runStage(ctx v1.Context, inst *v1.InstanceRecord, stage *v1.Stage) {
	node := newNode(inst.ID, "", metaID(stage.Meta), v1.LevelStage, copyParams(stage.Ext.Input))
	e.persistNode(inst, node)
	e.runStageOn(ctx, inst, stage, node, false)
}

// runStageOn 在给定节点上调度 Stage 子树；resumed=true 为恢复路径，跳过 IsSuspend 拦截。
func (e *Engine) runStageOn(ctx v1.Context, inst *v1.InstanceRecord, stage *v1.Stage, node *v1.NodeRecord, resumed bool) {
	if !resumed && stage.Ext.IsSuspend != nil && *stage.Ext.IsSuspend {
		e.finishNode(node, v1.NodeSuspended, "")
		e.publish(v1.EventNodeSuspended, inst.ID, node.ID, "", "", nil)
		return
	}

	e.markRunning(node)
	start := time.Now()
	for _, step := range stage.Steps {
		e.runStep(ctx, inst, string(node.ID), step)
	}

	if nodeTimedOut(start, &stage.Ext) {
		e.finishNode(node, v1.NodeFailed, "node timeout")
		e.saveNode(node)
		e.publish(v1.EventNodeTimeout, inst.ID, node.ID, "", "", nil)
		return
	}

	finishParent(node, inst)
}

// runStep 调度 Step：新建 Step 节点后进入 Task 调度。
func (e *Engine) runStep(ctx v1.Context, inst *v1.InstanceRecord, parentID string, step *v1.Step) {
	node := newNode(inst.ID, parentID, metaID(step.Meta), v1.LevelStep, copyParams(step.Ext.Input))
	e.persistNode(inst, node)
	e.runStepOn(ctx, inst, step, node, false)
}

// runStepOn 在给定节点上调度 Step 子树；resumed=true 为恢复路径，跳过 IsSuspend 拦截。
// 前置未满足的 Task 按方案 B 标记 Skipped，单个失败不中断后续评估。
func (e *Engine) runStepOn(ctx v1.Context, inst *v1.InstanceRecord, step *v1.Step, node *v1.NodeRecord, resumed bool) {
	if !resumed && step.Ext.IsSuspend != nil && *step.Ext.IsSuspend {
		e.finishNode(node, v1.NodeSuspended, "")
		e.publish(v1.EventNodeSuspended, inst.ID, node.ID, "", "", nil)
		return
	}

	e.markRunning(node)
	start := time.Now()
	pre := make(map[v1.NodeID]*v1.NodeRecord)
	for _, task := range step.Tasks {
		tNode := e.runTask(ctx, inst, string(node.ID), task, pre)
		pre[tNode.ID] = tNode
	}

	if nodeTimedOut(start, &step.Ext) {
		e.finishNode(node, v1.NodeFailed, "node timeout")
		e.saveNode(node)
		e.publish(v1.EventNodeTimeout, inst.ID, node.ID, "", "", nil)
		return
	}

	finishParent(node, inst)
}

// runTask 调度单个 Task：依赖检查 → 挂起判断 → 节点超时 → 动作链执行。
func (e *Engine) runTask(ctx v1.Context, inst *v1.InstanceRecord, parentID string, task *v1.Task, pre map[v1.NodeID]*v1.NodeRecord) *v1.NodeRecord {
	node := newNode(inst.ID, parentID, metaID(task.Meta), v1.LevelTask, copyParams(task.Ext.Input))

	// 依赖检查：前置未 Succeeded → 后置 Skipped（方案 B）
	for _, dep := range task.Depends {
		if dep == nil || *dep == "" {
			continue
		}
		preNode, ok := pre[v1.NodeID(*dep)]
		if !ok || !depSatisfied(preNode) {
			e.finishNode(node, v1.NodeSkipped, "dependency not satisfied")
			e.persistNode(inst, node)
			e.publish(v1.EventNodeSkipped, inst.ID, node.ID, "", "", nil)
			return node
		}
	}

	// 挂起：等待唤醒，不执行动作链
	if task.Ext.IsSuspend != nil && *task.Ext.IsSuspend {
		e.finishNode(node, v1.NodeSuspended, "")
		e.persistNode(inst, node)
		e.publish(v1.EventNodeSuspended, inst.ID, node.ID, "", "", nil)
		return node
	}

	// 进入 Running：登记节点并发布 Running 事件，供轮询与 WS 实时观察进度。
	e.persistNode(inst, node)
	e.markRunning(node)

	// 节点级超时判定
	start := time.Now()
	status, errMsg := e.runActionChain(ctx, node, &task.Ext)
	if nodeTimedOut(start, &task.Ext) {
		status = v1.NodeFailed
		errMsg = "node timeout"
		e.publish(v1.EventNodeTimeout, inst.ID, node.ID, "", "", nil)
	}

	e.finishNode(node, status, errMsg)
	e.saveNode(node)
	e.publish(nodeEvent(status), inst.ID, node.ID, "", "", nil)
	return node
}

func (e *Engine) persistNode(inst *v1.InstanceRecord, node *v1.NodeRecord) {
	for _, n := range inst.Nodes {
		if n.ID == node.ID {
			_ = e.repo.SaveNodeState(node)
			return
		}
	}
	inst.Nodes = append(inst.Nodes, node)
	_ = e.repo.SaveNodeState(node)
}

// saveNode 按节点 ID 回写仓储终态，不重复追加实例节点集合。
func (e *Engine) saveNode(node *v1.NodeRecord) {
	_ = e.repo.SaveNodeState(node)
}

// markRunning 节点进入 Running：更新状态、回写仓储并发布 Running 事件，供 REST 轮询与 WS 实时观察进度。
func (e *Engine) markRunning(node *v1.NodeRecord) {
	node.Status = v1.NodeRunning
	e.saveNode(node)
	e.publish(v1.EventNodeRunning, node.InstanceID, node.ID, "", "", nil)
}

// nodeTimedOut 判断节点子树/动作链是否超出 timeout；timeout 为 0 表示不限制。
func nodeTimedOut(start time.Time, ext *v1.Ext) bool {
	timeout := parseDuration(ext.Timeout)
	return timeout > 0 && time.Since(start) > timeout
}

func (e *Engine) finishNode(node *v1.NodeRecord, status v1.NodeStatus, errMsg string) {
	node.Status = status
	node.Err = errMsg
	node.UpTime = time.Now()
	if nodeTerminal(status) {
		node.DlvTime = time.Now()
	}
}

// finishParent 父节点状态跟随子树最差状态：Failed > Suspended > Succeeded。
func finishParent(node *v1.NodeRecord, inst *v1.InstanceRecord) {
	switch {
	case childHasStatus(inst, node.ID, v1.NodeFailed):
		node.Status = v1.NodeFailed
		node.Err = "child node failed"
	case childHasStatus(inst, node.ID, v1.NodeSuspended):
		node.Status = v1.NodeSuspended
	default:
		node.Status = v1.NodeSucceeded
	}
	node.UpTime = time.Now()
	if nodeTerminal(node.Status) {
		node.DlvTime = time.Now()
	}
}

// childHasStatus 判断指定父节点下是否存在指定状态的子节点。
func childHasStatus(inst *v1.InstanceRecord, parentID v1.NodeID, status v1.NodeStatus) bool {
	for _, n := range inst.Nodes {
		if n.ParentID == parentID && n.Status == status {
			return true
		}
	}
	return false
}

func newNode(instID v1.InstanceID, parentID, id string, level v1.NodeLevel, input map[string]any) *v1.NodeRecord {
	return &v1.NodeRecord{
		InstanceID: instID,
		ID:         v1.NodeID(id),
		ParentID:   v1.NodeID(parentID),
		Level:      level,
		Status:     v1.NodePending,
		Input:      input,
		CreTime:    time.Now(),
	}
}

func nodeEvent(s v1.NodeStatus) v1.EventType {
	switch s {
	case v1.NodeRunning:
		return v1.EventNodeRunning
	case v1.NodeSucceeded:
		return v1.EventNodeSucceeded
	case v1.NodeFailed:
		return v1.EventNodeFailed
	case v1.NodeSkipped:
		return v1.EventNodeSkipped
	case v1.NodeSuspended:
		return v1.EventNodeSuspended
	default:
		return v1.EventNodePending
	}
}

func metaID(m v1.Meta) string {
	if m.ID == nil {
		return ""
	}
	return *m.ID
}
