# 异步模型与生命周期设计

> 本文对齐 `internal/engine` 的异步编排模型：实例如何被拉起、运行态如何登记、等待语义、控制操作对后台 goroutine 的影响，以及当前边界与限制。实现以代码为准，本文描述现状口径。

## 1. 模型概览

- 每个工作流实例对应**一个后台 goroutine**；`Run` 先落库 `Running` 实例并登记运行态，然后**立即返回实例 ID**，编排不阻塞触发接口。
- 调用方按需用 `WaitInstance(id, timeout)` 阻塞等待实例终结；进度通过节点/动作事件与实例查询观察。
- 运行态（`runtime.Store` + `InstanceState`）为**纯内存**，重启后丢失；重启后只能靠文件仓储 + `Recover()` 续跑。

## 2. 触发与登记（Run 时序）

`Engine.Run(tpl, save, vars)` 执行步骤：

1. 校验模板非空且 `metadata.id/version/description` 三段齐备；`vars` 为实例入参变量表（nil 表示无外部变量）。
2. 生成实例 ID（UUID v4，`util/id.New()`）；`save` 非空时先调用回调拿 SQL 并执行一次业务落库（失败即返回，不建实例）。
3. 构造 `InstanceRecord`：状态 `Running`，变量取自 `vars`；`CreTime` 留零由 `SaveInstance` 补，`UpTime` 待首次落库后回填。
4. 按 **ID + Version + Description** 三键查模板记录：不存在才 `SaveTemplate`（`FlowTpl` 的扁平记录，`spec` 为模板主体）；已存在直接复用，运行不改写模板。
5. `SaveInstance` 把 `Running` 实例落库：首次由仓储补 `CreTime`，再以同一时刻回填 `UpTime` 存一次，保证 `creTime <= upTime`。
6. 构造实例根 `ext.AsynCtx`（`WithInstanceTimeout`，默认 72h），把入参变量灌入 `global`；`runtime.Put` 登记运行态：`InstanceState` 持有实例记录、模板引用、根 `Async` 与一个 `done` 通道。
7. 启动后台 goroutine：`defer st.Close()` 关闭 `done`；终态（非 `Suspended`）释放实例超时定时器；逐 Stage 调度，全程透传根 `Async`，各节点派生子 `AsynCtx`。

```mermaid
sequenceDiagram
    participant C as 调用方
    participant E as Engine
    participant R as runtime.Store
    participant Repo as Repository
    participant Store as BizStore
    participant B as EventBus/Audit

    C->>E: Run(tpl, save, vars)
    opt save != nil
        E->>C: 回调(in) 返回 (sql, args)
        E->>Store: BizStore.Run(sql, args)（失败即返回，不建实例）
    end
    opt 模板尚未落库
        E->>Repo: SaveTemplate(三键, spec)
    end
    E->>Repo: SaveInstance(Running)
    E->>R: Put(id, State{record, tpl, done})
    E-->>C: 返回 instanceID（不等待编排）
    loop 后台 goroutine
        E->>Repo: 逐 Stage 调度，完成后回写实例
        E->>Repo: summarize 汇总终态并落库
        E->>B: 发布实例终态事件
        E->>R: close(done)
    end
```

## 3. 后台编排与终结

后台 goroutine 流程：

1. 遍历 `tpl.Spec.Stages`，逐级调度 Stage → Step → Task → Action 链；每个 Stage 完成后 `SaveInstance` 回写。
2. 全部 Stage 结束后，`summarize(nodes)` 汇总实例状态：任一节点 `Failed` → `Failed`；存在 `Suspended` → `Suspended`；仍有未终结节点 → `Running`；否则 `Completed`。
3. 终态为 `Completed / Failed / Terminated` 时写入 `DlvTime`；再次落库。
4. 按汇总状态发布实例事件（`InstanceCompleted / InstanceFailed / InstanceTerminated / InstanceSuspended`）。
5. `close(done)` 唤醒所有等待方。

> 实例启动时**不发** `InstanceStarted`；实例事件只在挂起/恢复/终止/终结汇总时发布。`InstanceStarted`、`InstanceTimeout` 常量已定义但当前发布路径未触发，接入方不应依赖。

## 4. 等待语义（WaitInstance）

`WaitInstance(id, timeout)` 委托 `runtime.Store.Wait`：

