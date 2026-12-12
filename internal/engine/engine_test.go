package engine

import (
	"strings"
	"testing"
	"time"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
)

type fakeExec struct {
	name     v1.ActionName
	runErr   error
	out      v1.Output
	delay    time.Duration
	readFrom v1.NodeID
	lastRead v1.Output
}

func (f *fakeExec) Name() v1.ActionName     { return f.name }
func (f *fakeExec) SetName(n v1.ActionName) { f.name = n }
func (f *fakeExec) Execute(ctx v1.Context, _ v1.Act) (v1.Output, error) {
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	if f.readFrom != "" {
		if out, ok := ctx.NodeOutput(f.readFrom); ok {
			f.lastRead = out
		}
	}
	if f.runErr != nil {
		return nil, f.runErr
	}
	return f.out, nil
}

const successTpl = `
apiVersion: v1
kind: Flow
metadata:
  id: flow-a
  description: 测试流程
  version: 1.0.0
spec:
  stages:
    - id: s1
      steps:
        - id: st1
          tasks:
            - id: t1
              action:
                - name: validate
`

const depTpl = `
apiVersion: v1
kind: Flow
metadata:
  id: flow-b
  description: 依赖流程
  version: 1.0.0
spec:
  stages:
    - id: s1
      steps:
        - id: st1
          tasks:
            - id: t1
              action:
                - name: failExec
            - id: t2
              depends: [t1]
              action:
                - name: validate
`

const suspendTpl = `
apiVersion: v1
kind: Flow
metadata:
  id: flow-c
  description: 挂起流程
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
                - name: validate
`

func parseTpl(t *testing.T, e *Engine, yaml string) *v1.FlowTpl {
	t.Helper()
	tpl, err := e.ParseTemplate(strings.NewReader(yaml))
	if err != nil {
		t.Fatalf("parse template failed: %v", err)
	}
	return tpl
}

func TestRunSuccess(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "validate", out: v1.Output{"ok": true}})

	tpl := parseTpl(t, e, successTpl)
	instID, err := e.Run(tpl, zeroContext{})
	if err != nil {
		t.Fatalf("run failed: %v", err)
	}

	detail, err := e.GetInstance(instID)
	if err != nil {
		t.Fatalf("get instance failed: %v", err)
	}
	if detail.Status != v1.InstanceCompleted {
		t.Fatalf("status mismatch: %s", detail.Status)
	}
	if len(detail.Nodes) != 3 {
		t.Fatalf("node count mismatch: %d", len(detail.Nodes))
	}
	node := findNodeView(detail.Nodes, "t1")
	if node == nil {
		t.Fatal("task t1 not found")
	}
	if node.Status != v1.NodeSucceeded {
		t.Fatalf("node status mismatch: %s", node.Status)
	}
	if len(node.Acts) != 1 || node.Acts[0].Name != "validate" || node.Acts[0].Status != v1.ActSucceeded {
		t.Fatalf("act record mismatch: %+v", node.Acts)
	}
}

func findNodeView(nodes []*v1.NodeView, id string) *v1.NodeView {
	for _, n := range nodes {
		if string(n.ID) == id {
			return n
		}
	}
	return nil
}

func TestDepSkipped(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "validate", out: v1.Output{}})
	e.registry.Register(&fakeExec{name: "failExec", runErr: v1.ErrNotFound})

	tpl := parseTpl(t, e, depTpl)
	instID, _ := e.Run(tpl, zeroContext{})

	detail, _ := e.GetInstance(instID)
	if detail.Status != v1.InstanceFailed {
		t.Fatalf("instance status mismatch: %s", detail.Status)
	}
	n1 := findNodeView(detail.Nodes, "t1")
	n2 := findNodeView(detail.Nodes, "t2")
	if n1 == nil || n2 == nil {
		t.Fatal("task nodes not found")
	}
	if n1.Status != v1.NodeFailed {
		t.Fatalf("t1 should be Failed, got %s", n1.Status)
	}
	if n2.Status != v1.NodeSkipped {
		t.Fatalf("t2 should be Skipped, got %s", n2.Status)
	}
}

