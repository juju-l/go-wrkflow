# Engine 状态机编排设计

> 本文档对齐 internal/engine 的内部结构、层级编排、状态迁移与控制流。实现落地以本文为准。

## 1. 分层编排结构

Engine 装配仓储、注册表、事件总线、审计、日志与运行时态，向下按 Stage → Step → Task → Action 链逐层调度。

```mermaid
flowchart TD
    E[Engine] --> SR[Stage 调度器 stageRunner]
    SR --> STR[Step 调度器 stepRunner]
    STR --> TR[Task 调度器 taskRunner]
    TR --> AR[Action 链执行器 actRunner]
    AR --> B[BeforeAct 序列]
    AR --> M[Main Action]
    AR --> A[AfterAct 序列]
    AR --> EX[Executor.Execute]
```

- 同级 Stage / Step：当前**顺序执行**；并行能力预留，后续可扩展。
- Task：按 `Depends` 做拓扑调度，前置未满足则等待/跳过。
- Action 链：BeforeAct → Main(Action) → AfterAct。

## 2. 节点状态机

节点状态：`Pending / WaitingDepends / Running / Succeeded / Failed / Skipped / Suspended`

```mermaid
stateDiagram-v2
    [*] --> Pending
    Pending --> WaitingDepends: 存在未完成依赖
    Pending --> Running: 无依赖
    WaitingDepends --> Running: 依赖全部 Succeeded
    WaitingDepends --> Skipped: 前置 Failed / Skipped
    Running --> Succeeded: 执行成功
    Running --> Failed: 重试耗尽
    Running --> Suspended: IsSuspend（模板休眠）/ 实例根 Pause（isPause）
    Suspended --> Running: Resume 唤醒
    Succeeded --> [*]
    Failed --> [*]
    Skipped --> [*]
```

## 3. 实例状态机

实例状态：`Running / Suspended / Completed / Failed / Terminated`（无 Pending）

```mermaid
stateDiagram-v2
    [*] --> Running: Run
    Running --> Suspended: 实例根 Pause / 全部节点休眠
    Suspended --> Running: Resume
    Running --> Completed: 全部节点 Succeeded
    Running --> Failed: 节点 Failed 且不可恢复
    Running --> Terminated: Terminate
    Suspended --> Terminated: Terminate
    Completed --> [*]
    Failed --> [*]
    Terminated --> [*]
```

## 4. Task 调度控制流

```mermaid
flowchart TD
    A[进入 Task] --> B{是否有 Depends}
    B -- 否 --> R[Running]
    B -- 是 --> C{前置全部 Succeeded?}
    C -- 是 --> R
    C -- 否 / 前置 Failed --> S[Skipped]
    R --> D{IsSuspend?}
    D -- 是 --> H[Suspended 等待唤醒]
    D -- 否 --> X[执行 Action 链]
    H -->|Resume: 首次唤醒先置 IsResume=true| X
    X --> Y{执行结果}
    Y -- 成功 --> OK[Succeeded]
    Y -- 失败 --> NG[Failed]
```

## 5. Action 链执行顺序

```mermaid
flowchart LR
    B[BeforeAct 序列] --> M[Main Action]
    M --> A[AfterAct 序列]
```

- Before 是前置检查/预处理；After 无论 Main 成败都执行。

## 6. engine 内部组件划分

```
internal/engine/
├── engine.go      入口、依赖装配、v1.Engine 实现、Recover / Cancel / WaitInstance
├── pause.go       Pause / Resume 子树作用域控制、isPause 落盘与级联放行
├── runner.go      stage / step / task 层级调度与节点超时判定
├── action.go      动作执行、Retry / Timeout、ActRecord 写入
├── machine.go     状态迁移校验与推进
├── projector.go   Record → View 只读投影
└── event.go       事件发布、Resume 双发 OpResume
```

## 7. 事件与记录写入位置

| 时机 | 事件 | 写入记录 |
|---|---|---|
| 实例终结/挂起/恢复/终止 | Completed / Failed / Terminated / Suspended / Resumed（启动**不发** Started；InstanceTimeout 预留未发布） | InstanceRecord |
| 节点状态变更 | NodePending / WaitingDepends / Running / Succeeded / Failed / Skipped / Suspended / Resumed / Timeout / NodePaused / NodeReleased | NodeRecord |
| 动作执行 | ActStarted / Succeeded / Failed / Skipped（ActTimeout 预留未发布，超时失败走 ActFailed；带 ActKind） | ActRecord |
| 唤醒 / 暂停操作 | 执行事件（NodeResumed / NodePaused / NodeReleased）+ `OpResume` / `OpPause` 审计事件**双发** | 审计记录 |
| 系统 | SystemStarted / Stopped / Unknown | — |

