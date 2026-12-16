# 工作流引擎方案评估报告

> 评估对象：`go-wrkflow` 当前代码（module `go-wrkflow`，go 1.23）
> 评估范围：架构分层、设计文档完备度、异步模型、持久化与恢复、状态机生命周期、横切能力、测试质量、缺口与优化空间。
> 结论性质：基于源码走读与现有测试结果，非生产压测结论。

## 0. 结论速览

| 维度 | 现状 | 评级 |
| --- | --- | --- |
| 分层与契约 | v1 抽象（模型/契约/记录/视图/横切接口）与 internal 实现分离，仓储/总线/审计/日志/执行器均可替换 | 良好 |
| 编排闭环 | Stage→Step→Task 层级、Before/Main/After 动作链、依赖拓扑、挂起/恢复/终止、超时、断点续跑已打通 | 良好 |
| 异步模型 | 每实例一个后台 goroutine，立即返回 ID；有等待通道与并发登记，但无并发上限、无优雅收尾、存在指针级竞态 | 可用但需加固 |
| 持久化 | 文件仓储落盘实例/节点/动作/模板与审计事件，重启 `Recover()` 续跑；运行态仍在内存 | 原型可用 |
| 生产化程度 | 缺实例级总超时、取消传播、并发控制、持久化后端、完善 API 与运维文档；内部首版可跑，距生产可用有明确差距 | 中等 |

**总体判断**：当前是一套**分层清晰、编排闭环完整的内部首版/原型**，核心编排与可观测性链路已经跑通；下一步重点不是再加编排特性，而是补**并发与生命周期加固、持久化后端、取消/超时闭环、API 与文档同步**。

## 1. 范围与依据

### 1.1 代码结构

```
app/vipex.cc/wkf/v1/   单包文件级拆分（不含实现）
  contract.go      行为契约：Engine/Executor/Registry/Subscription/Repository
  cross.go         横切抽象：EventBus/Event/AuditLogger/Logger/事件常量/错误变量
  model.go         领域模型：FlowTpl/Stage/Step/Task/Ext/Retry/Meta/Act/Output + 标识符 + 状态枚举
  persistence.go   记录结构与查询：InstanceRecord/NodeRecord/ActState/TemplateRecord/InstanceQuery
  executor.go      执行器骨架：FuncExecutor / WrapInterrupt 入口中断检查
  biz_save.go      派发前业务落库回调 BizSaveFunc
  biz_store.go     业务数据 SQL 执行口 BizStore + SQLResult
  auth_store.go    认证数据 SQL 执行口 AuthStore
  view.go          只读投影：Instance/Node/Template View + PageQuery/PageResult
internal/
  parser/      模板解析与校验
  executor/    执行器注册表
  repository/  内存仓储 + 文件 JSON 仓储
  eventbus/    全量订阅事件总线（慢订阅丢弃）
  audit/       操作审计适配层（事件转仓储，一条一个 JSON 文件）
  logger/      结构化日志
  runtime/     实例运行时态（内存登记表）
  engine/      核心调度器
  scheduler/   定时触发占位（未实现）
cmd/restapi|cli|wss/  服务端(restapi，内置 sleep 演示执行器)与客户端(cli/wss)入口；业务侧经 WithRegistry 注入自有 Executor
```

### 1.2 测试现状

- `go vet ./...`、`go build ./...`、`go test ./...` 当前通过；WS 服务端原偶发 flaky（测试发布早于总线订阅登记的时序窗口）已通过测试内同步订阅就绪修复，`-race` 批量复跑稳定。
- 覆盖：成功路径、依赖跳过、挂起/恢复、终止、动作/节点/Stage/Step 超时、跨节点输出、进度事件顺序、仓储过滤分页、审计过滤、总线丢弃、文件仓储重载、中断实例续跑、Cancel 取消。

## 2. 架构分层评审

### 2.1 优点

