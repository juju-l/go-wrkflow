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

// TemplateView 模板列表项：只含标识与创建时间，不带模板主体。
type TemplateView struct {
	ID          TemplateID `json:"id"`
	APIVersion  string     `json:"apiVersion"`
	Kind        string     `json:"kind"`
	Version     string     `json:"version"`
	Description string     `json:"description"`
	CreTime     time.Time  `json:"creTime"`
}

// TemplateDetailView 模板详情：扁平结构，等价于 TemplateRecord 去掉内部字段，
// 模板主体通过 spec 返回（Stage→Step→Task 的完整定义），不再单独投影骨架。
type TemplateDetailView struct {
	TemplateView
	Spec    Spec      `json:"spec"`
	UpTime  time.Time `json:"upTime"`
	DlvTime time.Time `json:"dlvTime"`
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
