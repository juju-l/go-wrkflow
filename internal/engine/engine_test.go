package engine

import (
	"strings"
	"testing"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
	"go-wrkflow/internal/repository"
	"go-wrkflow/util/ext"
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
func (f *fakeExec) Execute(ctx *ext.AsynCtx, _ v1.Act, _ v1.Logger) (v1.Output, error) {
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	if f.readFrom != "" {
		if v, ok := ctx.GetGlobal(string(f.readFrom)); ok {
			if out, ok := v.(v1.Output); ok {
				f.lastRead = out
			}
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

// wait 阻塞等待异步编排结束，避免在实例尚未终结时断言状态。
func wait(t *testing.T, e *Engine, id v1.InstanceID) {
	t.Helper()
	if err := e.WaitInstance(id, 5*time.Second); err != nil {
		t.Fatalf("wait instance: %v", err)
	}
}

func TestRunSuccess(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "validate", out: v1.Output{"ok": true}, delay: 5 * time.Millisecond})

	tpl := parseTpl(t, e, successTpl)
	instID, err := e.Run(tpl, nil, nil)
	if err != nil {
		t.Fatalf("run failed: %v", err)
	}
	wait(t, e, instID)

	detail, err := e.GetInstance(instID)
	if err != nil {
		t.Fatalf("get instance failed: %v", err)
	}
	if detail.Status != v1.InstanceCompleted {
		t.Fatalf("status mismatch: %s", detail.Status)
	}
	if detail.CreTime.IsZero() {
		t.Fatal("instance creTime should be filled by repository")
	}
	if detail.UpTime.IsZero() || detail.CreTime.After(detail.UpTime) {
		t.Fatalf("instance time order invalid: creTime=%s upTime=%s", detail.CreTime, detail.UpTime)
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
	act := node.Acts[0]
	if act.CreTime.IsZero() || act.UpTime.IsZero() || act.DlvTime.IsZero() {
		t.Fatalf("act times should be projected without trimming: %+v", act)
	}
	if node.CostMS <= 0 {
		t.Fatalf("terminal node costMs should be filled, got %d", node.CostMS)
	}
	if node.IsResume {
		t.Fatal("fresh node should not be resumed")
	}
}

func findNodeView(nodes []v1.NodeView, id string) *v1.NodeView {
	for i := range nodes {
		if string(nodes[i].ID) == id {
			return &nodes[i]
		}
	}
	return nil
}

func TestDepSkipped(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "validate", out: v1.Output{}})
	e.registry.Register(&fakeExec{name: "failExec", runErr: v1.ErrNotFound})

	tpl := parseTpl(t, e, depTpl)
	instID, _ := e.Run(tpl, nil, nil)
	wait(t, e, instID)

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
	instID, _ := e.Run(tpl, nil, nil)
	wait(t, e, instID)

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
	instID, _ := e.Run(tpl, nil, nil)
	wait(t, e, instID)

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
	instID, _ := e.Run(tpl, nil, nil)
	wait(t, e, instID)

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

	// 缺省分页参数要回显归一化结果（page=1、size=总数），不能把 0/0 原样返回。
	def, err := e.ListInstances(v1.PageQuery{})
	if err != nil {
		t.Fatalf("list default failed: %v", err)
	}
	if def.Page != 1 || def.Size != def.Total {
		t.Fatalf("default paging mismatch: page=%d size=%d total=%d", def.Page, def.Size, def.Total)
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
	instID, _ := e.Run(tpl, nil, nil)
	wait(t, e, instID)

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
	instID, _ := e.Run(tpl, nil, nil)
	wait(t, e, instID)

	detail, _ := e.GetInstance(instID)
	node := findNodeView(detail.Nodes, "t1")
	if node == nil || node.Status != v1.NodeFailed {
		t.Fatalf("node should be Failed, got %+v", node)
	}
	if node.Err != "node timeout" {
		t.Fatalf("node timeout err mismatch: %q", node.Err)
	}
}

const stageTimeoutTpl = `
apiVersion: v1
kind: Flow
metadata:
  id: flow-ts1
  description: Stage 超时
  version: 1.0.0
spec:
  stages:
    - id: s1
      timeout: 10ms
      steps:
        - id: st1
          tasks:
            - id: t1
              action:
                - name: slow
`

const stepTimeoutTpl = `
apiVersion: v1
kind: Flow
metadata:
  id: flow-ts2
  description: Step 超时
  version: 1.0.0
spec:
  stages:
    - id: s1
      steps:
        - id: st1
          timeout: 10ms
          tasks:
            - id: t1
              action:
                - name: slow
`

func TestStageTimeout(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "slow", out: v1.Output{}, delay: 50 * time.Millisecond})

	tpl := parseTpl(t, e, stageTimeoutTpl)
	instID, _ := e.Run(tpl, nil, nil)
	wait(t, e, instID)

	detail, _ := e.GetInstance(instID)
	stage := findNodeView(detail.Nodes, "s1")
	if stage == nil || stage.Status != v1.NodeFailed {
		t.Fatalf("stage should be Failed, got %+v", stage)
	}
	if stage.Err != "node timeout" {
		t.Fatalf("stage err mismatch: %q", stage.Err)
	}
}

