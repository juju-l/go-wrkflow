package v1

import (
	"io"

	"go-wrkflow/util/ext"
)

// Engine 工作流引擎顶层行为契约。
type Engine interface {
	ParseTemplate(reader io.Reader) (*FlowTpl, error)
	// Run 拉起实例；save 非空时在派发前先执行一次业务落库（见 BizSaveFunc）。
	Run(tpl *FlowTpl, save BizSaveFunc, vars map[string]any) (InstanceID, error)
	// ImportTemplateDir 扫描目录下全部 .yml/.yaml 模板并入库；解析失败的文件跳过并记录。
	ImportTemplateDir(dir string) error
	// RunByTemplateID 按已入库模板 ID 取模板并拉起实例。
	RunByTemplateID(tplID TemplateID, save BizSaveFunc, vars map[string]any) (InstanceID, error)
	// Resume 恢复指定作用域：nodeID 为空表示实例根；
	// 作用域内存在未唤醒的 isSuspend 节点时走唤醒路径，否则放行被暂停的子树。
	Resume(instanceID InstanceID, nodeID NodeID) error
	// Pause 暂停指定作用域及其全部后代：nodeID 为空表示实例根。
	Pause(instanceID InstanceID, nodeID NodeID) error
	Terminate(instanceID InstanceID, reason string) error
	GetInstance(instanceID InstanceID) (*InstanceDetailView, error)
	ListInstances(query PageQuery) (*PageResult, error)
	ListTemplates() ([]TemplateView, error)
	GetTemplate(id TemplateID) (*TemplateDetailView, error)
}

// Executor 动作执行器契约。
//
// 中断约定：Execute 收到的 ctx 是节点子上下文。长任务必须在循环/等待/IO 间隙
// 监听 ctx.Done() 或检查 ctx.Err()，上下文取消/超时后尽早返回；HTTP/DB 等底层
// 请求应把 ctx 透传下去。Go 无法强杀 goroutine，引擎只能在入口与等待侧兜底，
// 动作本体不监听 ctx 时，取消/超时后仍会跑到自然结束。
// 可嵌入 FuncExecutor 骨架（见 executor.go），业务只填 Run，入口中断检查由骨架完成。
type Executor interface {
	Name() ActionName
	SetName(name ActionName)
	Execute(ctx *ext.AsynCtx, act Act, log Logger) (Output, error)
}

// Registry 执行器注册表契约。
type Registry interface {
	Register(exec Executor)
	Unregister(name ActionName) error
	Get(name ActionName) (Executor, error)
}

// Subscription 事件订阅句柄契约。
type Subscription interface {
	ID() string
}

// Repository 记录仓储契约。
type Repository interface {
	SaveTemplate(tpl *TemplateRecord) error
	LoadTemplate(id TemplateID, version string, description string) (*TemplateRecord, error)
	QueryTemplates(id TemplateID) ([]*TemplateRecord, error)
	QueryAllTemplates() ([]*TemplateRecord, error)

	SaveInstance(inst *InstanceRecord) error
	LoadInstance(id InstanceID) (*InstanceRecord, error)
	QueryInstances(q InstanceQuery) ([]*InstanceRecord, error)
	CountInstances(q InstanceQuery) (int, error)

	SaveNodeState(node *NodeRecord) error
	LoadNodeStates(id InstanceID) ([]*NodeRecord, error)

	SaveContext(id InstanceID, vars map[string]any) error

	// 事件审计留存：路线 B，事件纳入仓储统一持久化；只写与按条件查询，不参与恢复。
	SaveEvent(evt *Event) error
	QueryEvents(q AuditQuery) ([]*Event, error)
}
