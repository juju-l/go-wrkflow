# go-wrkflow

Go 生产级工作流引擎。分层：`app/vipex.cc/wkf/v1` 只放模型、契约接口、记录结构与横切抽象（不含实现）；`internal` 承载全部实现。

## Module

```
module go-wrkflow
go 1.23
```

v1 包导入路径：`go-wrkflow/app/vipex.cc/wkf/v1`

## 目录结构

```
go-wrkflow/
├── app/vipex.cc/wkf/
│   ├── v1/            模型 · 契约 · 记录仓储 · 视图 · 横切接口（单包，文件级拆分）
│   │   ├── contract.go      行为契约：Engine / Executor / Registry / Subscription / Repository
│   │   ├── cross.go         横切抽象：EventBus / Event / AuditLogger / Logger / 事件常量 / 错误变量
│   │   ├── model.go         领域模型：FlowTpl/Stage/Step/Task/Ext/Retry/Meta/Act/Output + 标识符 + 状态枚举
│   │   ├── persistence.go    记录结构与查询：InstanceRecord/NodeRecord/ActRecord/TemplateRecord/InstanceQuery
│   │   ├── executor.go       执行器骨架：FuncExecutor / WrapInterrupt 与入口中断检查
│   │   └── view.go          只读投影：Instance/Node/Act/Template View + PageQuery/PageResult
│   ├── v2/ v3/        后续版本占位（.gitkeep）
├── internal/
│   ├── parser/        模板解析与校验
│   ├── executor/      执行器注册表
│   ├── repository/    仓储实现：内存 + 文件 JSON
│   ├── eventbus/      全量订阅事件总线
│   ├── audit/         操作审计适配层（历史落仓储 JSONL）
│   ├── logger/        结构化日志
│   ├── runtime/       实例运行时临时态
│   ├── engine/        核心调度器（装配上述依赖）
│   └── scheduler/      调度器占位（定时/延迟/周期触发，待落地）
├── util/
│   ├── ext/           AsynCtx：实例/节点异步生命周期上下文（超时、取消、挂起、global 变量表）
│   └── id/           零依赖 UUID v4 生成（运行期实例标识）
├── config/            模板配置目录：启动扫描全部 .yml/.yaml 入库；内置 sleep 演示动作，其余动作需业务执行器注册
├── cmd/
│   ├── restapi/       业务服务端：引擎 + 总线 + 仓储，REST 资源面 + 控制面 + WS 推送端点
│   ├── cli/           REST 客户端：命令行，轮询实例进度（代替 curl/浏览器）
│   └── wss/           WS 客户端：内置调试页静态服务，页面连 restapi 的 /ws/events
├── docs/
└── go.mod
```

## 设计文档

| 文档 | 内容 |
| --- | --- |
| `docs/engine-design.md` | 层级编排、节点/实例状态机、动作链顺序、内部组件、事件与记录写入、挂起/恢复/终止语义、定稿决策点 |
| `docs/async-lifecycle.md` | 异步 goroutine 生命周期、Run 登记时序、等待语义、运行态结构、控制操作影响与边界限制 |
| `docs/recovery-persistence.md` | 文件 JSON 仓储布局、记录结构、写入/加载路径、Recover 续跑规则、恢复判定矩阵与文件后端局限 |
| `docs/design-review.md` | 架构与异步/持久化评审、风险登记册、P0/P1/P2 待办与优化空间 |
| `docs/scheduler-design.md` | 调度器职责边界、计划模型、misfire 补偿草案（当前未实现） |

## 分层约定

- **Record**：给仓储实现者（持久化/运行态出入参），可变，落 `persistence.go`。
- **View**：给 Engine 调用者（restapi 服务端 / 业务方），只读投影，落 `view.go`；`Record → View` 映射由 internal 完成。
- **契约**：行为接口落 `contract.go`；领域模型与状态枚举落 `model.go`；横切抽象与错误变量落 `cross.go`。
- **横切**：EventBus / AuditLogger / Logger 契约在 v1，实现在 internal。

## 状态枚举

- 实例：Running / Suspended / Completed / Failed / Terminated（无 Pending）
- 节点：Pending / WaitingDepends / Running / Succeeded / Failed / Skipped / Suspended
- 动作：Pending / Running / Succeeded / Failed / Skipped
- 动作类别：Before / Main / After

## 执行模型与超时

### 异步编排

`Engine.Run` 为**异步**：先落库一个 `Running` 实例、登记运行态，**立即返回实例 ID**；实例编排跑在后台 goroutine，每个 Stage 完成后回写实例，全部结束后汇总终态、落库并发布实例终态事件。

调用方按需阻塞等待终结：

```go
instID, _ := e.Run(tpl, nil)
_ = e.WaitInstance(instID, 30*time.Second) // 阻塞等待，超时返回 error
```

