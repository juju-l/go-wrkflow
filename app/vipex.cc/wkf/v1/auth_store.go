package v1

import "context"

// AuthStore 认证相关数据的 SQL 执行入口，与 BizStore 语义隔离、实例独立：
// 认证库通常单独部署/单独账号，不应复用业务连接池。
//
// 约定与风险同 BizStore（详见项目 README「业务 SQL 存取接口」）：
//   - query 只来自服务端代码，值一律用 args 占位；
//   - 单次调用为单语句原子执行；
//   - 返回值复用 SQLResult。
type AuthStore interface {
	Run(ctx context.Context, query string, args ...any) (*SQLResult, error)
}
