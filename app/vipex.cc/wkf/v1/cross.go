package v1

import (
	"errors"
	"time"
)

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
	// 控制态暂停/放行：与上面的模板休眠（Suspended/Resumed）是两套语义，不复用。
	EventNodePaused   EventType = "NodePaused"
	EventNodeReleased EventType = "NodeReleased"

	// 动作事件
	EventActStarted   EventType = "ActStarted"
	EventActSucceeded EventType = "ActSucceeded"
	EventActFailed    EventType = "ActFailed"
	EventActSkipped   EventType = "ActSkipped"
	EventActTimeout   EventType = "ActTimeout"

	// 操作审计事件
	EventOpResume EventType = "OpResume"
	EventOpPause  EventType = "OpPause"
)

// Event 同时承担总线消息、WS 下行报文与审计存储行（events/<id>.json）；
// 三种角色字段完全一致，保持单一结构，不拆分 EventRecord。
type Event struct {
	ID         string     `json:"id"`
	Type       EventType  `json:"type"`
	InstanceID InstanceID `json:"instanceId"`
	NodeID     NodeID     `json:"nodeId"`
	ActKind    ActKind    `json:"actKind"`
	// 事件统一使用三个时间字段：CreTime 为事件发生时间（引擎写入），UpTime/DlvTime 预留，当前恒为零值。
	CreTime  time.Time      `json:"creTime"`
	UpTime   time.Time      `json:"upTime"`
	DlvTime  time.Time      `json:"dlvTime"`
	Operator string         `json:"operator"`
	Host     string         `json:"host"`
	Payload  map[string]any `json:"payload"`
}

type EventBus interface {
	Publish(evt *Event)
	Subscribe(ch chan<- *Event) Subscription
	Unsubscribe(sub Subscription)
}

type AuditQuery struct {
	InstanceID InstanceID
	Operator   string
	Start      time.Time
	End        time.Time
}

type AuditLogger interface {
	Record(evt *Event)
	Query(q AuditQuery) ([]*Event, error)
}

type LogField struct {
	Key   string
	Value any
}

type Logger interface {
	Debug(msg string, fields ...LogField)
	Info(msg string, fields ...LogField)
	Warn(msg string, fields ...LogField)
	Error(msg string, fields ...LogField)
}

var (
	ErrNotFound         = errors.New("instance not found")
	ErrExecutorNotFound = errors.New("executor not found")
	ErrExecutorRunNil   = errors.New("executor run function is nil")
	ErrAlreadyResumed   = errors.New("already resumed, cannot repeat execute")
	ErrSuspended        = errors.New("node suspended, waiting for resume")
	ErrNodeNotRunning   = errors.New("node is not running, cannot pause")
	ErrTerminated       = errors.New("instance already terminated")
	ErrNotImplemented   = errors.New("not implemented")
)
