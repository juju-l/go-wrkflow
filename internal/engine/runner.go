package engine

import (
	"context"
	"errors"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
	"go-wrkflow/util/ext"
)

// runStage 调度 Stage：新建 Stage 节点后进入子树调度。
func (e *Engine) runStage(inst *v1.InstanceRecord, stage *v1.Stage, async *ext.AsynCtx) {
	node := newNode(inst.ID, "", metaID(stage.Meta), v1.LevelStage, copyParams(stage.Ext.Input))
	e.persistNode(inst, node)
	e.runStageOn(inst, stage, node, false, async)
}

// runStageOn 在给定节点上调度 Stage 子树；resumed=true 为恢复路径，跳过 IsSuspend 拦截。
func (e *Engine) runStageOn(inst *v1.InstanceRecord, stage *v1.Stage, node *v1.NodeRecord, resumed bool, async *ext.AsynCtx) {
	if !resumed && stage.Ext.IsSuspend {
		e.finishNode(node, v1.NodeSuspended, "")
		e.publish(v1.EventNodeSuspended, inst.ID, node.ID, "", "", nil)
		return
	}

	// 派生 Stage 级子上下文：承载整棵子树超时，父实例取消沿链传播。
	child := async.WithTimeout(parseDuration(stage.Ext.Timeout))
	defer child.Cancel()
	e.registerCtx(inst, node.ID, child)
	defer e.unregisterCtx(inst, node.ID)

	e.markRunning(node)
	start := time.Now()
	// 暂停闸门：作用域被暂停时在此阻塞，恢复后继续。
	if err := child.WaitPause(); err != nil {
		e.finishNode(node, v1.NodeFailed, nodeErrMsg(child))
		e.saveNode(node)
		e.publish(v1.EventNodeTimeout, inst.ID, node.ID, "", "", nil)
		return
	}
	for i := range stage.Steps {
		step := &stage.Steps[i]
		select {
		case <-child.Done():
			e.finishNode(node, v1.NodeFailed, nodeErrMsg(child))
			e.saveNode(node)
			e.publish(v1.EventNodeTimeout, inst.ID, node.ID, "", "", nil)
			return
		default:
		}
		e.runStep(inst, string(node.ID), step, child)
	}

	// 子上下文已到期/被取消时以它为准，避免任务失败先落的 "child node failed" 盖过超时语义。
	if child.Err() != nil {
		e.finishNode(node, v1.NodeFailed, nodeErrMsg(child))
		e.saveNode(node)
		e.publish(v1.EventNodeTimeout, inst.ID, node.ID, "", "", nil)
		return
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
func (e *Engine) runStep(inst *v1.InstanceRecord, parentID string, step *v1.Step, async *ext.AsynCtx) {
	node := newNode(inst.ID, parentID, metaID(step.Meta), v1.LevelStep, copyParams(step.Ext.Input))
	e.persistNode(inst, node)
	e.runStepOn(inst, step, node, false, async)
}

// runStepOn 在给定节点上调度 Step 子树；resumed=true 为恢复路径，跳过 IsSuspend 拦截。
// 前置未满足的 Task 按方案 B 标记 Skipped，单个失败不中断后续评估。
func (e *Engine) runStepOn(inst *v1.InstanceRecord, step *v1.Step, node *v1.NodeRecord, resumed bool, async *ext.AsynCtx) {
	if !resumed && step.Ext.IsSuspend {
		e.finishNode(node, v1.NodeSuspended, "")
		e.publish(v1.EventNodeSuspended, inst.ID, node.ID, "", "", nil)
		return
	}

	// 派生 Step 级子上下文：承载整棵子树超时，父取消沿链传播。
	child := async.WithTimeout(parseDuration(step.Ext.Timeout))
	defer child.Cancel()
	e.registerCtx(inst, node.ID, child)
	defer e.unregisterCtx(inst, node.ID)

	e.markRunning(node)
	start := time.Now()
	// 暂停闸门：作用域被暂停时在此阻塞，恢复后继续。
	if err := child.WaitPause(); err != nil {
		e.finishNode(node, v1.NodeFailed, nodeErrMsg(child))
		e.saveNode(node)
		e.publish(v1.EventNodeTimeout, inst.ID, node.ID, "", "", nil)
		return
	}
	pre := make(map[v1.NodeID]*v1.NodeRecord)
	for i := range step.Tasks {
		task := &step.Tasks[i]
		select {
		case <-child.Done():
			e.finishNode(node, v1.NodeFailed, nodeErrMsg(child))
			e.saveNode(node)
			e.publish(v1.EventNodeTimeout, inst.ID, node.ID, "", "", nil)
			return
		default:
		}
		tNode := e.runTask(inst, string(node.ID), task, pre, child)
		pre[tNode.ID] = tNode
	}

	if child.Err() != nil {
		e.finishNode(node, v1.NodeFailed, nodeErrMsg(child))
		e.saveNode(node)
		e.publish(v1.EventNodeTimeout, inst.ID, node.ID, "", "", nil)
		return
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
func (e *Engine) runTask(inst *v1.InstanceRecord, parentID string, task *v1.Task, pre map[v1.NodeID]*v1.NodeRecord, async *ext.AsynCtx) *v1.NodeRecord {
	node := newNode(inst.ID, parentID, metaID(task.Meta), v1.LevelTask, copyParams(task.Ext.Input))

	// 依赖检查：前置未 Succeeded → 后置 Skipped（方案 B）
	for _, dep := range task.Depends {
		if dep == "" {
			continue
		}
		preNode, ok := pre[v1.NodeID(dep)]
		if !ok || !depSatisfied(preNode) {
			e.finishNode(node, v1.NodeSkipped, "dependency not satisfied")
			e.persistNode(inst, node)
			e.publish(v1.EventNodeSkipped, inst.ID, node.ID, "", "", nil)
			return node
		}
	}

	// 挂起：等待唤醒，不执行动作链
	if task.Ext.IsSuspend {
		e.finishNode(node, v1.NodeSuspended, "")
		e.persistNode(inst, node)
		e.publish(v1.EventNodeSuspended, inst.ID, node.ID, "", "", nil)
		return node
	}

	// 进入 Running：登记节点并发布 Running 事件，供轮询与 WS 实时观察进度。
	e.persistNode(inst, node)
	e.markRunning(node)

	// 派生 Task 级子上下文：承载节点超时，父取消沿链传播。
	child := async.WithTimeout(parseDuration(task.Ext.Timeout))
	defer child.Cancel()
	e.registerCtx(inst, node.ID, child)
	defer e.unregisterCtx(inst, node.ID)

	// 节点级超时判定；子上下文取消/到期优先于节点事后超时。
	start := time.Now()
	var status v1.NodeStatus
	var errMsg string
	// 暂停闸门：作用域被暂停时在此阻塞，恢复后继续执行动作链。
	if perr := child.WaitPause(); perr != nil {
		status, errMsg = v1.NodeFailed, nodeErrMsg(child)
		e.publish(v1.EventNodeTimeout, inst.ID, node.ID, "", "", nil)
	} else {
		status, errMsg = e.runActionChain(node, &task.Ext, child)
		switch {
		case child.Err() != nil:
			status = v1.NodeFailed
			errMsg = nodeErrMsg(child)
			e.publish(v1.EventNodeTimeout, inst.ID, node.ID, "", "", nil)
		case nodeTimedOut(start, &task.Ext):
			status = v1.NodeFailed
			errMsg = "node timeout"
			e.publish(v1.EventNodeTimeout, inst.ID, node.ID, "", "", nil)
		}
	}

	e.finishNode(node, status, errMsg)
	// 成功节点把 Main 输出写入共享变量表（key=节点 ID），供后续动作跨节点读取。
	if status == v1.NodeSucceeded {
		child.SetGlobal(string(node.ID), node.Output)
	}
	e.saveNode(node)
	e.publish(nodeEvent(status), inst.ID, node.ID, "", "", nil)
	return node
}

// nodeErrMsg 节点上下文错误信息：超时记 node timeout，取消记上下文错误。
func nodeErrMsg(c *ext.AsynCtx) string {
	if err := c.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return "node timeout"
		}
		return err.Error()
	}
	return "context canceled"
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
		node.CostMS = time.Since(node.CreTime).Milliseconds()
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
		node.CostMS = time.Since(node.CreTime).Milliseconds()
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
		// CreTime 留零，由仓储在首次 SaveNodeState 时补。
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
	return m.ID
}
