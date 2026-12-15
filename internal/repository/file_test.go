package repository

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
)

// TestFileRepositoryReload 模拟进程重启：同目录重建仓储后，模板与实例记录应能从文件读回，
// 模板按 ID + Version + Description 三键定位。
func TestFileRepositoryReload(t *testing.T) {
	dir := t.TempDir()
	repo, err := NewFile(dir)
	if err != nil {
		t.Fatalf("new file repo: %v", err)
	}

	if err := repo.SaveTemplate(newTemplate("flow-a", "下单流程", "1.0.0")); err != nil {
		t.Fatalf("save template: %v", err)
	}
	inst := newInstance("inst-1", "flow-a", string(v1.InstanceRunning))
	inst.Description = "下单流程"
	inst.Nodes = []*v1.NodeRecord{
		{ID: "t1", Level: v1.LevelTask, Status: v1.NodeSucceeded, Output: v1.Output{"k": "v"}},
	}
	if err := repo.SaveInstance(inst); err != nil {
		t.Fatalf("save instance: %v", err)
	}

	// 模拟重启：同目录再开一个仓储，历史记录从文件加载。
	reloaded, err := NewFile(dir)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}

	tpl, err := reloaded.LoadTemplate("flow-a", "1.0.0", "下单流程")
	if err != nil {
		t.Fatalf("load template: %v", err)
	}
	if tpl.Version != "1.0.0" {
		t.Fatalf("template version = %s", tpl.Version)
	}

	got, err := reloaded.LoadInstance("inst-1")
	if err != nil {
		t.Fatalf("load instance: %v", err)
	}
	if got.Status != v1.InstanceRunning {
		t.Fatalf("instance status = %s", got.Status)
	}
	if len(got.Nodes) != 1 || got.Nodes[0].Output["k"] != "v" {
		t.Fatalf("nodes reload mismatch: %+v", got.Nodes)
	}

	// 三键版本不匹配应返回 NotFound。
	if _, err := reloaded.LoadTemplate("flow-a", "9.9.9", "下单流程"); err != v1.ErrNotFound {
		t.Fatalf("expect NotFound, got %v", err)
	}
}

// TestFileRepositoryEventsReload 模拟重启：事件平铺在 events/ 下、一条一个 JSON 文件，
// 重建仓储后历史事件应能从文件读回并按条件过滤。
func TestFileRepositoryEventsReload(t *testing.T) {
	dir := t.TempDir()
	repo, err := NewFile(dir)
	if err != nil {
		t.Fatalf("new file repo: %v", err)
	}
	base := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	events := []*v1.Event{
		{InstanceID: "inst-1", Operator: "alice", Type: v1.EventInstanceStarted, Timestamp: base},
		{InstanceID: "inst-1", Operator: "alice", Type: v1.EventNodeSucceeded, Timestamp: base.Add(time.Minute)},
		{InstanceID: "inst-2", Operator: "bob", Type: v1.EventInstanceFailed, Timestamp: base.Add(2 * time.Minute)},
	}
	for _, evt := range events {
		if err := repo.SaveEvent(evt); err != nil {
			t.Fatalf("save event: %v", err)
		}
	}

	// 每条事件应落在 events/<事件ID>.json（平铺，不再按实例分目录）。
	for _, evt := range events {
		name := filepath.Join(dir, "events", evt.ID+".json")
		if _, err := os.Stat(name); err != nil {
			t.Fatalf("event file missing %s: %v", name, err)
		}
	}

	// 模拟重启：同目录重建仓储，事件从文件回填内存。
	reloaded, err := NewFile(dir)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}

	all, err := reloaded.QueryEvents(v1.AuditQuery{})
	if err != nil || len(all) != 3 {
		t.Fatalf("reload events mismatch: %d, err=%v", len(all), err)
	}
	byInst, err := reloaded.QueryEvents(v1.AuditQuery{InstanceID: "inst-1"})
	if err != nil || len(byInst) != 2 {
		t.Fatalf("instance filter mismatch: %d, err=%v", len(byInst), err)
	}
	byOp, err := reloaded.QueryEvents(v1.AuditQuery{Operator: "bob"})
	if err != nil || len(byOp) != 1 || byOp[0].InstanceID != "inst-2" {
		t.Fatalf("operator filter mismatch: %+v, err=%v", byOp, err)
	}
}

// TestFileRepositoryEventsIgnoreNonJSON 只加载 events/ 根目录下的 *.json：
// 子目录、*.jsonl 等其它文件一律忽略；损坏的 JSON 文件跳过、不阻断启动。
func TestFileRepositoryEventsIgnoreNonJSON(t *testing.T) {
	dir := t.TempDir()
	evtDir := filepath.Join(dir, "events")
	if err := os.MkdirAll(evtDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(evtDir, "new-1.json"),
		[]byte(`{"id":"new-1","type":"InstanceStarted","instanceId":"inst-8","timestamp":"2026-01-02T10:00:00Z"}`), 0o644); err != nil {
		t.Fatalf("write new: %v", err)
	}
	if err := os.WriteFile(filepath.Join(evtDir, "broken.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatalf("write broken: %v", err)
	}
	if err := os.WriteFile(filepath.Join(evtDir, "old.jsonl"),
		[]byte(`{"id":"old-1","instanceId":"inst-9"}`+"\n"), 0o644); err != nil {
		t.Fatalf("write legacy: %v", err)
	}
	sub := filepath.Join(evtDir, "inst-9")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sub, "nested.json"),
		[]byte(`{"id":"nested","instanceId":"inst-9"}`), 0o644); err != nil {
		t.Fatalf("write nested: %v", err)
	}

	repo, err := NewFile(dir)
	if err != nil {
		t.Fatalf("new file repo should tolerate broken event file: %v", err)
	}
	all, err := repo.QueryEvents(v1.AuditQuery{})
	if err != nil || len(all) != 1 || all[0].ID != "new-1" {
		t.Fatalf("events mismatch: %+v, err=%v", all, err)
	}
}
