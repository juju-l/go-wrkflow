package engine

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
	"go-wrkflow/internal/repository"
	"go-wrkflow/util/id"
)

type fakeBizStore struct {
	queries []string
	args    [][]any
	err     error
	block   bool
}

func (f *fakeBizStore) Run(ctx context.Context, query string, args ...any) (*v1.SQLResult, error) {
	f.queries = append(f.queries, query)
	f.args = append(f.args, args)
	if f.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if f.err != nil {
		return nil, f.err
	}
	return &v1.SQLResult{RowsAffected: 1}, nil
}

func TestRun_SaveBizRecord(t *testing.T) {
	store := &fakeBizStore{}
	repo := repository.NewMemory()
	e := New(WithBizStore(store), WithRepository(repo))
	e.registry.Register(&fakeExec{name: "validate"})

	tpl := parseTpl(t, e, successTpl)
	vars := map[string]any{"authId": "auth-1", "name": "订单A"}
	var gotIn map[string]any

	instID, err := e.Run(tpl, func(in map[string]any) (string, []any, error) {
		gotIn = in
		v, _ := in["vars"].(map[string]any)
		return "INSERT INTO biz (id, auth_id, instance_id, name) VALUES ($1,$2,$3,$4)",
			[]any{"biz-1", v["authId"], in["instanceId"], v["name"]}, nil
	}, vars)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	wait(t, e, instID)

	if gotIn["instanceId"] != string(instID) {
		t.Fatalf("in.instanceId=%v want %s", gotIn["instanceId"], instID)
	}
	if _, ok := gotIn["templateId"]; ok {
		t.Fatalf("in should not carry templateId")
	}
	inVars, _ := gotIn["vars"].(map[string]any)
	if inVars["authId"] != "auth-1" || inVars["name"] != "订单A" {
		t.Fatalf("in.vars mismatch: %v", inVars)
	}

	if len(store.queries) != 1 {
		t.Fatalf("want 1 biz call, got %d", len(store.queries))
	}
	if got := store.args[0][2]; got != string(instID) {
		t.Fatalf("sql arg instanceId=%v want %s", got, instID)
	}

	rec, err := repo.LoadInstance(instID)
	if err != nil {
		t.Fatalf("instance should exist: %v", err)
	}
	if rec.Vars["name"] != "订单A" {
		t.Fatalf("instance vars mismatch: %v", rec.Vars)
	}
}

func TestRun_SaveBizVarsIsCopy(t *testing.T) {
	store := &fakeBizStore{}
	repo := repository.NewMemory()
	e := New(WithBizStore(store), WithRepository(repo))
	e.registry.Register(&fakeExec{name: "validate"})
	tpl := parseTpl(t, e, successTpl)
	vars := map[string]any{"name": "原值"}

	instID, err := e.Run(tpl, func(in map[string]any) (string, []any, error) {
		in["vars"].(map[string]any)["name"] = "被回调改了"
		return "INSERT INTO biz (id) VALUES ($1)", []any{"biz-1"}, nil
	}, vars)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	wait(t, e, instID)

	if vars["name"] != "原值" {
		t.Fatalf("caller vars mutated: %v", vars)
	}
	rec, err := repo.LoadInstance(instID)
	if err != nil {
		t.Fatalf("get instance: %v", err)
	}
	if rec.Vars["name"] != "原值" {
		t.Fatalf("instance vars mutated: %v", rec.Vars)
	}
}

