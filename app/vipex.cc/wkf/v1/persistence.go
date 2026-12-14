package v1

import "time"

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
	Acts       []*ActRecord   `json:"acts"`
	RetryCount int            `json:"retryCount"`
	Err        string         `json:"err"`
	CostMS     int64          `json:"costMs"`
	CreTime    time.Time      `json:"creTime"`
	UpTime     time.Time      `json:"upTime"`
	DlvTime    time.Time      `json:"dlvTime"`
}

type ActRecord struct {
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

// 唯一键: (ID, Description, Version)
type TemplateRecord struct {
	ID          TemplateID `json:"id"`
	APIVersion  string     `json:"apiVersion"`
	Version     string     `json:"version"`
	Description string     `json:"description"`
	Content     string     `json:"content"`
	CreTime     time.Time  `json:"creTime"`
	UpTime      time.Time  `json:"upTime"`
}

type InstanceQuery struct {
	TemplateID TemplateID
	Status     InstanceStatus
	Keyword    string
	Page       int
	Size       int
}