func TestSuspendResume(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "validate", out: v1.Output{}})

	tpl := parseTpl(t, e, suspendTpl)
	instID, _ := e.Run(tpl, zeroContext{})

	detail, _ := e.GetInstance(instID)
	if detail.Status != v1.InstanceSuspended {
		t.Fatalf("instance should be Suspended, got %s", detail.Status)
	}
	if node := findNodeView(detail.Nodes, "t1"); node == nil || node.Status != v1.NodeSuspended {
		t.Fatalf("node should be Suspended, got %+v", node)
	}

	if err := e.Resume(instID, "t1"); err != nil {
		t.Fatalf("resume failed: %v", err)
	}
	detail, _ = e.GetInstance(instID)
	if node := findNodeView(detail.Nodes, "t1"); node == nil || node.Status != v1.NodeSucceeded {
		t.Fatalf("node should be Succeeded after resume, got %+v", node)
	}

	if err := e.Resume(instID, "t1"); err != v1.ErrAlreadyResumed {
		t.Fatalf("expected ErrAlreadyResumed, got %v", err)
	}
}

func TestTerminate(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "validate", out: v1.Output{}})

	tpl := parseTpl(t, e, successTpl)
	instID, _ := e.Run(tpl, zeroContext{})

	if err := e.Terminate(instID, "manual stop"); err != nil {
		t.Fatalf("terminate failed: %v", err)
	}
	if err := e.Resume(instID, "t1"); err != v1.ErrTerminated {
		t.Fatalf("expected ErrTerminated, got %v", err)
	}
	detail, _ := e.GetInstance(instID)
	if detail.Status != v1.InstanceTerminated || detail.Reason != "manual stop" {
		t.Fatalf("terminated view mismatch: %+v", detail)
	}
}

func TestListInstances(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "validate", out: v1.Output{}})

	tpl := parseTpl(t, e, successTpl)
	e.Run(tpl, zeroContext{})

	page, err := e.ListInstances(v1.PageQuery{Page: 1, Size: 10})
	if err != nil {
		t.Fatalf("list failed: %v", err)
	}
	if page.Total != 1 || len(page.List) != 1 {
		t.Fatalf("list count mismatch: %+v", page)
	}
	if page.List[0].TemplateID != "flow-a" {
		t.Fatalf("view template id mismatch: %s", page.List[0].TemplateID)
	}
}

const actionTimeoutTpl = `
apiVersion: v1
kind: Flow
metadata:
  id: flow-t1
  description: 动作超时
  version: 1.0.0
spec:
  stages:
    - id: s1
      steps:
        - id: st1
          tasks:
            - id: t1
              timeout: 20ms
              action:
                - name: slow
`

const nodeTimeoutTpl = `
apiVersion: v1
kind: Flow
metadata:
  id: flow-t2
  description: 节点超时
  version: 1.0.0
spec:
  stages:
    - id: s1
      steps:
        - id: st1
          tasks:
            - id: t1
              timeout: 10ms
              action:
                - name: slow
`

func TestActionTimeout(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "slow", out: v1.Output{}, delay: 50 * time.Millisecond})

	tpl := parseTpl(t, e, actionTimeoutTpl)
	instID, _ := e.Run(tpl, zeroContext{})

	detail, _ := e.GetInstance(instID)
	node := findNodeView(detail.Nodes, "t1")
	if node == nil || node.Status != v1.NodeFailed {
		t.Fatalf("node should be Failed, got %+v", node)
	}
	if len(node.Acts) != 1 || node.Acts[0].Status != v1.ActFailed {
		t.Fatalf("act should be Failed: %+v", node.Acts)
	}
}

func TestNodeTimeout(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "slow", out: v1.Output{}, delay: 30 * time.Millisecond})

	tpl := parseTpl(t, e, nodeTimeoutTpl)
	instID, _ := e.Run(tpl, zeroContext{})

	detail, _ := e.GetInstance(instID)
	node := findNodeView(detail.Nodes, "t1")
	if node == nil || node.Status != v1.NodeFailed {
		t.Fatalf("node should be Failed, got %+v", node)
	}
	if node.Err != "node timeout" {
		t.Fatalf("node timeout err mismatch: %q", node.Err)
	}
}

