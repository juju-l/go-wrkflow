# 持久化与断点恢复设计

> 本文对齐文件 JSON 仓储与 `Recover()` 续跑机制：目录布局、记录结构、写入与加载路径、恢复规则、判定矩阵，以及幂等前提与文件后端局限。实现以代码为准，本文描述现状口径。

## 1. 概览

- 默认持久化后端为**本地文件仓储**（`internal/repository/file.go`）：实例、节点、动作、模板落盘 JSON，审计事件一条一个 JSON 文件（`events/<事件ID>.json` 平铺）；进程启动时扫描目录回填内存。
- 启动时 `Recover()` 扫描非终态实例，按三键读回模板，从断点续跑：已成功子树跳过，挂起实例保持等待人工唤醒，中断节点保留已成功后代并重跑未完成部分。
- 仓储契约在 v1，内存与文件两种实现可互换；后续可替换为 DB/Redis，引擎编排不变。

## 2. 目录布局与文件命名

```
<data>/
├── templates/
│   └── <safeID>__<safeVersion>__<safeDescription>.json
├── instances/
│   └── <safeID>.json
└── events/
    └── <eventID>.json           # 审计事件：一条一个文件，文件名即事件 ID（UUID v4）
```

- **模板文件**：三键 `ID + Version + Description` 参与命名，文件名非法字符（非字母数字、`.`、`-`、`_`）替换为下划线（`safeName`）。
- **实例文件**：以实例 ID 命名；文件内含节点树与动作树的全量记录（最新态，非历史版本快照）。
- 目录在仓储初始化时 `MkdirAll` 创建；`<data>` 目录由入口 `-data` 参数指定，默认 `./data`。

## 3. 记录结构（v1）

| 类型 | 归属文件 | 职责 |
| --- | --- | --- |
| `TemplateRecord` | `persistence.go` | 模板持久化记录：ID、APIVersion、Kind、Version、Description、模板主体 `Spec`、创建/更新/投递时间（`DlvTime` 恒为零） |
| `InstanceRecord` | `persistence.go` | 实例记录：ID、模板三键、实例状态、实例根暂停位 `IsPause`、上下文变量 `Vars`、节点树 `Nodes`、终止原因、创建/更新/投递时间 |
| `NodeRecord` | `persistence.go` | 节点记录：实例 ID、节点 ID、父节点 ID、层级、模板 ID、节点状态、暂停根标记 `IsPause`、是否已唤醒、输入/输出、动作树 `Acts`、重试次数、错误、耗时、三个时间字段 |
| `ActState` | `persistence.go` | 动作运行态：动作类别、名称、输入、输出、动作状态、错误、耗时、重试次数、三个时间字段（均由引擎写入） |
| `InstanceQuery` | `persistence.go` | 仓储查询条件：模板 ID、状态、关键字、分页页码与页长 |

> Record 给仓储实现者（持久化/运行态出入参），可变；对外只读投影见 `view.go` 的 `Instance/Node/Template View`。`ActState` 是叶子记录，`NodeView` 直接复制其值，不再单独投影。

## 4. 写入路径

`FileRepository` 内嵌 `*MemoryRepository`：写操作**先内存 upsert，再同步落盘**，落盘前仓储自身加互斥锁。

| 方法 | 内存行为 | 落盘行为 |
| --- | --- | --- |
| `SaveTemplate` | 三键 upsert；已存在则更新 spec 并保留 `CreTime`，不存在时零值补当前时间 | 序列化写模板文件 |
| `SaveInstance` | 实例 upsert；`CreTime` 零值补当前时间、更新时保留原值；不修改 `UpTime` | 序列化写实例文件（含节点/动作树） |
| `SaveNodeState` | 按节点 ID 更新或追加；`CreTime` 零值补当前时间、更新时保留原值 | 重新加载实例记录并回写实例文件 |
| `SaveContext` | 把变量合并进实例 `Vars` | 重新加载实例记录并回写实例文件 |

- 序列化使用 `json.MarshalIndent`（两空格缩进），文件权限 `0o644`。
- 写操作整体在仓储锁内；实例/模板文件为直接覆盖写（**无临时文件再替换**），事件文件走「临时文件 + rename」保证单条原子可见；均无文件锁与快照/压缩（见第 9 节局限）。

