# cli 客户端（cli/v1 协议）

纯命令行客户端，不装配引擎、总线或仓储；与 restapi 建立一条 **CLI 专用协议**连接（`Upgrade: cli/v1`），按一问一答串行收发，代替 curl / 浏览器完成查询、创建与控制操作。

## 传输协议

- 连接前先做 HTTP/1.1 升级：`GET /cli` + `Connection: Upgrade` + `Upgrade: cli/v1`；
- 升级后双方以「4 字节大端长度 + 1 字节类型 + JSON 载荷」分帧，类型为 `REQ/RES/PING/PONG/ERROR/CLOSE`；
- 同一时刻只有一个在途请求（一问一答）：`run` 的轮询也在这条连接上串行发送多个请求；
- 服务端只接受 `/api/` 路径，业务逻辑与 REST 完全相同（同一套 mux/handler）；
- **不做 HTTP 回退**：升级失败（版本不符、缺少 Upgrade 头、被代理剥离）直接报错退出，错误信息带 `server must speak cli/v1, no HTTP fallback`。

> 需要临时排查且不想用 CLI 时，仍可直接用 `curl` 调 REST 接口（服务端两套协议并存）。

## 全局参数

- `--server <url>`：restapi 基础地址，默认 `http://127.0.0.1:8080`；可置于子命令前后（如 `cli --server <url> templates ls` 或 `cli templates ls --server <url>`）。

## 子命令

```
cli templates ls                                  # 模板列表
cli templates get <id>                            # 模板详情
cli instances ls [--page N --size N]              # 实例分页列表
cli instances get <id>                            # 实例详情（节点/动作树）
cli run --template <id> [--vars k=v,...] [--timeout 5m] [--no-wait]
cli resume <id> [--node <nodeId>]                 # 恢复实例或指定节点子树
cli pause <id> [--node <nodeId>]                  # 暂停实例或指定节点子树
cli terminate <id> [--reason ...]                 # 终止实例
```

## 轮询行为

`templates ls` 每行输出 `id/kind/version/description/creTime`；`templates get` 输出 `id/apiVersion/kind/version/description` 抬头，随后把模板的 `spec` 渲染为 YAML（模板不再保存原文，命令也不再打印 content）。

`run` 创建实例后默认轮询实例详情：间隔 1s，仅打印状态发生变化的节点行；进入终态（Completed / Failed / Terminated / Suspended）后输出完整详情树。`--timeout` 控制最大等待时长，超时返回错误；`--no-wait` 只创建并返回实例 ID，不轮询。

`--node` 省略即作用于整个实例；传入 Stage/Step/Task 的 ID 时作用域为该节点及其全部后代。`<id>` 与 flag 的顺序不影响解析，`pause <id> --node t1` 与 `pause --node t1 <id>` 等价。恢复继承来的暂停位时会自动放行最近的暂停根（实例根暂停下恢复任意子节点 = 恢复实例）。对已终态节点暂停、或时机不对的恢复，服务端返回 409，cli 原样打印服务端错误文案后以非零码退出。

> cli 是客户端，必须先启动 restapi；模板由服务端扫描 `-config` 目录入库，cli 不上传本地模板文件。