const stageSuspendTpl = `
apiVersion: v1
kind: Flow
metadata:
  id: flow-s1
  description: Stage 挂起
  version: 1.0.0
spec:
  stages:
    - id: s1
      isSuspend: true
      steps:
        - id: st1
          tasks:
            - id: t1
              action:
                - name: validate
`

func TestStageSuspend(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "validate", out: v1.Output{}})

	tpl := parseTpl(t, e, stageSuspendTpl)
	instID, _ := e.Run(tpl, zeroContext{})

	detail, _ := e.GetInstance(instID)
	stage := findNodeView(detail.Nodes, "s1")
	if stage == nil || stage.Status != v1.NodeSuspended {
		t.Fatalf("stage should be Suspended, got %+v", stage)
	}
	// 子树被阻断：Step/Task 节点不应产生
	if findNodeView(detail.Nodes, "st1") != nil {
		t.Fatal("step should be blocked by suspended stage")
	}
	if findNodeView(detail.Nodes, "t1") != nil {
		t.Fatal("task should be blocked by suspended stage")
	}
}

const stageResumeTpl = `
apiVersion: v1
kind: Flow
metadata:
  id: flow-r1
  description: Stage 恢复
  version: 1.0.0
spec:
  stages:
    - id: s1
      isSuspend: true
      steps:
        - id: st1
          tasks:
            - id: t1
              action:
                - name: validate
`

func TestStageResumeSubtree(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "validate", out: v1.Output{}})

	tpl := parseTpl(t, e, stageResumeTpl)
	instID, _ := e.Run(tpl, zeroContext{})

	if err := e.Resume(instID, "s1"); err != nil {
		t.Fatalf("resume stage failed: %v", err)
	}
	detail, _ := e.GetInstance(instID)

	// 父节点记录不重复追加
	if n := countNodes(detail.Nodes, "s1"); n != 1 {
		t.Fatalf("stage record should be unique, got %d", n)
	}
	step := findNodeView(detail.Nodes, "st1")
	task := findNodeView(detail.Nodes, "t1")
	if step == nil || step.Status != v1.NodeSucceeded {
		t.Fatalf("step should be Succeeded after resume, got %+v", step)
	}
	if task == nil || task.Status != v1.NodeSucceeded {
		t.Fatalf("task should be Succeeded after resume, got %+v", task)
	}
	if detail.Status != v1.InstanceCompleted {
		t.Fatalf("instance should be Completed, got %s", detail.Status)
	}
}

func TestListTotal(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "validate", out: v1.Output{}})

	tpl := parseTpl(t, e, successTpl)
	e.Run(tpl, zeroContext{})
	e.Run(tpl, zeroContext{})

	page, err := e.ListInstances(v1.PageQuery{Page: 1, Size: 10})
	if err != nil {
		t.Fatalf("list failed: %v", err)
	}
	if page.Total != 2 {
		t.Fatalf("total should be 2, got %d", page.Total)
	}
	if len(page.List) != 2 {
		t.Fatalf("list should have 2 entries, got %d", len(page.List))
	}
}

const crossOutputTpl = `
apiVersion: v1
kind: Flow
metadata:
  id: flow-x1
  description: 跨节点输出
  version: 1.0.0
spec:
  stages:
    - id: s1
      steps:
        - id: st1
          tasks:
            - id: t1
              action:
                - name: producer
            - id: t2
              depends: [t1]
              action:
                - name: consumer
`

func TestCrossNodeOutput(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "producer", out: v1.Output{"value": "hello"}})
	consumer := &fakeExec{name: "consumer", readFrom: "t1"}
	e.registry.Register(consumer)

	tpl := parseTpl(t, e, crossOutputTpl)
	instID, _ := e.Run(tpl, zeroContext{})

	detail, _ := e.GetInstance(instID)
	if detail.Status != v1.InstanceCompleted {
		t.Fatalf("instance should be Completed, got %s", detail.Status)
	}
	if consumer.lastRead == nil || consumer.lastRead["value"] != "hello" {
		t.Fatalf("consumer should read t1 output, got %+v", consumer.lastRead)
	}
}

func countNodes(nodes []*v1.NodeView, id string) int {
	n := 0
	for _, node := range nodes {
		if string(node.ID) == id {
			n++
		}
	}
	return n
}
