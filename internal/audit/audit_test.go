package audit

import (
	"testing"
	"time"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
)

func evt(id v1.InstanceID, operator string, ts time.Time) *v1.Event {
	return &v1.Event{InstanceID: id, Operator: operator, Timestamp: ts}
}

func TestQueryFilterByInstance(t *testing.T) {
	l := New(nil)
	l.Record(evt("inst-1", "alice", time.Now()))
	l.Record(evt("inst-2", "alice", time.Now()))

	out, err := l.Query(v1.AuditQuery{InstanceID: "inst-1"})
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if len(out) != 1 || out[0].InstanceID != "inst-1" {
		t.Fatalf("instance filter mismatch: %+v", out)
	}
}

func TestQueryFilterByOperator(t *testing.T) {
	l := New(nil)
	l.Record(evt("inst-1", "alice", time.Now()))
	l.Record(evt("inst-1", "bob", time.Now()))

	out, err := l.Query(v1.AuditQuery{Operator: "bob"})
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if len(out) != 1 || out[0].Operator != "bob" {
		t.Fatalf("operator filter mismatch: %+v", out)
	}
}

func TestQueryFilterByTimeRange(t *testing.T) {
	base := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	l := New(nil)
	l.Record(evt("inst-1", "alice", base.Add(-time.Hour)))
	l.Record(evt("inst-1", "alice", base))
	l.Record(evt("inst-1", "alice", base.Add(time.Hour)))

	out, err := l.Query(v1.AuditQuery{Start: base.Add(-30 * time.Minute), End: base.Add(30 * time.Minute)})
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if len(out) != 1 || !out[0].Timestamp.Equal(base) {
		t.Fatalf("time range filter mismatch: %+v", out)
	}
}
