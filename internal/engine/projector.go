package engine

import (
	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
)

// projectInstance 将实例记录投影为列表只读视图。
func projectInstance(inst *v1.InstanceRecord) *v1.InstanceView {
	if inst == nil {
		return nil
	}
	return &v1.InstanceView{
		ID:              inst.ID,
		Status:          inst.Status,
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
	nodes := make([]*v1.NodeView, 0, len(inst.Nodes))
	for _, n := range inst.Nodes {
		nodes = append(nodes, projectNode(n))
	}
	return &v1.InstanceDetailView{
		InstanceView: *projectInstance(inst),
		Context:      inst.Vars,
		Nodes:        nodes,
	}
}

func projectNode(n *v1.NodeRecord) *v1.NodeView {
	if n == nil {
		return nil
	}
	acts := make([]*v1.ActView, 0, len(n.Acts))
	for _, a := range n.Acts {
		acts = append(acts, projectAct(a))
	}
	return &v1.NodeView{
		ID:       n.ID,
		ParentID: n.ParentID,
		Level:    n.Level,
		Status:   n.Status,
		Output:   n.Output,
		Err:      n.Err,
		CostMS:   n.CostMS,
		Acts:     acts,
	}
}

func projectAct(a *v1.ActRecord) *v1.ActView {
	if a == nil {
		return nil
	}
	return &v1.ActView{
		Kind:   a.Kind,
		Name:   a.Name,
		Status: a.Status,
		Input:  a.Input,
		Output: a.Output,
		Err:    a.Err,
		CostMS: a.CostMS,
	}
}
