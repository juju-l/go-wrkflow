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
│   │   ├── persistence.go    记录结构与查询：InstanceRecord/NodeRecord/ActState/TemplateRecord/InstanceQuery
│   │   ├── executor.go       执行器骨架：FuncExecutor / WrapInterrupt 与入口中断检查
│   │   ├── biz_save.go       派发前业务落库回调 BizSaveFunc
│   │   ├── biz_store.go      业务数据 SQL 执行口 BizStore + SQLResult
│   │   ├── auth_store.go     认证数据 SQL 执行口 AuthStore
│   │   └── view.go          只读投影：Instance/Node/Template View + PageQuery/PageResult
├── internal/
│   ├── parser/        模板解析与校验
│   ├── executor/      执行器注册表
│   ├── repository/    仓储实现：内存 + 文件 JSON；业务/认证 FileStore 与原生 SQL SQLStore
│   ├── eventbus/      全量订阅事件总线
│   ├── audit/         操作审计适配层（事件转仓储，一条一个 JSON 文件）
│   ├── logger/        结构化日志
│   ├── runtime/       实例运行时临时态
│   ├── engine/        核心调度器（装配上述依赖）
│   └── scheduler/      调度器占位（定时/延迟/周期触发，待落地）
├── util/
│   ├── ext/           AsynCtx：实例/节点异步生命周期上下文（超时、取消、挂起、global 变量表）
│   └── id/           零依赖 UUID v4 生成（运行期实例标识）
├── config/            模板配置目录：启动扫描全部 .yml/.yaml 入库；内置 sleep 演示动作，其余动作需业务执行器注册
├── cmd/
│   ├── restapi/       业务服务端：引擎 + 总线 + 仓储，REST 资源面 + 控制面 + WS 推送 + CLI 协议端点
│   ├── cli/           CLI 客户端（cli/v1 专用协议）：命令行，轮询实例进度（代替 curl/浏览器）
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
| `internal/repository/README.md` | 仓储落地参考：PostgreSQL 建表 SQL、GORM 模型与实现、事件留存决策与快照评估、FileStore / SQLStore 约定 |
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
instID, _ := e.Run(tpl, nil, nil)          // 第二个参数为业务落库回调，nil 表示不落业务表
_ = e.WaitInstance(instID, 30*time.Second) // 阻塞等待，超时返回 error
```

适合单任务 40–50 分钟、整流程需要跑完的长流程场景：触发接口不被业务动作阻塞，进度经节点/动作事件与实例查询观察。

### 派发前业务落库（BizSaveFunc）

`Run` / `RunByTemplateID` 的第二个参数是业务落库回调，签名：

```go
type BizSaveFunc func(in map[string]any) (sql string, args []any, err error)
```

- `in` 固定两项：`in["vars"]`（调用方传入的规则参数**浅拷贝**）、`in["instanceId"]`（引擎刚生成的实例 ID）；不携带模板信息，需要时在闭包里捕获 `tpl.Metadata.ID`。
- 回调返回**一条** SQL 与绑定参数，引擎交给 `WithBizStore` 注入的 `v1.BizStore` 执行一次，`ctx` 独立派生、默认 10s（`WithBizSaveTimeout` 可调）。
- **时机是派发前**：SQL 在保存 `Running` 实例之前执行，失败直接返回错误且不创建实例，不会出现「实例在跑、业务行没写」的中间态；成功后才落实例、起后台 goroutine。
- 回调同步跑在 `Run` 的调用方 goroutine 上，必须快速返回；引擎不写 auth 表，认证数据由 `WithAuthStore` 注入后经 `e.AuthStore()` 取用。
- 失败不改流程状态、不发事件、不写审计，只通过返回值体现。

```go
authID := lookupAuthID(ctx, vars["name"]) // 登录后先查 auth.id
instID, err := e.Run(tpl, func(in map[string]any) (string, []any, error) {
    v := in["vars"].(map[string]any)
    now := time.Now().UTC()
    return `INSERT INTO biz (id, auth_id, instance_id, name, creTime, upTime, dlvTime)
            VALUES ($1, $2, $3, $4, $5, $6, $7)`,
        []any{id.New(), authID, in["instanceId"], v["name"], now, now, nil}, nil // dlvTime 未投递为 null
}, vars)
```

文件存储（`internal/repository.FileStore`）下，`bizs/<id>.json` 一次一行；切 PostgreSQL 时只需把 `WithBizStore` 换成 `internal/repository.SQLStore`，回调形状不变。

REST 侧规则直接写在 `cmd/restapi/handlers.go` 的 `createInstance` 里，每次创建写一条 `bizs/<uuid>.json`：

- `name`：暂用 `inst-<序号>`，进程内原子自增，启动按已落库实例数续号，失败不回退、允许跳号；
- `auth_id`：**按用户名真实查询** auth 存储——`SELECT id FROM auth WHERE name = $1`，语句在文件存储与 PostgreSQL 上通用；
- 不写 `template_id`（业务表只留与实例、用户相关的字段）；`creTime/upTime` 用当前 UTC 时间，`dlvTime` 为 `null`。

当前登录用户暂**硬编码为 `admin`**（`currentAuthName`）。真实业务改成解析 JWT 即可，后面的查询与落库逻辑不变：

```go
// 1) 从 Authorization: Bearer <jwt> 解析用户名（验签用你自己的 JWT 库）
func currentUser(r *http.Request) (string, error) {
    token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
    claims, err := verifyJWT(token, jwtKey) // 返回 map[string]any
    if err != nil {
        return "", err
    }
    name, _ := claims["name"].(string)
    if name == "" {
        return "", errors.New("token missing name claim")
    }
    return name, nil
}

