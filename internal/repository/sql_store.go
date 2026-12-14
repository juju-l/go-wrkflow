package repository

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"go-wrkflow/app/vipex.cc/wkf/v1"
)

// SQLStore 原生 SQL 执行器的参考实现：只负责把调用方的 SQL 跑在给定连接池上。
// 同一实现同时满足 v1.BizStore 与 v1.AuthStore；两个接口建议各自持有独立实例（独立库/独立账号）。
//
// 边界：不做表名白名单、不做 DDL 拦截、不做事务编排——隔离与安全靠数据库账号与 schema 权限。
type SQLStore struct {
	db *sql.DB
}

var (
	_ v1.BizStore  = (*SQLStore)(nil)
	_ v1.AuthStore = (*SQLStore)(nil)
)

// NewSQLStore 基于调用方给定的连接池构造执行器；db 为 nil 时 Run 直接报错。
func NewSQLStore(db *sql.DB) *SQLStore { return &SQLStore{db: db} }

// Run 执行一条 SQL：返回结果集的语句走 Query，其余走 Exec 拿受影响行数。
func (s *SQLStore) Run(ctx context.Context, query string, args ...any) (*v1.SQLResult, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("sql store: nil db")
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, fmt.Errorf("sql store: empty query")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if returnsRows(q) {
		return s.queryRows(ctx, q, args)
	}
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("sql store: exec: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		// 驱动不支持受影响行数时不算失败，业务按 0 处理即可。
		affected = 0
	}
	return &v1.SQLResult{RowsAffected: affected}, nil
}

// queryRows 扫描结果集为 []map[string]any；行数由调用方的 LIMIT 控制。
func (s *SQLStore) queryRows(ctx context.Context, q string, args []any) (*v1.SQLResult, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("sql store: query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	cols, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("sql store: columns: %w", err)
	}
	out := &v1.SQLResult{Columns: cols, Rows: make([]map[string]any, 0, 16)}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}

	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return nil, fmt.Errorf("sql store: scan: %w", err)
		}
		line := make(map[string]any, len(cols))
		for i, c := range cols {
			line[c] = normalizeValue(vals[i])
		}
		out.Rows = append(out.Rows, line)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sql store: rows: %w", err)
	}
	out.RowsAffected = int64(len(out.Rows))
	return out, nil
}

// normalizeValue 把驱动返回的字节切片转成字符串，其余类型原样透出。
func normalizeValue(v any) any {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return v
}

// returnsRows 判断语句是否需要读结果集：
//   - SELECT / WITH / VALUES / TABLE / SHOW / EXPLAIN / CALL 等以首关键字判定；
//   - 含 RETURNING 的 DML 也按读结果处理（此时 RowsAffected 取返回行数）。
func returnsRows(q string) bool {
	s := stripLeadingComments(strings.ToLower(strings.TrimSpace(q)))
	if s == "" {
		return false
	}
	head := s
	if i := strings.IndexAny(head, " \t\r\n("); i >= 0 {
		head = head[:i]
	}
	switch head {
	case "select", "with", "values", "table", "show", "explain", "call", "describe":
		return true
	}
	return strings.Contains(s, " returning ")
}

// stripLeadingComments 去掉行首的空格、-- 行注释与 /* */ 块注释，便于取首个关键字。
func stripLeadingComments(s string) string {
	for {
		s = strings.TrimSpace(s)
		switch {
		case strings.HasPrefix(s, "--"):
			if i := strings.IndexByte(s, '\n'); i >= 0 {
				s = s[i+1:]
				continue
			}
			return ""
		case strings.HasPrefix(s, "/*"):
			if i := strings.Index(s, "*/"); i >= 0 {
				s = s[i+2:]
				continue
			}
			return ""
		default:
			return s
		}
	}
}
