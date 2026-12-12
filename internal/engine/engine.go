package engine

import (
	"errors"
	"io"
	"strconv"
	"sync"
	"time"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"

	"vipex.cc/wkf/internal/audit"
	"vipex.cc/wkf/internal/eventbus"
	"vipex.cc/wkf/internal/executor"
	"vipex.cc/wkf/internal/logger"
	"vipex.cc/wkf/internal/parser"
	"vipex.cc/wkf/internal/repository"
	"vipex.cc/wkf/internal/runtime"
)

// Engine 核心调度器：装配解析、注册、仓储、事件、审计、日志与运行时态
type Engine struct {
	parser   *parser.Parser
	registry v1.Registry
	repo     v1.Repository
	bus      v1.EventBus
	audit    v1.AuditLogger
	log      v1.Logger
	runtime  *runtime.Store
	host     string

	mu       sync.Mutex
	instSeq  int
	eventSeq int
}

var _ v1.Engine = (*Engine)(nil)

type Option func(*Engine)

func WithRegistry(r v1.Registry) Option     { return func(e *Engine) { e.registry = r } }
func WithRepository(r v1.Repository) Option { return func(e *Engine) { e.repo = r } }
func WithEventBus(b v1.EventBus) Option      { return func(e *Engine) { e.bus = b } }
func WithAudit(a v1.AuditLogger) Option     { return func(e *Engine) { e.audit = a } }
func WithLogger(l v1.Logger) Option         { return func(e *Engine) { e.log = l } }
func WithHost(host string) Option           { return func(e *Engine) { e.host = host } }

func New(opts ...Option) *Engine {
	e := &Engine{
		parser:   parser.New(),
		registry: executor.New(),
		repo:     repository.NewMemory(),
		bus:      eventbus.New(),
		audit:    audit.New(),
		log:      logger.New(),
		runtime:  runtime.NewStore(),
		host:     "",
	}
	for _, o := range opts {
		o(e)
	}
	return e
}

func (e *Engine) ParseTemplate(reader io.Reader) (*v1.FlowTpl, error) {
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	tpl, err := e.parser.Parse(data)
	if err != nil {
		return nil, err
	}
	tpl.Content = string(data)
	return tpl, nil
}

func (e *Engine) Run(tpl *v1.FlowTpl, ctx v1.Context) (v1.InstanceID, error) {
	if tpl == nil {
		return "", errors.New("template is nil")
	}
	if ctx == nil {
		ctx = zeroContext{}
	}
	now := time.Now()
	inst := &v1.InstanceRecord{
		ID:              e.nextInstID(),
		APIVersion:      derefStr(tpl.APIVersion),
		TemplateID:      v1.TemplateID(derefStr(tpl.Metadata.ID)),
		TemplateVersion: derefStr(tpl.Metadata.Version),
		Description:     derefStr(tpl.Metadata.Description),
		Status:          v1.InstanceRunning,
		Vars:            ctx.Input(),
		CreTime:         now,
	}

	// 模板按三键持久化，供重启恢复时读回解析。
	_ = e.repo.SaveTemplate(&v1.TemplateRecord{
		ID:          inst.TemplateID,
		APIVersion:  inst.APIVersion,
		Version:     inst.TemplateVersion,
		Description: inst.Description,
		Content:     tpl.Content,
		CreTime:     now,
		UpTime:      now,
	})

	// 先落运行中实例并登记运行态，立即返回 ID；编排放后台 goroutine。
	_ = e.repo.SaveInstance(inst)
	done := make(chan struct{})
	e.runtime.Put(inst.ID, runtime.NewInstanceState(inst, tpl, done))

	go func() {
		defer close(done)
		internalCtx := newContext(ctx, inst)
		for _, stage := range tpl.Spec.Stages {
			e.runStage(internalCtx, inst, stage)
			_ = e.repo.SaveInstance(inst)
		}

		inst.Status = summarize(inst.Nodes)
		inst.UpTime = time.Now()
		if inst.Status == v1.InstanceCompleted || inst.Status == v1.InstanceFailed || inst.Status == v1.InstanceTerminated {
			inst.DlvTime = time.Now()
		}
		_ = e.repo.SaveInstance(inst)
		e.publish(instanceEvent(inst.Status), inst.ID, "", "", "", nil)
	}()

	return inst.ID, nil
}