// 2) createInstance 里把硬编码换成解析结果，其余不动
name, err := currentUser(r)
if err != nil { writeJSON(w, nil, err); return }
authID, err := resolveAuthID(r.Context(), e.AuthStore(), name)
```

auth 存储需先有该用户记录：文件存储由 `SeedAdminAuth()` 写入 `admin`，真实用户按同样结构（`auths/<id>.json`，字段 `id/name/creTime/upTime/dlvTime`）落盘或入库。查不到用户时创建实例会直接报 `auth user "xxx" not found`，不会写脏的 `auth_id`。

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

- REST / WS 入口默认用**本地文件仓储**（`-data` 目录，默认 `./data`）：实例、节点、动作、模板落盘 JSON，审计事件一条一个 JSON 文件（`events/<事件ID>.json` 平铺），启动时加载回内存；后续可替换为 DB/Redis 后端，引擎编排不变。
- 模板记录是 **`FlowTpl` 的扁平结构**：`id / apiVersion / kind / version / description / spec` + `creTime / upTime / dlvTime`，`spec` 即模板主体（Stage→Step→Task 完整定义），不保存模板原文。模板只在**导入**或**首次运行**时落库，已存在则跳过，运行不会改写模板记录。
- 时间字段统一为 `creTime / upTime / dlvTime`：`creTime` 由仓储在为零时补（`Event` 例外，由引擎在发布时写入）；`upTime / dlvTime` 由引擎维护。模板的 `dlvTime`、`Event` 的 `upTime / dlvTime` 无对应语义，恒为零值。
- 启动时 `Recover()` 扫描非终态实例并从断点续跑：已 `Succeeded` 的子树跳过；`Suspended` 保持等待人工 `Resume`；中断在 `Running/Pending/Failed` 的节点保留已成功后代，重跑未完成部分。
- 模板按 **ID + Version + Description** 三键定位读回，`ToFlowTpl()` 回填 `metadata` 后直接运行，不再经过 YAML 解析。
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

- `cmd/restapi`：三套协议并存——HTTP（REST）、WebSocket（`/ws/events`）、CLI（`/cli`，`Upgrade: cli/v1`）；CLI 协议帧编解码在 `cmd/restapi/proto.go`，握手与循环在 `cmd/restapi/cli.go`，业务逻辑与 REST 共用同一 mux；`cmd/cli` 按 cli/v1 直连，**不做 HTTP 回退**（代理剥离 Upgrade 时 CLI 不可用，需改用 `curl` 调 REST）
- `cmd/restapi`：REST 实例/模板列表/详情（实例视图**不含业务名**，名称走 `GET /api/v1/instances/{id}/name` 单独反查）/404、缺失 templateId、控制路由（resume/pause/terminate，含暂停作用域与恢复 409 状态码）、鉴权拒绝、CORS 预检；WS 全量广播、实例/类型过滤、断线补发、鉴权拒绝。
- `cmd/cli`：cli/v1 帧编解码黄金字节、升级握手与拒绝、控制动作与错误文案、终态轮询（httptest 起的 CLI 协议 mock 服务端）。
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
  - `GET /api/v1/templates`、`GET /api/v1/templates/{id}`：详情为扁平记录结构（含完整 `spec`），不再单独返回 `stages` 骨架
  - `GET /api/v1/instances?page=1&size=10`、`GET /api/v1/instances/{id}`
  - `GET /api/v1/instances/{id}/name`：用实例 ID 反查 `biz.name`，无记录返回 200 + 空串（实例视图不含 name）
  - `GET /api/v1/bizs?name=&limit=`：业务名模糊搜索（存储侧 `WHERE name ILIKE $1`），返回 `{list,total,limit}`；`limit` 缺省 50、上限 200，`creTime` 倒序（不复用实例分页语义）
  - 控制面：`POST /api/v1/instances/{id}/resume`、`/pause`（body `{"nodeId":"..."}`，省略即实例根，传 Stage/Step/Task 则作用于该节点及全部后代）、`/terminate`（body `{"reason":"..."}`）。
- WS 推送面：`GET /ws/events?instance=<ID>&node=<ID>&type=<Type[,Type]>&since=<RFC3339>`。
- CLI 协议面：`GET /cli` + `Upgrade: cli/v1`，升级后按帧一问一答，服务端复用 REST 同一套 mux（详见 `cmd/restapi/README.md`）。

### CLI 客户端（cli/v1 协议）

```
go run ./cmd/cli --server http://127.0.0.1:8080 templates ls
go run ./cmd/cli --server http://127.0.0.1:8080 instances ls
go run ./cmd/cli run --template <id> [--vars k=v,...] [--timeout 5m] [--no-wait]
go run ./cmd/cli pause <id>                    # 暂停整个实例（实例根作用域）
go run ./cmd/cli pause <id> --node <nodeId>    # 只暂停该节点及其全部后代
go run ./cmd/cli resume <id>                   # 放行整个实例
go run ./cmd/cli resume <id> --node <nodeId>   # 恢复该节点作用域
go run ./cmd/cli terminate <id> [--reason ...]
```

`pause` / `resume` 的节点作用域参数是 `--node <nodeId>`（长选项，值可为 Stage / Step / Task 的节点 ID）：

- **省略 `--node`**（或传空串）等价于实例根：暂停整个实例，实例状态置 `Suspended`；恢复则放行整棵树。
- **带 `--node`** 时作用域是"该节点 + 全部后代"，祖先与兄弟不受影响；暂停只落盘作用域根的 `isPause`，其余节点由视图派生。
- 对**继承暂停位**的节点执行 `resume`（比如恢复暂停 Stage 下的某个 Task）会向上找到最近的暂停根并整体放行；实例根处于暂停时，对任意子节点 `resume` 等价于恢复实例。
- 已进入终态的节点（`Succeeded / Failed / Skipped`）不接受 `pause`，节点还没被创建（没跑到过也没暂停过）时会返回 404。

CLI 不装配引擎，经 cli/v1 连接拉取实例详情（服务端复用 REST 同一套 handler）；默认 1s 间隔轮询、增量打印节点进度，到终态输出详情树。

cli 采用 CLI 专用协议（`Upgrade: cli/v1`）：先 HTTP 升级，再按「长度前缀 + 类型 + JSON」一问一答，服务端复用 REST 的同一套 mux/handler。它**不做 HTTP 回退**——代理剥离 Upgrade、或服务端版本不符时直接报错退出；此时可临时用 `curl` 调 REST。协议细节与风险见 `cmd/restapi/README.md`。

### WSS 页面客户端（WebSocket 交互）

```
go run ./cmd/wss -addr :8081
```

浏览器打开 `http://localhost:8081/`，页面作为 WS 客户端连接 restapi `:8080` 的 `/ws/events`，实时展示时间、主机、节点、动作与载荷；也可在页面填模板 ID，经 REST 在服务端创建实例。CLI / WSS 均为客户端，须先启动 restapi。

