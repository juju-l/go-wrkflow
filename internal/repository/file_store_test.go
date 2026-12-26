package repository

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
)

const insertBizSQL = `INSERT INTO biz (id, auth_id, instance_id, name, creTime, upTime, dlvTime)
        VALUES ($1, $2, $3, $4, $5, $6, $7)`

func newTempStore(t *testing.T) (*FileStore, string) {
	t.Helper()
	root := t.TempDir()
	s, err := NewFileStore(root)
	if err != nil {
		t.Fatalf("new file store: %v", err)
	}
	for _, d := range []string{dirBiz, dirAuth} {
		if fi, err := os.Stat(filepath.Join(root, d)); err != nil || !fi.IsDir() {
			t.Fatalf("dir %s not created: %v", d, err)
		}
	}
	return s, root
}

func TestFileStore_InsertBizWritesJSON(t *testing.T) {
	s, root := newTempStore(t)
	now := time.Date(2026, 12, 15, 2, 0, 0, 0, time.UTC)

	res, err := s.Run(context.Background(), insertBizSQL,
		"biz-1", "auth-1", "inst-1", "订单A", now, now, nil)
	if err != nil {
		t.Fatalf("insert: %v", err)
	}
	if res.RowsAffected != 1 || len(res.Rows) != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}

	data, err := os.ReadFile(filepath.Join(root, dirBiz, "biz-1.json"))
	if err != nil {
		t.Fatalf("read record: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got["id"] != "biz-1" || got["auth_id"] != "auth-1" || got["instance_id"] != "inst-1" {
		t.Fatalf("id columns mismatch: %v", got)
	}
	if got["name"] != "订单A" {
		t.Fatalf("payload mismatch: %v", got)
	}
	if got["creTime"] != "2026-12-15T02:00:00Z" || got["upTime"] != "2026-12-15T02:00:00Z" {
		t.Fatalf("time format mismatch: %v", got)
	}
	if v, ok := got["dlvTime"]; !ok || v != nil {
		t.Fatalf("dlvTime should stay null, got %v", got["dlvTime"])
	}
	// 按 SQL 列顺序落盘，便于 diff 与人工排查。
	raw := string(data)
	if strings.Index(raw, `"id"`) > strings.Index(raw, `"auth_id"`) {
		t.Fatalf("columns not in sql order: %s", raw)
	}
	if left, _ := filepath.Glob(filepath.Join(root, dirBiz, ".tmp-*")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

func TestFileStore_InsertOverwritesSameID(t *testing.T) {
	s, root := newTempStore(t)
	now := time.Now().UTC()
	run := func(name string) {
		t.Helper()
		if _, err := s.Run(context.Background(), insertBizSQL,
			"biz-1", "auth-1", "inst-1", name, now, now, nil); err != nil {
			t.Fatalf("insert %s: %v", name, err)
		}
	}
	run("第一版")
	run("第二版")

	entries, err := os.ReadDir(filepath.Join(root, dirBiz))
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("want 1 file, got %d", len(entries))
	}
	data, _ := os.ReadFile(filepath.Join(root, dirBiz, "biz-1.json"))
	if !strings.Contains(string(data), "第二版") {
		t.Fatalf("record not overwritten: %s", data)
	}
}

func TestFileStore_InsertWithCommentAndLiterals(t *testing.T) {
	s, root := newTempStore(t)
	q := `-- 业务落库
	INSERT INTO "biz" (id, auth_id, instance_id, name, creTime, upTime, dlvTime)
	VALUES ('biz-2', 'auth-1', 'inst-2', 'it''s ok', NULL, NULL, NULL);`
	if _, err := s.Run(context.Background(), q); err != nil {
		t.Fatalf("insert with literals: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(root, dirBiz, "biz-2.json"))
	if !strings.Contains(string(data), `it's ok`) {
		t.Fatalf("escaped literal mismatch: %s", data)
	}
}

func TestFileStore_Unsupported(t *testing.T) {
	s, _ := newTempStore(t)
	ctx := context.Background()
	cases := []struct {
		name  string
		query string
		want  error
	}{
		{"auth insert", "INSERT INTO auth (id, name) VALUES ($1, $2)", v1.ErrNotImplemented},
		{"update", "UPDATE biz SET name = $1 WHERE id = $2", nil},
		{"delete", "DELETE FROM biz WHERE id = $1", nil},
		{"unknown table", "INSERT INTO users (id) VALUES ($1)", nil},
		{"empty", "   ", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := s.Run(ctx, c.query, "x", "y")
			if err == nil {
				t.Fatalf("want error for %q", c.query)
			}
			if c.want != nil && !errors.Is(err, c.want) {
				t.Fatalf("want %v, got %v", c.want, err)
			}
		})
	}
}

func TestFileStore_InvalidInsert(t *testing.T) {
	s, _ := newTempStore(t)
	ctx := context.Background()
	cases := []struct {
		name  string
		query string
		args  []any
	}{
		{"no column list", "INSERT INTO biz VALUES ($1)", []any{"a"}},
		{"bad placeholder", "INSERT INTO biz (id) VALUES ($2)", []any{"a"}},
		{"column mismatch", "INSERT INTO biz (id, name) VALUES ($1)", []any{"a"}},
		{"missing id", "INSERT INTO biz (name) VALUES ($1)", []any{"a"}},
		{"unsafe id", "INSERT INTO biz (id) VALUES ($1)", []any{"../evil"}},
		{"unterminated quote", "INSERT INTO biz (id, name) VALUES ($1, 'oops)", []any{"a"}},
		{"now() unsupported", "INSERT INTO biz (id, creTime) VALUES ($1, now())", []any{"a"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := s.Run(ctx, c.query, c.args...); err == nil {
				t.Fatalf("want error for %q", c.query)
			}
		})
	}
}

func TestFileStore_ContextCanceled(t *testing.T) {
	s, _ := newTempStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Run(ctx, insertBizSQL, "biz-1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

func TestFileStore_SeedAdminAuthIdempotent(t *testing.T) {
	s, root := newTempStore(t)

	seedID, created, err := s.SeedAdminAuth()
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	if !created || seedID == "" {
		t.Fatalf("first seed should create: id=%q created=%v", seedID, created)
	}
	if againID, created2, err := s.SeedAdminAuth(); err != nil || created2 || againID != seedID {
		t.Fatalf("second seed should reuse %q: id=%q created=%v err=%v", seedID, againID, created2, err)
	}

	entries, err := os.ReadDir(filepath.Join(root, dirAuth))
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != seedID+".json" {
		t.Fatalf("want single %s.json, got %v", seedID, entries)
	}

	data, err := os.ReadFile(filepath.Join(root, dirAuth, entries[0].Name()))
	if err != nil {
		t.Fatalf("read seed: %v", err)
	}
	var rec AuthRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatalf("unmarshal seed: %v", err)
	}
	if rec.ID != seedID || rec.Name != "admin" {
		t.Fatalf("seed content mismatch: %+v", rec)
	}
	if rec.CreTime.IsZero() || rec.UpTime.IsZero() || rec.DlvTime != nil {
		t.Fatalf("seed time fields mismatch: %+v", rec)
	}
	if !strings.Contains(string(data), `"dlvTime": null`) {
		t.Fatalf("dlvTime should serialize as null: %s", data)
	}
}

func TestFileStore_SeedSkipsExistingAdmin(t *testing.T) {
	s, root := newTempStore(t)
	now := time.Now().UTC()
	existing := AuthRecord{ID: "auth-admin", Name: "admin", CreTime: now, UpTime: now}
	raw, _ := json.Marshal(existing)
	if err := os.WriteFile(filepath.Join(root, dirAuth, "auth-admin.json"), raw, 0o644); err != nil {
		t.Fatalf("prepare existing: %v", err)
	}
	if id, created, err := s.SeedAdminAuth(); err != nil || created || id != "auth-admin" {
		t.Fatalf("should reuse existing admin: id=%q created=%v err=%v", id, created, err)
	}
}

func TestFileStore_SelectBizILike(t *testing.T) {
	s, _ := newTempStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
	for _, rec := range []struct{ id, name string }{
		{"biz-1", "Create-PR-Flow"},
		{"biz-2", "merge pr flow"},
		{"biz-3", "Release-Pipeline_v2"},
	} {
		if _, err := s.Run(ctx, insertBizSQL, rec.id, "auth-1", "inst-"+rec.id, rec.name, now, now, nil); err != nil {
			t.Fatalf("insert %s: %v", rec.id, err)
		}
	}

	// 两端 %：大小写不敏感包含匹配。
	res, err := s.Run(ctx, "SELECT id, name FROM biz WHERE name ILIKE $1", "%PR%")
	if err != nil {
		t.Fatalf("ilike contains: %v", err)
	}
	if res.RowsAffected != 2 {
		t.Fatalf("want 2 rows for %%PR%%, got %d (%+v)", res.RowsAffected, res.Rows)
	}

	// 仅尾部 %：前缀匹配。
	res, err = s.Run(ctx, "SELECT id FROM biz WHERE name ILIKE $1", "create%")
	if err != nil || res.RowsAffected != 1 || res.Rows[0]["id"] != "biz-1" {
		t.Fatalf("ilike prefix mismatch: %+v err=%v", res, err)
	}

	// 仅一个 %：不过滤，返回全部。
	res, err = s.Run(ctx, "SELECT id FROM biz WHERE name ILIKE $1", "%")
	if err != nil || res.RowsAffected != 3 {
		t.Fatalf("ilike all mismatch: rows=%d err=%v", res.RowsAffected, err)
	}

	// 无 % 时按等值（大小写不敏感）；`_` 不做单字符通配，按字面处理。
	if res, err = s.Run(ctx, "SELECT id FROM biz WHERE name ILIKE $1", "release-pipeline_v2"); err != nil || res.RowsAffected != 1 {
		t.Fatalf("ilike exact mismatch: %+v err=%v", res, err)
	}
	if res, err = s.Run(ctx, "SELECT id FROM biz WHERE name ILIKE $1", "%pipeline?v2%"); err != nil || res.RowsAffected != 0 {
		t.Fatalf("`_` must be literal: %+v err=%v", res, err)
	}

	// 等值条件与非字符串列仍走原路径；不支持的算子继续报错。
	if _, err := s.Run(ctx, "SELECT id FROM biz WHERE instance_id = $1", "inst-biz-2"); err != nil {
		t.Fatalf("equality on biz: %v", err)
	}
	if _, err := s.Run(ctx, "SELECT id FROM biz WHERE name ~ $1", "pr"); err == nil {
		t.Fatal("want error for unsupported operator")
	}
}

func TestFileStore_SelectAuthByName(t *testing.T) {
	s, _ := newTempStore(t)
	adminID, _, err := s.SeedAdminAuth()
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	ctx := context.Background()

	res, err := s.Run(ctx, "SELECT id, name FROM auth WHERE name = $1", "admin")
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if res.RowsAffected != 1 || len(res.Rows) != 1 {
		t.Fatalf("want 1 row, got %+v", res)
	}
	if len(res.Columns) != 2 || res.Columns[0] != "id" || res.Columns[1] != "name" {
		t.Fatalf("columns should follow sql order: %v", res.Columns)
	}
	if res.Rows[0]["id"] != adminID || res.Rows[0]["name"] != "admin" {
		t.Fatalf("row mismatch: %v", res.Rows[0])
	}

	// 字面量条件与 * 投影
	res, err = s.Run(ctx, "SELECT * FROM auths WHERE name = 'admin'")
	if err != nil {
		t.Fatalf("select literal: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["id"] != adminID {
		t.Fatalf("star select mismatch: %+v", res)
	}

	// 查不到返回空结果，不报错
	res, err = s.Run(ctx, "SELECT id FROM auth WHERE name = $1", "nobody")
	if err != nil || res.RowsAffected != 0 {
		t.Fatalf("want empty result, got %+v err=%v", res, err)
	}

	// 不支持的操作符/语句
	if _, err := s.Run(ctx, "SELECT id FROM auth WHERE name > $1", "admin"); err == nil {
		t.Fatal("want error for unsupported operator")
	}
	if _, err := s.Run(ctx, "SELECT id FROM auth"); err != nil {
		t.Fatalf("select without where should work: %v", err)
	}
}