// WaitInstance 阻塞等待实例编排结束；超时返回 error。供 CLI / 测试 / 同步调用方使用。
func (e *Engine) WaitInstance(id v1.InstanceID, timeout time.Duration) error {
	return e.runtime.Wait(id, timeout)
}

// Recover 启动恢复：扫描仓储中非终态实例，重建运行态并从断点续跑。
// 已 Succeeded 的子树跳过；Suspended 保持等待人工 Resume；中断在 Running/Pending/Failed 的节点
// 清掉后代后重跑（要求业务动作幂等）。模板按 ID + Version + Description 三键定位读回。
func (e *Engine) Recover() error {
	recs, err := e.repo.QueryInstances(v1.InstanceQuery{})
	if err != nil {
		return err
	}
	for _, inst := range recs {
		if instanceTerminal(inst.Status) {
			continue
		}
		tpl, err := e.recoverTemplate(inst)
		if err != nil {
			e.log.Warn("recover: load template failed",
				v1.LogField{Key: "instance", Value: string(inst.ID)},
				v1.LogField{Key: "err", Value: err.Error()})
			continue
		}
		done := make(chan struct{})
		e.runtime.Put(inst.ID, runtime.NewInstanceState(inst, tpl, done))
		go e.recoverInstance(inst, tpl, done)
	}
	return nil
}

// recoverTemplate 按三键从模板仓储读回内容并解析为 FlowTpl。
func (e *Engine) recoverTemplate(inst *v1.InstanceRecord) (*v1.FlowTpl, error) {
	tplRec, err := e.repo.LoadTemplate(inst.TemplateID, inst.TemplateVersion, inst.Description)
	if err != nil {
		return nil, err
	}
	return e.parser.Parse([]byte(tplRec.Content))
}

// recoverInstance 后台从断点续跑单个实例。
func (e *Engine) recoverInstance(inst *v1.InstanceRecord, tpl *v1.FlowTpl, done chan struct{}) {
	defer close(done)
	ctx := newContext(&recoveryContext{inst: inst}, inst)
	for _, stage := range tpl.Spec.Stages {
		e.recoverStage(ctx, inst, stage)
		_ = e.repo.SaveInstance(inst)
	}

	inst.Status = summarize(inst.Nodes)
	inst.UpTime = time.Now()
	if inst.Status == v1.InstanceCompleted || inst.Status == v1.InstanceFailed || inst.Status == v1.InstanceTerminated {
		inst.DlvTime = time.Now()
	}
	_ = e.repo.SaveInstance(inst)
	e.publish(instanceEvent(inst.Status), inst.ID, "", "", "", nil)
}

// recoverStage 定位已有 Stage 节点：已成功/挂起跳过；中断则保留已成功后代，从断点重跑未完成子树。
func (e *Engine) recoverStage(ctx v1.Context, inst *v1.InstanceRecord, stage *v1.Stage) {
	node := findRecord(inst, v1.NodeID(metaID(stage.Meta)))
	if node == nil {
		e.runStage(ctx, inst, stage)
		return
	}
	switch node.Status {
	case v1.NodeSucceeded, v1.NodeSuspended:
		return
	}

	resetForRerun(node)
	start := time.Now()
	for _, step := range stage.Steps {
		e.recoverStep(ctx, inst, string(node.ID), step)
	}

	if nodeTimedOut(start, &stage.Ext) {
		e.finishNode(node, v1.NodeFailed, "node timeout")
		e.saveNode(node)
		e.publish(v1.EventNodeTimeout, inst.ID, node.ID, "", "", nil)
		return
	}
	finishParent(node, inst)
}

