package v1

import "time"

/* import */
///
// InstanceView 列表用只读投影
type InstanceView struct {
	ID              InstanceID
	Status          InstanceStatus
	TemplateID      TemplateID
	TemplateVersion string
	Description     string
	Reason          string
	CreTime         time.Time
	UpTime          time.Time
	DlvTime         time.Time
}

// InstanceDetailView 详情用只读投影，全量返回节点与动作树
type InstanceDetailView struct {
	InstanceView
	Context map[string]any
	Nodes   []*NodeView
}

type NodeView struct {
	ID       NodeID
	ParentID NodeID
	Level    NodeLevel
	Status   NodeStatus
	Output   Output
	Err      string
	CostMS   int64
	Acts     []*ActView
}

type ActView struct {
	Kind   ActKind
	Name   ActionName
	Status ActStatus
	Input  map[string]any
	Output Output
	Err    string
	CostMS int64
}

// TemplateView 模板对外展示（模板只存一次，无 UpTime）
type TemplateView struct {
	ID          TemplateID
	APIVersion  string
	Version     string
	Description string
	CreTime     time.Time
}
