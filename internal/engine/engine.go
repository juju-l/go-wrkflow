package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
	"go-wrkflow/util/ext"
	"go-wrkflow/util/id"

	"go-wrkflow/internal/audit"
	"go-wrkflow/internal/eventbus"
	"go-wrkflow/internal/executor"
	"go-wrkflow/internal/logger"
	"go-wrkflow/internal/parser"
	"go-wrkflow/internal/repository"
	"go-wrkflow/internal/runtime"
)

// defaultInstanceTimeout 实例级总超时兜底；可通过 WithInstanceTimeout 覆盖。
const defaultInstanceTimeout = 72 * time.Hour

// defaultBizSaveTimeout 派发前业务落库的超时；可通过 WithBizSaveTimeout 覆盖。
const defaultBizSaveTimeout = 10 * time.Second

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
	bizStore        v1.BizStore
	authStore       v1.AuthStore
	bizSaveTimeout  time.Duration

	mu sync.Mutex
}

var _ v1.Engine = (*Engine)(nil)

type Option func(*Engine)

func WithRegistry(r v1.Registry) Option     { return func(e *Engine) { e.registry = r } }
func WithRepository(r v1.Repository) Option { return func(e *Engine) { e.repo = r } }
func WithEventBus(b v1.EventBus) Option     { return func(e *Engine) { e.bus = b } }
func WithAudit(a v1.AuditLogger) Option     { return func(e *Engine) { e.audit = a } }
func WithLogger(l v1.Logger) Option         { return func(e *Engine) { e.log = l } }
func WithHost(host string) Option           { return func(e *Engine) { e.host = host } }
func WithInstanceTimeout(d time.Duration) Option {
	return func(e *Engine) { e.instanceTimeout = d }
}

// WithBizStore 注入业务数据入口：Run/RunByTemplateID 的 BizSaveFunc 由它执行。
func WithBizStore(s v1.BizStore) Option { return func(e *Engine) { e.bizStore = s } }

// WithAuthStore 注入认证数据入口，供上层经 AuthStore() 取用；引擎自身不写入。
func WithAuthStore(s v1.AuthStore) Option { return func(e *Engine) { e.authStore = s } }