// recoverStep 定位已有 Step 节点：已成功/挂起跳过；中断则保留已成功 Task，从断点重跑未完成 Task。
func (e *Engine) recoverStep(ctx v1.Context, inst *v1.InstanceRecord, parentID string, step *v1.Step) {
	node := findRecord(inst, v1.NodeID(metaID(step.Meta)))
	if node == nil {
		e.runStep(ctx, inst, parentID, step)
		return
	}
	switch node.Status {
	case v1.NodeSucceeded, v1.NodeSuspended:
		return
	}

	resetForRerun(node)
	start := time.Now()
	pre := make(map[v1.NodeID]*v1.NodeRecord)
	for _, task := range step.Tasks {
		existing := findRecord(inst, v1.NodeID(metaID(task.Meta)))
		if existing != nil && existing.Status == v1.NodeSucceeded {
			pre[existing.ID] = existing
			continue
		}
		tNode := e.runTask(ctx, inst, string(node.ID), task, pre)
		pre[tNode.ID] = tNode
	}

	if nodeTimedOut(start, &step.Ext) {
		e.finishNode(node, v1.NodeFailed, "node timeout")
		e.saveNode(node)
		e.publish(v1.EventNodeTimeout, inst.ID, node.ID, "", "", nil)
		return
	}
	finishParent(node, inst)
}

// resetForRerun 重置中断节点的终态痕迹，准备重跑。
func resetForRerun(node *v1.NodeRecord) {
	node.Status = v1.NodePending
	node.Err = ""
	node.Output = nil
	node.Acts = nil
	node.RetryCount = 0
}

// Cancel 取消实例（占位）：当前不实现具体业务，预留后续接入取消传播与资源清理。
func (e *Engine) Cancel(instanceID v1.InstanceID, reason string) error {
	_ = instanceID
	_ = reason
	return nil
}

// instanceTerminal 判断实例是否已进入终态，不再参与恢复调度。
func instanceTerminal(s v1.InstanceStatus) bool {
	switch s {
	case v1.InstanceCompleted, v1.InstanceFailed, v1.InstanceTerminated:
		return true
	}
	return false
}

// findRecord 按节点 ID 在实例记录中查找节点。
func findRecord(inst *v1.InstanceRecord, id v1.NodeID) *v1.NodeRecord {
	for _, n := range inst.Nodes {
		if n.ID == id {
			return n
		}
	}
	return nil
}


func (e *Engine) Resume(instanceID v1.InstanceID, nodeID v1.NodeID) error {
	inst, err := e.repo.LoadInstance(instanceID)
	if err != nil {
		return v1.ErrNotFound
	}
	if inst.Status == v1.InstanceTerminated {
		return v1.ErrTerminated
	}

	var node *v1.NodeRecord
	for _, n := range inst.Nodes {
		if n.ID == nodeID {
			node = n
			break
		}
	}
	if node == nil {
		return v1.ErrNotFound
	}
	if node.IsResume {
		return v1.ErrAlreadyResumed
	}
	if node.Status != v1.NodeSuspended {
		return v1.ErrSuspended
	}

	// 首次唤醒：先置 IsResume=true，再执行任务
	node.IsResume = true

	st, ok := e.runtime.Get(instanceID)
	if !ok || st.Template == nil {
		return v1.ErrNotFound
	}
	ref := findNode(st.Template, nodeID)
	if ref == nil {
		return v1.ErrNotFound
	}

	ctx := newContext(nil, inst)

	switch ref.level {
	case v1.LevelTask:
		// 恢复路径：在现有挂起节点上执行动作链，不再受 IsSuspend 拦截
		status, errMsg := e.runActionChain(ctx, node, &ref.task.Ext)
		e.finishNode(node, status, errMsg)
		_ = e.repo.SaveNodeState(node)
	case v1.LevelStage:
		e.removeSubtree(inst, nodeID)
		e.runStageOn(ctx, inst, ref.stage, node, true)
	case v1.LevelStep:
		e.removeSubtree(inst, nodeID)
		e.runStepOn(ctx, inst, ref.step, node, true)
	}

	inst.Status = summarize(inst.Nodes)
	inst.UpTime = time.Now()
	_ = e.repo.SaveInstance(inst)

	// 唤醒双发：节点恢复事件 + OpResume 审计事件
	e.publish(v1.EventNodeResumed, inst.ID, node.ID, "", "", nil)
	e.publish(v1.EventOpResume, inst.ID, node.ID, "", "", nil)
	return nil
}