- 实例已登记：在 `done` 通道与 timer 上 `select`；`done` 关闭返回 `nil`，timer 到期返回 `wait instance deadline exceeded`。`done` 标识当前编排轮次结束，与实例生命周期上下文 `Async` 分离。
- 实例未登记（或 `done` 为 nil）：直接返回 `nil`，视为已结束。
- 实例根上下文为 `ext.AsynCtx`，默认带 **72h** 实例级超时兜底（`WithInstanceTimeout` 可覆盖）；终态 goroutine 结束时 `Cancel()` 释放超时定时器，挂起实例保留 `Async` 供同进程 `Resume` 复用。

> 当前进度：根 `AsynCtx` 已接入运行态；**取消/超时传播已接通**——Stage/Step/Task 三层进入 Running 时分别基于父 `AsynCtx` 派生 `WithTimeout(ext.Timeout)` 子上下文，子树/动作执行监听 `child.Done()`，重试前检查 `child.Err()`；`Cancel` 已接通运行态 `Async.Cancel()`，终态统一 Failed + Reason（主动取消写传入原因，超时回填 deadline 原因），实例/节点超时与主动取消均有单测覆盖。`nodeTimedOut` 仅保留为事后兜底判定。

适用场景：CLI 同步执行、测试断言、需要阻塞拿到终结结果的同步调用方；长流程 HTTP/WS 入口不阻塞在等待上。

## 5. 运行态结构

```
runtime.Store
├── mu     sync.RWMutex
└── states map[InstanceID]*InstanceState
                ├── Record   *InstanceRecord
                ├── Template *FlowTpl
                ├── Async    *ext.AsynCtx
                ├── done     chan struct{}
                └── mu       sync.Mutex
```

- `Get / Put` 走读写锁；`Wait` 取到运行态后在 `done` 通道上等待；`Close()` 幂等关闭 `done`。
- `Async` 是实例生命周期句柄（超时/取消/挂起/恢复），与 `done`（轮次结束信号）职责分离。
- 运行态不进入 v1 记录结构，不持久化；`Template` 引用仅存在于同进程内存。

## 6. 并发与同步现状

| 位置 | 同步手段 | 说明 |
| --- | --- | --- |
| 实例 ID | `util/id` UUID v4（crypto/rand） | 生成全局唯一实例标识，无序号锁 |
| 事件序号 `eventSeq` | `Engine.mu` 互斥锁 | 事件 ID 顺序号 |
| 仓储 map（模板/实例/节点） | 仓储自身读写锁 | 内存与文件实现均加锁 |
| 事件总线扇出 | 总线读锁 | 发布者不阻塞，慢订阅丢弃计数 |

**已知隐患（登记于 design-review P0-1）**：`SaveInstance` 保存的是实例指针，后台编排 goroutine 与查询路径共享同一指针；当前测试多为同步等待后断言，`go test -race` 未触发，但并发查询路径尚未覆盖。建议仓储保存时拷贝实例记录，或在记录上加独立锁，并补并发竞态用例。

## 7. 控制操作对异步模型的影响

| 操作 | 行为 | 是否中止在跑动作 goroutine |
| --- | --- | --- |
| `Pause(id, nodeID)` | 作用域根（`nodeID` 为空即实例根）落 `isPause=true`，并把该节点 ctx 置 `Paused`；实例根暂停时实例置 `Suspended` 并发 `InstanceSuspended`，节点级暂停发 `NodePaused`；两者都发审计 `OpPause` | 否；在跑动作不被强杀，但节点的 `WaitPause` 闸门会阻塞其后继 |
| `Resume(id, nodeID)` | 恢复作用域落在**暂停根**：实例根暂停时对任意子节点恢复等价于放行整树；节点只有继承暂停位时向上找到最近的暂停根整体放行（不再出现"返回成功但上层仍暂停"）。实例根无运行态（如重启后）则重建运行态从断点续跑。再走模板休眠唤醒：仅认 `Suspended` 节点，先置 `IsResume=true` 再执行，失败回滚为 `false`；重复唤醒返回 `ErrAlreadyResumed` | 否；`WaitPause` 被唤醒后动作自行继续 |
| `Terminate(id, reason)` | 实例置 `Terminated`、清 `isPause`，落库并发 `InstanceTerminated`，随后 `Async.Cancel()` 中断编排 | 否；在跑动作继续直到返回 |
| `Cancel(id, reason)` | 置实例 `Failed`、`Reason=reason` 并落库发 `InstanceFailed`，再调运行态 `Async.Cancel()` 中断编排；终态幂等。终态统一 **Failed + Reason**，不引入独立 Cancelled 状态 | 否；在跑动作 goroutine 不被强杀，只等其返回 |
| `Recover()` | 重启后扫描非终态实例，重建运行态并后台续跑；`isPause` 实例保持 `Suspended` 跳过，等人工 `Resume` | — |

