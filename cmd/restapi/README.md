# restapi 业务服务端

工作流引擎的唯一服务端进程：持有引擎、事件总线、审计与文件仓储，对外提供 REST 资源面、控制面与 WebSocket 推送端点。cli / wss 均为客户端，经本进程接入。

## 启动

```
go run ./cmd/restapi -addr :8080 -config ./config
```

- `-data`：持久化目录（默认 `./data`），实例/节点/动作/模板落盘 JSON，审计事件按实例分文件落 JSONL。
- `-config`：模板目录（默认 `./config`），启动扫描全部 `.yml/.yaml` 入库。
- 启动时 `Recover()` 续跑上次未完成的实例。

## REST 资源面

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `POST` | `/api/v1/instances` | body `{"templateId":"...","vars":{...}}`，按模板 ID 拉起实例，返回 `201 {"instanceId":"..."}`（UUID v4） |
| `GET` | `/api/v1/templates` | 模板列表 |
| `GET` | `/api/v1/templates/{id}` | 模板详情（含原始内容与结构化步骤骨架 `stages`：Stage→Step→Task），不存在 404 |
| `GET` | `/api/v1/instances?page=&size=` | 实例分页列表（含总数） |
| `GET` | `/api/v1/instances/{id}` | 实例详情（节点与动作树），不存在 404 |

## 控制面

| 方法 | 路径 | body |
| --- | --- | --- |
| `POST` | `/api/v1/instances/{id}/resume` | `{"nodeId":"..."}`，可省略/传空表示实例根 |
| `POST` | `/api/v1/instances/{id}/pause` | `{"nodeId":"..."}`，可省略/传空表示实例根 |
| `POST` | `/api/v1/instances/{id}/terminate` | `{"reason":"..."}` |

- `nodeId` 指向 Stage / Step / Task 时，作用域为该节点**及其全部后代**；省略即整个实例。
- 暂停落盘只写作用域根的 `isPause`，视图按 `ParentID` 链派生；节点级暂停不改实例状态（实例仍 `Running`），实例根暂停才置 `Suspended`。
- 暂停/恢复分别发布 `InstanceSuspended`（或 `NodePaused`）/ `NodeReleased`，并写审计 `OpPause` / `OpResume`。
- 节点不存在返回 404；对非运行中节点暂停返回 500 + `node not running`；已终态实例返回 `ErrTerminated`。

## WS 推送面

`GET /ws/events?instance=<ID>&node=<ID>&type=<Type[,Type]>&since=<RFC3339>`

- 过滤条件 AND 关系；`since` 触发断线补发，先推审计历史再推实时。
- 单写泵保证连接写安全；服务端每 30s 发一次 Ping，Ping 前刷新写截止时间；读侧 60s 未收到 pong（或任何消息）判定为半开连接并清理。慢订阅 channel 满则丢弃并计数。

## 内置执行器

- `sleep`：延时动作，供 `config/app_configs.yml` 长运行演示链路跑通并观测进度。参数 `duration`/`delay`（如 `60s`、`1500ms`）或 `seconds`（数值秒）；等待按 200ms 分段，可被取消/超时打断，并在暂停期间挂起（暂停时长不计入已等待量），返回 `slept_ms`。
- 除此之外注册表为空：业务动作由接入方实现自有 `v1.Executor` 并经 `WithRegistry` 注入；未注册动作运行时如实记为 Failed。

## 其他

- CORS 默认全放行（`Allow-Origin: *`，预检 204）；预留 `Authenticator` 鉴权钩子，默认放行。
- 事件总线为进程内扇出，慢订阅 channel 满即丢弃；审计历史落 JSONL（`events/<实例ID>.jsonl`），启动回填，重启后 WS 历史可补发。多副本横向扩容需外部 MQ/DB，属后续演进。
- `Recover / Cancel / WaitInstance` 尚未纳入 `v1.Engine` 接口（历史遗留），服务端经具体引擎类型调用，本次不扩展契约。
