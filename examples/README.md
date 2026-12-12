# FlowTpl 示例

三份模板均通过 parser 解析与校验，可直接用 CLI 加载：

```
go run ./cmd/cli run examples/order-process.yaml
go run ./cmd/cli run examples/simple.yaml
go run ./cmd/cli run examples/long-running.yaml
```

| 文件 | 覆盖特性 |
|---|---|
| `order-process.yaml` | Stage→Step→Task 层级、Depends 拓扑、Before/Main/After 动作链、重试、Stage/Step/Task 三级超时、输入/输出声明、动作参数、挂起等待唤醒 |
| `simple.yaml` | 单 Stage→Step→Task 最简链路，快速验证解析与链路跑通 |
| `long-running.yaml` | 多级链路 + `sleep` 延时动作（约 3s/节点），用于观察节点 Running 与动作实时进度事件 |

> 内置示例执行器（`hello/echo/noop/log-start/log-end/check-stock/lock-stock/reserve-coupon/create-order/ship-order`）由 `cmd/demoexec` 统一注册，供 CLI / REST / WS 复用；另有 `sleep` 延时动作，支持 `duration`/`delay`（如 `3s`）或 `seconds`（数值）参数。业务侧实现自己的 `Executor` 后，经 `WithRegistry` 注入替换即可。未注册的动作运行时如实记为 Failed，不影响模板解析。
> 节点级 `timeout` 可配在 Stage / Step / Task 上，`timeout: 0` 或省略表示不限制；超时后节点置 Failed 并发布 `NodeTimeout` 事件。
