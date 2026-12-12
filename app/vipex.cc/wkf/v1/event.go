package v1

import "time"

/* import */
///
type EventType string

const (
	// 系统事件
	EventSystemStarted EventType = "SystemStarted"
	EventSystemStopped EventType = "SystemStopped"
	EventSystemUnknown EventType = "SystemUnknown"

	// 实例事件
	EventInstanceStarted    EventType = "InstanceStarted"
	EventInstanceSuspended  EventType = "InstanceSuspended"
	EventInstanceResumed    EventType = "InstanceResumed"
	EventInstanceCompleted  EventType = "InstanceCompleted"
	EventInstanceFailed     EventType = "InstanceFailed"
	EventInstanceTerminated EventType = "InstanceTerminated"
	EventInstanceTimeout    EventType = "InstanceTimeout"

	// 节点事件
	EventNodePending        EventType = "NodePending"
	EventNodeWaitingDepends EventType = "NodeWaitingDepends"
	EventNodeRunning        EventType = "NodeRunning"
	EventNodeSucceeded      EventType = "NodeSucceeded"
	EventNodeFailed         EventType = "NodeFailed"
	EventNodeSkipped        EventType = "NodeSkipped"
	EventNodeSuspended      EventType = "NodeSuspended"
	EventNodeResumed        EventType = "NodeResumed"
	EventNodeTimeout        EventType = "NodeTimeout"

	// 动作事件
	EventActStarted   EventType = "ActStarted"
	EventActSucceeded EventType = "ActSucceeded"
	EventActFailed    EventType = "ActFailed"
	EventActSkipped   EventType = "ActSkipped"
	EventActTimeout    EventType = "ActTimeout"

	// 操作审计事件
	EventOpResume EventType = "OpResume"
)

type Event struct {
	ID         string
	Type       EventType
	InstanceID InstanceID
	NodeID     NodeID
	ActKind    ActKind
	Timestamp  time.Time
	Operator   string
	Host       string
	Payload    map[string]any
}

type Subscription interface {
	ID() string
}

type EventBus interface {
	Publish(evt *Event)
	Subscribe(ch chan<- *Event) Subscription
	Unsubscribe(sub Subscription)
}
