package engine

import (
	"context"
	"fmt"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
	"go-wrkflow/util/ext"

	"go-wrkflow/internal/runtime"
)

// Pause 暂停指定作用域及其全部后代；nodeID 为空表示实例根。
// 记录层只写作用域根的 IsPause（后代由视图投影沿 ParentID 派生）；
// 运行层暂停该作用域上下文；仅实例根暂停才改实例状态与发实例事件。
func (e *Engine) Pause(instanceID v1.InstanceID, nodeID v1.NodeID) error {
	inst, err := e.repo.LoadInstance(instanceID)
	if err != nil {
		return v1.ErrNotFound
	}
	if instanceTerminal(inst.Status) {
		return v1.ErrTerminated
	}
	st, hasRuntime := e.runtime.Get(instanceID)
	if hasRuntime {
		inst = st.Record
	}

	if nodeID != "" {
		node := findRecord(inst, nodeID)
		if node == nil {
			return v1.ErrNotFound
		}
		if nodeTerminal(node.Status) {
			return v1.ErrNodeNotRunning
		}
		node.IsPause = true
		_ = e.repo.SaveNodeState(node)
	}

	if hasRuntime {
		if c, ok := st.Ctx(nodeID); ok {
			c.Pause()
		}
	}

	if nodeID == "" {
		inst.IsPause = true
		inst.Status = v1.InstanceSuspended
		inst.UpTime = time.Now()
	}
	_ = e.repo.SaveInstance(inst)

	if nodeID == "" {
		e.publish(v1.EventInstanceSuspended, inst.ID, "", "", "", nil)
	} else {
		e.publish(v1.EventNodePaused, inst.ID, nodeID, "", "", nil)
	}
	e.publish(v1.EventOpPause, inst.ID, nodeID, "", "", nil)
	return nil
}

// Resume 恢复指定作用域：nodeID 为空表示实例根。
// 优先放行控制态暂停（清作用域根及后代的 IsPause 并恢复上下文）；
// 若目标节点是模板休眠且尚未唤醒，则走唤醒路径（先置 IsResume 防重复，失败回滚）。
func (e *Engine) Resume(instanceID v1.InstanceID, nodeID v1.NodeID) error {
	inst, err := e.repo.LoadInstance(instanceID)
	if err != nil {
		return v1.ErrNotFound
	}
	if inst.Status == v1.InstanceTerminated {
		return v1.ErrTerminated
	}
	st, hasRuntime := e.runtime.Get(instanceID)
	if hasRuntime {
		inst = st.Record
	}
	if nodeID != "" && findRecord(inst, nodeID) == nil {
		return v1.ErrNotFound
	}

	// ① 控制态放行
	// 恢复的作用域可能不是调用方传入的那个节点：根暂停覆盖整棵树，子节点上的
	// “恢复”应解释为放行实例根；节点只有继承来的暂停位时，应放行最近的暂停根，
	// 否则会返回成功但上层仍然暂停。
	released := false
	releaseRoot := nodeID
	cleared := []v1.NodeID(nil)
	switch {
	case inst.IsPause:
		inst.IsPause = false
		released, releaseRoot = true, ""
	case nodeID == "":
		// 未暂停，交给后续分支判断（可能落入模板休眠唤醒）。
	case findRecord(inst, nodeID).IsPause:
		cleared = e.clearPause(inst, nodeID)
		released, releaseRoot = true, nodeID
	default:
		if root := pausedAncestorNode(inst, findRecord(inst, nodeID)); root != nil {
			cleared = e.clearPause(inst, root.ID)
			released, releaseRoot = true, root.ID
		}
	}

	if released {
		if hasRuntime {
			ids := append([]v1.NodeID{nodeID, releaseRoot}, cleared...)
			for _, id := range ids {
				if c, ok := st.Ctx(id); ok {
					c.Resume()
				}
			}
			inst.Status = summarize(inst.Nodes)
			inst.UpTime = time.Now()
			_ = e.repo.SaveInstance(inst)
		} else {
			// 进程重启后已无编排协程：重建运行态并从断点续跑。
			inst.Status = v1.InstanceRunning
			inst.UpTime = time.Now()
			_ = e.repo.SaveInstance(inst)
			if err := e.restartInstance(inst); err != nil {
				return err
			}
		}

		if nodeID == "" {
			e.publish(v1.EventInstanceResumed, inst.ID, "", "", "", nil)
		} else {
			e.publish(v1.EventNodeReleased, inst.ID, nodeID, "", "", nil)
		}
		e.publish(v1.EventOpResume, inst.ID, nodeID, "", "", nil)
		return nil
	}

	// ② 模板休眠唤醒（仅节点级）
	if nodeID == "" {
		return v1.ErrSuspended
	}
	node := findRecord(inst, nodeID)
	if node.IsResume {
		return v1.ErrAlreadyResumed
	}
	if node.Status != v1.NodeSuspended {
		return v1.ErrSuspended
	}
	if !hasRuntime || st.Template == nil {
		return v1.ErrNotFound
	}
	ref := findNode(st.Template, nodeID)
	if ref == nil {
		return v1.ErrNotFound
	}
	// 只允许唤醒自身 isSuspend 的挂起点：Stage/Step 由子节点派生出的 Suspended 是汇总态，
	// 对它“唤醒”会重跑整棵子树并覆盖已唤醒的 Task，因此如实拒绝并指向真正的挂起点。
	if !ref.ownSuspend() {
		return fmt.Errorf("%w: %s is suspended by its descendants, wake the suspended child instead", v1.ErrSuspended, nodeID)
	}

	// 首次唤醒：先置 IsResume=true，避免顺序重复唤醒；执行失败时回滚以便重试。
	node.IsResume = true
	switch ref.level {
	case v1.LevelTask:
		// 恢复路径：在现有挂起节点上执行动作链，不再受 IsSuspend 拦截
		status, errMsg := e.runActionChain(node, &ref.task.Ext, st.Async)
		e.finishNode(node, status, errMsg)
		_ = e.repo.SaveNodeState(node)
	case v1.LevelStage:
		e.removeSubtree(inst, nodeID)
		e.runStageOn(inst, ref.stage, node, true, st.Async)
	case v1.LevelStep:
		e.removeSubtree(inst, nodeID)
		e.runStepOn(inst, ref.step, node, true, st.Async)
	}
	if node.Status != v1.NodeSucceeded {
		node.IsResume = false
		_ = e.repo.SaveNodeState(node)
	}

	inst.Status = summarize(inst.Nodes)
	inst.UpTime = time.Now()
	_ = e.repo.SaveInstance(inst)

	// 唤醒双发：节点恢复事件 + OpResume 审计事件
	e.publish(v1.EventNodeResumed, inst.ID, node.ID, "", "", nil)
	e.publish(v1.EventOpResume, inst.ID, node.ID, "", "", nil)

	// 唤醒成功后从断点续跑余下调度，直到下一次挂起或实例结束；失败时不续跑，保留重试机会。
	if node.Status == v1.NodeSucceeded {
		e.resumeWake(inst, st, node.ID)
	}
	return nil
}

