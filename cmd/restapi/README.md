# restapi HTTP 入口

标准库 `net/http` 实现，无外部依赖，默认监听 `:8080`（`-addr` 可覆盖）；`-data` 指定持久化目录（默认 `./data`），启动时 `Recover()` 续跑上次未完成的实例。

接口：

- `POST /api/v1/instances` 异步触发新实例，请求体为 Flow 模板 YAML，返回 `201` 与 `{"instanceId":"..."}`；编排后台执行，调用方再经详情接口或 WS 观察进度。
- `GET /api/v1/instances?page=&size=` 实例列表（分页 + 总数）
- `GET /api/v1/instances/{id}` 实例详情（节点与动作树）

实例不存在返回 `404`，其余错误返回 `500`，响应为 JSON。

- 跨域默认全放行：`Access-Control-Allow-Origin: *`，预检 `OPTIONS` 直接返回 `204`。
- 预留 `Authenticator` 鉴权钩子，默认放行；生产环境可注入 token / 凭证校验，失败返回 `401`。
