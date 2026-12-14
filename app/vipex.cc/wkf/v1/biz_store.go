package v1

import "context"

// SQLResult 是原生 SQL 执行结果，BizStore 与 AuthStore 共用：
//   - SELECT 类语句返回 Columns/Rows，RowsAffected 取行数；
//   - DML 类语句 Rows 为空，RowsAffected 取驱动返回的受影响行数；
//   - 不做行数限制，分页由调用方在 SQL 里自带 LIMIT/OFFSET。
type SQLResult struct {
	Columns      []string
	Rows         []map[string]any
	RowsAffected int64
}

// BizStore 纯业务数据的 SQL 执行入口。
//
// 约定（风险由调用方承担，详见项目 README「业务 SQL 存取接口」）：
//   - query 只来自服务端代码，禁止把外部请求参数拼进 SQL，值必须走 args 占位（如 $1）；
//   - 不提供表名白名单与 DDL 防护，隔离依赖数据库账号与 schema 权限；
//   - 单次调用为单语句原子执行，多语句事务请封装为数据库函数后一次调用；
//   - 结果类型以驱动为准（numeric 可能是 []byte/字符串，timestamptz 为 time.Time）。
type BizStore interface {
	Run(ctx context.Context, query string, args ...any) (*SQLResult, error)
}