func TestRun_SaveBizBuildError(t *testing.T) {
	store := &fakeBizStore{}
	repo := repository.NewMemory()
	e := New(WithBizStore(store), WithRepository(repo))
	tpl := parseTpl(t, e, successTpl)

	_, err := e.Run(tpl, func(map[string]any) (string, []any, error) {
		return "", nil, errors.New("rule failed")
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "rule failed") {
		t.Fatalf("want build error, got %v", err)
	}
	if len(store.queries) != 0 {
		t.Fatalf("sql should not run when build fails")
	}
	if total := instanceTotal(t, e); total != 0 {
		t.Fatalf("instance should not be saved, total=%d", total)
	}
}

func TestRun_SaveBizExecError(t *testing.T) {
	store := &fakeBizStore{err: errors.New("db down")}
	repo := repository.NewMemory()
	e := New(WithBizStore(store), WithRepository(repo))
	tpl := parseTpl(t, e, successTpl)

	_, err := e.Run(tpl, func(map[string]any) (string, []any, error) {
		return "INSERT INTO biz (id) VALUES ($1)", []any{"biz-1"}, nil
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "db down") {
		t.Fatalf("want exec error, got %v", err)
	}
	if total := instanceTotal(t, e); total != 0 {
		t.Fatalf("instance should not be saved, total=%d", total)
	}
}

func TestRun_SaveWithoutStore(t *testing.T) {
	e := New()
	tpl := parseTpl(t, e, successTpl)
	_, err := e.Run(tpl, func(map[string]any) (string, []any, error) {
		return "INSERT INTO biz (id) VALUES ($1)", []any{"biz-1"}, nil
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "biz store is not configured") {
		t.Fatalf("want missing store error, got %v", err)
	}
}

func instanceTotal(t *testing.T, e *Engine) int {
	t.Helper()
	page, err := e.ListInstances(v1.PageQuery{Page: 1, Size: 10})
	if err != nil {
		t.Fatalf("list instances: %v", err)
	}
	return page.Total
}

func TestRun_SaveBizTimeout(t *testing.T) {
	store := &fakeBizStore{block: true}
	e := New(WithBizStore(store), WithBizSaveTimeout(time.Millisecond))
	tpl := parseTpl(t, e, successTpl)

	start := time.Now()
	_, err := e.Run(tpl, func(map[string]any) (string, []any, error) {
		return "INSERT INTO biz (id) VALUES ($1)", []any{"biz-1"}, nil
	}, nil)
	if err == nil {
		t.Fatal("want timeout error")
	}
	if time.Since(start) > time.Second {
		t.Fatalf("timeout not effective, took %s", time.Since(start))
	}
}

func TestRunByTemplateID_PassesSave(t *testing.T) {
	store := &fakeBizStore{}
	e := New(WithBizStore(store))
	e.registry.Register(&fakeExec{name: "validate"})
	tpl := parseTpl(t, e, successTpl)

	// 第一次 Run 负责把模板入库，供 RunByTemplateID 读取。
	instID, err := e.Run(tpl, nil, nil)
	if err != nil {
		t.Fatalf("seed run: %v", err)
	}
	wait(t, e, instID)

	called := 0
	if _, err := e.RunByTemplateID(v1.TemplateID(tpl.Metadata.ID), func(map[string]any) (string, []any, error) {
		called++
		return "INSERT INTO biz (id) VALUES ($1)", []any{"biz-2"}, nil
	}, nil); err != nil {
		t.Fatalf("run by template id: %v", err)
	}
	if called != 1 || len(store.queries) != 1 {
		t.Fatalf("save callback not propagated: called=%d store=%d", called, len(store.queries))
	}
}

func TestRun_SaveBizToFileStore(t *testing.T) {
	root := t.TempDir()
	store, err := repository.NewFileStore(root)
	if err != nil {
		t.Fatalf("new file store: %v", err)
	}
	e := New(WithBizStore(store))
	e.registry.Register(&fakeExec{name: "validate"})
	tpl := parseTpl(t, e, successTpl)

	now := time.Now().UTC()
	instID, err := e.Run(tpl, func(in map[string]any) (string, []any, error) {
		v := in["vars"].(map[string]any)
		return `INSERT INTO biz (id, auth_id, instance_id, name, creTime, upTime, dlvTime)
		        VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			[]any{id.New(), v["authId"], in["instanceId"], v["name"], now, now, nil}, nil
	}, map[string]any{"authId": "auth-1", "name": "订单A"})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	wait(t, e, instID)

	entries, err := os.ReadDir(filepath.Join(root, "bizs"))
	if err != nil {
		t.Fatalf("read bizs: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("want 1 biz file, got %d", len(entries))
	}
	data, err := os.ReadFile(filepath.Join(root, "bizs", entries[0].Name()))
	if err != nil {
		t.Fatalf("read biz record: %v", err)
	}
	var rec map[string]any
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if rec["instance_id"] != string(instID) || rec["name"] != "订单A" || rec["auth_id"] != "auth-1" {
		t.Fatalf("biz record mismatch: %v", rec)
	}
	if _, ok := rec["template_id"]; ok {
		t.Fatalf("record should not carry template_id: %v", rec)
	}
}