适合单任务 40–50 分钟、整流程需要跑完的长流程场景：触发接口不被业务动作阻塞，进度经节点/动作事件与实例查询观察。

### 进度事件（中途可观察）

> 实例启动时**不发** `InstanceStarted`；实例事件仅在挂起 `InstanceSuspended`、恢复 `InstanceResumed`、终止 `InstanceTerminated` 及终结汇总 `InstanceCompleted / InstanceFailed` 时发布。运行期暂停另发节点级 `NodePaused` / `NodeReleased`，与模板休眠的 `NodeSuspended` / `NodeResumed` 区分。

长流程执行期间，引擎实时向事件总线推送进行中事件，WS 订阅方与 CLI 滚动输出据此观察当前走到哪一步：

| 时机 | 事件 | 携带信息 |
| --- | --- | --- |
| 节点（Stage/Step/Task）进入执行 | `EventNodeRunning` | 实例、节点 |
| 单个动作开始 | `EventActStarted` | 实例、节点、动作类别 Before/Main/After |
| 动作成功 | `EventActSucceeded` | 实例、节点、动作类别 |
| 动作失败 / 未注册执行器 | `EventActFailed` | 实例、节点、动作类别、错误 |
| 节点终态 | `EventNodeSucceeded / Failed / Skipped / Timeout` | 实例、节点、错误 |
| 模板休眠 / 唤醒 | `EventNodeSuspended / NodeResumed` | 实例、节点 |
| 运行期暂停 / 放行 | `EventNodePaused / NodeReleased`（实例根暂停另发 `InstanceSuspended`） | 实例、节点 |

节点进入 Running 时同步回写仓储，REST 轮询详情也能读到 `Running` 节点；事件同时入审计，断线重连可补发。

### 超时层级

| 层级 | 判定方式 | 配置 | 超时时行为 |
| --- | --- | --- | --- |
| 动作 Action | 动作 goroutine 监听节点子上下文 `Done()`；超时/取消即返回错误；同一节点动作链共用该节点超时 | `stage|step|task.ext.timeout`（`Act` 无独立 timeout 字段） | 动作置 Failed，发 `EventActFailed`（`EventActTimeout` 常量预留，当前未发布） |
| 节点 Stage / Step / Task | 进入 Running 派生子 `AsynCtx.WithTimeout` 承载节点超时，超时经 `child.Done()` 打断等待；`nodeTimedOut` 留作事后兜底；`timeout == 0` 不限制 | `stage|step|task.ext.timeout` | 节点置 Failed、Err=`node timeout`，发 `EventNodeTimeout` |

### 持久化与断点续跑

- REST / WS 入口默认用**本地文件仓储**（`-data` 目录，默认 `./data`）：实例、节点、动作、模板落盘 JSON，审计事件按实例分文件落 JSONL，启动时加载回内存；后续可替换为 DB/Redis 后端，引擎编排不变。
- 启动时 `Recover()` 扫描非终态实例并从断点续跑：已 `Succeeded` 的子树跳过；`Suspended` 保持等待人工 `Resume`；中断在 `Running/Pending/Failed` 的节点保留已成功后代，重跑未完成部分。
- 模板按 **ID + Version + Description** 三键定位读回。
- 中断节点重跑**要求业务动作幂等**（下单/扣库存等不可重复生效）；`Cancel` 置 Failed + 原因并中断后台编排，终态不引入独立 Cancelled 状态。

### 已知限制

- 节点超时经子上下文 `child.Done()` 中途打断动作等待；但 Go 无法强杀 goroutine，超时后底层动作仍可能继续运行直至结束，只能等其返回。
- 实例级总 deadline 已兜底：根 `AsynCtx` 默认 72h 超时（`WithInstanceTimeout` 可覆盖），到期自动取消并回填 `instance deadline exceeded`；取消/超时已沿 Stage/Step/Task/Action 链路传播。
- 续跑基于文件仓储；若换回内存仓储，重启后记录仍会丢失。`Cancel` 已接通（置 Failed + 原因并中断编排），仅余在跑动作 goroutine 的收尾资源清理。

## 测试与手工验证

### 自动化测试

```
go vet ./...
go build ./...
go test ./...
```

各入口单测覆盖：

- `cmd/restapi`：REST 实例/模板列表/详情/404、缺失 templateId、控制路由（resume/pause/terminate）、鉴权拒绝、CORS 预检；WS 全量广播、实例/类型过滤、断线补发、鉴权拒绝。
- `cmd/cli`：HTTP 客户端各方法解码、控制动作、HTTP 错误、终态轮询（httptest mock 服务端）。
- `cmd/wss`：内置调试页返回。
- `internal/engine`：成功路径、依赖跳过、挂起恢复、终止、动作超时、节点超时、Stage 超时、Step 超时、Stage 挂起、Stage 恢复子树、跨节点输出、进度事件（NodeRunning / ActStarted / ActSucceeded 顺序）。
- `internal/parser` `executor` `repository` `audit` `eventbus`：解析校验、注册表、仓储过滤分页、审计过滤、慢订阅丢弃。

