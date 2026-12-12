package v1

/* import */
///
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

func init () {
	//
}
