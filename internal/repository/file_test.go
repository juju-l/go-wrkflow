package repository

import (
	"testing"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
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
