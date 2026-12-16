package v1

import "time"

// InstanceRecord 实例运行态记录。CreTime 由仓储首次落库时补，UpTime / DlvTime 由引擎维护。
type InstanceRecord struct {
	ID              InstanceID     `json:"id"`
	APIVersion      string         `json:"apiVersion"`
	TemplateID      TemplateID     `json:"templateId"`
	TemplateVersion string         `json:"templateVersion"`
	Description     string         `json:"description"`
	Status          InstanceStatus `json:"status"`
	// IsPause 标记实例根为暂停作用域根；节点级暂停只写在 NodeRecord 上。
	IsPause bool           `json:"isPause"`
	Vars    map[string]any `json:"vars"`
	Nodes   []*NodeRecord  `json:"nodes"`
	Reason  string         `json:"reason"`
	CreTime time.Time      `json:"creTime"`
	UpTime  time.Time      `json:"upTime"`
	DlvTime time.Time      `json:"dlvTime"`
}

// NodeRecord 节点运行态记录。CreTime 由仓储首次落库补（SaveNodeState 或整树 SaveInstance），UpTime / DlvTime 由引擎维护。
type NodeRecord struct {
	InstanceID InstanceID `json:"instanceId"`
	ID         NodeID     `json:"id"`
	ParentID   NodeID     `json:"parentId"`
	Level      NodeLevel  `json:"level"`
	TemplateID string     `json:"templateId"`
	Status     NodeStatus `json:"status"`
	IsResume   bool       `json:"isResume"`
	// IsPause 标记该节点为暂停作用域根（只写根，后代由视图投影沿 ParentID 派生）。
	IsPause    bool           `json:"isPause"`
	Input      map[string]any `json:"input"`
	Output     Output         `json:"output"`
	Acts       []*ActState    `json:"acts"`
	RetryCount int            `json:"retryCount"`
	Err        string         `json:"err"`
	CostMS     int64          `json:"costMs"`
	CreTime    time.Time      `json:"creTime"`
	UpTime     time.Time      `json:"upTime"`
	DlvTime    time.Time      `json:"dlvTime"`
}

// ActState 动作运行态：由引擎写入并随节点落盘，同时直接作为对外投影，
// 不再维护独立的 ActView；存储字段即详情字段。
type ActState struct {
	Kind       ActKind        `json:"kind"`
	Name       ActionName     `json:"name"`
	Input      map[string]any `json:"input"`
	Output     Output         `json:"output"`
	Status     ActStatus      `json:"status"`
	Err        string         `json:"err"`
	CostMS     int64          `json:"costMs"`
	RetryCount int            `json:"retryCount"`
	CreTime    time.Time      `json:"creTime"`
	UpTime     time.Time      `json:"upTime"`
	DlvTime    time.Time      `json:"dlvTime"`
}

// TemplateRecord 模板持久化记录：FlowTpl 的扁平结构（metadata 拆成顶层列）+ 三个时间字段。
// 唯一键: (ID, Description, Version)。
type TemplateRecord struct {
	ID          TemplateID `json:"id"`
	APIVersion  string     `json:"apiVersion"`
	Kind        string     `json:"kind"`
	Version     string     `json:"version"`
	Description string     `json:"description"`
	Spec        Spec       `json:"spec"`
	CreTime     time.Time  `json:"creTime"`
	UpTime      time.Time  `json:"upTime"`
	// DlvTime 模板无投递语义，恒为零值；保留字段只为与实例/节点/动作/事件保持同一套时间结构。
	DlvTime time.Time `json:"dlvTime"`
}

// NewTemplateRecord 由完整模板生成持久化记录；生产路径只负责塞值，
// CreTime 由仓储在为零时补，UpTime 由调用方（引擎）写入。
func NewTemplateRecord(tpl *FlowTpl) *TemplateRecord {
	return &TemplateRecord{
		ID:          TemplateID(tpl.Metadata.ID),
		APIVersion:  tpl.APIVersion,
		Kind:        tpl.Kind,
		Version:     tpl.Metadata.Version,
		Description: tpl.Metadata.Description,
		Spec:        tpl.Spec,
	}
}

// ToFlowTpl 由记录重组回完整模板：metadata 三段回填，其余字段原样取用。
func (r *TemplateRecord) ToFlowTpl() *FlowTpl {
	return &FlowTpl{
		APIVersion: r.APIVersion,
		Kind:       r.Kind,
		Metadata: Metadata{
			ID:          string(r.ID),
			Description: r.Description,
			Version:     r.Version,
		},
		Spec: r.Spec,
	}
}

type InstanceQuery struct {
	TemplateID TemplateID
	Status     InstanceStatus
	Keyword    string
	Page       int
	Size       int
}