### 服务端 restapi（先启动）

```
go run ./cmd/restapi -addr :8080 -config ./config
```

- 唯一持有 engine / bus / audit / repo；启动扫描 `-config` 目录全部 `.yml/.yaml` 模板入库，`Recover()` 续跑上次未完成实例。
- REST 资源面（`:8080`）：
  - `POST /api/v1/instances`，body `{"templateId":"<模板ID>","vars":{...}}`，异步返回 `201 {"instanceId":"..."}`（实例 ID 为 UUID）。
  - `GET /api/v1/templates`、`GET /api/v1/templates/{id}`
  - `GET /api/v1/instances?page=1&size=10`、`GET /api/v1/instances/{id}`
  - 控制面：`POST /api/v1/instances/{id}/resume`、`/pause`（body `{"nodeId":"..."}`，省略即实例根，传 Stage/Step/Task 则作用于该节点及全部后代）、`/terminate`（body `{"reason":"..."}`）。
- WS 推送面：`GET /ws/events?instance=<ID>&node=<ID>&type=<Type[,Type]>&since=<RFC3339>`。

### CLI 客户端（REST 轮询）

```
go run ./cmd/cli --server http://127.0.0.1:8080 templates ls
go run ./cmd/cli --server http://127.0.0.1:8080 instances ls
go run ./cmd/cli run --template <id> [--vars k=v,...] [--timeout 5m] [--no-wait]
go run ./cmd/cli resume <id> --node <nodeId>
go run ./cmd/cli pause <id>
go run ./cmd/cli terminate <id> [--reason ...]
```

CLI 不装配引擎，经 REST 拉取实例详情；默认 1s 间隔轮询、增量打印节点进度，到终态输出详情树。

### WSS 页面客户端（WebSocket 交互）

```
go run ./cmd/wss -addr :8081
```

浏览器打开 `http://localhost:8081/`，页面作为 WS 客户端连接 restapi `:8080` 的 `/ws/events`，实时展示时间、主机、节点、动作与载荷；也可在页面填模板 ID，经 REST 在服务端创建实例。CLI / WSS 均为客户端，须先启动 restapi。

## 落地状态

### 已落地

- parser：yaml.v3 解析 + 层级/必填/依赖校验。
- executor：执行器注册表（注册/按名取/注销）。
- repository：内存实现 + 文件仓储（实例/节点/动作/模板落盘 JSON，审计事件落 JSONL，启动回填）。
- engine：实例创建（UUID v4 标识）、节点/动作编排、挂起/恢复/终止、事件发布、Record→View 投影、断点续跑 `Recover`、配置目录模板导入、按模板 ID 拉起实例、模板列表/详情查询。
- eventbus：非阻塞扇出、慢订阅丢弃计数；audit：适配层转发仓储，审计事件落 JSONL，按实例/操作人/时间过滤查询。
- util/id：零依赖 UUID v4 生成；util/ext：实例/节点异步生命周期上下文。

### 待落地

1. scheduler：计划模型 → 持久化/防重 → cron/延迟/周期触发与 misfire 补偿（当前占位）。
2. 动作中断检查：已提供 `FuncExecutor` / `WrapInterrupt` 骨架与入口 ctx 检查；长任务需在动作内部循环/IO 间隙监听 `ctx.Done()`、底层请求透传 ctx。Go 不可强杀 goroutine，动作本体不监听时，取消/超时后仍会跑到自然结束。
3. `Cancel` 收尾资源清理：在跑动作 goroutine 不可强杀，待动作返回后释放；暂停（Suspended，可恢复）与取消（Failed，不可恢复）语义已分离。
4. 并发控制与背压：并发槽位/工作队列，限制在跑实例与下游并发。
5. 持久化后端：DB/Redis 替换文件仓储；审计事件当前已落文件 JSONL，随后端迁移入库。
6. executor 更名映射（`SetName`）与注册表一致性补全。

## 业务执行器接入参考（暂停 / 挂起生命周期）

接入自有动作时，先区分两种"休眠"，二者对执行器代码的要求不同：

| 场景 | 谁触发 | 动作本体是否执行 | 方法内是否处理挂起 | 恢复方式 |
| --- | --- | --- | --- | --- |
| 模板 `isSuspend` 默认休眠 | 模板标记，调度时引擎拦截 | 第一次不执行，等 `Resume` | **不需要**，休眠/恢复由调度层负责 | `Resume` 重跑动作链 |
| 运行中 Pause | API 对在跑作用域调用 Pause | 已经在跑，节点起点由引擎闸住 | **不需要**：Stage/Step/Task 起点引擎已插入 `WaitPause` 闸门；但动作内部是长循环时，建议在分段处自查以做到“秒级”停下 | `Resume` 唤醒闸门 / `WaitPause` 继续 |

