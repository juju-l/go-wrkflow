package repository

import (
	"testing"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
)

func newTemplate(id, desc, ver string) *v1.TemplateRecord {
	return &v1.TemplateRecord{
		ID:          v1.TemplateID(id),
		Description: desc,
		Version:     ver,
		APIVersion:  "v1",
		Kind:        "Flow",
		Spec: v1.Spec{Stages: []v1.Stage{{
			Meta: v1.Meta{ID: "s1", Description: "阶段"},
		}}},
	}
}

func newInstance(id, tplID, status string) *v1.InstanceRecord {
	return &v1.InstanceRecord{
		ID:         v1.InstanceID(id),
		TemplateID: v1.TemplateID(tplID),
		Status:     v1.InstanceStatus(status),
	}
}

func TestTemplateSaveLoad(t *testing.T) {
	repo := NewMemory()
	repo.SaveTemplate(newTemplate("flow-a", "下单", "1.0.0"))
	repo.SaveTemplate(newTemplate("flow-a", "下单", "1.1.0"))

	rec, err := repo.LoadTemplate("flow-a", "1.1.0", "下单")
	if err != nil {
		t.Fatalf("load template failed: %v", err)
	}
	if rec.Version != "1.1.0" {
		t.Fatalf("version mismatch: %s", rec.Version)
	}

	if _, err := repo.LoadTemplate("flow-a", "9.9.9", "下单"); err != v1.ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	all, err := repo.QueryTemplates("flow-a")
	if err != nil || len(all) != 2 {
		t.Fatalf("query templates count mismatch: %d, err=%v", len(all), err)
	}
}