页面底部的进行中实例 tab 显示 **biz.name**（业务名，约定全局唯一），取不到时回退实例 ID，完整 ID 挂在 `title` 悬浮提示。名称由页面按 tab 实时调用 `GET /api/v1/instances/{id}/name` 反查（客户端侧缓存，仅本次会话），实例视图与引擎都不持有该字段，保持状态机对业务字段零依赖。

三栏按 **15.5% / 63% / 21.5%** 分配（间距固定 12px，写作 `calc(15.5% - 4px)` / `calc(63% - 16px)` / `calc(21.5% - 4px)`）。右栏为业务面板：按 `biz.name` 模糊搜索（`GET /api/v1/bizs`），结果在栏内独立滚动、超长名称按像素宽度中间省略（`title` 保留完整值）；点击条目**只在**中栏回显流程并进入预览冻结（连接与事件计数照常，仅暂停事件驱动的界面刷新），右栏页脚常驻「恢复」按钮，点击后解冻并清空列表回到未搜索态。

## 落地状态

### 已落地

- parser：yaml.v3 解析 + 层级/必填/依赖校验。
- executor：执行器注册表（注册/按名取/注销）。
- repository：内存实现 + 文件仓储（实例/节点/动作/模板落盘 JSON，审计事件一条一个 JSON 文件、`events/` 平铺，启动回填）；业务/认证数据提供 `FileStore`（`bizs/`、`auths/` 一行一 JSON，auth 含 admin 种子）与 `SQLStore`（原生 SQL）两种实现。
- engine：实例创建（UUID v4 标识）、节点/动作编排、挂起/恢复/终止、事件发布、Record→View 投影、断点续跑 `Recover`、配置目录模板导入、按模板 ID 拉起实例、模板列表/详情查询、派发前业务落库 `BizSaveFunc`。
- eventbus：非阻塞扇出、慢订阅丢弃计数；audit：适配层转发仓储，审计事件一条一个 JSON 文件，按实例/操作人/时间过滤查询。
- util/id：零依赖 UUID v4 生成；util/ext：实例/节点异步生命周期上下文。

