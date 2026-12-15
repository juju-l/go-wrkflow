package engine

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
	"go-wrkflow/util/ext"
)

const pauseTpl = `
apiVersion: v1
kind: Flow
metadata:
  id: flow-p
  description: 暂停测试
  version: 1.0.0
spec:
  stages:
    - id: s1
      steps:
        - id: st1
          tasks:
            - id: t1
              action:
                - name: block
            - id: t2
              depends: [t1]
              action:
                - name: quick
`

// blockingExec 首个动作开始后等待控制态进入暂停，再阻塞直到恢复。
type blockingExec struct {
	name    v1.ActionName
	started chan struct{}
	once    sync.Once
}

func (b *blockingExec) Name() v1.ActionName     { return b.name }
func (b *blockingExec) SetName(n v1.ActionName) { b.name = n }

func (b *blockingExec) Execute(ctx *ext.AsynCtx, _ v1.Act, _ v1.Logger) (v1.Output, error) {
	b.once.Do(func() { close(b.started) })
	return v1.Output{"ok": true}, waitPaused(ctx, 2*time.Second)
}

// waitPaused 等待上下文进入暂停态后阻塞，模拟长任务在暂停点让出执行权。
func waitPaused(ctx *ext.AsynCtx, d time.Duration) error {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if ctx.State() == ext.Paused {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	return ctx.WaitPause()
}

// countingExec 记录被调用次数，用于判断后继任务是否被执行。
type countingExec struct {
	name v1.ActionName
	n    int32
}

func (c *countingExec) Name() v1.ActionName     { return c.name }
func (c *countingExec) SetName(n v1.ActionName) { c.name = n }
func (c *countingExec) Execute(*ext.AsynCtx, v1.Act, v1.Logger) (v1.Output, error) {
	atomic.AddInt32(&c.n, 1)
	return v1.Output{}, nil
}

func TestPauseScope_TaskBlocksDescendants(t *testing.T) {
	e := New()
	be := &blockingExec{name: "block", started: make(chan struct{})}
	ce := &countingExec{name: "quick"}
	e.registry.Register(be)
	e.registry.Register(ce)

	instID, err := e.Run(parseTpl(t, e, pauseTpl), nil, nil)
	if err != nil {
		t.Fatalf("run failed: %v", err)
	}
	<-be.started

	if err := e.Pause(instID, "t1"); err != nil {
		t.Fatalf("pause t1 failed: %v", err)
	}
	time.Sleep(60 * time.Millisecond)

	detail, _ := e.GetInstance(instID)
	// 节点级暂停不改实例状态，只体现在节点的有效暂停位上。
	if detail.Status != v1.InstanceRunning || detail.IsPause {
		t.Fatalf("instance should stay Running, got %s isPause=%v", detail.Status, detail.IsPause)
	}
	n1 := findNodeView(detail.Nodes, "t1")
	if n1 == nil || !n1.IsPause || n1.Status != v1.NodeRunning {
		t.Fatalf("t1 should be Running+paused, got %+v", n1)
	}
	if got := atomic.LoadInt32(&ce.n); got != 0 {
		t.Fatalf("t2 must not run while t1 paused, ran %d times", got)
	}

	if err := e.Resume(instID, "t1"); err != nil {
		t.Fatalf("resume t1 failed: %v", err)
	}
	wait(t, e, instID)

	detail, _ = e.GetInstance(instID)
	if detail.Status != v1.InstanceCompleted {
		t.Fatalf("status mismatch after resume: %s", detail.Status)
	}
	if got := atomic.LoadInt32(&ce.n); got != 1 {
		t.Fatalf("t2 should run once after resume, got %d", got)
	}
}

func TestPauseScope_InstanceStopsAll(t *testing.T) {
	e := New()
	be := &blockingExec{name: "block", started: make(chan struct{})}
	ce := &countingExec{name: "quick"}
	e.registry.Register(be)
	e.registry.Register(ce)

	instID, _ := e.Run(parseTpl(t, e, pauseTpl), nil, nil)
	<-be.started

	if err := e.Pause(instID, ""); err != nil {
		t.Fatalf("pause instance failed: %v", err)
	}
	time.Sleep(60 * time.Millisecond)

	detail, _ := e.GetInstance(instID)
	if detail.Status != v1.InstanceSuspended || !detail.IsPause {
		t.Fatalf("instance should be Suspended+paused, got %s isPause=%v", detail.Status, detail.IsPause)
	}
	if atomic.LoadInt32(&ce.n) != 0 {
		t.Fatal("descendant task must not run while instance paused")
	}

	if err := e.Resume(instID, ""); err != nil {
		t.Fatalf("resume instance failed: %v", err)
	}
	wait(t, e, instID)

	detail, _ = e.GetInstance(instID)
	if detail.Status != v1.InstanceCompleted || detail.IsPause {
		t.Fatalf("instance should be Completed and unpaused, got %s isPause=%v", detail.Status, detail.IsPause)
	}
}

func TestPauseScope_StagePausesSubtree(t *testing.T) {
	e := New()
	be := &blockingExec{name: "block", started: make(chan struct{})}
	ce := &countingExec{name: "quick"}
	e.registry.Register(be)
	e.registry.Register(ce)

	instID, _ := e.Run(parseTpl(t, e, pauseTpl), nil, nil)
	<-be.started

	if err := e.Pause(instID, "s1"); err != nil {
		t.Fatalf("pause stage failed: %v", err)
	}
	time.Sleep(60 * time.Millisecond)

	detail, _ := e.GetInstance(instID)
	for _, id := range []string{"s1", "st1", "t1"} {
		n := findNodeView(detail.Nodes, id)
		if n == nil || !n.IsPause {
			t.Fatalf("%s should derive paused, got %+v", id, n)
		}
	}
	if atomic.LoadInt32(&ce.n) != 0 {
		t.Fatal("tasks under paused stage must not run")
	}

	if err := e.Resume(instID, "s1"); err != nil {
		t.Fatalf("resume stage failed: %v", err)
	}
	wait(t, e, instID)

	detail, _ = e.GetInstance(instID)
	if detail.Status != v1.InstanceCompleted {
		t.Fatalf("status mismatch: %s", detail.Status)
	}
	for _, id := range []string{"s1", "st1", "t1"} {
		if n := findNodeView(detail.Nodes, id); n == nil || n.IsPause {
			t.Fatalf("%s pause flag should be cleared, got %+v", id, n)
		}
	}
}

// 唤醒失败时回滚 IsResume，允许再次唤醒，而不是被 ErrAlreadyResumed 永久锁死。
func TestResumeSuspendNode_RollbackOnFailure(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "validate", runErr: v1.ErrNotFound})

	instID, _ := e.Run(parseTpl(t, e, suspendTpl), nil, nil)
	wait(t, e, instID)

	if err := e.Resume(instID, "t1"); err != nil {
		t.Fatalf("first resume failed: %v", err)
	}
	detail, _ := e.GetInstance(instID)
	n1 := findNodeView(detail.Nodes, "t1")
	if n1 == nil || n1.Status != v1.NodeFailed {
		t.Fatalf("t1 should be Failed after failed wake, got %+v", n1)
	}
	if n1.IsResume {
		t.Fatal("IsResume should roll back to false when wake fails")
	}
	if err := e.Resume(instID, "t1"); err == v1.ErrAlreadyResumed {
		t.Fatal("failed wake must stay retryable, got ErrAlreadyResumed")
	}
}

