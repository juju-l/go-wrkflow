# restapi 业务服务端

工作流引擎的唯一服务端进程：持有引擎、事件总线、审计与文件仓储，对外提供 REST 资源面、控制面与 WebSocket 推送端点。cli / wss 均为客户端，经本进程接入。

## 启动

```
go run ./cmd/restapi -addr :8080 -config ./config
```

- `-data`：持久化目录（默认 `./data`），实例/节点/动作/模板落盘 JSON，审计事件一条一个 JSON 文件（`events/<事件ID>.json` 平铺）。
- `-config`：模板目录（默认 `./config`），启动扫描全部 `.yml/.yaml` 入库。
- 启动时 `Recover()` 续跑上次未完成的实例。

## REST 资源面

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `POST` | `/api/v1/instances` | body `{"templateId":"...","vars":{...}}`，按模板 ID 拉起实例，返回 `201 {"instanceId":"..."}`（UUID v4） |
| `GET` | `/api/v1/templates` | 模板列表 |
| `GET` | `/api/v1/templates/{id}` | 模板详情：扁平记录结构（`id/apiVersion/kind/version/description/creTime/spec/upTime/dlvTime`），`spec` 内含完整 Stage→Step→Task 定义，不存在 404 |
| `GET` | `/api/v1/instances?page=&size=` | 实例分页列表（含总数）；`page` 缺省 1，`size` 缺省取总数（不分页），响应回显归一化后的值 |
| `GET` | `/api/v1/instances/{id}` | 实例详情（节点与动作树），不存在 404 |
| `GET` | `/api/v1/instances/{id}/name` | 业务名反查 biz 记录，返回 `200 {"instanceId":"...","name":"..."}`；无记录时 `name` 为空串 |
| `GET` | `/api/v1/bizs?name=&limit=` | 业务名模糊搜索（`WHERE name ILIKE $1`，参数 `%kw%`），返回 `200 {"list":[{"id","instanceId","name","creTime"}],"total":N,"limit":50}`；`name` 省略等于不过滤（`%`），`limit` 缺省 50、上限 200，`creTime` 倒序 |

## 控制面

| 方法 | 路径 | body |
| --- | --- | --- |
| `POST` | `/api/v1/instances/{id}/resume` | `{"nodeId":"..."}`，可省略/传空表示实例根 |
| `POST` | `/api/v1/instances/{id}/pause` | `{"nodeId":"..."}`，可省略/传空表示实例根 |
| `POST` | `/api/v1/instances/{id}/terminate` | `{"reason":"..."}` |

- `nodeId` 指向 Stage / Step / Task 时，作用域为该节点**及其全部后代**；省略即整个实例。
- 暂停落盘只写作用域根的 `isPause`，视图按 `ParentID` 链派生；节点级暂停不改实例状态（实例仍 `Running`），实例根暂停才置 `Suspended`。
- 暂停/恢复分别发布 `InstanceSuspended`（或 `NodePaused`）/ `NodeReleased`，并写审计 `OpPause` / `OpResume`。
- 状态码分层：`ErrNotFound` → 404（实例或节点不存在，含"节点尚未被创建"）；`ErrNodeNotRunning`（对已终态节点暂停）、`ErrSuspended`（恢复时机不对）、`ErrAlreadyResumed`、`ErrTerminated` → **409**；其余内部错误 → 500。
- 恢复落在暂停根上：实例根暂停时对任意子节点 `resume` 等价于恢复实例；节点只有继承暂停位时会向上找到最近的暂停根整体放行，不会出现"返回 200 但上层仍暂停"。
- 模板休眠节点（`isSuspend`）的 `resume` 是**唤醒 + 续跑**：重跑该节点动作链后继续调度「同 Step 余下 Task → 同 Stage 余下 Step → 后续 Stage」，跳过已 `Succeeded` 的节点，直到下一次挂起或实例结束才返回（同步，可能耗时较长）。
- 只接受自身 `isSuspend` 的挂起点：对由子节点派生的 `Suspended`（Stage/Step 汇总态）唤醒返回 **409**，提示改为唤醒真正的挂起子节点。

## WS 推送面

`GET /ws/events?instance=<ID>&node=<ID>&type=<Type[,Type]>&since=<RFC3339>`