func TestInstanceSaveLoad(t *testing.T) {
	repo := NewMemory()
	repo.SaveInstance(newInstance("inst-1", "flow-a", "Running"))

	inst, err := repo.LoadInstance("inst-1")
	if err != nil {
		t.Fatalf("load instance failed: %v", err)
	}
	if inst.TemplateID != "flow-a" {
		t.Fatalf("template id mismatch: %s", inst.TemplateID)
	}
	if inst.CreTime.IsZero() {
		t.Fatal("CreTime should be filled by repository")
	}

	if _, err := repo.LoadInstance("inst-x"); err != v1.ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

// TestCreTimeOwnedByRepository 创建时间只在首次落库时补；更新时即使调用方传零值也保留原值。
func TestCreTimeOwnedByRepository(t *testing.T) {
	repo := NewMemory()
	inst := newInstance("inst-1", "flow-a", "Running")
	if err := repo.SaveInstance(inst); err != nil {
		t.Fatalf("save instance: %v", err)
	}
	created := inst.CreTime
	if created.IsZero() {
		t.Fatal("instance CreTime not filled")
	}

	next := *inst
	next.Status = "Succeeded"
	next.CreTime = time.Time{}
	if err := repo.SaveInstance(&next); err != nil {
		t.Fatalf("update instance: %v", err)
	}
	if !next.CreTime.Equal(created) {
		t.Fatalf("instance CreTime changed: %s -> %s", created, next.CreTime)
	}

	n := &v1.NodeRecord{InstanceID: "inst-1", ID: "n1", Status: v1.NodePending}
	if err := repo.SaveNodeState(n); err != nil {
		t.Fatalf("save node: %v", err)
	}
	nodeCreated := n.CreTime
	if nodeCreated.IsZero() {
		t.Fatal("node CreTime not filled")
	}
	nn := *n
	nn.Status = v1.NodeSucceeded
	nn.CreTime = time.Time{}
	if err := repo.SaveNodeState(&nn); err != nil {
		t.Fatalf("update node: %v", err)
	}
	nodes, err := repo.LoadNodeStates("inst-1")
	if err != nil || len(nodes) != 1 {
		t.Fatalf("load nodes: %v, %d", err, len(nodes))
	}
	if !nodes[0].CreTime.Equal(nodeCreated) {
		t.Fatalf("node CreTime changed: %s -> %s", nodeCreated, nodes[0].CreTime)
	}
}

func TestQueryInstancesFilterAndPage(t *testing.T) {
	repo := NewMemory()
	repo.SaveInstance(newInstance("i1", "flow-a", "Running"))
	repo.SaveInstance(newInstance("i2", "flow-a", "Failed"))
	repo.SaveInstance(newInstance("i3", "flow-b", "Running"))

	running, _ := repo.QueryInstances(v1.InstanceQuery{Status: "Running"})
	if len(running) != 2 {
		t.Fatalf("running count mismatch: %d", len(running))
	}

	byTpl, _ := repo.QueryInstances(v1.InstanceQuery{TemplateID: "flow-a"})
	if len(byTpl) != 2 {
		t.Fatalf("template filter count mismatch: %d", len(byTpl))
	}

	page1, _ := repo.QueryInstances(v1.InstanceQuery{Page: 1, Size: 2})
	if len(page1) != 2 {
		t.Fatalf("page1 count mismatch: %d", len(page1))
	}
	page2, _ := repo.QueryInstances(v1.InstanceQuery{Page: 2, Size: 2})
	if len(page2) != 1 {
		t.Fatalf("page2 count mismatch: %d", len(page2))
	}
}

func TestNodeState(t *testing.T) {
	repo := NewMemory()
	repo.SaveInstance(newInstance("inst-1", "flow-a", "Running"))

	n1 := &v1.NodeRecord{InstanceID: "inst-1", ID: "n1", Status: v1.NodePending}
	if err := repo.SaveNodeState(n1); err != nil {
		t.Fatalf("save node failed: %v", err)
	}

	n1.Status = v1.NodeSucceeded
	if err := repo.SaveNodeState(n1); err != nil {
		t.Fatalf("update node failed: %v", err)
	}

	nodes, err := repo.LoadNodeStates("inst-1")
	if err != nil {
		t.Fatalf("load nodes failed: %v", err)
	}
	if len(nodes) != 1 || nodes[0].Status != v1.NodeSucceeded {
		t.Fatalf("node state mismatch: %+v", nodes)
	}

	ghost := &v1.NodeRecord{InstanceID: "inst-x", ID: "nx"}
	if err := repo.SaveNodeState(ghost); err != v1.ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestSaveContext(t *testing.T) {
	repo := NewMemory()
	repo.SaveInstance(newInstance("inst-1", "flow-a", "Running"))

	if err := repo.SaveContext("inst-1", map[string]any{"a": 1}); err != nil {
		t.Fatalf("save context failed: %v", err)
	}
	if err := repo.SaveContext("inst-1", map[string]any{"b": 2}); err != nil {
		t.Fatalf("merge context failed: %v", err)
	}

	inst, _ := repo.LoadInstance("inst-1")
	if inst.Vars["a"] != 1 || inst.Vars["b"] != 2 {
		t.Fatalf("vars mismatch: %+v", inst.Vars)
	}

	if err := repo.SaveContext("inst-x", map[string]any{"c": 3}); err != v1.ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestEventsQueryFilter(t *testing.T) {
	repo := NewMemory()
	base := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	if err := repo.SaveEvent(&v1.Event{InstanceID: "inst-1", Operator: "alice", CreTime: base}); err != nil {
		t.Fatalf("save event: %v", err)
	}
	if err := repo.SaveEvent(&v1.Event{InstanceID: "inst-2", Operator: "alice", CreTime: base.Add(time.Hour)}); err != nil {
		t.Fatalf("save event: %v", err)
	}
	if err := repo.SaveEvent(&v1.Event{InstanceID: "inst-1", Operator: "bob", CreTime: base.Add(2 * time.Hour)}); err != nil {
		t.Fatalf("save event: %v", err)
	}

	byInst, err := repo.QueryEvents(v1.AuditQuery{InstanceID: "inst-1"})
	if err != nil || len(byInst) != 2 {
		t.Fatalf("instance filter mismatch: %d, err=%v", len(byInst), err)
	}
	byOp, err := repo.QueryEvents(v1.AuditQuery{Operator: "bob"})
	if err != nil || len(byOp) != 1 || byOp[0].InstanceID != "inst-1" {
		t.Fatalf("operator filter mismatch: %+v, err=%v", byOp, err)
	}
	byRange, err := repo.QueryEvents(v1.AuditQuery{Start: base.Add(-30 * time.Minute), End: base.Add(30 * time.Minute)})
	if err != nil || len(byRange) != 1 || !byRange[0].CreTime.Equal(base) {
		t.Fatalf("time range filter mismatch: %+v, err=%v", byRange, err)
	}

	if err := repo.SaveEvent(nil); err == nil {
		t.Fatalf("nil event should error")
	}
}
