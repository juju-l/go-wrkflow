package engine

import (
	"go-wrkflow/app/vipex.cc/wkf/v1"
)

// projectInstance 将实例记录投影为列表只读视图。
func projectInstance(inst *v1.InstanceRecord) v1.InstanceView {
	if inst == nil {
		return v1.InstanceView{}
	}
	return v1.InstanceView{
		ID:              inst.ID,
		Status:          inst.Status,
		IsPause:         inst.IsPause,
		TemplateID:      inst.TemplateID,
		TemplateVersion: inst.TemplateVersion,
		Description:     inst.Description,
		Reason:          inst.Reason,
		CreTime:         inst.CreTime,
		UpTime:          inst.UpTime,
		DlvTime:         inst.DlvTime,
	}
}

// projectDetail 将实例记录投影为详情视图，全量返回节点与动作树。
func projectDetail(inst *v1.InstanceRecord) *v1.InstanceDetailView {
	if inst == nil {
		return nil
	}
	nodes := make([]v1.NodeView, 0, len(inst.Nodes))
	byID := make(map[v1.NodeID]*v1.NodeRecord, len(inst.Nodes))
	for _, n := range inst.Nodes {
		byID[n.ID] = n
	}
	// 实例根暂停等价于整棵树被闸住，未结束的节点视图都派生为暂停态；
	// 已进入终态的节点（已完成/已跳过等）不会被暂停，展示上保持原色。
	allPaused := inst.IsPause
	for _, n := range inst.Nodes {
		paused := (allPaused || pausedInChain(byID, n)) && !nodeTerminal(n.Status)
		nodes = append(nodes, projectNode(n, paused))
	}
	return &v1.InstanceDetailView{
		InstanceView: projectInstance(inst),
		Context:      inst.Vars,
		Nodes:        nodes,
	}
}

// pausedInChain 判断节点自身或任一祖先是否为暂停作用域根，得到有效暂停态。
func pausedInChain(byID map[v1.NodeID]*v1.NodeRecord, n *v1.NodeRecord) bool {
	for cur := n; cur != nil; {
		if cur.IsPause {
			return true
		}
		if cur.ParentID == "" {
			return false
		}
		cur = byID[cur.ParentID]
	}
	return false
}

func projectNode(n *v1.NodeRecord, paused bool) v1.NodeView {
	if n == nil {
		return v1.NodeView{}
	}
	acts := make([]v1.ActView, 0, len(n.Acts))
	for _, a := range n.Acts {
		acts = append(acts, projectAct(a))
	}
	return v1.NodeView{
		ID:       n.ID,
		ParentID: n.ParentID,
		Level:    n.Level,
		Status:   n.Status,
		IsResume: n.IsResume,
		IsPause:  paused,
		Output:   n.Output,
		Err:      n.Err,
		CostMS:   n.CostMS,
		Acts:     acts,
	}
}

func projectAct(a *v1.ActRecord) v1.ActView {
	if a == nil {
		return v1.ActView{}
	}
	return v1.ActView{
		Kind:   a.Kind,
		Name:   a.Name,
		Status: a.Status,
		Input:  a.Input,
		Output: a.Output,
		Err:    a.Err,
		CostMS: a.CostMS,
	}
}