- **依赖倒置落地**：`Repository` / `EventBus` / `AuditLogger` / `Logger` / `Registry` 均在 v1 定义契约，internal 提供实现；入口通过 Option 注入，替换后端不影响编排。
- **Record / View 分离**：记录结构给仓储实现者，只读投影给调用方，`Record → View` 映射由 internal 完成，避免内部可变状态外泄。
- **职责内聚**：parser（解析校验）、executor（注册表）、repository（持久化）、eventbus（扇出）、audit（留痕）、runtime（运行时态）、engine（装配编排）分包边界清楚。
- **可替换性**：文件仓储可后续换 DB/Redis；执行器经注册表注入，业务侧可替换为自有实现。

#### 2.1.1 三层切片元素选型约定

模板模型、Record、View 三层的切片元素采用不同选型，选型依据是数据可变性与共享方式，避免一刀切：

| 层 | 代表结构 | 切片元素 | 选型理由 |
| --- | --- | --- | --- |
| 模板模型（输入反序列化） | `FlowTpl / Stage / Step / Task / Act` | 值（`[]Stage`、`[]Act`、`[]string`…） | 模板由服务端配置目录加载，运行期不可变；值类型拷贝语义简单，避免共享指针带来的误修改困惑 |
| Record（运行态可变共享） | `InstanceRecord / NodeRecord / ActState` | 指针（`[]*NodeRecord`、`[]*ActState`） | 承载原地更新与仓储句柄；若值化会产生副本，导致后台编排、查询与仓储视图之间状态不一致 |
| View（只读投影） | `InstanceDetailView / NodeView / InstanceView` | 值（`[]NodeView`、`[]ActState`、`[]InstanceView`） | 只读快照，元素为值；详情/分页本体仍保留指针（`*InstanceDetailView`、`*TemplateDetailView`、`*PageResult`），避免整表大对象拷贝 |

`ActState` 是叶子记录：`NodeRecord` 用指针持有，`NodeView` 直接复制其值，不再单独定义 ActView；因此它同时出现在 Record 与 View 两行。

