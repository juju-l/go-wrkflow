package v1

import "gopkg.in/yaml.v3"

// FlowTpl 一份模板的完整定义：apiVersion / kind / metadata / spec 四段，对应模板 YAML 的顶层结构。
// 运行期模型只读；持久化时拆为 TemplateRecord（见 persistence.go），不再保存第二份原文。
type FlowTpl struct {
	APIVersion string   `yaml:"apiVersion" json:"apiVersion"`
	Kind       string   `yaml:"kind" json:"kind"`
	Metadata   Metadata `yaml:"metadata" json:"metadata"`
	Spec       Spec     `yaml:"spec" json:"spec"`
}

// Metadata 模板标识：ID + Description + Version 三元组唯一确定一个模板版本。
type Metadata struct {
	ID          string `yaml:"id" json:"id"`
	Description string `yaml:"description" json:"description"`
	Version     string `yaml:"version" json:"version"`
}

// Spec 模板主体：上下文变量、Stage 列表与自定义状态。
type Spec struct {
	Context  map[string]any `yaml:"context" json:"context"`
	Stages   []Stage        `yaml:"stages" json:"stages"`
	CuStates map[string]any `yaml:"cuStates" json:"cuStates"`
}

// CloneSpec 深拷贝模板主体，同时修正 JSON 存储带来的数值类型漂移：
// JSON 反序列化把整数读成 float64，经 YAML 往返后整数值回到 int、真小数保持 float64；
// map/slice 也全部重建，避免多个实例共享同一份模板数据。
func CloneSpec(spec Spec) (Spec, error) {
	data, err := yaml.Marshal(spec)
	if err != nil {
		return Spec{}, err
	}
	var out Spec
	if err := yaml.Unmarshal(data, &out); err != nil {
		return Spec{}, err
	}
	return out, nil
}

type Stage struct {
	Meta  `yaml:",inline"`
	Ext   `yaml:",inline"`
	Steps []Step `yaml:"steps" json:"steps"`
}

type Step struct {
	Meta  `yaml:",inline"`
	Ext   `yaml:",inline"`
	Tasks []Task `yaml:"tasks" json:"tasks"`
}

type Task struct {
	Meta    `yaml:",inline"`
	Ext     `yaml:",inline"`
	Depends []string `yaml:"depends" json:"depends"`
}

type Ext struct {
	Input     map[string]any `yaml:"input" json:"input"`
	Output    map[string]any `yaml:"output" json:"output"`
	When      map[string]any `yaml:"when" json:"when"`
	Retry     Retry          `yaml:"retry" json:"retry"`
	Timeout   string         `yaml:"timeout" json:"timeout"`
	BeforeAct []Act          `yaml:"beforeAct" json:"beforeAct"`
	AfterAct  []Act          `yaml:"afterAct" json:"afterAct"`
	Action    []Act          `yaml:"action" json:"action"`
	IsSuspend bool           `yaml:"isSuspend" json:"isSuspend"`
}

type Retry struct {
	Count    int    `yaml:"count" json:"count"`
	Interval string `yaml:"interval" json:"interval"`
	Backoff  string `yaml:"backoff" json:"backoff"`
}

type Meta struct {
	ID          string `yaml:"id" json:"id"`
	Description string `yaml:"description" json:"description"`
	Version     string `yaml:"version" json:"version"`
}

type Act struct {
	Name   string         `yaml:"name" json:"name"`
	Params map[string]any `yaml:"params" json:"params"`
}

type Output map[string]any

type InstanceID string

type NodeID string

type ActionName string

type TemplateID string

type InstanceStatus string

const (
	InstanceRunning    InstanceStatus = "Running"
	InstanceSuspended  InstanceStatus = "Suspended"
	InstanceCompleted  InstanceStatus = "Completed"
	InstanceFailed     InstanceStatus = "Failed"
	InstanceTerminated InstanceStatus = "Terminated"
)

type NodeLevel string

const (
	LevelStage NodeLevel = "Stage"
	LevelStep  NodeLevel = "Step"
	LevelTask  NodeLevel = "Task"
)

type NodeStatus string

const (
	NodePending        NodeStatus = "Pending"
	NodeWaitingDepends NodeStatus = "WaitingDepends"
	NodeRunning        NodeStatus = "Running"
	NodeSucceeded      NodeStatus = "Succeeded"
	NodeFailed         NodeStatus = "Failed"
	NodeSkipped        NodeStatus = "Skipped"
	NodeSuspended      NodeStatus = "Suspended"
)

type ActKind string

const (
	ActBefore ActKind = "Before"
	ActMain   ActKind = "Main"
	ActAfter  ActKind = "After"
)

type ActStatus string

const (
	ActPending   ActStatus = "Pending"
	ActRunning   ActStatus = "Running"
	ActSucceeded ActStatus = "Succeeded"
	ActFailed    ActStatus = "Failed"
	ActSkipped   ActStatus = "Skipped"
)
