package v1

import "time"

/* import */
///
type ActRecord struct {
	Kind       ActKind
	Name       ActionName
	Input      map[string]any
	Output     Output
	Status     ActStatus
	Err        string
	CostMS     int64
	RetryCount int
	CreTime    time.Time
	UpTime     time.Time
	DlvTime    time.Time
}