// 实例根暂停时，节点视图也应派生为暂停态（供页面统一渲染暂停样式）。
func TestProjectDetail_InstancePauseDerivesToNodes(t *testing.T) {
	d := projectDetail(&v1.InstanceRecord{
		ID:      "i1",
		Status:  v1.InstanceSuspended,
		IsPause: true,
		Nodes: []*v1.NodeRecord{
			{ID: "s1", Level: v1.LevelStage, Status: v1.NodeRunning},
			{ID: "t1", ParentID: "s1", Level: v1.LevelTask, Status: v1.NodeRunning},
		},
	})
	if d == nil || !d.IsPause {
		t.Fatalf("instance view should be paused: %+v", d)
	}
	for _, n := range d.Nodes {
		if !n.IsPause {
			t.Fatalf("node %s should derive paused", n.ID)
		}
	}

	// 未暂停实例不应误置节点暂停位。
	d = projectDetail(&v1.InstanceRecord{ID: "i2", Status: v1.InstanceRunning, Nodes: []*v1.NodeRecord{
		{ID: "s1", Level: v1.LevelStage, Status: v1.NodeRunning},
	}})
	if d.IsPause || d.Nodes[0].IsPause {
		t.Fatal("running instance must not report paused")
	}
}

// 根暂停覆盖整棵树：对任意子节点执行恢复都等价于放行实例根，不能返回“节点未暂停”。
func TestResumeChildUnderInstancePauseReleasesRoot(t *testing.T) {
	e := New()
	be := &blockingExec{name: "block", started: make(chan struct{})}
	ce := &countingExec{name: "quick"}
	e.registry.Register(be)
	e.registry.Register(ce)

	instID, _ := e.Run(parseTpl(t, e, pauseTpl), nil, nil)
	<-be.started

	if err := e.Pause(instID, ""); err != nil {
		t.Fatalf("pause instance failed: %v", err)
	}
	time.Sleep(60 * time.Millisecond)

	detail, _ := e.GetInstance(instID)
	if !detail.IsPause {
		t.Fatal("instance should be paused")
	}

	if err := e.Resume(instID, "t1"); err != nil {
		t.Fatalf("resume child under instance pause failed: %v", err)
	}
	wait(t, e, instID)

	detail, _ = e.GetInstance(instID)
	if detail.IsPause || detail.Status != v1.InstanceCompleted {
		t.Fatalf("instance should be released and completed, got %s isPause=%v", detail.Status, detail.IsPause)
	}
	if got := atomic.LoadInt32(&ce.n); got != 1 {
		t.Fatalf("t2 should run once after release, got %d", got)
	}
}