func TestStepTimeout(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "slow", out: v1.Output{}, delay: 50 * time.Millisecond})

	tpl := parseTpl(t, e, stepTimeoutTpl)
	instID, _ := e.Run(tpl, nil, nil)
	wait(t, e, instID)

	detail, _ := e.GetInstance(instID)
	step := findNodeView(detail.Nodes, "st1")
	if step == nil || step.Status != v1.NodeFailed {
		t.Fatalf("step should be Failed, got %+v", step)
	}
	if step.Err != "node timeout" {
		t.Fatalf("step err mismatch: %q", step.Err)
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
	instID, _ := e.Run(tpl, nil, nil)
	wait(t, e, instID)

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
	instID, _ := e.Run(tpl, nil, nil)
	wait(t, e, instID)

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
	instID1, _ := e.Run(tpl, nil, nil)
	wait(t, e, instID1)
	instID2, _ := e.Run(tpl, nil, nil)
	wait(t, e, instID2)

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
	instID, _ := e.Run(tpl, nil, nil)
	wait(t, e, instID)

	detail, _ := e.GetInstance(instID)
	if detail.Status != v1.InstanceCompleted {
		t.Fatalf("instance should be Completed, got %s", detail.Status)
	}
	if consumer.lastRead == nil || consumer.lastRead["value"] != "hello" {
		t.Fatalf("consumer should read t1 output, got %+v", consumer.lastRead)
	}
}

// TestProgressEvents 长流程中途可观察：节点进入 Running 与动作开始/成功事件必须实时推送。
func TestProgressEvents(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "validate", out: v1.Output{}})

	ch := make(chan *v1.Event, 64)
	sub := e.bus.Subscribe(ch)
	defer e.bus.Unsubscribe(sub)

	tpl := parseTpl(t, e, successTpl)
	instID, _ := e.Run(tpl, nil, nil)
	wait(t, e, instID)

	var events []*v1.Event
drain:
	for {
		select {
		case evt := <-ch:
			events = append(events, evt)
		default:
			break drain
		}
	}

	hasType := func(typ v1.EventType) bool {
		for _, evt := range events {
			if evt.Type == typ {
				return true
			}
		}
		return false
	}
	if !hasType(v1.EventNodeRunning) {
		t.Fatalf("should publish NodeRunning progress event, got %d events", len(events))
	}
	if !hasType(v1.EventActStarted) {
		t.Fatal("should publish ActStarted event")
	}
	if !hasType(v1.EventActSucceeded) {
		t.Fatal("should publish ActSucceeded event")
	}

	runningNodes := map[v1.NodeID]int{}
	startedIdx, succeededIdx := -1, -1
	for i, evt := range events {
		if evt.Type == v1.EventNodeRunning {
			runningNodes[evt.NodeID]++
		}
		if evt.Type == v1.EventActStarted {
			startedIdx = i
		}
		if evt.Type == v1.EventActSucceeded {
			succeededIdx = i
		}
	}
	for _, nid := range []v1.NodeID{"s1", "st1", "t1"} {
		if runningNodes[nid] != 1 {
			t.Fatalf("node %s should enter Running once, got %d", nid, runningNodes[nid])
		}
	}
	if startedIdx < 0 || succeededIdx < 0 || startedIdx >= succeededIdx {
		t.Fatalf("ActStarted should precede ActSucceeded: started=%d succeeded=%d", startedIdx, succeededIdx)
	}
}