// WithBizSaveTimeout 调整派发前业务落库的超时，默认 10s。
func WithBizSaveTimeout(d time.Duration) Option {
	return func(e *Engine) {
		if d > 0 {
			e.bizSaveTimeout = d
		}
	}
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
		bizSaveTimeout:  defaultBizSaveTimeout,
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

func (e *Engine) Run(tpl *v1.FlowTpl, save v1.BizSaveFunc, vars map[string]any) (v1.InstanceID, error) {
	if tpl == nil {
		return "", errors.New("template is nil")
	}
	if tpl.Metadata.ID == "" || tpl.Metadata.Version == "" || tpl.Metadata.Description == "" {
		return "", errors.New("template metadata id/version/description is required")
	}
	instID := e.nextInstID()
	// 业务落库前置于实例建档：失败时不留下 Running 实例，避免恢复流程捡到脏态。
	if save != nil {
		if err := e.saveBiz(instID, save, vars); err != nil {
			return "", err
		}
	}
	now := time.Now()
	inst := &v1.InstanceRecord{
		ID:              instID,
		APIVersion:      tpl.APIVersion,
		TemplateID:      v1.TemplateID(tpl.Metadata.ID),
		TemplateVersion: tpl.Metadata.Version,
		Description:     tpl.Metadata.Description,
		Status:          v1.InstanceRunning,
		Vars:            vars,
		// CreTime 留零，由仓储在首次落库时补，保证创建时间只有仓储一个来源。
	}

	// 模板只由「导入」或「首次运行」落库一次：已存在则直接复用记录里的 spec，
	// 避免用内存里可能过期的模板覆盖仓储中的新版本，也不让运行刷新模板的 upTime。
	if _, err := e.repo.LoadTemplate(inst.TemplateID, inst.TemplateVersion, inst.Description); err != nil {
		if !errors.Is(err, v1.ErrNotFound) {
			return "", err
		}
		rec := v1.NewTemplateRecord(tpl)
		rec.UpTime = now
		if err := e.repo.SaveTemplate(rec); err != nil {
			return "", err
		}
	}

	// 先落运行中实例并登记运行态，立即返回 ID；编排放后台 goroutine。
	// 首次落库由仓储补 CreTime；创建即首次更新，UpTime 取同一时刻，避免创建晚于更新。
	_ = e.repo.SaveInstance(inst)
	inst.UpTime = inst.CreTime
	_ = e.repo.SaveInstance(inst)
	async := ext.WithTimeout(context.Background(), e.instanceTimeout)
	for k, v := range vars {
		async.SetGlobal(k, v)
	}
	st := runtime.NewInstanceState(inst, tpl, async)
	st.RegisterCtx("", async)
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
		// 暂停中的实例不自动续跑：保持 Suspended，等 Resume 重建运行态后续跑。
		if inst.IsPause {
			if inst.Status != v1.InstanceSuspended {
				inst.Status = v1.InstanceSuspended
				inst.UpTime = time.Now()
				_ = e.repo.SaveInstance(inst)
			}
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
		st.RegisterCtx("", async)
		e.runtime.Put(inst.ID, st)
		go e.recoverInstance(inst, tpl, async, st)
	}
	return nil
}

// recoverTemplate 按三键从模板仓储读回记录并重组为 FlowTpl（spec 已由仓储深拷贝）。
func (e *Engine) recoverTemplate(inst *v1.InstanceRecord) (*v1.FlowTpl, error) {
	tplRec, err := e.repo.LoadTemplate(inst.TemplateID, inst.TemplateVersion, inst.Description)
	if err != nil {
		return nil, err
	}
	return tplRec.ToFlowTpl(), nil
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

// resumeWake 唤醒成功后的续跑：从被唤醒的节点向上补齐调度，直到下一次挂起或实例结束。
// 顺序为「同 Step 余下 Task → 同 Stage 余下 Step → 后续 Stage」，全程跳过已 Succeeded 的节点
// （不重跑已成功任务），超时按本段续跑重新计时；期间再次挂起的 Task 原样停在 Suspended，
// 失败则按 finishParent 正常向上传播。三处续跑都复用 recover* 的同一条记录驱动循环，不另写调度。
func (e *Engine) resumeWake(inst *v1.InstanceRecord, st *runtime.InstanceState, nodeID v1.NodeID) {
	tpl := st.Template
	if tpl == nil {
		return
	}
	ref := findNode(tpl, nodeID)
	if ref == nil {
		return
	}

	// 定位被唤醒节点所属 Stage，并记下其在模板中的序号（后续 Stage 从它之后开始补）。
	var stage *v1.Stage
	stageID := v1.NodeID("")
	stageIdx := -1
	switch ref.level {
	case v1.LevelStage:
		stage, stageID, stageIdx = ref.stage, nodeID, indexOfStage(tpl, ref.stage)
	case v1.LevelStep:
		stage, stageID, stageIdx = ref.stage, v1.NodeID(ref.parentID), indexOfStage(tpl, ref.stage)
	case v1.LevelTask:
		stepRef := findNode(tpl, v1.NodeID(ref.parentID))
		if stepRef == nil || stepRef.step == nil {
			return
		}
		stage, stageID, stageIdx = stepRef.stage, v1.NodeID(stepRef.parentID), indexOfStage(tpl, stepRef.stage)
		// 先把同 Step 余下 Task 跑完；已成功的 Task（含刚唤醒的这个）由 continueStep 自行跳过。
		if stepNode := findRecord(inst, v1.NodeID(ref.parentID)); stepNode != nil && stepNode.Status != v1.NodeSucceeded {
			e.continueStep(inst, stepNode, stepRef.step, st.Async)
		}
	}
	if stage == nil || stageID == "" {
		return
	}

	// Step/Task 级唤醒：所在 Stage 尚未完成则继续跑余下 Step（Stage 级唤醒已整段跑过，此处自然跳过）。
	stageNode := findRecord(inst, stageID)
	if stageNode != nil && stageNode.Status != v1.NodeSucceeded {
		e.continueStage(inst, stageNode, stage, st.Async)
	}

	// 所在 Stage 仍未成功（再次挂起或失败）：停在本次挂起，等下一次人工唤醒。
	if stageNode == nil || stageNode.Status != v1.NodeSucceeded {
		e.finalizeWake(inst, st)
		return
	}

	// 补后续 Stage：已成功的早退，未创建的整段执行，挂起的保持原状。
	for i := stageIdx + 1; i < len(tpl.Spec.Stages); i++ {
		e.recoverStage(inst, &tpl.Spec.Stages[i], st.Async)
	}
	e.finalizeWake(inst, st)
}

// finalizeWake 收尾唤醒续跑：按节点状态汇总实例终态，落库并发布实例事件；
// 进入终态时取消实例上下文，释放超时定时器（原编排协程已退出，没人再替它收尾）。
func (e *Engine) finalizeWake(inst *v1.InstanceRecord, st *runtime.InstanceState) {
	e.finalizeInstance(inst, st.Async)
	_ = e.repo.SaveInstance(inst)
	e.publish(instanceEvent(inst.Status), inst.ID, "", "", inst.Reason, nil)
	if instanceTerminal(inst.Status) {
		st.Async.Cancel()
	}
}

// indexOfStage 返回 Stage 在模板中的序号；不存在返回 -1。
func indexOfStage(tpl *v1.FlowTpl, stage *v1.Stage) int {
	for i := range tpl.Spec.Stages {
		if &tpl.Spec.Stages[i] == stage {
			return i
		}
	}
	return -1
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
	// 暂停子树保持原状，等 Resume 恢复后继续。
	if node.IsPause {
		return
	}
	e.continueStage(inst, node, stage, async)
}

// continueStage 在已有 Stage 节点上续跑余下 Step：已成功的 Step 跳过、遇挂起停下，最后按子树最差状态回填。
// 重启续跑与唤醒续跑共用此循环，超时按本次续跑段重新计时。
func (e *Engine) continueStage(inst *v1.InstanceRecord, node *v1.NodeRecord, stage *v1.Stage, async *ext.AsynCtx) {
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
	// 暂停子树保持原状，等 Resume 恢复后继续。
	if node.IsPause {
		return
	}
	e.continueStep(inst, node, step, async)
}

// continueStep 在已有 Step 节点上续跑余下 Task：已成功的 Task 跳过并作为 depends 前置，
// 其余按顺序重跑（可能再次挂起或失败），最后按子树最差状态回填 Step。
func (e *Engine) continueStep(inst *v1.InstanceRecord, node *v1.NodeRecord, step *v1.Step, async *ext.AsynCtx) {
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

func (e *Engine) Terminate(instanceID v1.InstanceID, reason string) error {
	inst, err := e.repo.LoadInstance(instanceID)
	if err != nil {
		return v1.ErrNotFound
	}
	if inst.Status == v1.InstanceTerminated {
		return v1.ErrTerminated
	}
	// 优先改运行态持有的实例指针，保证后台编排 goroutine 可见同一对象。
	if st, ok := e.runtime.Get(instanceID); ok {
		inst = st.Record
		inst.IsPause = false
		inst.Status = v1.InstanceTerminated
		inst.Reason = reason
		inst.UpTime = time.Now()
		inst.DlvTime = time.Now()
		_ = e.repo.SaveInstance(inst)
		// 终止需真正打断在跑编排：取消实例上下文，动作经 ctx.Done 尽快返回。
		st.Async.Cancel()
		e.publish(v1.EventInstanceTerminated, inst.ID, "", "", reason, nil)
		return nil
	}
	inst.IsPause = false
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
	// 回显归一化后的分页参数：page 缺省 1，size 缺省取总数（仓储层即按“不分页”处理），
	// 避免调用方拿到 page=0/size=0 这种无法继续翻页的响应。
	page, size := query.Page, query.Size
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = total
	}
	return &v1.PageResult{List: list, Total: total, Page: page, Size: size}, nil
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
		rec := v1.NewTemplateRecord(tpl)
		rec.UpTime = time.Now()
		if err := e.repo.SaveTemplate(rec); err != nil {
			e.log.Warn("import template: save",
				v1.LogField{Key: "file", Value: name},
				v1.LogField{Key: "err", Value: err.Error()})
		}
	}
	return nil
}

// loadTemplateRecord 按 ID 取最新一条模板记录；不存在返回 v1.ErrNotFound。
func (e *Engine) loadTemplateRecord(id v1.TemplateID) (*v1.TemplateRecord, error) {
	recs, err := e.repo.QueryTemplates(id)
	if err != nil {
		return nil, err
	}
	if len(recs) == 0 {
		return nil, v1.ErrNotFound
	}
	// QueryTemplates 按创建时间升序，末条即该 ID 的最新版本。
	return recs[len(recs)-1], nil
}

// saveBiz 调用调用方回调产出 SQL 并执行一次，in 固定为 vars + instanceId。
func (e *Engine) saveBiz(instID v1.InstanceID, save v1.BizSaveFunc, vars map[string]any) error {
	if e.bizStore == nil {
		return errors.New("biz store is not configured, cannot save business record")
	}
	in := map[string]any{
		"vars":       copyVars(vars),
		"instanceId": string(instID),
	}
	query, args, err := save(in)
	if err != nil {
		return fmt.Errorf("build biz sql: %w", err)
	}
	if strings.TrimSpace(query) == "" {
		return errors.New("biz sql is empty")
	}
	ctx, cancel := context.WithTimeout(context.Background(), e.bizSaveTimeout)
	defer cancel()
	if _, err := e.bizStore.Run(ctx, query, args...); err != nil {
		return fmt.Errorf("save biz record: %w", err)
	}
	return nil
}

// copyVars 浅拷贝入参，避免回调改动影响实例 Vars。
func copyVars(vars map[string]any) map[string]any {
	out := make(map[string]any, len(vars))
	for k, v := range vars {
		out[k] = v
	}
	return out
}

// AuthStore 返回注入的认证数据入口，未注入时为 nil。
func (e *Engine) AuthStore() v1.AuthStore { return e.authStore }

// BizStore 返回业务存储；仅用于调用方（如 REST 展示层）旁路读取业务字段，引擎不使用。
func (e *Engine) BizStore() v1.BizStore { return e.bizStore }

// RunByTemplateID 按已入库模板 ID 取模板并拉起实例。
func (e *Engine) RunByTemplateID(tplID v1.TemplateID, save v1.BizSaveFunc, vars map[string]any) (v1.InstanceID, error) {
	rec, err := e.loadTemplateRecord(tplID)
	if err != nil {
		return "", err
	}
	return e.Run(rec.ToFlowTpl(), save, vars)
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
			Kind:        r.Kind,
			Version:     r.Version,
			Description: r.Description,
			CreTime:     r.CreTime,
		})
	}
	return out, nil
}