### 待落地

1. scheduler：计划模型 → 持久化/防重 → cron/延迟/周期触发与 misfire 补偿（当前占位）。
2. 动作中断检查：已提供 `FuncExecutor` / `WrapInterrupt` 骨架与入口 ctx 检查；长任务需在动作内部循环/IO 间隙监听 `ctx.Done()`、底层请求透传 ctx。Go 不可强杀 goroutine，动作本体不监听时，取消/超时后仍会跑到自然结束。
3. `Cancel` 收尾资源清理：在跑动作 goroutine 不可强杀，待动作返回后释放；暂停（Suspended，可恢复）与取消（Failed，不可恢复）语义已分离。
4. 并发控制与背压：并发槽位/工作队列，限制在跑实例与下游并发。
5. 持久化后端：DB/Redis 替换文件仓储；审计事件当前一条一个 JSON 文件，随后端迁移入库。
6. executor 更名映射（`SetName`）与注册表一致性补全。

## 业务执行器接入参考（暂停 / 挂起生命周期）

接入自有动作时，先区分两种"休眠"，二者对执行器代码的要求不同：

| 场景 | 谁触发 | 动作本体是否执行 | 方法内是否处理挂起 | 恢复方式 |
| --- | --- | --- | --- | --- |
| 模板 `isSuspend` 默认休眠 | 模板标记，调度时引擎拦截 | 第一次不执行，等 `Resume` | **不需要**，休眠/恢复由调度层负责 | `Resume` 唤醒该节点并**续跑余下调度** |
| 运行中 Pause | API 对在跑作用域调用 Pause | 已经在跑，节点起点由引擎闸住 | **不需要**：Stage/Step/Task 起点引擎已插入 `WaitPause` 闸门；但动作内部是长循环时，建议在分段处自查以做到“秒级”停下 | `Resume` 唤醒闸门 / `WaitPause` 继续 |

暂停作用域语义（`Pause(instanceID, nodeID)` / `Resume(instanceID, nodeID)`）：

