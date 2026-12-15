package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
	"go-wrkflow/internal/engine"
	"go-wrkflow/internal/executor"
	"go-wrkflow/util/ext"
)

const slowYaml = `
apiVersion: v1
kind: Flow
metadata:
  id: flow-slow
  description: 长任务
  version: 1.0.0
spec:
  stages:
    - id: s1
      steps:
        - id: st1
          tasks:
            - id: t1
              action:
                - name: slow
`

// slowExec 首次执行时通知测试已启动，然后挂在暂停点等待被恢复。
type slowExec struct {
	once    sync.Once
	started chan struct{}
}

func (s *slowExec) Name() v1.ActionName     { return "slow" }
func (s *slowExec) SetName(n v1.ActionName) { _ = n }

func (s *slowExec) Execute(ctx *ext.AsynCtx, _ v1.Act, _ v1.Logger) (v1.Output, error) {
	s.once.Do(func() { close(s.started) })
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.State() == ext.Paused {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if err := ctx.WaitPause(); err != nil {
		return nil, err
	}
	return v1.Output{"ok": true}, nil
}

// newControlMux 装配控制路由，返回 mux、引擎、模板与启动信号通道。
func newControlMux(t *testing.T) (http.Handler, *engine.Engine, *v1.FlowTpl, chan struct{}) {
	t.Helper()
	reg := executor.New()
	se := &slowExec{started: make(chan struct{})}
	reg.Register(se)
	e := engine.New(engine.WithRegistry(reg))

	tpl, err := e.ParseTemplate(strings.NewReader(slowYaml))
	if err != nil {
		t.Fatalf("parse template: %v", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/instances/{id}", getInstance(e))
	mux.HandleFunc("POST /api/v1/instances/{id}/pause", pauseInstance(e))
	mux.HandleFunc("POST /api/v1/instances/{id}/resume", resumeInstance(e))
	return mux, e, tpl, se.started
}

func detailOf(t *testing.T, mux http.Handler, id v1.InstanceID) v1.InstanceDetailView {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/instances/"+string(id), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("get instance status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var d v1.InstanceDetailView
	if err := json.NewDecoder(rec.Body).Decode(&d); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	return d
}

func postJSON(t *testing.T, mux http.Handler, path, body string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Code
}

func startSlow(t *testing.T, e *engine.Engine, tpl *v1.FlowTpl, started chan struct{}) v1.InstanceID {
	t.Helper()
	id, err := e.Run(tpl, nil, nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("executor did not start")
	}
	return id
}

// 无请求体等价于整实例暂停/恢复。
func TestPauseResume_InstanceScope(t *testing.T) {
	mux, e, tpl, started := newControlMux(t)
	id := startSlow(t, e, tpl, started)

	if code := postJSON(t, mux, "/api/v1/instances/"+string(id)+"/pause", ""); code != http.StatusOK {
		t.Fatalf("pause status = %d", code)
	}
	time.Sleep(60 * time.Millisecond)
	d := detailOf(t, mux, id)
	if d.Status != v1.InstanceSuspended || !d.IsPause {
		t.Fatalf("instance should be Suspended+paused, got %s isPause=%v", d.Status, d.IsPause)
	}

	if code := postJSON(t, mux, "/api/v1/instances/"+string(id)+"/resume", "{}"); code != http.StatusOK {
		t.Fatalf("resume status = %d", code)
	}
	if err := e.WaitInstance(id, 5*time.Second); err != nil {
		t.Fatalf("wait: %v", err)
	}
	d = detailOf(t, mux, id)
	if d.Status != v1.InstanceCompleted || d.IsPause {
		t.Fatalf("should complete and unpause, got %s isPause=%v", d.Status, d.IsPause)
	}
}

// 带 nodeId 只暂停该子树，实例状态保持 Running。
func TestPauseResume_NodeScope(t *testing.T) {
	mux, e, tpl, started := newControlMux(t)
	id := startSlow(t, e, tpl, started)

	if code := postJSON(t, mux, "/api/v1/instances/"+string(id)+"/pause", `{"nodeId":"t1"}`); code != http.StatusOK {
		t.Fatalf("pause node status = %d", code)
	}
	time.Sleep(60 * time.Millisecond)
	d := detailOf(t, mux, id)
	if d.Status != v1.InstanceRunning {
		t.Fatalf("instance should stay Running, got %s", d.Status)
	}
	var paused bool
	for _, n := range d.Nodes {
		if string(n.ID) == "t1" {
			paused = n.IsPause
		}
	}
	if !paused {
		t.Fatal("t1 should be paused")
	}

	if code := postJSON(t, mux, "/api/v1/instances/"+string(id)+"/resume", `{"nodeId":"t1"}`); code != http.StatusOK {
		t.Fatalf("resume node status = %d", code)
	}
	if err := e.WaitInstance(id, 5*time.Second); err != nil {
		t.Fatalf("wait: %v", err)
	}
	if d := detailOf(t, mux, id); d.Status != v1.InstanceCompleted {
		t.Fatalf("should complete, got %s", d.Status)
	}
}

// 不存在的节点按 ErrNotFound 映射为 404，避免前端静默误判成功。
func TestPause_UnknownNodeNotFound(t *testing.T) {
	mux, e, tpl, started := newControlMux(t)
	id := startSlow(t, e, tpl, started)

	if code := postJSON(t, mux, "/api/v1/instances/"+string(id)+"/pause", `{"nodeId":"nope"}`); code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", code)
	}
}

// 根暂停后对子节点执行恢复：等价于放行整棵树，不能报 500。
func TestResumeChildUnderInstancePause(t *testing.T) {
	mux, e, tpl, started := newControlMux(t)
	id := startSlow(t, e, tpl, started)

	if code := postJSON(t, mux, "/api/v1/instances/"+string(id)+"/pause", ""); code != http.StatusOK {
		t.Fatalf("pause status = %d", code)
	}
	time.Sleep(60 * time.Millisecond)

	if code := postJSON(t, mux, "/api/v1/instances/"+string(id)+"/resume", `{"nodeId":"t1"}`); code != http.StatusOK {
		t.Fatalf("resume child status = %d, want 200", code)
	}
	if err := e.WaitInstance(id, 5*time.Second); err != nil {
		t.Fatalf("wait: %v", err)
	}
	if d := detailOf(t, mux, id); d.Status != v1.InstanceCompleted || d.IsPause {
		t.Fatalf("instance should complete, got %s isPause=%v", d.Status, d.IsPause)
	}
}

// 状态冲突类错误返回 409，便于前端区分“时机不对”与真正的服务端故障。
func TestResumeConflictReturns409(t *testing.T) {
	mux, e, tpl, started := newControlMux(t)
	id := startSlow(t, e, tpl, started)
	_ = e.Pause(id, "s1")
	time.Sleep(60 * time.Millisecond)
	_ = e.Resume(id, "s1")
	if err := e.WaitInstance(id, 5*time.Second); err != nil {
		t.Fatalf("wait: %v", err)
	}

	// 实例已完成后再次恢复：不存在的模板休眠唤醒 → 状态冲突。
	if code := postJSON(t, mux, "/api/v1/instances/"+string(id)+"/resume", `{"nodeId":"t1"}`); code != http.StatusConflict {
		t.Fatalf("resume after completed status = %d, want 409", code)
	}
}
