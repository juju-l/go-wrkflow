package v1

import "time"

/* import */
///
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
