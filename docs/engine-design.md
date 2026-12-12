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
    Running --> Suspended: IsSuspend / 人工暂停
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
    Running --> Suspended: Pause / 节点挂起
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
├── engine.go      入口、依赖装配、v1.Engine 实现
├── runner.go      stage / step / task 层级调度
├── action.go      动作执行、Retry / Timeout、ActRecord 写入
├── machine.go     状态迁移校验与推进
├── projector.go   Record → View 只读投影
└── event.go       事件发布、Resume 双发 OpResume
```

## 7. 事件与记录写入位置

| 时机 | 事件 | 写入记录 |
|---|---|---|
| 实例创建/完成/失败/终止/超时 | InstanceStarted / Completed / Failed / Terminated / Timeout | InstanceRecord |
| 节点状态变更 | NodePending / WaitingDepends / Running / Succeeded / Failed / Skipped / Suspended / Resumed / Timeout | NodeRecord |
| 动作执行 | ActStarted / Succeeded / Failed / Skipped / Timeout（带 ActKind） | ActRecord |
| 唤醒操作 | 执行事件 + `OpResume` 审计事件**双发** | 审计记录 |
| 系统 | SystemStarted / Stopped / Unknown | — |

- 状态变更只发一条事件；
- Event.Host 标识多例并发下处理该实例的机器；
- 审计支持按实例 ID、操作人、时间范围查询。

## 8. 挂起 / 恢复 / 终止语义

- **挂起粒度**：当前节点及全部子节点中断；恢复同粒度。
- **挂起仅存在于** Stage / Step / Task，Act 不涉及。
- **唤醒防重**：
  - IsResume 表示是否唤醒过，默认 false；
  - 首次收到唤醒：先置 IsResume=true，再执行任务；
  - IsResume=true 后重复唤醒：拒绝，返回 `ErrAlreadyResumed`（此时任务可能仍在执行，并非已完成）。
- **终止**：实例级清理，已终止实例再操作返回 `ErrTerminated`。

## 9. 定稿决策点（已确认）

1. 同级 Stage/Step **顺序执行**；Task 按 Depends 拓扑调度；并行能力预留。
2. Before 失败 **中断 Main**（Before 为前置检查）。
3. After **始终执行**，无论 Main 成败。
4. 前置 Failed / Skipped → 后置 **Skipped**（方案 B）：后置未执行，不连带 Failed；实例整体仍按失败处理。
5. Retry 作用域：**动作级**；Timeout 支持**动作级 / 节点级（Stage / Step / Task）**。
6. 节点 CostMS 只统计 Running 区间，不含挂起与等待依赖的空闲时间。
7. 编排为**异步**：`Run` 先落 Running 实例并登记运行态后立即返回实例 ID，编排在后台 goroutine；`WaitInstance(id, timeout)` 阻塞等待终结，供 CLI / 测试 / 同步调用方使用。节点超时为事后判定，不中途强杀；当前无实例级总 deadline。
8. **进度可观察**：节点（Stage/Step/Task）进入执行时置 Running、回写仓储并发布 `NodeRunning`；动作开始/成功/失败分别发布 `ActStarted/ActSucceeded/ActFailed`。事件经总线推送 WS 订阅方，并同步入审计支持断线补发；REST 轮询详情也能读到 Running 节点。
9. **持久化与续跑**：默认文件 JSON 仓储落盘实例/节点/动作/模板，启动 `Recover()` 扫描非终态实例从断点续跑；模板按 ID+Version+Description 三键读回。已 Succeeded 子树跳过，Suspended 保持等待唤醒，中断节点重跑未完成部分（要求动作幂等）。`Cancel` 为占位方法，取消传播与资源清理待落地。

## 10. 横切与入口实现现状

### 横切（internal）

- **eventbus**：非阻塞扇出，发布者永不阻塞；订阅 channel 满时按慢订阅策略丢弃事件，丢弃计数经 `Dropped()` 暴露供监控。需不丢事件时由订阅方使用足够缓冲 channel 或替换持久化总线。
- **audit**：`Query` 支持按实例 ID、操作人、起止时间范围过滤；空条件不过滤。
- **logger**：基于标准库 `log` 输出级别 + 结构化字段（key=value），后端可替换为 zap 等。

### 入口（cmd）

- **cli**：`cli run <template.yaml>`，解析校验后拉起实例并打印节点/动作视图。
- **restapi**：标准库 `net/http`，只读接口 `GET /api/v1/instances`、`GET /api/v1/instances/{id}`；不存在返回 404。CORS 默认全放行（`Allow-Origin: *`，预检 204）；预留 `Authenticator` 鉴权钩子，默认放行。
- **wss**：gorilla/websocket 订阅总线推送，`GET /ws/events`。过滤条件 `instance` / `node` / `type`（逗号分隔多类型）为 AND 关系；`since=<RFC3339>` 触发断线补发，先从 audit 推历史再推实时。单写泵保证写安全，30s 心跳；预留 `Authenticator` 鉴权钩子，默认放行。

### 仍预留（待对齐后落地）

- 同级 Stage/Step 并行调度与依赖并发模型；当前顺序执行。
- scheduler 计划模型、持久化/防重、cron/延迟/周期触发与 misfire 补偿；能力草案见 [scheduler-design.md](./scheduler-design.md)，当前占位不实现。
- executor 更名映射同步（`Rename` / `SetName`），待 v1 契约补充更名方法。

