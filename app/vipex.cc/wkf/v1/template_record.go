package v1

import "time"

/* import */
///
// 唯一键: (ID, Description, Version)
type TemplateRecord struct {
	ID          TemplateID
	APIVersion  string
	Version     string
	Description string
	Content     string
	CreTime     time.Time
	UpTime      time.Time
}