说明：Record 层现存的指针共享并发隐患（见 [4.1](#41-当前实现模型)）与切片元素选型是两件事，指针切片本身不引入新的竞态；反之把 Record 改为值切片会加剧副本不一致。后续若加固 Record 并发，应走"仓储保存时拷贝记录 + 实例记录加锁"路径，而非值化切片。

### 2.2 问题

- **v1 引擎接口与实现部分不同步**：`v1.Engine` 接口已声明 `ParseTemplate / Run / ImportTemplateDir / RunByTemplateID / Resume / Pause / Terminate / GetInstance / ListInstances / ListTemplates / GetTemplate`；但实现上的 `Recover`、`Cancel`、`WaitInstance` 仍未进接口，调用方依赖具体 `*engine.Engine` 才能用恢复/取消/等待能力。
- **运行态与持久态边界偏薄**：`runtime.Store` 纯内存，重启后丢失；同进程 `Resume` 依赖内存运行态，重启后只能走 `Recover` 续跑，两条恢复路径的边界未在接口/文档上讲清。
- **空脚手架残留**：`internal/scheduler` 为占位（仅职责草案，无实现）。`app/.../v2 v3` 空版本目录已删除，后续需要新版本时再新建。`config/` 存放模板配置（启动扫描入库），`util/` 含 `ext`（AsynCtx）与 `id`（UUID v4）。`openapiv3.yml`、`CHANGE-LOG`、`CI-JENKINS` 实际不存在（早期记录已更正）。

## 3. 设计文档完备度评审

### 3.1 现有文档

| 文档 | 覆盖内容 | 评价 |
| --- | --- | --- |
| `docs/engine-design.md` | 分层结构、节点/实例状态机、Task 控制流、动作链顺序、内部组件、事件与记录写入位置、挂起/恢复/终止语义、定稿决策点、横切与入口现状 | 编排层覆盖较完整 |
| `docs/scheduler-design.md` | 调度器职责边界、计划模型、计划管理 API、调度执行、misfire 补偿、状态可观测、持久化恢复、落地顺序、待对齐决策（草案） | 草案充分，尚未实现 |
| `README.md` | 目录、分层约定、状态枚举、异步模型、进度事件、超时、持久化续跑、限制、手工验证、待落地顺序 | 可读，但存在滞后 |

### 3.2 文档缺口

1. **缺系统总览 / 数据模型 / API 契约文档**：`openapiv3.yml` 为空；实例/节点/动作记录字段、状态流转、事件契约、REST/WS 端点未在一处集中描述。
2. **异步模型专节（已补）**：goroutine 生命周期、`WaitInstance` 等待语义、并发登记、运行态内存边界、重启行为已系统整理至 `docs/async-lifecycle.md`。
3. **持久化与恢复专节（已补）**：文件目录布局、三键定位、`Recover` 跳过/重跑规则、幂等前提与仓储格式、恢复流程图已整理至 `docs/recovery-persistence.md`。
4. **部署/运维文档缺失**：数据目录备份与损坏处理、证书接入、并发规模、日志后端接入、监控指标（事件丢弃数、在跑实例数、耗时）均未成文。

### 3.3 文档滞后点（已同步代码）

> 以下滞后点已在 README / engine-design 中修正，记录当前口径备查。

- 目录结构：`entry.go`、`openapiv3.yml`、`CHANGE-LOG`、`CI-JENKINS` 均不存在；`config/`、`util/` 为真实目录；空版本目录 `app/.../v2 v3` 已删除；repository 标注为内存 + 文件 JSON；待落地清单已按实际进度重写为"已落地 / 待落地"。
- 超时配置：`Act` 无独立 timeout 字段，动作链复用所属节点 `ext.Timeout`；动作超时失败走 `EventActFailed`，`EventActTimeout` 预留未发布。
- restapi 服务端：提供 `POST /api/v1/instances` 创建实例（异步返回 instanceId）及 resume/pause/terminate 控制路由；REST 与 WS 同进程共享同一引擎与总线。cli 走 cli/v1 专用协议（服务端复用同一 mux），wss 走 WS + REST，均为客户端、不装配引擎。
- 实例事件：启动不发 `InstanceStarted`，仅挂起/恢复/终止/终结汇总时发布；`InstanceStarted / InstanceTimeout / ActTimeout` 常量已定义但发布路径未触发，接入方不应依赖。

## 4. 异步处理评审

### 4.1 当前实现模型

- `Run(tpl, save, vars)`：生成实例 ID（UUID v4）→ `save` 非空时先执行一次业务落库（失败即返回，不建实例）→ 落库 `Running` 实例 → `runtime.Put` 登记运行态（含 `done` 通道）→ **立即返回实例 ID**；编排跑在后台 goroutine。
- 后台 goroutine：逐 Stage 调度，每个 Stage 完成后回写实例；全部结束后汇总终态、落库、发布实例终态事件、`close(done)`。
- `WaitInstance(id, timeout)`：阻塞等待 `done` 通道关闭，超时返回 error，供 CLI/测试/同步调用方使用。
- 并发登记：`runtime.Store` 读写锁；事件序号 `eventSeq` 加锁；仓储 map 加锁；事件总线读锁扇出。

### 4.2 正确性核对

| 检查项 | 结论 |
| --- | --- |
| 后台执行不阻塞触发接口 | 成立，Run 立即返回 ID |
| 等待可取消/超时 | 成立，`WaitInstance` 带 timer 超时 |
| 多实例并发登记 | 成立，Store 加锁 |
| 实例记录并发读写 | **存在隐患**：`SaveInstance` 存的是指针，后台编排 goroutine 与仓储 map 持有同一指针；`LoadInstance` 虽返回拷贝，但指针指向字段的读写未加锁。当前测试多为同步等待后断言，`go test -race` 未报 race；并发查询路径尚未覆盖，需补并发用例复核 |
| 运行态重启保留 | 不成立，`runtime.Store` 纯内存 |
| 优雅收尾 | 不成立，进程退出时在跑实例不被主动收尾，依赖重启 `Recover` 兜底 |

### 4.3 风险点

1. **无并发上限/队列**：每实例一个 goroutine，长流程堆积时 goroutine 数、内存、下游压力均无约束；缺并发槽位/排队/背压。
2. **指针级共享隐患**：后台 goroutine 直接改 map 内实例指针的状态/节点/动作，查询路径读同一指针快照；当前测试未覆盖并发查询，`-race` 暂未触发，建议仓储保存时拷贝实例记录，或在实例记录上加独立锁，并补并发竞态用例。
3. **进程退出无收尾**：无信号处理（SIGTERM/SIGINT）停止接收新实例、等待在跑实例或标记待恢复；直接退出后中断态靠文件仓储 + `Recover` 恢复。
4. **后台 goroutine 不可强杀**：Go 无法中途终止 goroutine；超时/取消只能等动作返回，底层动作可能继续跑到结束。
5. **终态取值定为 Failed + 原因**：根 `AsynCtx` 默认 72h 超时自动取消（可 `WithInstanceTimeout` 覆盖）；`Cancel` 已接通运行态 `Async.Cancel()`，主动取消写传入 reason，超时回填 deadline 原因，不新增 Cancelled 状态。Stage/Step/Task 已派生子 `AsynCtx` 承载各自超时，`nodeTimedOut` 仅留作事后兜底。
6. **总线不持久化**：总线慢订阅直接丢弃；审计事件已落仓储（一条一个 JSON 文件），重启后 WS 历史可补发，但未被订阅到的实时推送不可追回。

### 4.4 异步演进建议

- 引入实例级上下文（`context.WithCancel`），编排循环与动作执行均可订阅取消信号；为后续 Cancel/超时传播打基础。
- 增加并发控制器（信号量/工作队列）限制在跑实例数与下游并发。
- 仓储保存实例记录时做拷贝，切断后台 goroutine 与查询路径的指针共享；必要时实例记录内嵌互斥锁。
- 补进程信号钩子：退出前停止接收、等待在跑实例收尾或落待恢复态。

## 5. 持久化与断点续跑评审

### 5.1 已落地

- 文件 JSON 仓储：实例 `<id>.json`，模板按三键（ID + Version + Description）命名；写操作先内存 upsert 再落盘，启动扫描目录回填。
- `Recover()`：扫描非终态实例 → 三键读模板记录并 `ToFlowTpl()` 重组出模板 → 重建运行态登记 → 后台 `recoverInstance` 续跑。
- 续跑规则：已 `Succeeded` 子树跳过；`Suspended` 保持等待人工 `Resume`；中断在 `Running/Pending/Failed` 的节点保留已成功后代，重跑未完成部分；节点记录按 ID 去重，不重复追加。
- 模板启动时由 `ImportTemplateDir` 扫描配置目录入库，存 `FlowTpl` 的扁平记录（`spec` 为模板主体）；`Run` 仅在记录不存在时补写一次，已存在跳过，恢复直接用记录重组模板。

### 5.2 缺口与前提

- **幂等前提**：中断节点重跑要求业务动作幂等；下单/扣库存等不可重复生效的动作，当前不具备"失败待人工"策略。
- **文件后端局限**：单实例单文件并发写、无文件锁、无快照/压缩；目录规模增大后查询/备份成本上升，适合原型与小流量，生产应换 DB/Redis。
- **审计历史已落库**：审计事件纳入仓储（一条一个 JSON 文件）并启动回填；总线实时推送仍在内存，慢订阅丢弃不可追回。
- **三键定位的版本语义**：同 ID 多版本/多描述共存，恢复时严格按三键匹配；模板被覆盖或删除会导致对应中断实例无法恢复（当前 `Recover` 记 Warn 跳过）。

## 6. 状态机与生命周期评审

### 6.1 实例/节点状态

- 实例：Running / Suspended / Completed / Failed / Terminated（无 Pending）。
- 节点：Pending / WaitingDepends / Running / Succeeded / Failed / Skipped / Suspended。
- 动作：Pending / Running / Succeeded / Failed / Skipped。

### 6.2 生命周期操作现状

| 操作 | 现状 | 说明 |
| --- | --- | --- |
| `Run` | 已实现 | 异步拉起实例 |
| `Pause` | 已实现 | 子树作用域暂停：`isPause` 只写作用域根，节点 ctx 置 Paused；节点级不改实例状态，实例根暂停置 Suspended；发 `InstanceSuspended` / `NodePaused` + 审计 `OpPause` |
| `Resume` | 已实现 | 恢复落在暂停根：实例根暂停时对任意子节点恢复等价于放行整树，继承暂停位则向上找最近暂停根整体放行（无运行态则重建续跑）；模板休眠路径仅认 Suspended 节点，先置 `IsResume` 再执行、失败回滚；重复唤醒有 `ErrAlreadyResumed` 防护 |
| `Terminate` | 已实现 | 实例置 Terminated、清 `isPause`、`Async.Cancel()` 中断编排；在跑动作 goroutine 不可强杀 |
| `Cancel` | 已实现 | 置 Failed + Reason，调 `Async.Cancel()` 中断编排；终态幂等；不中止在跑动作 goroutine |
| `Recover` | 已实现 | 重启后续跑非终态实例；`isPause` 实例保持 Suspended 跳过，等人工 Resume |

### 6.3 缺口

- **Cancel 收尾待完善**：终态取值已定为 Failed + 原因（主动取消写传入 reason，超时回填 deadline 原因），不引入独立 Cancelled 状态；暂停（Suspended，可恢复）与取消（Failed，不可恢复）语义已分离。在跑动作 goroutine 不可强杀，需等其返回，资源清理链路待补。
- **暂停已接线（原缺口关闭）**：`Pause`/`Resume` 现在同时改控制态并闸住子树；闸门位于 Stage/Step/Task 起点，动作内部长循环仍需分段自查（`ctx.Err()` + `ctx.WaitPause()`）才能秒级停下。已暂停实例重启后由 `Resume` 重建运行态从断点续跑。
- **失败重试/补偿**：仅有动作级 `Retry`；实例级失败重试、补偿动作、失败分支编排未实现。
- **跨节点状态可见性**：成功节点把 Main 输出写入实例根 `AsynCtx.global`（key=节点 ID），后置动作经 `GetGlobal` 读取；实例 Vars 与 global 变量作用域/覆盖规则尚未成文。旧 `v1.Context` 接口及其三套实现已移除。

## 7. 横切能力评审

### 7.1 事件总线

- 非阻塞扇出，发布者永不阻塞；channel 满时丢弃并计数（`Dropped()`）。
- 缺口：总线实时流无持久化、无订阅位点、无背压；慢订阅事件丢失不可追回（审计历史另落 JSON 文件，不影响总线实时流）。

### 7.2 审计

- 适配层转发仓储，支持实例/操作人/起止时间过滤；审计事件一条一个 JSON 文件，启动回填内存。
- 缺口：总线实时推送仍在内存；文件后端无并发写保护（见仓储局限）。

### 7.3 日志

- 标准库 `log` + 级别 + 结构化字段，后端可替换。
- 缺口：未接结构化日志后端（zap 等），无请求/实例 trace 字段贯穿。

### 7.4 执行器注册表

- 注册/更名/按名取执行器；未注册动作如实记 Failed。
- 缺口：更名映射（`SetName`）与注册表一致性待补；执行器无超时/并发/资源约束的统一包装。

### 7.5 仓储契约

- 模板/实例/节点/上下文读写接口齐全；内存 + 文件两种实现。
- 缺口：无批量/事务/乐观锁；文件实现无并发写保护。

## 8. 测试与质量评审

### 8.1 已覆盖

成功编排、依赖跳过、挂起恢复、终止、三级超时、跨节点输出、进度事件顺序、仓储过滤分页、审计过滤、总线丢弃、文件仓储重载、中断实例续跑、Cancel 取消。

### 8.2 待加强

- **竞态检测**：补 `go test -race` 常态化，复核实例指针共享竞态。
- **wss 测试偶发 flaky（已修复）**：根因是测试主 goroutine 在服务端 `Subscribe` 登记前就 `Publish`，事件无订阅者被总线丢弃；已在测试内等待订阅就绪（总线补 `Subscribers()` 计数），`-race` 批量复跑稳定。慢订阅丢弃本身仍是既定策略，积压超出缓冲的事件仍会被丢弃计数。
- **并发与超时边界**：补多实例并发、动作长时间阻塞、节点超时后底层动作继续运行的行为断言。
- **恢复场景矩阵**：补 Suspended 重启保持、模板缺失/版本不匹配、节点部分成功后重跑、重复恢复幂等性用例。
- **入口契约测试**：REST 状态码、WS 过滤/补发/心跳的回归用例固化。
- **错误注入**：仓储写入失败、执行器 panic、上下文取消等异常路径。

## 9. 缺口与待办（按优先级）

### P0 — 影响正确性与生产可用，优先处理

| 编号 | 事项 | 说明 |
| --- | --- | --- |
| P0-1 | 实例记录并发竞态加固 | 仓储保存拷贝实例记录，或记录加锁；补并发查询用例并跑 `go test -race` 复核 |
| P0-2 | 实例级上下文与取消传播 | **已落地**：根 `AsynCtx` 贯穿编排链路，`Cancel` 接通 `Async.Cancel()`，终态 Failed + Reason |
| P0-3 | 补实例级总超时/deadline | **已落地**：根 AsynCtx 默认 72h 兜底（可覆盖）；Stage/Step/Task 派生子 AsynCtx 承载节点超时，`nodeTimedOut` 留作事后兜底 |
| P0-4 | 同步 v1 引擎契约 | **部分落地**：模板导入/按 ID 运行/模板列表与详情已进 `v1.Engine`；`Recover / Cancel / WaitInstance` 仍待纳入接口或明确分层归属 |
| P0-5 | 文档与代码同步 | 目录结构、超时配置、事件口径、restapi REST POST 与 C/S 分层等滞后点已同步；异步生命周期见 `async-lifecycle.md`，持久化恢复见 `recovery-persistence.md`；部署运维、监控指标、API/事件 schema 集中成文仍待补 |

### P1 — 生产化必需

| 编号 | 事项 | 说明 |
| --- | --- | --- |
| P1-1 | 并发控制与背压 | 并发槽位/工作队列，限制在跑实例与下游并发 |
| P1-2 | 持久化后端 | 评估 DB/Redis 替换文件仓储；审计事件当前一条一个 JSON 文件，DB 后端落地时一并迁移 |
| P1-3 | 优雅收尾 | 信号钩子：停止接收新实例、等待在跑实例收尾或落待恢复态 |
| P1-4 | 生命周期 API 完善 | REST 暴露 Pause/Resume/Terminate/Cancel；明确暂停与取消的状态区分 |
| P1-5 | 失败重试与补偿 | 实例级重试、补偿动作、失败分支编排策略 |
| P1-6 | Resume 重启链路补全 | 挂起实例重启后可被唤醒，补齐恢复路径的挂起/唤醒语义 |

### P2 — 演进与增强

| 编号 | 事项 | 说明 |
| --- | --- | --- |
| P2-1 | 同级 Stage/Step 并行调度 | 当前顺序执行；依赖并发模型待设计（见 engine-design 预留项） |
| P2-2 | scheduler 定时触发 | 计划模型 → 持久化/防重 → 调度器；草案见 scheduler-design.md |
| P2-3 | 可观测性 | 指标：在跑实例数、事件丢弃数、节点/动作耗时、超时/失败率；日志接入结构化后端 |
| P2-4 | 模板版本与灰度 | 版本管理、变更校验、灰度发布与回滚策略 |
| P2-5 | 执行器治理 | 统一超时/并发/资源约束包装，执行器健康检查与更名映射 |
| P2-6 | OpenAPI 契约 | 补全 `openapiv3.yml`，对齐 REST/WS 端点与事件 schema |

## 10. 优化空间与演进路线

### 10.1 近期（首版加固）

1. 竞态与超时加固（P0-1/2/3），契约与文档同步（P0-4/5）。
2. 补并发用例与 `-race` 回归，固化入口契约测试。
3. 梳理并清理空脚手架/占位文件，明确预留包用途。

### 10.2 中期（生产化）

1. 持久化后端落地（DB/Redis）；审计历史已落文件（一条一个 JSON），随后端迁移入库。
2. 并发控制、优雅收尾、生命周期 API 闭环；Cancel 与暂停语义分离。
3. 实例级失败重试/补偿策略，恢复场景矩阵固化。

### 10.3 远期（能力扩展）

1. 并行编排模型与依赖并发；定时/周期/延迟触发（scheduler）。
2. 模板版本治理、灰度回滚；执行器治理与可观测指标体系。
3. 多实例部署下的实例归属与防重（分布式运行态/租约）。

## 11. 风险登记册

| 风险 | 等级 | 影响 | 缓解建议 |
| --- | --- | --- | --- |
| 实例记录指针共享隐患 | 高 | 并发查询与编排并发读写同一指针，极端情况下状态/节点读数错乱 | 仓储拷贝记录 + 加锁；补并发用例与 `-race` 回归 |
| 动作非幂等被重跑 | 高 | 续跑/重试导致重复下单、重复扣库存 | 动作幂等改造；补"失败待人工"策略；关键动作做去重键 |
| 子上下文超时后动作不可强杀 | 中 | 节点 child 超时/取消后，底层动作 goroutine 仍跑到结束 | 已提供 `FuncExecutor`/`WrapInterrupt` 骨架与入口 ctx 检查；动作内部循环/IO 监听 `ctx.Done()`；`nodeTimedOut` 事后兜底（Stage/Step/Task 子 AsynCtx 已派生） |
| 后台 goroutine 不可强杀 | 中 | 超时/取消后底层动作继续运行 | 骨架入口检查已落地；动作本体仍需在间隙监听 `ctx.Done()` 并透传底层 ctx，否则只能等其自然结束 |
| 总线事件未持久化 | 中 | 慢订阅丢弃的实时推送不可追回；审计历史已落文件可重启补发 | 总线按需替换持久化实现 |
| 文件仓储并发写 | 中 | 多实例并发落盘存在覆盖/损坏风险 | 换 DB 后端或加文件锁 + 写临时文件再替换 |
| 文档滞后误导接入 | 中 | 接入方按过期约定使用 | P0-5 同步文档并在发布前核对 |
| 空脚手架残留 | 低 | 包结构混乱，误判能力已落地 | 明确预留或清理，目录注释标注 |

## 附录：当前已落地能力清单

- 模板解析与必填/层级/依赖校验（parser）。
- 三级层级 Stage→Step→Task，Before/Main/After 动作链，Depends 拓扑跳过。
- 动作级重试；超时配置挂在节点 `ext.Timeout`，派生子 AsynCtx 承载，同一节点动作链共用，超时经 `child.Done()` 打断等待（Stage/Step/Task 同口径，`Act` 无独立 timeout）。
- 节点/动作实时进度事件（NodeRunning、ActStarted/ActSucceeded/ActFailed、节点终态）。
- 实例挂起 Pause / 恢复 Resume / 终止 Terminate。
- 文件 JSON 持久化 + 启动 `Recover()` 断点续跑；模板三键定位。
- 内存/文件两种仓储；事件总线扇出与慢订阅丢弃计数；审计事件一条一个 JSON 文件落仓储，按实例/操作人/时间过滤查询。
- CLI 滚动进度、REST 实例创建/列表/详情、WS 实时推送 + 过滤 + 断线补发 + 调试页。
- 占位：scheduler（未实现触发）；Cancel 已接通，仅余在跑动作 goroutine 收尾资源清理待补。
