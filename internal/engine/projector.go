package engine

import (
	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
)

// projectInstance 将实例记录投影为列表只读视图。
func projectInstance(inst *v1.InstanceRecord) v1.InstanceView {
	if inst == nil {
		return v1.InstanceView{}
	}
	return v1.InstanceView{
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
	nodes := make([]v1.NodeView, 0, len(inst.Nodes))
	for _, n := range inst.Nodes {
		nodes = append(nodes, projectNode(n))
	}
	return &v1.InstanceDetailView{
		InstanceView: projectInstance(inst),
		Context:      inst.Vars,
		Nodes:        nodes,
	}
}

func projectNode(n *v1.NodeRecord) v1.NodeView {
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
