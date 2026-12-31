package engine

import (
	"strings"
	"sync/atomic"
	"testing"

	"go-wrkflow/app/vipex.cc/wkf/v1"
)

// wakeTpl 同 Step 内：t1 默认休眠 → t2 依赖 t1 → t3 独立。用于验证唤醒后余下任务继续。
const wakeTpl = `
apiVersion: v1
kind: Flow
metadata:
  id: flow-w1
  description: 唤醒续跑
  version: 1.0.0
spec:
  stages:
    - id: s1
      steps:
        - id: st1
          tasks:
            - id: t1
              isSuspend: true
              action:
                - name: quick
            - id: t2
              depends: [t1]
              action:
                - name: quick
            - id: t3
              action:
                - name: quick
`

// doubleSuspendTpl 连续两个挂起点：唤醒第一个后应停在第二个。
const doubleSuspendTpl = `
apiVersion: v1
kind: Flow
metadata:
  id: flow-w2
  description: 连续挂起
  version: 1.0.0
spec:
  stages:
    - id: s1
      steps:
        - id: st1
          tasks:
            - id: t1
              isSuspend: true
              action:
                - name: quick
            - id: t2
              depends: [t1]
              isSuspend: true
              action:
                - name: quick
            - id: t3
              depends: [t2]
              action:
                - name: quick
`

// wakeFailTpl 唤醒后余下任务失败，失败应向上传播到实例。
const wakeFailTpl = `
apiVersion: v1
kind: Flow
metadata:
  id: flow-w3
  description: 唤醒后失败
  version: 1.0.0
spec:
  stages:
    - id: s1
      steps:
        - id: st1
          tasks:
            - id: t1
              isSuspend: true
              action:
                - name: quick
            - id: t2
              depends: [t1]
              action:
                - name: failExec
`

// wakeNextStageTpl 首个 Stage 内休眠，后续 Stage 正常：唤醒后不应重跑已成功的后续 Stage。
const wakeNextStageTpl = `
apiVersion: v1
kind: Flow
metadata:
  id: flow-w4
  description: 唤醒后续 Stage
  version: 1.0.0
spec:
  stages:
    - id: s1
      steps:
        - id: st1
          tasks:
            - id: t1
              isSuspend: true
              action:
                - name: quick
    - id: s2
      steps:
        - id: st2
          tasks:
            - id: t2
              action:
                - name: quick
`

// 唤醒后同 Step 余下 Task 继续跑，实例随之走到 Completed；已成功的任务不重跑。
func TestWakeContinuesStep(t *testing.T) {
	e := New()
	ce := &countingExec{name: "quick"}
	e.registry.Register(ce)

	instID, _ := e.Run(parseTpl(t, e, wakeTpl), nil, nil)
	wait(t, e, instID)

	detail, _ := e.GetInstance(instID)
	if detail.Status != v1.InstanceSuspended {
		t.Fatalf("instance should be Suspended before wake, got %s", detail.Status)
	}
	if got := atomic.LoadInt32(&ce.n); got != 1 {
		t.Fatalf("only the suspended task should run before wake, ran %d", got)
	}

	if err := e.Resume(instID, "t1"); err != nil {
		t.Fatalf("wake failed: %v", err)
	}

	detail, _ = e.GetInstance(instID)
	if detail.Status != v1.InstanceCompleted {
		t.Fatalf("instance should complete after wake, got %s", detail.Status)
	}
	if detail.DlvTime.IsZero() {
		t.Fatalf("terminal instance should carry dlvTime")
	}
	for _, id := range []string{"t1", "t2", "t3"} {
		if n := findNodeView(detail.Nodes, id); n == nil || n.Status != v1.NodeSucceeded {
			t.Fatalf("%s should be Succeeded after wake, got %+v", id, n)
		}
	}
	if got := atomic.LoadInt32(&ce.n); got != 3 {
		t.Fatalf("each task should run exactly once, total %d", got)
	}
}

