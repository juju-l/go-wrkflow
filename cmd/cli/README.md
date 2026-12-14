# cli REST 客户端

纯命令行客户端，不装配引擎、总线或仓储；经 HTTP 调用 restapi 服务端，代替 curl / 浏览器完成查询、创建与控制操作。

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

`run` 创建实例后默认轮询实例详情：间隔 1s，仅打印状态发生变化的节点行；进入终态（Completed / Failed / Terminated / Suspended）后输出完整详情树。`--timeout` 控制最大等待时长，超时返回错误；`--no-wait` 只创建并返回实例 ID，不轮询。

`--node` 省略即作用于整个实例；传入 Stage/Step/Task 的 ID 时作用域为该节点及其全部后代。

> cli 是客户端，必须先启动 restapi；模板由服务端扫描 `-config` 目录入库，cli 不上传本地模板文件。