// TestRecoverResumesInterruptedInstance 模拟进程重启：中断在 Running 的实例经 Recover 从断点续跑，
// 已 Succeeded 的 Task 不重跑，中断 Task 重跑到成功，实例最终 Completed。
func TestRecoverResumesInterruptedInstance(t *testing.T) {
	dir := t.TempDir()
	repo, err := repository.NewFile(dir)
	if err != nil {
		t.Fatalf("new file repo: %v", err)
	}

	producer := &fakeExec{name: "producer", out: v1.Output{"value": "hello"}}
	consumer := &fakeExec{name: "consumer", readFrom: "t1"}

	// 模板按三键落库（结构化 spec），供 Recover 读回重组。
	seed := New()
	tplX, err := seed.ParseTemplate(strings.NewReader(crossOutputTpl))
	if err != nil {
		t.Fatalf("parse template: %v", err)
	}
	recX := v1.NewTemplateRecord(tplX)
	recX.UpTime = time.Now()
	if err := repo.SaveTemplate(recX); err != nil {
		t.Fatalf("save template: %v", err)
	}

	// 构造中断实例：t1 已成功，t2 中断在 Running；父 Stage/Step 同为 Running。
	inst := &v1.InstanceRecord{
		ID:              "inst-1",
		TemplateID:      "flow-x1",
		TemplateVersion: "1.0.0",
		Description:     "跨节点输出",
		Status:          v1.InstanceRunning,
		Vars:            map[string]any{},
		Nodes: []*v1.NodeRecord{
			{InstanceID: "inst-1", ID: "s1", Level: v1.LevelStage, Status: v1.NodeRunning},
			{InstanceID: "inst-1", ID: "st1", Level: v1.LevelStep, Status: v1.NodeRunning},
			{InstanceID: "inst-1", ID: "t1", Level: v1.LevelTask, Status: v1.NodeSucceeded, Output: producer.out},
			{InstanceID: "inst-1", ID: "t2", Level: v1.LevelTask, Status: v1.NodeRunning},
		},
	}
	if err := repo.SaveInstance(inst); err != nil {
		t.Fatalf("save instance: %v", err)
	}

	// 模拟重启：新引擎实例复用同一仓储，执行器重新注册后执行 Recover。
	e := New(WithRepository(repo))
	e.registry.Register(producer)
	e.registry.Register(consumer)
	if err := e.Recover(); err != nil {
		t.Fatalf("recover: %v", err)
	}
	wait(t, e, inst.ID)

	detail, _ := e.GetInstance(inst.ID)
	if detail.Status != v1.InstanceCompleted {
		t.Fatalf("instance should be Completed, got %s", detail.Status)
	}
	t1 := findNodeView(detail.Nodes, "t1")
	if t1 == nil || t1.Status != v1.NodeSucceeded {
		t.Fatalf("t1 should stay Succeeded, got %+v", t1)
	}
	if t1.Output["value"] != "hello" {
		t.Fatalf("t1 output should be preserved, got %+v", t1.Output)
	}
	t2 := findNodeView(detail.Nodes, "t2")
	if t2 == nil || t2.Status != v1.NodeSucceeded {
		t.Fatalf("t2 should resume to Succeeded, got %+v", t2)
	}
	if consumer.lastRead == nil || consumer.lastRead["value"] != "hello" {
		t.Fatalf("consumer should read t1 output after resume, got %+v", consumer.lastRead)
	}
}