func (e *Engine) Pause(instanceID v1.InstanceID) error {
	inst, err := e.repo.LoadInstance(instanceID)
	if err != nil {
		return v1.ErrNotFound
	}
	if inst.Status == v1.InstanceTerminated {
		return v1.ErrTerminated
	}
	inst.Status = v1.InstanceSuspended
	inst.UpTime = time.Now()
	_ = e.repo.SaveInstance(inst)
	e.publish(v1.EventInstanceSuspended, inst.ID, "", "", "", nil)
	return nil
}

func (e *Engine) Terminate(instanceID v1.InstanceID, reason string) error {
	inst, err := e.repo.LoadInstance(instanceID)
	if err != nil {
		return v1.ErrNotFound
	}
	if inst.Status == v1.InstanceTerminated {
		return v1.ErrTerminated
	}
	inst.Status = v1.InstanceTerminated
	inst.Reason = reason
	inst.UpTime = time.Now()
	inst.DlvTime = time.Now()
	_ = e.repo.SaveInstance(inst)
	e.publish(v1.EventInstanceTerminated, inst.ID, "", "", reason, nil)
	return nil
}

func (e *Engine) GetInstance(instanceID v1.InstanceID) (*v1.InstanceDetailView, error) {
	inst, err := e.repo.LoadInstance(instanceID)
	if err != nil {
		return nil, v1.ErrNotFound
	}
	return projectDetail(inst), nil
}

func (e *Engine) ListInstances(query v1.PageQuery) (*v1.PageResult, error) {
	recs, err := e.repo.QueryInstances(v1.InstanceQuery{Page: query.Page, Size: query.Size})
	if err != nil {
		return nil, err
	}
	total, err := e.repo.CountInstances(v1.InstanceQuery{})
	if err != nil {
		return nil, err
	}
	list := make([]*v1.InstanceView, 0, len(recs))
	for _, r := range recs {
		list = append(list, projectInstance(r))
	}
	return &v1.PageResult{List: list, Total: total, Page: query.Page, Size: query.Size}, nil
}

func (e *Engine) nextInstID() v1.InstanceID {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.instSeq++
	return v1.InstanceID("inst-" + strconv.Itoa(e.instSeq))
}

type nodeRef struct {
	level    v1.NodeLevel
	parentID string
	stage    *v1.Stage
	step     *v1.Step
	task     *v1.Task
}

func findNode(tpl *v1.FlowTpl, id v1.NodeID) *nodeRef {
	for _, stage := range tpl.Spec.Stages {
		sid := metaID(stage.Meta)
		if v1.NodeID(sid) == id {
			return &nodeRef{level: v1.LevelStage, parentID: "", stage: stage}
		}
		for _, step := range stage.Steps {
			stid := metaID(step.Meta)
			if v1.NodeID(stid) == id {
				return &nodeRef{level: v1.LevelStep, parentID: sid, step: step, stage: stage}
			}
			for _, task := range step.Tasks {
				tid := metaID(task.Meta)
				if v1.NodeID(tid) == id {
					return &nodeRef{level: v1.LevelTask, parentID: stid, task: task, step: step}
				}
			}
		}
	}
	return nil
}

func instanceEvent(s v1.InstanceStatus) v1.EventType {
	switch s {
	case v1.InstanceRunning:
		return v1.EventInstanceStarted
	case v1.InstanceSuspended:
		return v1.EventInstanceSuspended
	case v1.InstanceCompleted:
		return v1.EventInstanceCompleted
	case v1.InstanceFailed:
		return v1.EventInstanceFailed
	case v1.InstanceTerminated:
		return v1.EventInstanceTerminated
	default:
		return v1.EventInstanceStarted
	}
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// removeSubtree 移除 root 节点的全部后代记录（root 本身保留），供恢复重跑前清理。
func (e *Engine) removeSubtree(inst *v1.InstanceRecord, rootID v1.NodeID) {
	descendant := make(map[v1.NodeID]bool)
	for _, n := range inst.Nodes {
		if n.ParentID == rootID {
			descendant[n.ID] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, n := range inst.Nodes {
			if !descendant[n.ID] && descendant[n.ParentID] {
				descendant[n.ID] = true
				changed = true
			}
		}
	}
	filtered := inst.Nodes[:0]
	for _, n := range inst.Nodes {
		if !descendant[n.ID] {
			filtered = append(filtered, n)
		}
	}
	inst.Nodes = filtered
}

