# cli 命令行入口

标准库实现，无外部依赖。

```
cli run <template.yaml>
```

读取模板 → 解析校验 → 异步拉起实例 → 订阅总线实时滚动打印节点 Running 与动作进度 → `WaitInstance` 阻塞等待编排终结 → 打印实例与节点/动作视图。
业务执行器需通过 engine 选项注册；未注册的动作如实记为 Failed。内置示例执行器（含 `sleep` 延时动作）由 `cmd/demoexec` 统一注册，供 CLI / REST / WS demo 复用。

> CLI 使用内存仓储，单次命令跑完即退出，不参与进程重启断点续跑；持久化与 `Recover()` 续跑由 REST / WS 入口（文件 JSON 仓储）提供。
