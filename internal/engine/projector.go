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

// projectTplStages 把模板结构化树投影为只读步骤骨架（Stage→Step→Task，不含运行状态）。
func projectTplStages(tpl *v1.FlowTpl) []v1.TplNodeView {
	if tpl == nil {
		return nil
	}
	out := make([]v1.TplNodeView, 0, len(tpl.Spec.Stages))
	for i := range tpl.Spec.Stages {
		st := &tpl.Spec.Stages[i]
		stage := v1.TplNodeView{ID: st.Meta.ID, Level: v1.LevelStage, Desc: st.Meta.Description}
		for j := range st.Steps {
			sp := &st.Steps[j]
			step := v1.TplNodeView{ID: sp.Meta.ID, Level: v1.LevelStep, ParentID: st.Meta.ID, Desc: sp.Meta.Description}
			for k := range sp.Tasks {
				tk := &sp.Tasks[k]
				step.Children = append(step.Children, v1.TplNodeView{
					ID:       tk.Meta.ID,
					Level:    v1.LevelTask,
					ParentID: sp.Meta.ID,
					Desc:     tk.Meta.Description,
				})
			}
			stage.Children = append(stage.Children, step)
		}
		out = append(out, stage)
	}
	return out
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