- `nodeID` 省略（空）表示实例根，等于暂停/恢复整个实例；传入 `stage` / `step` / `task` 的 ID 则只作用于**该节点及其全部后代**，祖先与兄弟不受影响。
- 暂停落盘只写作用域根的 `isPause`；视图里其余节点的 `isPause` 由 `ParentID` 链上溯派生（避免文件仓储 N 次落盘）。
- **已进入终态的节点不会被投影成暂停态**：`Succeeded / Failed / Skipped` 的节点即使处在暂停作用域内，视图 `isPause` 仍为 `false`，页面上继续保持原有的完成色与角标；暂停态只表达"还没做完、被闸住了"。因此暂停 Stage 时看到的是"Stage 标题 + 未完成的 Task 暂停"，此前已完成的 Task 不会被标成暂停。
- **恢复落在暂停根上而不是调用方节点上**：对继承来的暂停位（例如对暂停 Stage 下的 Task 点"恢复"）执行 `Resume`，引擎会向上找到最近的暂停根并整体放行；实例根处于暂停时，对任意子节点执行 `Resume` 等价于放行实例，不会返回"节点未暂停"。
- 被闸住的节点 `Status` 仍是 `Running`，暂停态单独由 `isPause` 表达；实例根暂停时实例状态置 `Suspended`。
- REST 状态码：`ErrNotFound` → 404；`ErrSuspended / ErrNodeNotRunning / ErrAlreadyResumed / ErrTerminated` 这类"时机不对"的状态冲突 → **409**；其余内部错误 → 500。
- 暂停期间进程重启：`Recover` 遇到 `isPause` 的实例保持 `Suspended` 不自动续跑，等 `Resume` 时才重建运行态并从断点续跑。
- 暂停计时：暂停期间不推进动作已等待时长，也不消耗 `timeout` 之外的业务进度（`cmd/restapi/sleep.go` 的 `sleepPausable` 是分段实现范例）。

模板休眠（`isSuspend`）的唤醒语义与暂停恢复不同，单独说明：

- `Resume` 对挂起节点做两件事：先重跑该节点的动作链，成功后**从该节点继续调度余下工作**，顺序为「同 Step 余下 Task → 同 Stage 余下 Step → 后续 Stage」，遇到下一个 `isSuspend` 挂起点或实例结束即停下。
- 续跑全程**跳过已 `Succeeded` 的节点**（含刚唤醒的节点本身），不重跑已完成任务；失败按正常链路向上传播（`child node failed`），实例进入 `Failed`。
- 唤醒是**同步**执行：`POST .../resume` 一直等到这一段跑完或再次挂起才返回，客户端不需要轮询"是否继续"。
- 超时按**本次续跑段**重新计时（与重启续跑共用同一条记录驱动循环，见 `resumeWake` / `continueStep` / `continueStage`）。
- 只接受**自身** `isSuspend` 的挂起点：Stage/Step 由子节点派生出来的 `Suspended` 是汇总态，对它唤醒会重跑整棵子树并覆盖已唤醒的 Task，因此直接返回 `409` 并提示改唤醒真正的挂起子节点。

判断口径：

- 只走模板 `isSuspend` 默认休眠：普通 code，不写挂起检查。
- 要支持运行中暂停 / 恢复：节点起点已由引擎闸住；动作内部循环建议按分段查 `ctx.Err()` + `ctx.WaitPause()`，让暂停与取消都能及时生效。
- 两者都要：直接加上即可，对 `isSuspend` 路径无副作用（动作一开始没跑，这段代码不会执行到）。
- 无论哪种场景，方法都保留 `ctx`、IO 透传 `ctx`，以响应超时与取消。
- 模板休眠的 `Resume` 会**重跑被唤醒节点自己的动作链**（动作内进度若没落库就从头开始），但余下调度是从断点续跑的，已成功的兄弟/后续节点不会被重跑。

### 示例：支持运行中暂停的 `tst` 动作

示例代码（本仓库未内置该文件，可另存为 `cmd/restapi/tst.go` 后编译；内置的只有 `sleep`）：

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

## 业务 SQL 存取接口（BizStore / AuthStore）

面向业务数据与认证数据的两个独立 SQL 执行口，存储层只负责“把调用方给的 SQL 跑到给定连接池上”，不做表名白名单、不做字段映射、不做事务编排。

| 接口 | 文件 | 用途 | 典型独立部署 |
| --- | --- | --- | --- |
| `v1.BizStore` | `app/vipex.cc/wkf/v1/biz_store.go` | 纯业务数据读写 | 业务库 + 业务账号 |
| `v1.AuthStore` | `app/vipex.cc/wkf/v1/auth_store.go` | 用户/凭证/会话等认证数据 | 认证库 + 认证账号（独立连接池） |

两个接口方法一致，实现共用 `internal/repository.SQLStore`（同一实现可同时满足两者，但建议各自持独立实例）：

```go
type SQLResult struct {
    Columns      []string
    Rows         []map[string]any
    RowsAffected int64
}

Run(ctx context.Context, query string, args ...any) (*SQLResult, error)
```