// clearPause 清除以 rootID 为根的子树上全部 IsPause 标记，返回被清除的节点 ID。
func (e *Engine) clearPause(inst *v1.InstanceRecord, rootID v1.NodeID) []v1.NodeID {
	cleared := make([]v1.NodeID, 0, 4)
	for _, id := range subtreeIDs(inst, rootID) {
		n := findRecord(inst, id)
		if n == nil || !n.IsPause {
			continue
		}
		n.IsPause = false
		_ = e.repo.SaveNodeState(n)
		cleared = append(cleared, id)
	}
	return cleared
}

// pausedAncestorNode 返回最近的处于暂停态的祖先节点；没有则返回 nil。
func pausedAncestorNode(inst *v1.InstanceRecord, node *v1.NodeRecord) *v1.NodeRecord {
	if node == nil {
		return nil
	}
	for cur := node; cur.ParentID != ""; {
		cur = findRecord(inst, cur.ParentID)
		if cur == nil {
			return nil
		}
		if cur.IsPause {
			return cur
		}
	}
	return nil
}

// subtreeIDs 返回以 rootID 为根的子树全部节点 ID（含根）。
func subtreeIDs(inst *v1.InstanceRecord, rootID v1.NodeID) []v1.NodeID {
	out := []v1.NodeID{rootID}
	seen := map[v1.NodeID]bool{rootID: true}
	for changed := true; changed; {
		changed = false
		for _, n := range inst.Nodes {
			if !seen[n.ID] && seen[n.ParentID] {
				seen[n.ID] = true
				out = append(out, n.ID)
				changed = true
			}
		}
	}
	return out
}

// restartInstance 重建实例运行态并从断点续跑，供重启后恢复暂停实例使用。
func (e *Engine) restartInstance(inst *v1.InstanceRecord) error {
	tpl, err := e.recoverTemplate(inst)
	if err != nil {
		return err
	}
	st := e.newRuntime(inst, tpl)
	go e.recoverInstance(inst, tpl, st.Async, st)
	return nil
}

// newRuntime 构造并登记实例运行态，同时把实例根上下文登记为空 ID。
func (e *Engine) newRuntime(inst *v1.InstanceRecord, tpl *v1.FlowTpl) *runtime.InstanceState {
	async := ext.WithTimeout(context.Background(), e.instanceTimeout)
	if inst.Vars != nil {
		for k, v := range inst.Vars {
			async.SetGlobal(k, v)
		}
	}
	st := runtime.NewInstanceState(inst, tpl, async)
	st.RegisterCtx("", async)
	e.runtime.Put(inst.ID, st)
	return st
}

// registerCtx 登记节点存活上下文，供按 ID 暂停/恢复。
func (e *Engine) registerCtx(inst *v1.InstanceRecord, id v1.NodeID, c *ext.AsynCtx) {
	if st, ok := e.runtime.Get(inst.ID); ok {
		st.RegisterCtx(id, c)
	}
}

// unregisterCtx 节点结束或中断后注销上下文。
func (e *Engine) unregisterCtx(inst *v1.InstanceRecord, id v1.NodeID) {
	if st, ok := e.runtime.Get(inst.ID); ok {
		st.UnregisterCtx(id)
	}
}
