package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
)

// ---- 极简 stub 驱动：不引入外部依赖，用来验证查询/执行两条路径与行数截断 ----

type stubDriver struct{}

func (stubDriver) Open(string) (driver.Conn, error) { return stubConn{}, nil }

type stubConn struct{}

func (stubConn) Prepare(query string) (driver.Stmt, error) { return stubStmt{query: query}, nil }
func (stubConn) Close() error                              { return nil }
func (stubConn) Begin() (driver.Tx, error)                 { return nil, errors.New("tx unsupported") }

type stubStmt struct{ query string }

func (s stubStmt) Close() error  { return nil }
func (s stubStmt) NumInput() int { return -1 }
func (s stubStmt) Exec([]driver.Value) (driver.Result, error) {
	if strings.Contains(s.query, "boom") {
		return nil, errors.New("boom")
	}
	return driver.RowsAffected(3), nil
}
func (s stubStmt) Query([]driver.Value) (driver.Rows, error) {
	if strings.Contains(s.query, "boom") {
		return nil, errors.New("boom")
	}
	return &stubRows{
		cols: []string{"id", "name", "raw"},
		data: [][]driver.Value{
			{int64(1), "alice", []byte("b1")},
			{int64(2), "bob", nil},
		},
	}, nil
}

type stubRows struct {
	cols []string
	data [][]driver.Value
	i    int
}

func (r *stubRows) Columns() []string { return r.cols }
func (r *stubRows) Close() error      { return nil }
func (r *stubRows) Next(dest []driver.Value) error {
	if r.i >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.i])
	r.i++
	return nil
}

func newStubStore(t *testing.T) *SQLStore {
	t.Helper()
	if !driverRegistered {
		sql.Register("stubstore", stubDriver{})
		driverRegistered = true
	}
	db, err := sql.Open("stubstore", "")
	if err != nil {
		t.Fatalf("open stub db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return NewSQLStore(db)
}

var driverRegistered bool

func TestSQLStore_QueryRows(t *testing.T) {
	s := newStubStore(t)
	res, err := s.Run(context.Background(), "SELECT id, name, raw FROM t WHERE id > $1", 0)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if got, want := len(res.Columns), 3; got != want {
		t.Fatalf("columns = %d, want %d", got, want)
	}
	if got, want := len(res.Rows), 2; got != want {
		t.Fatalf("rows = %d, want %d", got, want)
	}
	if res.Rows[0]["name"] != "alice" {
		t.Fatalf("row0 name = %v", res.Rows[0]["name"])
	}
	// []byte 统一转字符串，避免业务侧类型断言踩坑。
	if res.Rows[0]["raw"] != "b1" {
		t.Fatalf("raw = %v, want string b1", res.Rows[0]["raw"])
	}
	if res.Rows[1]["raw"] != nil {
		t.Fatalf("nil should stay nil, got %v", res.Rows[1]["raw"])
	}
	if res.RowsAffected != 2 {
		t.Fatalf("affected=%d, want 2", res.RowsAffected)
	}
}

func TestSQLStore_Exec(t *testing.T) {
	s := newStubStore(t)
	res, err := s.Run(context.Background(), "UPDATE t SET name = $1 WHERE id = $2", "x", 1)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Rows != nil || res.RowsAffected != 3 {
		t.Fatalf("exec result mismatch: %+v", res)
	}
}

func TestSQLStore_Errors(t *testing.T) {
	if _, err := NewSQLStore(nil).Run(context.Background(), "select 1"); err == nil {
		t.Fatal("nil db should fail")
	}
	s := newStubStore(t)
	if _, err := s.Run(context.Background(), "   "); err == nil {
		t.Fatal("empty query should fail")
	}
	if _, err := s.Run(context.Background(), "select boom"); err == nil {
		t.Fatal("driver error should surface")
	}
	if _, err := s.Run(context.Background(), "update boom set a=1"); err == nil {
		t.Fatal("driver error should surface on exec")
	}
}

func TestReturnsRows(t *testing.T) {
	cases := map[string]bool{
		"SELECT 1":          true,
		"  select * from t": true,
		"-- 注释\nSELECT 1":   true,
		"/* c */ with x as (select 1) select * from x": true,
		"VALUES (1)":       true,
		"TABLE biz_order":  true,
		"EXPLAIN SELECT 1": true,
		"INSERT INTO t(a) VALUES(1) RETURNING id": true,
		"INSERT INTO t(a) VALUES(1)":              false,
		"UPDATE t SET a=1":                        false,
		"DELETE FROM t":                           false,
		"":                                        false,
	}
	for q, want := range cases {
		if got := returnsRows(q); got != want {
			t.Fatalf("returnsRows(%q) = %v, want %v", q, got, want)
		}
	}
}
