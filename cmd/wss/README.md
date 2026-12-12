# wss WebSocket 事件推送入口

基于 gorilla/websocket，默认监听 `:8081`（`-addr` 可覆盖）；`-data` 指定持久化目录（默认 `./data`），启动时 `Recover()` 续跑上次未完成的实例。

进度事件经总线推送到本入口：节点 `NodeRunning`、动作 `ActStarted/ActSucceeded/ActFailed` 与节点终态事件实时下发，供长流程中途观察当前走到哪一步。

## 启动

```
go run ./cmd/wss -addr :8081              # 只起推送服务，等待外部触发
go run ./cmd/wss -addr :8081 -demo       # 额外启动即跑一个 sleep 长运行演示实例，便于调试台观察实时进度
```

## 调试台

浏览器访问服务根路径 `http://localhost:8081/` 即进入内置 HTML 调试台（`static/index.html`，embed 打包）：可填写实例/节点/类型/补发起点，连接后实时展示事件列表、连接状态与事件计数。

## 连接

```
GET /ws/events
GET /ws/events?instance=<instanceID>&node=<nodeID>&type=<EventType[,Type]>&since=<RFC3339>
```

查询参数（多条件 AND 关系）：

- `instance`：按实例 ID 过滤；不传则全量广播。
- `node`：按节点 ID 过滤。
- `type`：事件类型，逗号分隔多个，如 `NodeSucceeded,NodeFailed`。
- `since`：RFC3339 时间戳；带该参数时先从审计历史补发该时间之后的事件，再进入实时推送（断线重连补发）。

## 消息格式

服务端向客户端推送 JSON 帧，结构对应 `v1.Event`：

```json
{
  "ID": "inst-1-1",
  "Type": "NodeSucceeded",
  "InstanceID": "inst-1",
  "NodeID": "t1",
  "ActKind": "Main",
  "Timestamp": "2026-12-10T01:40:00Z",
  "Operator": "",
  "Host": "",
  "Payload": {}
}
```

## 机制

- 每连接独立事件 channel，订阅总线；连接关闭自动退订。
- 写操作集中在单写泵，保证连接写安全；读泵仅处理关闭与 pong。
- 每 30s 发送 ping，写超时 10s。
- 跨域默认全放行（`CheckOrigin` 一律允许）。

## 鉴权钩子

预留 `Authenticator`（`func(*http.Request) error`），注入后在升级前校验；默认 `nil` 放行，不校验 token。生产环境可接入凭证 / Origin 校验。

## 待补

- 鉴权策略落地：token 校验规则、凭证来源（header / query / cookie）。
- 补发去重：客户端按事件 ID / 时间戳去重，避免补发与实时重叠。
