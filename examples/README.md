# FlowTpl 示例

两份模板均通过 parser 解析与校验，可直接用 CLI 加载：

```
go run ./cmd/cli run examples/order-process.yaml
go run ./cmd/cli run examples/simple.yaml
```

| 文件 | 覆盖特性 |
|---|---|
| `order-process.yaml` | Stage→Step→Task 层级、Depends 拓扑、Before/Main/After 动作链、重试、超时、输入/输出声明、动作参数、挂起等待唤醒 |
| `simple.yaml` | 单 Stage→Step→Task 最简链路，快速验证解析与链路跑通 |

> CLI 已内置示例执行器（`hello/echo/noop/log-start/log-end/check-stock/lock-stock/reserve-coupon/create-order/ship-order`），示例模板可直接跑通；业务侧实现自己的 `Executor` 后，经 `WithRegistry` 注入替换即可。未注册的动作运行时如实记为 Failed，不影响模板解析。