暂停作用域语义（`Pause(instanceID, nodeID)` / `Resume(instanceID, nodeID)`）：

- `nodeID` 省略（空）表示实例根，等于暂停/恢复整个实例；传入 `stage` / `step` / `task` 的 ID 则只作用于**该节点及其全部后代**，祖先与兄弟不受影响。
- 暂停落盘只写作用域根的 `isPause`；视图里其余节点的 `isPause` 由 `ParentID` 链上溯派生（避免文件仓储 N 次落盘）。
- 被闸住的节点 `Status` 仍是 `Running`，暂停态单独由 `isPause` 表达；实例根暂停时实例状态置 `Suspended`。
- 暂停期间进程重启：`Recover` 遇到 `isPause` 的实例保持 `Suspended` 不自动续跑，等 `Resume` 时才重建运行态并从断点续跑。
- 暂停计时：暂停期间不推进动作已等待时长，也不消耗 `timeout` 之外的业务进度（`cmd/restapi/sleep.go` 的 `sleepPausable` 是分段实现范例）。

判断口径：

- 只走模板 `isSuspend` 默认休眠：普通 code，不写挂起检查。
- 要支持运行中暂停 / 恢复：节点起点已由引擎闸住；动作内部循环建议按分段查 `ctx.Err()` + `ctx.WaitPause()`，让暂停与取消都能及时生效。
- 两者都要：直接加上即可，对 `isSuspend` 路径无副作用（动作一开始没跑，这段代码不会执行到）。
- 无论哪种场景，方法都保留 `ctx`、IO 透传 `ctx`，以响应超时与取消。
- 模板休眠的 `Resume` 是**重跑整个动作链**，不是断点续跑；动作内进度若没落库，恢复后从头开始。

### 示例：支持运行中暂停的 `tst` 动作

`cmd/restapi/tst.go`：

```go
package main

import (
	"fmt"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
	"go-wrkflow/util/ext"
)

// tst 业务方法：覆盖运行中暂停/恢复，以及取消/超时打断。
// 若只走模板 isSuspend 默认休眠，方法内不需要 State()/WaitPause() 这套。
func tst(ctx *ext.AsynCtx, str string) (string, error) {
	const step = 5 * time.Second // 分段粒度，按业务调整

	for {
		// ① 取消 / 超时：先查上下文错误
		if err := ctx.Err(); err != nil {
			return "", err
		}

		// ② 运行中暂停：被 Pause 置 Paused 时阻塞等待，直到 Resume / Cancel / ctx 取消
		if ctx.State() == ext.Paused {
			if err := ctx.WaitPause(); err != nil {
				return "", err
			}
		}

		// ③ 本分段业务处理（替换为真实计算 / IO；IO 必须把 ctx 透传下去）

		// ④ 分段等待：select 监听取消/超时，不用 time.Sleep 阻塞整段
		timer := time.NewTimer(step)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		}
		timer.Stop()

		// 业务结束时退出循环；此处占位
		break
	}

	return str, nil
}

// RegisterTst 注册为模板中名为 tst 的动作。
func RegisterTst(reg v1.Registry) {
	reg.Register(&v1.FuncExecutor{Action: "tst", Run: tstRun})
}

// tstRun 适配层：从模板参数取入参，调用业务方法；log 由引擎注入，供业务统一打日志。
func tstRun(ctx *ext.AsynCtx, act v1.Act, log v1.Logger) (v1.Output, error) {
	raw, ok := act.Params["str"]
	if !ok {
		return nil, fmt.Errorf("missing param: str")
	}
	str, ok := raw.(string)
	if !ok {
		return nil, fmt.Errorf("param str must be string, got %T", raw)
	}

	if log != nil {
		log.Info("tst start", v1.LogField{Key: "act", Value: act.Name})
	}

	out, err := tst(ctx, str)
	if err != nil {
		return nil, err
	}
	return v1.Output{"result": out}, nil
}
```

`cmd/restapi/main.go` 接入一行：

```go
reg := executor.New()
RegisterTst(reg) // 新增
```

模板 YML：

```yaml
tasks:
  - id: biz-tst
    action:
      - name: tst
        params: { str: "hello" }
    timeout: "10m" # 按业务预估时长留余量；到期 ctx 自动取消
    retry:
      count: 2
      interval: "10s"
```

> 注册名 `Action: "tst"` 必须与模板 `action.name: tst` 一致。业务错误返回 `error` 后由引擎按 `retry` 重试，耗尽后置节点 Failed；超时/取消经 `ctx.Done()` 打断并落为 Failed。
