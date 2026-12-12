package v1

import "time"

/* import */
///
type InstanceRecord struct {
	ID              InstanceID
	APIVersion      string
	TemplateID      TemplateID
	TemplateVersion string
	Description     string
	Status          InstanceStatus
	Vars            map[string]any
	Nodes           []*NodeRecord
	Reason          string
	CreTime         time.Time
	UpTime          time.Time
	DlvTime         time.Time
}