// GetTemplate 按 ID 返回模板详情（扁平记录 + 完整 spec）；不存在返回 v1.ErrNotFound。
func (e *Engine) GetTemplate(id v1.TemplateID) (*v1.TemplateDetailView, error) {
	rec, err := e.loadTemplateRecord(id)
	if err != nil {
		return nil, err
	}
	return &v1.TemplateDetailView{
		TemplateView: v1.TemplateView{
			ID:          rec.ID,
			APIVersion:  rec.APIVersion,
			Kind:        rec.Kind,
			Version:     rec.Version,
			Description: rec.Description,
			CreTime:     rec.CreTime,
		},
		Spec:    rec.Spec,
		UpTime:  rec.UpTime,
		DlvTime: rec.DlvTime,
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

// ownSuspend 判断节点是否因自身 isSuspend 挂起。由子节点派生的挂起态（Stage/Step 的
// Suspended 汇总态）不是真挂起点：对它唤醒会重跑整棵子树，把已唤醒的成果覆盖掉。
func (r *nodeRef) ownSuspend() bool {
	switch {
	case r == nil:
		return false
	case r.task != nil:
		return r.task.Ext.IsSuspend
	case r.step != nil:
		return r.step.Ext.IsSuspend
	case r.stage != nil:
		return r.stage.Ext.IsSuspend
	}
	return false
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