// 唤醒后遇到下一个挂起点即停下，实例保持 Suspended；再唤醒第二个才结束。
func TestWakeStopsAtNextSuspend(t *testing.T) {
	e := New()
	e.registry.Register(&countingExec{name: "quick"})

	instID, _ := e.Run(parseTpl(t, e, doubleSuspendTpl), nil, nil)
	wait(t, e, instID)

	if err := e.Resume(instID, "t1"); err != nil {
		t.Fatalf("first wake failed: %v", err)
	}
	detail, _ := e.GetInstance(instID)
	if detail.Status != v1.InstanceSuspended {
		t.Fatalf("instance should stay Suspended at the second suspend point, got %s", detail.Status)
	}
	if n := findNodeView(detail.Nodes, "t2"); n == nil || n.Status != v1.NodeSuspended {
		t.Fatalf("t2 should be Suspended, got %+v", n)
	}
	if n := findNodeView(detail.Nodes, "t3"); n == nil || n.Status != v1.NodeSkipped {
		t.Fatalf("t3 should stay Skipped behind t2, got %+v", n)
	}

	if err := e.Resume(instID, "t2"); err != nil {
		t.Fatalf("second wake failed: %v", err)
	}
	detail, _ = e.GetInstance(instID)
	if detail.Status != v1.InstanceCompleted {
		t.Fatalf("instance should complete after second wake, got %s", detail.Status)
	}
	if n := findNodeView(detail.Nodes, "t3"); n == nil || n.Status != v1.NodeSucceeded {
		t.Fatalf("t3 should run after second wake, got %+v", n)
	}
}

// 唤醒后余下任务失败：错误按 finishParent 正常向上传播，实例 Failed。
func TestWakePropagatesFailure(t *testing.T) {
	e := New()
	e.registry.Register(&countingExec{name: "quick"})
	e.registry.Register(&fakeExec{name: "failExec", runErr: v1.ErrNotFound})

	instID, _ := e.Run(parseTpl(t, e, wakeFailTpl), nil, nil)
	wait(t, e, instID)

	if err := e.Resume(instID, "t1"); err != nil {
		t.Fatalf("wake failed: %v", err)
	}
	detail, _ := e.GetInstance(instID)
	if detail.Status != v1.InstanceFailed {
		t.Fatalf("instance should be Failed, got %s", detail.Status)
	}
	n2 := findNodeView(detail.Nodes, "t2")
	if n2 == nil || n2.Status != v1.NodeFailed {
		t.Fatalf("t2 should be Failed, got %+v", n2)
	}
	if !strings.Contains(n2.Err, "not found") {
		t.Fatalf("t2 err should carry the business error, got %q", n2.Err)
	}
}

// 唤醒后续跑会补后续 Stage，但已成功的 Stage 不重跑。
func TestWakeKeepsSucceededStage(t *testing.T) {
	e := New()
	ce := &countingExec{name: "quick"}
	e.registry.Register(ce)

	instID, _ := e.Run(parseTpl(t, e, wakeNextStageTpl), nil, nil)
	wait(t, e, instID)

	// 原始编排会顺序跑完所有 Stage：休眠只挡住自己所在子树，后续 Stage 已经跑过。
	detail, _ := e.GetInstance(instID)
	if n := findNodeView(detail.Nodes, "t2"); n == nil || n.Status != v1.NodeSucceeded {
		t.Fatalf("t2 should already be Succeeded before wake, got %+v", n)
	}
	before := atomic.LoadInt32(&ce.n)

	if err := e.Resume(instID, "t1"); err != nil {
		t.Fatalf("wake failed: %v", err)
	}
	detail, _ = e.GetInstance(instID)
	if detail.Status != v1.InstanceCompleted {
		t.Fatalf("instance should complete after wake, got %s", detail.Status)
	}
	if after := atomic.LoadInt32(&ce.n); after != before+1 {
		t.Fatalf("wake should only rerun the woken task, ran %d -> %d", before, after)
	}
}

// 由子节点派生的挂起态（Step/Stage 汇总 Suspended）不允许唤醒：避免重跑整棵子树覆盖已唤醒的 Task。
func TestWakeRejectsDerivedSuspend(t *testing.T) {
	e := New()
	e.registry.Register(&countingExec{name: "quick"})

	instID, _ := e.Run(parseTpl(t, e, wakeTpl), nil, nil)
	wait(t, e, instID)

	// st1 自身没有 isSuspend，它的 Suspended 是从 t1 汇总来的：唤醒它等于重跑整棵子树，
	// 会把已经挂起等待人工确认的 t1 覆盖掉，因此必须拒绝。
	err := e.Resume(instID, "st1")
	if err == nil || !strings.Contains(err.Error(), "suspended by its descendants") {
		t.Fatalf("derived suspend wake should be rejected, got %v", err)
	}
	detail, _ := e.GetInstance(instID)
	if n := findNodeView(detail.Nodes, "t1"); n == nil || n.Status != v1.NodeSuspended {
		t.Fatalf("t1 must stay Suspended after rejected wake, got %+v", n)
	}

	// 真正的挂起点本身仍然可以唤醒。
	if err := e.Resume(instID, "t1"); err != nil {
		t.Fatalf("wake task failed: %v", err)
	}
}