## 5. 启动加载

仓储初始化时：

1. 创建 `templates/`、`instances/`、`events/` 目录。
2. `loadTemplates`：扫描模板目录 `.json`，反序列化为 `TemplateRecord` 并按三键回填内存；`spec` 经 YAML 往返深拷贝，JSON 里的数字在此复原为整数。
3. `loadInstances`：扫描实例目录 `.json`，反序列化为 `InstanceRecord` 并回填内存。
4. `loadEvents`：只扫描 `events/` 根目录的 `*.json`，每个文件反序列化为一条 `Event` 回填内存；子目录与非 `*.json` 文件忽略；单个损坏文件跳过，不阻断启动。
5. 模板或实例文件反序列化失败即返回错误、中断仓储初始化；事件文件损坏只跳过该条（审计历史不参与状态恢复）。

## 6. Recover 恢复流程

```mermaid
flowchart TD
    A[启动 Recover] --> B[QueryInstances 全量拉取]
    B --> C{instanceTerminal?<br/>Completed/Failed/Terminated}
    C -- 是 --> X[跳过，不参与恢复]
    C -- 否 --> D[三键 LoadTemplate 读回记录]
    D --> E{模板存在?}
    E -- 否 --> W[记 Warn，跳过该实例]
    E -- 是 --> F[ToFlowTpl 重组出完整模板]
    F --> G[runtime.Put 重建运行态]
    G --> H[后台 recoverInstance 续跑]
    H --> I[逐 Stage/Step/Task 定位已有节点]
    I --> J[汇总终态、落库、发实例事件]
```

### 6.1 筛选非终态实例

`instanceTerminal` 判定终态：`Completed / Failed / Terminated` 直接跳过；`Running / Suspended` 进入恢复候选。

### 6.2 模板读回与解析

- `recoverTemplate` 按实例记录的 `TemplateID + TemplateVersion + Description` 三键 `LoadTemplate`，取记录经 `ToFlowTpl()` 回填 `metadata` 后直接作为运行期模板，不再经过 YAML 解析。
- 模板缺失或三键不匹配：记 `Warn` 日志并跳过该实例，不登记运行态、不续跑。
- 模板由 `ImportTemplateDir` 扫描配置目录入库（存 `FlowTpl` 的扁平记录，`spec` 为模板主体）；`Run` 仅在记录不存在时补写一次，已存在则跳过；恢复只从仓储读记录，不依赖外部模板文件。

### 6.3 后台续跑

`recoverInstance` 重建实例根 `AsynCtx`：从实例 `Vars` 灌入 global，并把断点前已成功节点的 Main 输出按节点 ID 写入 global 供后置动作读取；随后逐 Stage 续跑。结束后 `summarize` 汇总终态，终态写入 `DlvTime`，落库并发布实例终态事件，关闭等待通道。

## 7. 三层续跑规则

恢复调度按 Stage → Step → Task 逐层定位已有节点记录。

### 7.1 定位与跳过

| 已有节点状态 | 处理 |
| --- | --- |
| 记录不存在 | 走正常 `run` 路径新建节点 |
| `Succeeded` | 跳过，保留既有后代记录 |
| `Suspended` | 跳过，保持等待人工 `Resume` 唤醒 |
| 任意状态且 `isPause=true` | 跳过并保持 `Suspended`，不自动续跑，等人工 `Resume`（此时重建运行态从断点续跑） |
| `Running / Pending / Failed` | 中断节点，进入重跑流程 |

### 7.2 重跑前重置

`resetForRerun` 清掉中断节点的终态痕迹，准备重跑：

- `Status = Pending`；`Err = ""`；`Output = nil`；`Acts = nil`；`RetryCount = 0`。

### 7.3 子树保留与重跑

- **Stage**：重置后逐 Step 调 `recoverStep`；子树返回后做节点超时判定。
- **Step**：重置后遍历 Tasks——已有且 `Succeeded` 的 Task 作为前置 `pre` 保留并跳过；其余 Task 以 `pre` 为依赖上下文重跑。
- **Task**：依赖拓扑由 `pre` 中前置是否 `Succeeded` 判定；前置未满足则等待/跳过。
- 节点记录按 ID 去重，不重复追加；已成功后代在重跑中不重复执行。

