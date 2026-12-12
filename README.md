# go-wrkflow

Go 生产级工作流引擎。分层：`app/vipex.cc/wkf/v1` 只放模型、契约接口、记录结构与横切抽象（不含实现）；`internal` 承载全部实现。

## Module

```
module vipex.cc/wkf
go 1.23
```

v1 包导入路径：`vipex.cc/wkf/app/vipex.cc/wkf/v1`

## 目录结构

```
go-wrkflow/
├── app/vipex.cc/wkf/
│   ├── v1/            模型 · 契约 · 记录仓储 · 视图 · 横切接口
│   ├── v2/ v3/        后续版本占位
│   └── openapiv3.yml
├── internal/
│   ├── parser/        模板解析与校验
│   ├── executor/      执行器注册表
│   ├── repository/    仓储内存占位实现
│   ├── eventbus/      全量订阅事件总线
│   ├── audit/         操作审计记录与查询
│   ├── logger/       结构化日志
│   ├── runtime/      实例运行时临时态
│   ├── engine/       核心调度器（装配上述依赖）
│   └── scheduler/     调度器占位（定时/延迟/周期触发，待落地）
├── cmd/
│   ├── cli/           命令行入口
│   ├── restapi/       HTTP 入口
│   └── wss/           WebSocket 订阅入口
├── config/ docs/ util/
├── entry.go
└── go.mod
```

## 分层约定

- **Record**：给仓储实现者（持久化/运行态出入参），可变。
- **View**：给 Engine 调用者（cli/restapi/wss/业务方），只读投影；`Record → View` 映射由 internal 完成。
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

长流程执行期间，引擎实时向事件总线推送进行中事件，WS 订阅方与 CLI 滚动输出据此观察当前走到哪一步：

| 时机 | 事件 | 携带信息 |
| --- | --- | --- |
| 节点（Stage/Step/Task）进入执行 | `EventNodeRunning` | 实例、节点 |
| 单个动作开始 | `EventActStarted` | 实例、节点、动作类别 Before/Main/After |
| 动作成功 | `EventActSucceeded` | 实例、节点、动作类别 |
| 动作失败 / 未注册执行器 | `EventActFailed` | 实例、节点、动作类别、错误 |
| 节点终态 | `EventNodeSucceeded / Failed / Skipped / Suspended / Timeout` | 实例、节点、错误 |

节点进入 Running 时同步回写仓储，REST 轮询详情也能读到 `Running` 节点；事件同时入审计，断线重连可补发。

### 超时层级

| 层级 | 判定方式 | 配置 | 超时时行为 |
| --- | --- | --- | --- |
| 动作 Action | goroutine + timer 强等待；`timeout <= 0` 直接死等 | `action[].timeout` | 动作置 Failed，发 `EventActTimeout` |
| 节点 Stage / Step / Task | 子树/动作链返回后比较耗时（事后判定）；`timeout == 0` 不限制 | `stage|step|task.ext.timeout` | 节点置 Failed、Err=`node timeout`，发 `EventNodeTimeout` |

### 持久化与断点续跑

- REST / WS 入口默认用**本地文件 JSON 仓储**（`-data` 目录，默认 `./data`）：实例、节点、动作、模板落盘，启动时加载回内存；后续可替换为 DB/Redis 后端，引擎编排不变。
- 启动时 `Recover()` 扫描非终态实例并从断点续跑：已 `Succeeded` 的子树跳过；`Suspended` 保持等待人工 `Resume`；中断在 `Running/Pending/Failed` 的节点保留已成功后代，重跑未完成部分。
- 模板按 **ID + Version + Description** 三键定位读回。
- 中断节点重跑**要求业务动作幂等**（下单/扣库存等不可重复生效）；`Cancel` 目前为占位方法，尚未实现取消传播与资源清理。

### 已知限制

- 节点超时为**事后判定**：子树/动作链返回后才比对耗时，不会中途强杀；Go 无法强杀 goroutine，超时后底层动作可能继续运行直至结束。
- 当前**无实例级总 deadline**：`InstanceRecord` 未携带整体超时字段，72h 兜底需后续在实例层补字段 + 边界检查 + Context.Done 取消传播。
- 续跑基于文件仓储；若换回内存仓储，重启后记录仍会丢失。`Cancel` 取消语义待落地。

## 测试与手工验证

### 自动化测试

```
go vet ./...
go build ./...
go test ./...
```

各入口单测覆盖：

- `cmd/restapi`：实例列表、详情、404、鉴权拒绝、CORS 预检头。
- `cmd/wss`：全量广播、实例/类型过滤、断线补发、鉴权拒绝、调试页。
- `internal/engine`：成功路径、依赖跳过、挂起恢复、终止、动作超时、节点超时、Stage 超时、Step 超时、Stage 挂起、Stage 恢复子树、跨节点输出、进度事件（NodeRunning / ActStarted / ActSucceeded 顺序）。
- `internal/parser` `executor` `repository` `audit` `eventbus`：解析校验、注册表、仓储过滤分页、审计过滤、慢订阅丢弃。

### CLI 手工验证

```
go run ./cmd/cli run examples/simple.yaml
go run ./cmd/cli run examples/order-process.yaml
go run ./cmd/cli run examples/long-running.yaml
```

CLI 会订阅事件总线，实时滚动打印节点 Running 与动作开始/成功/失败进度。

### restapi 手工验证

```
go run ./cmd/restapi -addr :8080
```

- 触发：`POST http://localhost:8080/api/v1/instances`，请求体为 Flow 模板 YAML，异步返回 `{"instanceId":"..."}`。
- 列表：`GET http://localhost:8080/api/v1/instances?page=1&size=10`
- 详情：`GET http://localhost:8080/api/v1/instances/{id}`
- 浏览器或 curl 直接访问即可；CORS 默认全放行。

### wss 手工验证

```
go run ./cmd/wss -addr :8081 -demo
```

- 浏览器打开 `http://localhost:8081/` 即进入内置 HTML 调试台，填写实例/节点/类型/补发起点后连接，事件实时列表展示。
- `-demo` 启动即异步跑一个长运行演示实例（sleep 3s/节点），调试台连上即可观察节点 Running 与动作流转；不加 `-demo` 只起推送服务，等待外部触发。
- 直连 WS：`ws://localhost:8081/ws/events?instance=<ID>&node=<ID>&type=<Type[,Type]>&since=<RFC3339>`。

## 待落地顺序

1. parser：yaml.v3 解析 + 层级/必填/依赖校验
2. executor：注册表与更名映射同步
3. repository：内存实现补全，再接具体后端
4. engine：实例创建、节点/动作编排、挂起/恢复/终止、事件双发、Record→View 投影
5. eventbus / audit / logger：慢订阅、过滤、日志后端细化
6. scheduler：计划模型 → 持久化/防重 → 调度器
