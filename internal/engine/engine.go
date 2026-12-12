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
	return e.parser.Parse(data)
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

	internalCtx := newContext(ctx, inst)
	for _, stage := range tpl.Spec.Stages {
		e.runStage(internalCtx, inst, stage)
	}

	inst.Status = summarize(inst.Nodes)
	inst.UpTime = time.Now()
	if inst.Status == v1.InstanceCompleted || inst.Status == v1.InstanceFailed || inst.Status == v1.InstanceTerminated {
		inst.DlvTime = time.Now()
	}
	_ = e.repo.SaveInstance(inst)
	e.runtime.Put(inst.ID, &runtime.InstanceState{Record: inst, Template: tpl})
	e.publish(instanceEvent(inst.Status), inst.ID, "", "", "", nil)
	return inst.ID, nil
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