- 过滤条件 AND 关系；`since` 触发断线补发，先推审计历史再推实时。
- 单写泵保证连接写安全；服务端每 30s 发一次 Ping，Ping 前刷新写截止时间；读侧 60s 未收到 pong（或任何消息）判定为半开连接并清理。慢订阅 channel 满则丢弃并计数。

## 内置执行器

- `sleep`：延时动作，供 `config/app_configs.yml` 长运行演示链路跑通并观测进度。参数 `duration`/`delay`（如 `60s`、`1500ms`）或 `seconds`（数值秒）；等待按 200ms 分段，可被取消/超时打断，并在暂停期间挂起（暂停时长不计入已等待量），返回 `slept_ms`。
- 除此之外注册表为空：业务动作由接入方实现自有 `v1.Executor` 并经 `WithRegistry` 注入；未注册动作运行时如实记为 Failed。

## 数据目录与业务/认证存储

`-data` 指向的目录同时承载引擎状态与业务数据：

| 目录 | 内容 |
| --- | --- |
| `templates/`、`instances/`、`events/` | 引擎模板（`id/apiVersion/kind/version/description/spec` + 三个时间字段）、实例（JSON）；事件审计 `events/<事件ID>.json`（一条一个文件，平铺，时间字段为 `creTime/upTime/dlvTime`） |
| `bizs/` | 业务记录，`<id>.json`，由引擎派发前的 `BizSaveFunc` 写入 |
| `auths/` | 认证记录，`<id>.json`；启动时若缺少 `admin` 则写入一条种子 |

- 启动即执行 `SeedAdminAuth`：`auths` 下没有 `name=admin` 的记录时生成 `{id: <uuid>, name: "admin", creTime, upTime, dlvTime: null}`，已存在则跳过（幂等）；
- 引擎装配了 `WithBizStore(store)` 与 `WithAuthStore(store)`；`POST /api/v1/instances` 在 `handlers.go` 的 `createInstance` 内直接实现业务规则，每次创建写一条 `bizs/<uuid>.json`：
  - `name`：暂用 `inst-<序号>`（`bizSeq` 原子自增，启动按已落库实例数续号，失败不回退、允许跳号）；
  - `auth_id`：按当前用户名真实查询 auth 存储 `SELECT id FROM auth WHERE name = $1`（文件存储与 PostgreSQL 同一条 SQL）；
  - 不写 `template_id`；`creTime/upTime` 为当前 UTC 时间，`dlvTime` 为 `null`。
- 当前登录用户暂硬编码 `admin`（`currentAuthName`）。真实业务改为解析 JWT：

```go
token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
claims, err := verifyJWT(token, jwtKey)   // 你的验签实现
name, _ := claims["name"].(string)        // JWT 里承载用户名的 claim
authID, err := resolveAuthID(r.Context(), e.AuthStore(), name)
```

  查不到用户会返回 `auth user "xxx" not found` 且不创建实例；auth 记录结构见 `internal/repository/README.md` 第 7 节。

## CLI 协议（cli/v1）

第三套协议，服务端与 HTTP、WebSocket 并存，业务实现共用同一份 mux。

**握手**

```
GET /cli HTTP/1.1
Host: 127.0.0.1:8080
Connection: Upgrade
Upgrade: cli/v1
```

```
HTTP/1.1 101 Switching Protocols
Connection: Upgrade
Upgrade: cli/v1
```

- 版本写在协议名里（`cli/v1`），不匹配返回 `426 Upgrade Required` 并回带 `Upgrade: cli/v1`；
- 缺少 `Connection: Upgrade`、或升级请求带 body，分别返回 426 / 400；
- 鉴权在 hijack **之前**执行，101 之后常规中间件不再生效；
- 只允许 `GET`，其他方法 405。

**帧格式**

```
+---------+--------+------------------+
| len(4B) | type(1B)| payload (JSON)   |
+---------+--------+------------------+
len = 1 + len(payload)，大端，单帧上限 8 MiB
```

| type | 名称 | 载荷 |
| --- | --- | --- |
| `0x01` | REQ | `{id, method, path, body}`，`path` 必须是 `/api/` 前缀 |
| `0x02` | RES | `{id, status, body?, text?}`，body 为 JSON，text 为 handler 写出的非 JSON 文本 |
| `0x03`/`0x04` | PING / PONG | 空 |
| `0x05` | ERROR | `{code, message}`，协议级错误（`unsupported_path`、`bad_frame` 等） |
| `0x06` | CLOSE | `{code, reason}` |

