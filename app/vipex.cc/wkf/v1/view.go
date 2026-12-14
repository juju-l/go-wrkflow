package v1

import "time"

// InstanceView 列表用只读投影
type InstanceView struct {
	ID     InstanceID     `json:"id"`
	Status InstanceStatus `json:"status"`
	// IsPause 实例根是否处于暂停态（节点级暂停不影响该值）。
	IsPause         bool       `json:"isPause"`
	TemplateID      TemplateID `json:"templateId"`
	TemplateVersion string     `json:"templateVersion"`
	Description     string     `json:"description"`
	Reason          string     `json:"reason"`
	CreTime         time.Time  `json:"creTime"`
	UpTime          time.Time  `json:"upTime"`
	DlvTime         time.Time  `json:"dlvTime"`
}

// InstanceDetailView 详情用只读投影，全量返回节点与动作树
type InstanceDetailView struct {
	InstanceView
	Context map[string]any `json:"context"`
	Nodes   []NodeView     `json:"nodes"`
}

type NodeView struct {
	ID       NodeID     `json:"id"`
	ParentID NodeID     `json:"parentId"`
	Level    NodeLevel  `json:"level"`
	Status   NodeStatus `json:"status"`
	IsResume bool       `json:"isResume"`
	// IsPause 有效暂停态：自身为暂停根或任一祖先为暂停根。
	IsPause bool      `json:"isPause"`
	Output  Output    `json:"output"`
	Err     string    `json:"err"`
	CostMS  int64     `json:"costMs"`
	Acts    []ActView `json:"acts"`
}

type ActView struct {
	Kind   ActKind        `json:"kind"`
	Name   ActionName     `json:"name"`
	Status ActStatus      `json:"status"`
	Input  map[string]any `json:"input"`
	Output Output         `json:"output"`
	Err    string         `json:"err"`
	CostMS int64          `json:"costMs"`
}

// TemplateView 模板对外展示（模板只存一次，无 UpTime）
type TemplateView struct {
	ID          TemplateID `json:"id"`
	APIVersion  string     `json:"apiVersion"`
	Version     string     `json:"version"`
	Description string     `json:"description"`
	CreTime     time.Time  `json:"creTime"`
}

// TemplateDetailView 模板详情：在列表视图基础上携带原始模板内容与结构化步骤骨架。
type TemplateDetailView struct {
	TemplateView
	Content string        `json:"content"`
	Stages  []TplNodeView `json:"stages"`
}

// TplNodeView 模板结构化步骤节点（Stage→Step→Task 树），供前端渲染完整链路骨架。
type TplNodeView struct {
	ID       string        `json:"id"`
	Level    NodeLevel     `json:"level"`
	ParentID string        `json:"parentId"`
	Desc     string        `json:"description"`
	Children []TplNodeView `json:"children"`
}

type PageQuery struct {
	Page int `json:"page"`
	Size int `json:"size"`
}

type PageResult struct {
	List  []InstanceView `json:"list"`
	Total int            `json:"total"`
	Page  int            `json:"page"`
	Size  int            `json:"size"`
}
