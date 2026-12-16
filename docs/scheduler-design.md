# Scheduler 定时触发设计（草案 · 暂不实现）

> 本文记录调度器落地后的职责边界与能力规划。当前 `internal/scheduler` 仅为占位包，**不实现具体调度逻辑**；待触发场景与决策点对齐后，按文末落地顺序推进。

## 1. 职责边界

Scheduler 只负责**何时拉起哪个模板的实例**，不做流程编排；编排仍归 engine。到点回调 `engine.Run`。

```
计划注册/管理 → 触发规则计算(NextRunAt) → 到点触发 → 加载模板 → 组装计划 Vars → engine.Run 拉起实例 → 记录触发结果
```

对接现有模块：

- 模板：从 `TemplateRecord` 按 `(ID, Description, Version)` 取记录，经 `ToFlowTpl()` 重组出 `FlowTpl`（不再解析文本）。
- 引擎：只调 `Run(tpl, nil, vars)`（无业务落库需求时第二个参数传 `nil`），不触碰内部编排。
- 事件/审计：触发事件复用现有 EventBus / AuditLogger。
- 多机：当前内存实现为单例；分布式防重与锁后置。

## 2. 计划模型（Schedule）

绑定一个目标模板 + 触发规则，建议字段：

| 类别 | 字段 | 说明 |
|---|---|---|
| 标识 | ID、名称、状态 | 状态：Active / Paused / Completed / Error |
| 绑定 | TemplateID、Version、Description | 复用模板唯一键 `(ID, Description, Version)` |
| 触发类型 | 一次性 `runAt`、固定 `interval`、`cron` 表达式 | 三选一 |
| 时间窗 | ActiveFrom / ActiveTo | 仅在窗口内触发 |
| 输入 | Vars map | 拉起实例时的默认上下文变量 |
| 调度状态 | LastRunAt、NextRunAt、LastStatus、LastErr | 可观测与防重依据 |
| 并发策略 | 串行 / 允许并发 / 跳过 | 上一例未结束时本次如何处理 |
| 审计 | Operator、CreTime、UpTime | 谁创建、何时变更 |

## 3. 计划管理 API

- `CreateSchedule`：绑模板 + 触发规则 + 输入。
- `UpdateSchedule`：改规则、输入、启停。
- `PauseSchedule` / `ResumeSchedule`。
- `DeleteSchedule`。
- `GetSchedule` / `ListSchedules`（含下次触发时间、上次结果）。
- `RunNow`：手动触发一次，不等调度。

## 4. 调度执行

- 计算每个计划的 `NextRunAt`，到点触发。
- 触发流程：加载模板 → 解析为 `FlowTpl` → 用计划 Vars 作为入参变量表 → 调 `engine.Run` → 回写本次触发的实例 ID。
- **防重**：同一计划同一触发点不重复拉起；多实例部署时靠锁/选主防重（分布式部分后置）。
- **并发控制**：
  - 串行：上一例未结束，下一例等待或排队；
  - 允许并发：直接起新实例；
  - 跳过：上一例未结束则本次跳过并记为跳过 / misfire。

## 5. Misfire 补偿（错过触发）

覆盖进程重启、部署窗口、GC 停顿等到点未触发的场景，策略可选：

- **立即补一次**（catch up）：重启后把错过的触发补上；
- **跳过**（ignore）：错过的不补，从下一个周期继续；
- **合并**：只补最近一次，不逐个追补。

每次 misfire 落审计 / 事件，便于排查。

## 6. 状态与可观测

- 计划状态机：Active → Paused / Completed（一次性跑完）/ Error。
- 触发记录：计划 ID、实例 ID、触发时间、结果（成功 / 失败 / 跳过 / misfire）、错误信息。
- 事件进总线与审计，restapi 服务端（REST/WS）可见；对外提供下次触发时间预览。

## 7. 持久化与重启恢复

- 计划定义、触发状态落仓储（复用 repository 或新增 schedule 仓储）。
- 进程重启后重载 Active 计划、重建定时器，并按 misfire 策略决定是否补偿错过的触发。

## 8. 落地顺序

1. 计划模型：v1 契约 + ScheduleRecord 记录结构。
2. 计划仓储：内存实现先跑通。
3. 调度核心：`NextRunAt` 计算 + 定时器/轮询 + 触发回调 engine。
4. 防重与并发策略。
5. misfire 补偿。
6. 事件 / 审计 / 对外 API 暴露。
7. 持久化 + 分布式锁（后置，单进程内存调度先不做）。

## 9. 待对齐决策点

- **cron 表达式**：引入 `robfig/cron/v3`（事实标准，外部依赖），还是本期只做固定间隔 + 一次性延迟，cron 后置。
- **并发策略默认值**：建议默认"跳过"（上一例未结束则本次跳过），避免重复实例压垮下游。
- **misfire 默认策略**：建议默认"跳过"，避免重启后批量补跑造成冲击。
- **分布式防重**：本期是否只做单进程内存调度，多机锁留到持久化阶段。
- **计划版本/历史**：是否保留计划变更历史，还是只存当前生效版本。

> 备注：Scheduler 的"串行"指同一计划的实例并发策略，与引擎内部节点是否并行是两件事；当前引擎内部节点保持顺序执行，不并行。
