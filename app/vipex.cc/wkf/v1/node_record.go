package v1

import "time"

/* import */
///
type NodeRecord struct {
	InstanceID InstanceID
	ID         NodeID
	ParentID   NodeID
	Level      NodeLevel
	TemplateID string
	Status     NodeStatus
	IsResume   bool
	Input      map[string]any
	Output     Output
	Acts       []*ActRecord
	RetryCount int
	Err        string
	CostMS     int64
	CreTime    time.Time
	UpTime     time.Time
	DlvTime    time.Time
}