- 一问一答：同一时刻只有一个在途请求，回完一个才处理下一个；
- 业务 4xx/5xx **不是**协议错误，照常走 RES 帧（客户端按 HTTP 语义处理）；
- 读侧空闲 2 分钟无任何帧即断开，单请求处理上限 30s。

**实现位置**：`cmd/restapi/proto.go`（帧编解码）、`cmd/restapi/cli.go`（握手与循环）；客户端对应 `cmd/cli/proto.go`、`cmd/cli/transport.go`。由于 restapi 是 `package main`，客户端无法 import，协议编解码在两处各有一份，靠两端 `proto_test.go` 的相同黄金字节样例防漂移。

**风险（有意接受）**

- 反向代理 / CDN / 云 LB 可能剥离未知 `Upgrade` token，导致 CLI 完全不可用（REST 不受影响，可用 `curl` 顶替）；
- 必须 HTTP/1.1，HTTP/2 环境无法升级；
- 无标准工具可调试（`curl`、`wscat` 都不认），排查依赖客户端错误信息或自行拼帧；
- **无自动降级**：升级失败即命令失败，这是刻意设计，避免双栈期行为不可预期。

## 业务名（biz.name）反查约定

- **不进实例视图**：`InstanceView` / `InstanceRecord` 都不含 `name`，引擎、事件、恢复流程对它一无所知。这样同一套状态机换到没有"名称"概念的场景（设备编排、批处理）不需要裁剪字段。
- **独立接口**：`GET /api/v1/instances/{id}/name` 用实例 ID 反查 `biz`，SQL 为 `SELECT name FROM biz WHERE instance_id = $1`；查不到返回 `200` 且 `name` 为空串（不是 404），调用方自行回退。
- **唯一性约定**：`biz.name` 由业务规则生成，**约定全局唯一**（当前 `inst-<序号>`，启动按已落库实例数续号）。文件存储没有唯一约束，重复即展示歧义，由业务规则保证。
- **查询代价（已接受）**：`FileStore` 的 SELECT 没有索引，每次调用都会扫一遍 `bizs/` 下的全部 JSON。wss 页面按 tab **实时**调用（客户端侧 `nameCache` 只做本次会话去重，不落存储），tab 数量 × 轮询频率会带来可观的 IO，这是"状态机零侵入"换来的代价。
- **前端回退**：wss 页面 tab 文案为 `nameCache[id] || id`，名称返回空就显示实例 ID；完整 ID 始终放在 `title` 悬浮提示里。
- **模糊搜索**：`GET /api/v1/bizs?name=<kw>&limit=<n>` 供 wss 右栏业务面板使用，**不复用** `page/size`（实例分页与业务检索是两套语义）。
  - 匹配下推到存储：`SELECT id, instance_id, name, creTime FROM biz WHERE name ILIKE $1`，参数固定 `%kw%`，关键字为空传 `%`。`FileStore` 侧只解释首尾 `%`（`_` 与中间 `%` 按字面），`SQLStore` 侧是 PostgreSQL 完整 `ILIKE`——两侧语义差异见 `internal/repository/README.md`。
  - 排序与截断留在 handler 内存：`creTime` 倒序（零值排末尾）、同刻按 `name` 正序；`limit` 缺省 50、上限 200，数字就地写在方法内。`total` 是命中总数、`list` 是截断后的当前页，**不提供下一页**（一次最多 200 条，够定位实例即可）。
  - 响应行是 handler 内局部类型 `bizRow`（`id/instanceId/name/creTime`），不进 `v1`、也不复用 `PageResult`。

## 其他

- CORS 默认全放行（`Allow-Origin: *`，预检 204）；预留 `Authenticator` 鉴权钩子，默认放行。
- 事件总线为进程内扇出，慢订阅 channel 满即丢弃；审计历史一条一个文件（`events/<事件ID>.json`），启动回填，重启后 WS 历史可补发。多副本横向扩容需外部 MQ/DB，属后续演进。
- `Recover / Cancel / WaitInstance` 尚未纳入 `v1.Engine` 接口（历史遗留），服务端经具体引擎类型调用，本次不扩展契约。