> 注：`InstanceStarted / InstanceTimeout / ActTimeout` 常量已在 v1 定义，但当前发布路径未触发；接入方不应依赖这三类事件。

- 状态变更只发一条事件；
- Event.Host 标识多例并发下处理该实例的机器；
- 审计支持按实例 ID、操作人、时间范围查询。

## 8. 挂起 / 恢复 / 终止语义

区分两类“停下”：模板声明的**休眠**（`isSuspend` → `IsResume`）与运行期**暂停**（`isPause`）。二者互不覆盖，可叠加。

- **挂起粒度**：模板休眠只认 `isSuspend` 声明的节点，Act 不涉及。
- **暂停粒度**：`Pause(id, nodeID)` 作用于目标节点及其全部后代；`nodeID` 为空即实例根。祖先与兄弟不受影响。
- **控制态实现**：每层各自持 `state`，`State()`/`WaitPause()` 沿父链上溯（`Cancelled > Paused > Running`），整棵树共享一个 `cond` 唤醒；`InstanceState.ctxs` 维护节点 ctx 注册表。
- **闸门**：`runner` 在 Stage/Step/Task `markRunning` 后插入 `child.WaitPause()`；暂停时节点 `Status` 保持 `Running`，仅 `isPause=true`。实例根暂停才将实例置 `Suspended` 并发布 `InstanceSuspended`，节点级暂停发布 `NodePaused`，放行发布 `NodeReleased`；两者都写审计 `OpPause` / `OpResume`。
- **落盘粒度**：`isPause` 只写在作用域根，视图投影沿 `ParentID` 派生有效值，避免文件仓储 N 次写盘。
- **投影口径**：已进入终态（`Succeeded / Failed / Skipped`）的节点不派生暂停态——暂停只表达"未完成且被闸住"，已完成节点保持原色。
- **恢复落点**：`Resume` 放行的是**暂停根**而非调用方节点。实例根暂停时对任意子节点恢复等价于放行整树；节点只有继承暂停位时，向上找最近的暂停根整体放行，避免"返回成功但上层仍暂停"。
- **重启**：`Recover` 遇 `isPause` 实例保持 `Suspended` 不自动续跑；`Resume` 时若无运行态则重建并从断点续跑。
- **超时/取消**：`WaitPause` 被 `Cancel` 或 ctx 到期立即唤醒并返回错误，动作按失败处理（闸门失败发布 `NodeTimeout` 并置节点 Failed）。
- **唤醒防重**：
  - IsResume 表示是否唤醒过，默认 false；
  - 首次收到唤醒：先置 IsResume=true，再执行任务；执行失败回滚为 false，允许再次唤醒；
  - IsResume=true 后重复唤醒：拒绝，返回 `ErrAlreadyResumed`（此时任务可能仍在执行，并非已完成）。
- **终止**：实例级清理，置 `Terminated`、清 `isPause`、`Async.Cancel()` 中断编排；已终止实例再操作返回 `ErrTerminated`。已完成/已失败实例调用 `Pause` 返回 `ErrTerminated`，对非运行中节点暂停返回 `ErrNodeNotRunning`。

## 9. 定稿决策点（已确认）

1. 同级 Stage/Step **顺序执行**；Task 按 Depends 拓扑调度；并行能力预留。
2. Before 失败 **中断 Main**（Before 为前置检查）。
3. After **始终执行**，无论 Main 成败。
4. 前置 Failed / Skipped → 后置 **Skipped**（方案 B）：后置未执行，不连带 Failed；实例整体仍按失败处理。
5. Retry 作用域：**动作级**；Timeout 配置挂在节点 `ext.Timeout`，进入 Running 时派生子 `AsynCtx.WithTimeout` 承载，作用于该节点 Before/Main/After 动作链上的全部动作（`Act` 无独立 timeout 字段）；超时经 `child.Done()` 中途打断动作等待。
6. 节点 CostMS 只统计 Running 区间，不含挂起与等待依赖的空闲时间。
7. 编排为**异步**：`Run(tpl, save, vars)` 在派发前可选先执行一次业务落库（`save` 非空，失败即返回且不建实例），随后落 Running 实例并登记运行态、立即返回实例 ID，编排在后台 goroutine；`WaitInstance(id, timeout)` 阻塞等待终结，供 CLI / 测试 / 同步调用方使用。节点 child 超时/取消即打断等待，但底层动作 goroutine 不可强杀；实例级总 deadline 由根 `AsynCtx` 默认 72h 兜底（`WithInstanceTimeout` 可覆盖），到期自动取消。
8. **进度可观察**：节点（Stage/Step/Task）进入执行时置 Running、回写仓储并发布 `NodeRunning`；动作开始/成功/失败分别发布 `ActStarted/ActSucceeded/ActFailed`。事件经总线推送 WS 订阅方，并同步入审计支持断线补发；REST 轮询详情也能读到 Running 节点。
9. **持久化与续跑**：默认文件仓储落盘实例/节点/动作/模板 JSON，审计事件一条一个 JSON 文件（`events/<事件ID>.json` 平铺）；模板启动由 `ImportTemplateDir` 扫描配置目录 `.yml/.yaml` 入库，`Recover()` 扫描非终态实例从断点续跑，模板按 ID+Version+Description 三键读回。已 Succeeded 子树跳过，Suspended 保持等待唤醒，中断节点重跑未完成部分（要求动作幂等）。`Cancel` 置 Failed + 原因并中断后台编排，终态不引入独立 Cancelled 状态。

