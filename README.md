# go-wrkflow

Go 生产级工作流引擎。分层：`app/vipex.cc/wkf/v1` 只放模型、契约接口、记录结构与横切抽象（不含实现）；`internal` 承载全部实现。

## Module

```
module vipex.cc/wkf
go 1.23
```

v1 包导入路径：`vipex.cc/wkf/app/vipex.cc/wkf/v1`

## 目录结构

```
go-wrkflow/
├── app/vipex.cc/wkf/
│   ├── v1/            模型 · 契约 · 记录仓储 · 视图 · 横切接口
│   ├── v2/ v3/        后续版本占位
│   └── openapiv3.yml
├── internal/
│   ├── parser/        模板解析与校验
│   ├── executor/      执行器注册表
│   ├── repository/    仓储内存占位实现
│   ├── eventbus/      全量订阅事件总线
│   ├── audit/         操作审计记录与查询
│   ├── logger/       结构化日志
│   ├── runtime/      实例运行时临时态
│   ├── engine/       核心调度器（装配上述依赖）
│   └── scheduler/     调度器占位（定时/延迟/周期触发，待落地）
├── cmd/
│   ├── cli/           命令行入口
│   ├── restapi/       HTTP 入口
│   └── wss/           WebSocket 订阅入口
├── config/ docs/ util/
├── entry.go
└── go.mod
```

## 分层约定

- **Record**：给仓储实现者（持久化/运行态出入参），可变。
- **View**：给 Engine 调用者（cli/restapi/wss/业务方），只读投影；`Record → View` 映射由 internal 完成。
- **横切**：EventBus / AuditLogger / Logger 契约在 v1，实现在 internal。

## 状态枚举

- 实例：Running / Suspended / Completed / Failed / Terminated（无 Pending）
- 节点：Pending / WaitingDepends / Running / Succeeded / Failed / Skipped / Suspended
- 动作：Pending / Running / Succeeded / Failed / Skipped
- 动作类别：Before / Main / After

## 测试与手工验证

### 自动化测试

```
go vet ./...
go build ./...
go test ./...
```

各入口单测覆盖：

- `cmd/restapi`：实例列表、详情、404、鉴权拒绝、CORS 预检头。
- `cmd/wss`：全量广播、实例/类型过滤、断线补发、鉴权拒绝、调试页。
- `internal/engine`：成功路径、依赖跳过、挂起恢复、终止、动作/节点超时、Stage 挂起、Stage 恢复子树、跨节点输出。
- `internal/parser` `executor` `repository` `audit` `eventbus`：解析校验、注册表、仓储过滤分页、审计过滤、慢订阅丢弃。

### CLI 手工验证

```
go run ./cmd/cli run examples/simple.yaml
go run ./cmd/cli run examples/order-process.yaml
```

### restapi 手工验证

```
go run ./cmd/restapi -addr :8080
```

- 列表：`GET http://localhost:8080/api/v1/instances?page=1&size=10`
- 详情：`GET http://localhost:8080/api/v1/instances/{id}`
- 浏览器或 curl 直接访问即可；CORS 默认全放行。

### wss 手工验证

```
go run ./cmd/wss -addr :8081
```

- 浏览器打开 `http://localhost:8081/` 即进入内置 HTML 调试台，填写实例/节点/类型/补发起点后连接，事件实时列表展示。
- 直连 WS：`ws://localhost:8081/ws/events?instance=<ID>&node=<ID>&type=<Type[,Type]>&since=<RFC3339>`。

## 待落地顺序

1. parser：yaml.v3 解析 + 层级/必填/依赖校验
2. executor：注册表与更名映射同步
3. repository：内存实现补全，再接具体后端
4. engine：实例创建、节点/动作编排、挂起/恢复/终止、事件双发、Record→View 投影
5. eventbus / audit / logger：慢订阅、过滤、日志后端细化
6. scheduler：计划模型 → 持久化/防重 → 调度器
