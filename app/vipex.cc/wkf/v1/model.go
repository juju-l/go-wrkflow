package v1

type FlowTpl struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Metadata   struct {
		ID          string `yaml:"id"`
		Description string `yaml:"description"`
		Version     string `yaml:"version"`
	} `yaml:"metadata"`
	Spec struct {
		Context  map[string]any `yaml:"context"`
		Stages   []Stage        `yaml:"stages"`
		CuStates map[string]any `yaml:"cuStates"` //___
	} `yaml:"spec"`
	// Content 为原始模板文本（运行时携带，不参与 yaml 解析），用于持久化与重启恢复时解析回模板。
	Content string `yaml:"-" json:"content"`
}

type Stage struct {
	Meta  `yaml:",inline"`
	Ext   `yaml:",inline"`
	Steps []Step `yaml:"steps"`
}

type Step struct {
	Meta  `yaml:",inline"`
	Ext   `yaml:",inline"`
	Tasks []Task `yaml:"tasks"`
}

type Task struct {
	Meta    `yaml:",inline"`
	Ext     `yaml:",inline"`
	Depends []string `yaml:"depends"`
}

type Ext struct {
	Input     map[string]any `yaml:"input"`
	Output    map[string]any `yaml:"output"`
	When      map[string]any `yaml:"when"`
	Retry     Retry          `yaml:"retry"`
	Timeout   string         `yaml:"timeout"`
	BeforeAct []Act          `yaml:"beforeAct"`
	AfterAct  []Act          `yaml:"afterAct"`
	Action    []Act          `yaml:"action"`
	IsSuspend bool           `yaml:"isSuspend"`
}

type Retry struct {
	Count    int    `yaml:"count"`
	Interval string `yaml:"interval"` //___
	Backoff  string `yaml:"backoff"`
}

type Meta struct {
	ID          string `yaml:"id"`
	Description string `yaml:"description"` //___
	Version     string `yaml:"version"`
}

type Act struct {
	Name   string         `yaml:"name"`
	Params map[string]any `yaml:"params"`
	//___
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