- **暂停作用域**：`Pause`/`Resume` 以“目标节点 + 全部后代”为单位；祖先与兄弟不受影响。控制态由 `isPause` 持久化，视图沿 `ParentID` 链派生有效值；**已进入终态（Succeeded/Failed/Skipped）的节点不派生暂停态**，暂停只表达“未完成且被闸住”。
- **控制态模型**：每个层级各自持有 `state`，`State()`/`WaitPause()` 沿父链上溯计算（`Cancelled > Paused > Running`），同一棵树共享一个 `cond` 做唤醒；父暂停即子暂停，子暂停不污染父。
- **取消顺序**：`AsynCtx.Cancel()` 先取消底层 `ctx`，再置 `Cancelled` 并广播，保证被唤醒的 `WaitPause()` 一定能拿到 `ctx.Err()`（`context.Canceled`），不会出现“状态已取消但 Err 仍为 nil”的竞态。
- **闸门位置**：`runner` 在 Stage/Step/Task 三处 `markRunning` 之后插入 `child.WaitPause()`，因此暂停在节点边界即时生效；动作内部的长循环需自行分段检查才能“秒级”停下（参考 `cmd/restapi/sleep.go` 的 `sleepPausable`）。
- **HTTP 状态码**：控制面 `ErrNotFound` → 404；`ErrSuspended / ErrNodeNotRunning / ErrAlreadyResumed / ErrTerminated` 这类时机冲突 → 409；其余 → 500。
- **挂起粒度**：模板休眠（`isSuspend`）仅存在于 Stage / Step / Task，Act 不涉及；运行中暂停可作用于任意上述层级。
- **唤醒防重**：`IsResume` 标记是否唤醒过；首次唤醒先置 `IsResume=true` 再执行，执行失败回滚为 `false` 以保证可重试；`IsResume=true` 时重复唤醒拒绝（此时任务可能仍在执行，并非已完成）。

## 8. 实例生命周期状态机

```mermaid
stateDiagram-v2
    [*] --> Running: Run / Recover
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

## 9. 边界与限制

1. **无并发上限 / 背压**：每实例一个 goroutine，长流程堆积时 goroutine 数、内存、下游压力均无约束；缺并发槽位/排队机制。
2. **无优雅收尾**：进程退出时在跑实例不被主动收尾，无信号钩子（SIGTERM/SIGINT）停止接收新实例或落待恢复态；直接退出后中断态依赖文件仓储 + `Recover` 兜底。
3. **goroutine 不可强杀**：Go 无法中途终止 goroutine；超时/取消只能等动作返回，底层动作可能继续跑到结束。
4. **终态取值已定为 Failed + 原因**：主动取消由 `Cancel` 写入传入 reason；实例 72h 超时到期由 `finalizeInstance` 回填 `instance deadline exceeded`；上下文错误回填 `Async.Err()`。不新增独立 Cancelled 状态。
5. **子上下文超时粒度**：Stage/Step/Task 已派生子 `AsynCtx` 承载各自超时；`nodeTimedOut` 事后判定保留为兜底。节点超时触发后底层动作 goroutine 仍不可强杀，需等其返回。
6. **总线实时推送在内存，审计历史已落库**：事件总线为进程内扇出，慢订阅 channel 满即丢弃；审计事件纳入仓储落文件（`data/events/<事件ID>.json`，一条一个文件，平铺），启动回填内存，重启后 WS 历史补发可查到。总线本身不做持久化，未被订阅到的实时推送不可追回。
7. **运行态重启丢失**：同进程 `Resume` 依赖内存运行态；重启后 `Recover` 会重建运行态并续跑非暂停实例，`isPause` 实例保持 `Suspended` 等人工 `Resume`，届时由 `restartInstance` 重建并从断点续跑。

## 10. 相关代码

- `internal/engine/engine.go`：`Run / WaitInstance / Recover / Terminate / Cancel` 与实例/事件序号。
- `internal/engine/pause.go`：`Pause / Resume` 子树作用域控制、`isPause` 落盘与级联放行、重启后续跑重建。
- `internal/engine/runner.go`：Stage/Step/Task 层级调度与节点超时判定。
- `internal/engine/action.go`：动作链执行、重试与子上下文超时/取消包装。
- `internal/runtime/state.go`：运行态登记表与等待通道。
- `app/.../v1/executor.go`：执行器骨架 `FuncExecutor` / `WrapInterrupt` 与入口中断检查。
- `util/ext/asynctx.go`：实例/节点异步生命周期上下文（超时、取消、挂起、global 变量表）。
- `docs/design-review.md`：异步模型正确性核对、风险点与演进建议（P0/P1 待办）。
