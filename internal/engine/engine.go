package engine

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
	"vipex.cc/wkf/util/ext"
	"vipex.cc/wkf/util/id"

	"vipex.cc/wkf/internal/audit"
	"vipex.cc/wkf/internal/eventbus"
	"vipex.cc/wkf/internal/executor"
	"vipex.cc/wkf/internal/logger"
	"vipex.cc/wkf/internal/parser"
	"vipex.cc/wkf/internal/repository"
	"vipex.cc/wkf/internal/runtime"
)

// defaultInstanceTimeout 实例级总超时兜底；可通过 WithInstanceTimeout 覆盖。
const defaultInstanceTimeout = 72 * time.Hour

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

	instanceTimeout time.Duration

	mu       sync.Mutex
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
func WithInstanceTimeout(d time.Duration) Option {
	return func(e *Engine) { e.instanceTimeout = d }
}

func New(opts ...Option) *Engine {
	e := &Engine{
		parser:          parser.New(),
		registry:        executor.New(),
		repo:            repository.NewMemory(),
		bus:             eventbus.New(),
		audit:           audit.New(nil),
		log:             logger.New(),
		runtime:         runtime.NewStore(),
		host:            defaultHost(),
		instanceTimeout: defaultInstanceTimeout,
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

func (e *Engine) Run(tpl *v1.FlowTpl, vars map[string]any) (v1.InstanceID, error) {
	if tpl == nil {
		return "", errors.New("template is nil")
	}
	now := time.Now()
	inst := &v1.InstanceRecord{
		ID:              e.nextInstID(),
		APIVersion:      tpl.APIVersion,
		TemplateID:      v1.TemplateID(tpl.Metadata.ID),
		TemplateVersion: tpl.Metadata.Version,
		Description:     tpl.Metadata.Description,
		Status:          v1.InstanceRunning,
		Vars:            vars,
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
	async := ext.WithTimeout(context.Background(), e.instanceTimeout)
	for k, v := range vars {
		async.SetGlobal(k, v)
	}
	st := runtime.NewInstanceState(inst, tpl, async)
	e.runtime.Put(inst.ID, st)

	go func() {
		defer st.Close()
		// 终态释放实例超时定时器；挂起保留 async 供同进程 Resume 复用。
		defer func() {
			if inst.Status != v1.InstanceSuspended {
				async.Cancel()
			}
		}()
		for i := range tpl.Spec.Stages {
			e.runStage(inst, &tpl.Spec.Stages[i], async)
			_ = e.repo.SaveInstance(inst)
		}

		e.finalizeInstance(inst, async)
		_ = e.repo.SaveInstance(inst)
		e.publish(instanceEvent(inst.Status), inst.ID, "", "", inst.Reason, nil)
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
		async := ext.WithTimeout(context.Background(), e.instanceTimeout)
		for k, v := range inst.Vars {
			async.SetGlobal(k, v)
		}
		st := runtime.NewInstanceState(inst, tpl, async)
		e.runtime.Put(inst.ID, st)
		go e.recoverInstance(inst, tpl, async, st)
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
func (e *Engine) recoverInstance(inst *v1.InstanceRecord, tpl *v1.FlowTpl, async *ext.AsynCtx, st *runtime.InstanceState) {
	defer st.Close()
	defer func() {
		if inst.Status != v1.InstanceSuspended {
			async.Cancel()
		}
	}()
	// 断点前已成功节点的 Main 输出灌入共享变量表，供恢复后的后置动作跨节点读取。
	for _, n := range inst.Nodes {
		if n.Status == v1.NodeSucceeded {
			async.SetGlobal(string(n.ID), n.Output)
		}
	}
	for i := range tpl.Spec.Stages {
		e.recoverStage(inst, &tpl.Spec.Stages[i], async)
		_ = e.repo.SaveInstance(inst)
	}

	e.finalizeInstance(inst, async)
	_ = e.repo.SaveInstance(inst)
	e.publish(instanceEvent(inst.Status), inst.ID, "", "", inst.Reason, nil)
}

// recoverStage 定位已有 Stage 节点：已成功/挂起跳过；中断则保留已成功后代，从断点重跑未完成子树。
func (e *Engine) recoverStage(inst *v1.InstanceRecord, stage *v1.Stage, async *ext.AsynCtx) {
	node := findRecord(inst, v1.NodeID(metaID(stage.Meta)))
	if node == nil {
		e.runStage(inst, stage, async)
		return
	}
	switch node.Status {
	case v1.NodeSucceeded, v1.NodeSuspended:
		return
	}

	resetForRerun(node)
	start := time.Now()
	for i := range stage.Steps {
		e.recoverStep(inst, string(node.ID), &stage.Steps[i], async)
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
func (e *Engine) recoverStep(inst *v1.InstanceRecord, parentID string, step *v1.Step, async *ext.AsynCtx) {
	node := findRecord(inst, v1.NodeID(metaID(step.Meta)))
	if node == nil {
		e.runStep(inst, parentID, step, async)
		return
	}
	switch node.Status {
	case v1.NodeSucceeded, v1.NodeSuspended:
		return
	}

	resetForRerun(node)
	start := time.Now()
	pre := make(map[v1.NodeID]*v1.NodeRecord)
	for i := range step.Tasks {
		task := &step.Tasks[i]
		existing := findRecord(inst, v1.NodeID(metaID(task.Meta)))
		if existing != nil && existing.Status == v1.NodeSucceeded {
			pre[existing.ID] = existing
			continue
		}
		tNode := e.runTask(inst, string(node.ID), task, pre, async)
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

// Cancel 主动取消实例：置 Failed 并记录原因，中断后台编排；终态幂等。
// 终态统一为 Failed + Reason，不引入独立 Cancelled 状态。
func (e *Engine) Cancel(instanceID v1.InstanceID, reason string) error {
	inst, err := e.repo.LoadInstance(instanceID)
	if err != nil {
		return v1.ErrNotFound
	}
	if instanceTerminal(inst.Status) {
		return nil
	}
	// 优先改运行态持有的实例指针，保证后台编排 goroutine 可见同一对象。
	st, hasRuntime := e.runtime.Get(instanceID)
	if hasRuntime {
		inst = st.Record
	}
	inst.Status = v1.InstanceFailed
	inst.Reason = reason
	inst.UpTime = time.Now()
	inst.DlvTime = time.Now()
	_ = e.repo.SaveInstance(inst)
	if hasRuntime {
		defer st.Async.Cancel()
	}
	e.publish(v1.EventInstanceFailed, inst.ID, "", "", reason, nil)
	return nil
}

// finalizeInstance 终结汇总：计算终态与送达时间；Failed 且原因为空时，按实例上下文回填超时/取消原因。
func (e *Engine) finalizeInstance(inst *v1.InstanceRecord, async *ext.AsynCtx) {
	inst.Status = summarize(inst.Nodes)
	inst.UpTime = time.Now()
	if inst.Status == v1.InstanceCompleted || inst.Status == v1.InstanceFailed || inst.Status == v1.InstanceTerminated {
		inst.DlvTime = time.Now()
	}
	if inst.Status == v1.InstanceFailed && inst.Reason == "" {
		switch {
		case async.Err() == context.DeadlineExceeded:
			inst.Reason = "instance deadline exceeded"
		case async.Err() != nil:
			inst.Reason = async.Err().Error()
		}
	}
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

	switch ref.level {
	case v1.LevelTask:
		// 恢复路径：在现有挂起节点上执行动作链，不再受 IsSuspend 拦截
		status, errMsg := e.runActionChain(node, &ref.task.Ext, st.Async)
		e.finishNode(node, status, errMsg)
		_ = e.repo.SaveNodeState(node)
	case v1.LevelStage:
		e.removeSubtree(inst, nodeID)
		e.runStageOn(inst, ref.stage, node, true, st.Async)
	case v1.LevelStep:
		e.removeSubtree(inst, nodeID)
		e.runStepOn(inst, ref.step, node, true, st.Async)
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
	list := make([]v1.InstanceView, 0, len(recs))
	for _, r := range recs {
		list = append(list, projectInstance(r))
	}
	return &v1.PageResult{List: list, Total: total, Page: query.Page, Size: query.Size}, nil
}

// ImportTemplateDir 扫描目录下全部 .yml/.yaml 模板并入库；单个文件解析失败时跳过并记录，不中断整体导入。
func (e *Engine) ImportTemplateDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasSuffix(name, ".yml") && !strings.HasSuffix(name, ".yaml") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			e.log.Warn("import template: read file",
				v1.LogField{Key: "file", Value: name},
				v1.LogField{Key: "err", Value: err.Error()})
			continue
		}
		tpl, err := e.parser.Parse(data)
		if err != nil {
			e.log.Warn("import template: parse file",
				v1.LogField{Key: "file", Value: name},
				v1.LogField{Key: "err", Value: err.Error()})
			continue
		}
		tpl.Content = string(data)
		now := time.Now()
		_ = e.repo.SaveTemplate(&v1.TemplateRecord{
			ID:          v1.TemplateID(tpl.Metadata.ID),
			APIVersion:  tpl.APIVersion,
			Version:     tpl.Metadata.Version,
			Description: tpl.Metadata.Description,
			Content:     tpl.Content,
			CreTime:     now,
			UpTime:      now,
		})
	}
	return nil
}

// loadTemplateRecord 按 ID 取最新一条模板记录；不存在返回 v1.ErrNotFound。
func (e *Engine) loadTemplateRecord(id v1.TemplateID) (*v1.TemplateRecord, error) {
	recs, err := e.repo.QueryAllTemplates()
	if err != nil {
		return nil, err
	}
	var latest *v1.TemplateRecord
	for _, r := range recs {
		if r.ID == id {
			latest = r // 列表按创建时间升序，覆盖到最后一条即最新
		}
	}
	if latest == nil {
		return nil, v1.ErrNotFound
	}
	return latest, nil
}

// RunByTemplateID 按已入库模板 ID 取模板并拉起实例。
func (e *Engine) RunByTemplateID(tplID v1.TemplateID, vars map[string]any) (v1.InstanceID, error) {
	rec, err := e.loadTemplateRecord(tplID)
	if err != nil {
		return "", err
	}
	tpl, err := e.parser.Parse([]byte(rec.Content))
	if err != nil {
		return "", err
	}
	tpl.Content = rec.Content
	return e.Run(tpl, vars)
}

// ListTemplates 列出全部已入库模板的对外视图。
func (e *Engine) ListTemplates() ([]v1.TemplateView, error) {
	recs, err := e.repo.QueryAllTemplates()
	if err != nil {
		return nil, err
	}
	out := make([]v1.TemplateView, 0, len(recs))
	for _, r := range recs {
		out = append(out, v1.TemplateView{
			ID:          r.ID,
			APIVersion:  r.APIVersion,
			Version:     r.Version,
			Description: r.Description,
			CreTime:     r.CreTime,
		})
	}
	return out, nil
}

// GetTemplate 按 ID 返回模板详情视图（含原始内容与结构化步骤骨架）；不存在返回 v1.ErrNotFound。
func (e *Engine) GetTemplate(id v1.TemplateID) (*v1.TemplateDetailView, error) {
	rec, err := e.loadTemplateRecord(id)
	if err != nil {
		return nil, err
	}
	tpl, err := e.parser.Parse([]byte(rec.Content))
	if err != nil {
		return nil, err
	}
	return &v1.TemplateDetailView{
		TemplateView: v1.TemplateView{
			ID:          rec.ID,
			APIVersion:  rec.APIVersion,
			Version:     rec.Version,
			Description: rec.Description,
			CreTime:     rec.CreTime,
		},
		Content: rec.Content,
		Stages:  projectTplStages(tpl),
	}, nil
}

func (e *Engine) nextInstID() v1.InstanceID {
	return v1.InstanceID(id.New())
}

// defaultHost 取本机主机名作为事件 Host 标识；取不到时返回空串。
func defaultHost() string {
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	return h
}

type nodeRef struct {
	level    v1.NodeLevel
	parentID string
	stage    *v1.Stage
	step     *v1.Step
	task     *v1.Task
}

func findNode(tpl *v1.FlowTpl, id v1.NodeID) *nodeRef {
	for i := range tpl.Spec.Stages {
		stage := &tpl.Spec.Stages[i]
		sid := metaID(stage.Meta)
		if v1.NodeID(sid) == id {
			return &nodeRef{level: v1.LevelStage, parentID: "", stage: stage}
		}
		for j := range stage.Steps {
			step := &stage.Steps[j]
			stid := metaID(step.Meta)
			if v1.NodeID(stid) == id {
				return &nodeRef{level: v1.LevelStep, parentID: sid, step: step, stage: stage}
			}
			for k := range step.Tasks {
				task := &step.Tasks[k]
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