// 继承暂停位的节点：恢复应放行最近的暂停根，而不是只清自己。
func TestResumeInheritedPauseReleasesAncestor(t *testing.T) {
	e := New()
	be := &blockingExec{name: "block", started: make(chan struct{})}
	ce := &countingExec{name: "quick"}
	e.registry.Register(be)
	e.registry.Register(ce)

	instID, _ := e.Run(parseTpl(t, e, pauseTpl), nil, nil)
	<-be.started

	if err := e.Pause(instID, "s1"); err != nil {
		t.Fatalf("pause stage failed: %v", err)
	}
	time.Sleep(60 * time.Millisecond)

	if err := e.Resume(instID, "t1"); err != nil {
		t.Fatalf("resume inherited pause failed: %v", err)
	}
	wait(t, e, instID)

	detail, _ := e.GetInstance(instID)
	if n := findNodeView(detail.Nodes, "s1"); n == nil || n.IsPause {
		t.Fatalf("stage pause flag should be cleared, got %+v", n)
	}
	if detail.Status != v1.InstanceCompleted {
		t.Fatalf("status mismatch: %s", detail.Status)
	}
}

// 已进入终态的节点不再派生暂停展示，即使祖先处于暂停态。
func TestPausedViewSkipsTerminalNodes(t *testing.T) {
	inst := &v1.InstanceRecord{
		ID:      "i1",
		Status:  v1.InstanceSuspended,
		IsPause: true,
		Nodes: []*v1.NodeRecord{
			{ID: "s1", Level: v1.LevelStage, Status: v1.NodeRunning, IsPause: true},
			{ID: "st1", ParentID: "s1", Level: v1.LevelStep, Status: v1.NodeRunning},
			{ID: "t1", ParentID: "st1", Level: v1.LevelTask, Status: v1.NodeSucceeded},
			{ID: "t2", ParentID: "st1", Level: v1.LevelTask, Status: v1.NodeRunning},
		},
	}
	detail := projectDetail(inst)
	if n := findNodeView(detail.Nodes, "t1"); n == nil || n.IsPause {
		t.Fatalf("succeeded task should not derive paused, got %+v", n)
	}
	for _, id := range []string{"s1", "st1", "t2"} {
		if n := findNodeView(detail.Nodes, id); n == nil || !n.IsPause {
			t.Fatalf("%s should derive paused, got %+v", id, n)
		}
	}
}