### 7.4 节点超时判定

续跑路径与正常路径一致：节点进入 Running 时派生子 `AsynCtx.WithTimeout(ext.Timeout)`，超时经 `child.Done()` 打断动作等待；超时置 `Failed`、Err=`node timeout`，发布 `EventNodeTimeout`。`nodeTimedOut` 仅留作事后兜底；底层动作 goroutine 不可强杀，需等其返回。

## 8. 恢复判定矩阵

| 场景 | 实例状态 | 已有节点状态 | 恢复行为 |
| --- | --- | --- | --- |
| 正常中断 | Running | Running/Pending/Failed | 重置痕迹，保留已成功后代，重跑未完成子树 |
| 前序已完成 | Running | Succeeded | 跳过该节点及后代，不重跑 |
| 挂起等待唤醒 | Suspended | Suspended | 保持等待，不自动续跑；人工 `Resume` 唤醒 |
| 已终结 | Completed/Failed/Terminated | 任意 | 不参与恢复调度 |
| 运行中暂停未恢复 | Suspended | 任意（`isPause=true`） | 保持 `Suspended` 跳过；`Resume` 无运行态则 `restartInstance` 重建续跑 |
| 模板缺失/版本不匹配 | Running/Suspended | 任意 | 记 Warn 跳过，实例保持非终态，待模板可用后下次启动恢复 |
| 重复启动恢复 | Running | 任意 | 扫描即重建运行态；节点按既有记录定位，已成功部分不重复执行 |

## 9. 幂等前提与文件后端局限

### 9.1 幂等前提（业务侧责任）

- 中断节点重跑要求业务动作**幂等**：下单、扣库存、转账等不可重复生效的动作，当前不具备"失败待人工"策略。
- 续跑/重试会再次执行动作；关键动作需自带去重键或幂等设计，否则可能重复下单/重复扣款。

### 9.2 文件后端局限

| 局限 | 说明 | 影响 |
| --- | --- | --- |
| 无并发写保护 | 多实例并发落盘无文件锁，直接写覆盖目标文件 | 极端并发下存在覆盖/损坏风险 |
| 实例文件无临时替换 | 实例/模板直接覆盖写，写过程中断可能留下半截文件（事件文件已走 temp + rename） | 文件损坏后该实例记录不可读 |
| 规模受限 | 单实例单文件，目录实例/模板数量增大后查询、备份成本上升 | 适合原型与小流量，生产应换 DB/Redis |
| 审计历史已落文件 | 审计事件一条一个 JSON 文件 `events/<事件ID>.json`（平铺、不清理），启动回填内存，重启后 WS 历史可补发 | 总线实时推送仍在内存，慢订阅丢弃的事件不可追回；同刻事件仅按时间戳排序 |
| 三键版本耦合 | 恢复严格按 ID+Version+Description 匹配；模板被覆盖/删除会导致对应中断实例无法恢复 | 模板治理需保留历史版本 |
| 重启后唤醒需重建运行态 | 重启后 `Recover` 对 `Suspended` / `isPause` 实例保持等待，跳过不续跑；`Resume` 时若无内存运行态则重建并从断点续跑 | 唤醒延迟取决于人工 `Resume`，非缺陷 |

## 10. 相关代码

- `internal/repository/file.go`：文件 JSON 仓储、目录初始化、模板/实例落盘与启动回填、文件名安全化。
- `internal/repository/memory.go`：内存仓储 upsert、过滤分页、节点状态与上下文合并。
- `internal/engine/engine.go`：`Recover / recoverTemplate / recoverInstance / recoverStage / recoverStep / resetForRerun / instanceTerminal`。
- `internal/engine/runner.go`：层级调度与 `nodeTimedOut` 超时判定。
- `docs/async-lifecycle.md`：异步 goroutine 生命周期、等待语义与运行态边界。
- `docs/design-review.md`：持久化评审、风险登记册与 P1 持久化后端待办。
