package audit

import (
	"sync"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
)

// Logger 审计记录与查询的适配层：路线 B，事件持久化归仓储。
// repo 非空时读写都转发仓储；repo 为 nil 时退回内存切片（测试与默认兜底）。
type Logger struct {
	repo    v1.Repository
	mu      sync.RWMutex
	records []*v1.Event
}

func New(repo v1.Repository) *Logger {
	return &Logger{repo: repo}
}

var _ v1.AuditLogger = (*Logger)(nil)

// Record 写入审计事件；仓储写失败按契约静默丢弃（接口不返回 error）。
func (l *Logger) Record(e *v1.Event) {
	if l.repo != nil {
		_ = l.repo.SaveEvent(e)
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.records = append(l.records, e)
}

// Query 按实例/操作人/时间窗查询审计事件。
func (l *Logger) Query(q v1.AuditQuery) ([]*v1.Event, error) {
	if l.repo != nil {
		return l.repo.QueryEvents(q)
	}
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
