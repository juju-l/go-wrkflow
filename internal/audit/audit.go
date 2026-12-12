package audit

import (
	"sync"
	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
)

// Logger 操作审计记录与查询（当前内存，后续可持久化到仓储）
type Logger struct {
	mu      sync.RWMutex
	records []*v1.Event
}

func New() *Logger { return &Logger{} }

var _ v1.AuditLogger = (*Logger)(nil)

func (l *Logger) Record(e *v1.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.records = append(l.records, e)
}

func (l *Logger) Query(q v1.AuditQuery) ([]*v1.Event, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := make([]*v1.Event, 0, len(l.records))
	for _, e := range l.records {
		if q.InstanceID != "" && e.InstanceID != q.InstanceID {
			continue
		}
		if q.Operator != "" && e.Operator != q.Operator {
			continue
		}
		if !q.Start.IsZero() && e.Timestamp.Before(q.Start) {
			continue
		}
		if !q.End.IsZero() && e.Timestamp.After(q.End) {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}