// TestCancelNotFound 取消不存在实例应返回 ErrNotFound。
func TestCancelNotFound(t *testing.T) {
	e := New()
	if err := e.Cancel("inst-x", "placeholder"); err != v1.ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

// TestRunPersistsTemplate Run 后模板按三键落库扁平记录（含 Kind 与完整 Spec），供重启恢复重组。
func TestRunPersistsTemplate(t *testing.T) {
	dir := t.TempDir()
	repo, err := repository.NewFile(dir)
	if err != nil {
		t.Fatalf("new file repo: %v", err)
	}
	e := New(WithRepository(repo))
	e.registry.Register(&fakeExec{name: "validate", out: v1.Output{"ok": true}})
	tpl := parseTpl(t, e, successTpl)
	instID, err := e.Run(tpl, nil, nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	wait(t, e, instID)

	rec, err := repo.LoadTemplate("flow-a", "1.0.0", "测试流程")
	if err != nil {
		t.Fatalf("load template: %v", err)
	}
	if len(rec.Spec.Stages) == 0 {
		t.Fatal("template spec should be persisted")
	}
	if rec.Spec.Stages[0].Meta.ID != "s1" {
		t.Fatalf("spec mismatch: %+v", rec.Spec.Stages[0])
	}
	if rec.Kind != "Flow" {
		t.Fatalf("kind mismatch: %s", rec.Kind)
	}
}

// TestRunDoesNotOverwriteExistingTemplate 模板已落库时，运行不得用内存里的模板覆盖仓储记录。
func TestRunDoesNotOverwriteExistingTemplate(t *testing.T) {
	dir := t.TempDir()
	repo, err := repository.NewFile(dir)
	if err != nil {
		t.Fatalf("new file repo: %v", err)
	}
	e := New(WithRepository(repo))
	e.registry.Register(&fakeExec{name: "validate", out: v1.Output{"ok": true}})

	seed := parseTpl(t, e, successTpl)
	rec := v1.NewTemplateRecord(seed)
	rec.UpTime = time.Now().Add(-time.Hour)
	if err := repo.SaveTemplate(rec); err != nil {
		t.Fatalf("save template: %v", err)
	}
	before, err := repo.LoadTemplate("flow-a", "1.0.0", "测试流程")
	if err != nil {
		t.Fatalf("load before: %v", err)
	}

	// 同三键但内容被改过的模板再运行：应直接复用记录，不覆盖。
	mutated := parseTpl(t, e, successTpl)
	mutated.Spec.Stages[0].Meta.ID = "hacked"
	instID, err := e.Run(mutated, nil, nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	wait(t, e, instID)

	after, err := repo.LoadTemplate("flow-a", "1.0.0", "测试流程")
	if err != nil {
		t.Fatalf("load after: %v", err)
	}
	if after.Spec.Stages[0].Meta.ID != "s1" {
		t.Fatalf("stored template overwritten: %s", after.Spec.Stages[0].Meta.ID)
	}
	if !after.UpTime.Equal(before.UpTime) {
		t.Fatalf("template upTime changed by run: %s -> %s", before.UpTime, after.UpTime)
	}
}

func countNodes(nodes []v1.NodeView, id string) int {
	n := 0
	for _, node := range nodes {
		if string(node.ID) == id {
			n++
		}
	}
	return n
}

// TestInstanceTimeout 实例级总超时兜底：动作持续时间超过实例超时后，实例与节点应转为 Failed。
func TestInstanceTimeout(t *testing.T) {
	e := New(WithInstanceTimeout(100 * time.Millisecond))
	e.registry.Register(&fakeExec{name: "validate", delay: 600 * time.Millisecond})

	tpl := parseTpl(t, e, successTpl)
	instID, _ := e.Run(tpl, nil, nil)
	wait(t, e, instID)

	detail, err := e.GetInstance(instID)
	if err != nil {
		t.Fatalf("get instance: %v", err)
	}
	if detail.Status != v1.InstanceFailed {
		t.Fatalf("instance should be Failed, got %s", detail.Status)
	}
	if !strings.Contains(detail.Reason, "deadline") {
		t.Fatalf("timeout reason should be filled, got %q", detail.Reason)
	}
	node := findNodeView(detail.Nodes, "t1")
	if node == nil || node.Status != v1.NodeFailed {
		t.Fatalf("t1 should be Failed, got %+v", node)
	}
}

// TestInstanceCancel 主动取消实例：编排中断，节点与实例转为 Failed，原因记为传入 reason。
func TestInstanceCancel(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "validate", delay: 500 * time.Millisecond})

	tpl := parseTpl(t, e, successTpl)
	instID, _ := e.Run(tpl, nil, nil)

	// 等待编排进入动作执行阶段，再经引擎方法主动取消。
	time.Sleep(50 * time.Millisecond)
	if err := e.Cancel(instID, "manual cancel: test"); err != nil {
		t.Fatalf("cancel failed: %v", err)
	}

	wait(t, e, instID)
	detail, _ := e.GetInstance(instID)
	if detail.Status != v1.InstanceFailed {
		t.Fatalf("instance should be Failed, got %s", detail.Status)
	}
	if detail.Reason != "manual cancel: test" {
		t.Fatalf("reason mismatch: %q", detail.Reason)
	}
	node := findNodeView(detail.Nodes, "t1")
	if node == nil || node.Status != v1.NodeFailed {
		t.Fatalf("t1 should be Failed, got %+v", node)
	}
}

// TestInstanceCancelTerminal 终态实例再次取消应幂等返回，不改写原因。
func TestInstanceCancelTerminal(t *testing.T) {
	e := New()
	e.registry.Register(&fakeExec{name: "validate", out: v1.Output{}})

	tpl := parseTpl(t, e, successTpl)
	instID, _ := e.Run(tpl, nil, nil)
	wait(t, e, instID)

	if err := e.Cancel(instID, "should not apply"); err != nil {
		t.Fatalf("cancel terminal failed: %v", err)
	}
	detail, _ := e.GetInstance(instID)
	if detail.Status != v1.InstanceCompleted {
		t.Fatalf("instance should remain Completed, got %s", detail.Status)
	}
}