## 10. 横切与入口实现现状

### 横切（internal）

- **eventbus**：非阻塞扇出，发布者永不阻塞；订阅 channel 满时按慢订阅策略丢弃事件，丢弃计数经 `Dropped()` 暴露供监控。需不丢事件时由订阅方使用足够缓冲 channel 或替换持久化总线。
- **audit**：适配层转发仓储，`Query` 支持按实例 ID、操作人、起止时间范围过滤，空条件不过滤；审计事件一条一个 JSON 文件并启动回填，重启后 WS 历史可补发。
- **logger**：基于标准库 `log` 输出级别 + 结构化字段（key=value），后端可替换为 zap 等。

### 入口（cmd，C/S 分离）

- **restapi（业务服务端）**：唯一持有 engine / bus / audit / repo / registry，对外提供三套接入面。启动扫描 `-config` 目录全部 `.yml/.yaml` 入库，`Recover()` 续跑未完成实例。
  - REST 资源面：`POST /api/v1/instances`（body `{"templateId":"...","vars":{...}}`，按模板 ID 拉起，异步返回 `{"instanceId":"..."}`，实例 ID 为 UUID v4）；`GET /api/v1/templates`、`GET /api/v1/templates/{id}`（不存在 404）；`GET /api/v1/instances`（分页）、`GET /api/v1/instances/{id}`（不存在 404）。
  - 控制面：`POST /api/v1/instances/{id}/resume`、`/pause`（body `{"nodeId":"..."}`，省略即实例根）、`/terminate`（body `{"reason":"..."}`）。`pause`/`resume` 的 `nodeId` 指向 Stage/Step/Task 时，作用域为该节点及其全部后代。
  - 暂停语义：`isPause` 只写在作用域根，视图按 `ParentID` 链派生有效值；被闸住的节点 `Status` 保持 `Running`；实例根暂停才把实例置 `Suspended`。`Recover` 对 `isPause` 实例保持 `Suspended`，等人工 `Resume` 后重建运行态从断点续跑。
  - 业务名反查：`GET /api/v1/instances/{id}/name` 用实例 ID 查 biz 存储返回 `{instanceId,name}`，无记录返回 200 + 空串；`InstanceView` 不含 name。
  - WS 推送面：gorilla/websocket，`GET /ws/events`；过滤 `instance` / `node` / `type`（逗号多类型）AND 关系；`since=<RFC3339>` 断线补发，先推 audit 历史再推实时；单写泵保证写安全，30s 心跳。
  - CLI 协议面：`GET /cli` + `Upgrade: cli/v1`，升级后帧式一问一答，服务端只接受 `/api/` 路径并复用同一 mux；协议细节见 `cmd/restapi/README.md`。
  - CORS 默认全放行（`Allow-Origin: *`，预检 204）；预留 `Authenticator` 鉴权钩子，默认放行。
- **cli（cli/v1 客户端）**：不装配引擎/总线，经 CLI 专用协议（`Upgrade: cli/v1`，握手后按「长度前缀 + 类型 + JSON」一问一答）调 restapi，服务端复用 REST 同一套 mux/handler，**不做 HTTP 回退**；子命令覆盖模板/实例查询、`run` 创建并轮询、`pause/resume --node`、`terminate` 控制。轮询默认 1s 间隔、增量打印节点进度，到终态输出详情树；超时可配。
- **wss（WS 客户端）**：极简静态服务，仅托管内置调试页；页面作为 WS 客户端连 restapi `/ws/events`，并可经 REST 创建实例。自身不持有引擎、总线或审计。

### 仍预留（待对齐后落地）

- 同级 Stage/Step 并行调度与依赖并发模型；当前顺序执行。
- scheduler 计划模型、持久化/防重、cron/延迟/周期触发与 misfire 补偿；能力草案见 [scheduler-design.md](./scheduler-design.md)，当前占位不实现。
- executor 更名映射同步（`Rename` / `SetName`），待 v1 契约补充更名方法。