- 带结果集的语句（`SELECT/WITH/VALUES/TABLE/SHOW/EXPLAIN/CALL` 及含 `RETURNING` 的 DML）走 `QueryContext`，`RowsAffected` 取返回行数；
- 其余语句走 `ExecContext`，`RowsAffected` 取驱动受影响行数；
- 不做行数限制、不做隐式截断：分页由调用方在 SQL 里自带 `LIMIT/OFFSET` 与 `ORDER BY`（约定，接口不代劳）。

装配示例（驱动由服务端自行选择并注册）：

```go
db, _ := sql.Open("pgx", os.Getenv("BIZ_DSN"))
db.SetMaxOpenConns(20)
bizStore := repository.NewSQLStore(db)
authStore := repository.NewSQLStore(authDB) // 认证库独立连接池
// 传给业务执行器构造函数，动作内用 ctx 透传超时：
// res, err := bizStore.Run(ctx, "SELECT id, amount FROM biz_order WHERE id=$1", orderID)
```

### 使用约定（分页与计数）

接口不限行、不截断、不代劳分页，因此「查哪一段」和「一共多少」都由调用方的 SQL 表达：

```go
// 列表/分页：自己带 LIMIT OFFSET，顺序稳定靠 ORDER BY
res, err := bizStore.Run(ctx, "SELECT id, amount FROM biz_order WHERE status=$1 ORDER BY id LIMIT $2 OFFSET $3", "paying", 50, 0)

// 计数：单独跑 count(*)，别靠 len(Rows) 推断总量
cnt, err := bizStore.Run(ctx, "SELECT count(*) AS n FROM biz_order WHERE status=$1", "paying")
```

两点提醒：

- 不带 `ORDER BY` 的 `LIMIT/OFFSET` 在 PostgreSQL 下顺序不保证，翻页可能重复或漏行；
- `RowsAffected` 在查询语句上等于本次返回行数（即本页条数），总条数必须来自 `count(*)`。

### 风险与边界（使用前必读）

| 风险 | 说明 | 缓解 |
| --- | --- | --- |
| SQL 注入 | 接口不校验语句；若把外部请求参数拼进 SQL，注入直接落到数据库 | 值一律走 `$1` 占位；禁止 `Sprintf`/字符串拼接；SQL 只允许来自服务端代码，永不接受前端传入的 SQL |
| 越权访问 | 无表名白名单，动作可读写库内任意可见表（含引擎表） | 业务表放独立 schema `biz`，业务账号只授权该 schema；引擎表留在 `public`，业务账号无权限 |
| 事务缺失 | 单次调用即单语句原子；`BEGIN…COMMIT` 字符串在连接池下不可靠 | 多语句事务封装为数据库函数，一次 `SELECT biz.xxx($1,$2)` 调用；确需 Go 侧事务再扩展 `Tx(fn)` |
| DDL 与误操作 | `Run` 可执行 `DROP/TRUNCATE/GRANT` | 只读场景用只读账号；生产建议在调用侧做语句前缀白名单（`SELECT/INSERT/UPDATE/DELETE/WITH`），DDL 走独立迁移流程 |
| 结果集过大 | 接口不做截断，一次误查大表会把整表读进内存并拖垮服务 | **调用方必须自带 `LIMIT/OFFSET`**（列表页 20~500 行为宜）；`ctx` 透传超时；对慢查询单独打点 |

> 说明：wss 右栏的 biz 搜索是**唯一**在 handler 里做内存排序/截断的用例（`limit` 50/200），因为 `FileStore` 不解析 `ORDER BY/LIMIT`；切到 PostgreSQL 后可把 `ORDER BY creTime DESC LIMIT $2` 一并下推，接口形状不变。
| 类型不确定 | PG 的 `numeric` 可能以 `[]byte`/字符串返回，`timestamptz` 为 `time.Time` | 实现已把 `[]byte` 转 `string`；其余按驱动原样透出，业务侧做显式断言/转换 |
| 重试幂等 | 引擎重跑节点会再次执行 SQL，裸 `INSERT` 产生重复行 | 写语句带唯一键 + `ON CONFLICT DO UPDATE`，或用业务幂等键去重 |
| 方言绑定 | 原生 SQL 与具体数据库绑定，无法切换到文件/内存后端 | 该接口只面向真实 SQL 库；单测用 stub 驱动或独立测试库，不参与内存后端契约测试 |
| 审计 | 业务数据写入无引擎事件覆盖 | 需要追溯时在调用侧记录 SQL 模板 + 参数（脱敏）+ 实例/节点 ID |
