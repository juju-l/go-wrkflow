package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
	"go-wrkflow/internal/engine"
)

// fakeBizStore 记录下发的 SQL 与参数，并原样返回预置行，用于验证下推条件、排序与截断。
type fakeBizStore struct {
	rows  []map[string]any
	err   error
	query string
	args  []any
}

func (f *fakeBizStore) Run(_ context.Context, query string, args ...any) (*v1.SQLResult, error) {
	f.query, f.args = query, args
	if f.err != nil {
		return nil, f.err
	}
	return &v1.SQLResult{Rows: f.rows}, nil
}

func bizMux(t *testing.T, store v1.BizStore) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/bizs", listBizs(engine.New(engine.WithBizStore(store))))
	return mux
}

func callBizs(t *testing.T, mux *http.ServeMux, query string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/bizs"+query, nil))
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body
}

func bizNames(t *testing.T, body map[string]any) []string {
	t.Helper()
	raw, _ := body["list"].([]any)
	out := make([]string, 0, len(raw))
	for _, it := range raw {
		m, _ := it.(map[string]any)
		name, _ := m["name"].(string)
		out = append(out, name)
	}
	return out
}

// 关键字下推为 `%kw%` 并走 ILIKE；命中按 creTime 倒序、零值排末尾、同刻按 name 正序。
func TestListBizs_SQLAndSort(t *testing.T) {
	older := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	newer := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	store := &fakeBizStore{rows: []map[string]any{
		{"id": "b1", "instance_id": "i1", "name": "Create-PR-Flow", "creTime": older},
		{"id": "b2", "instance_id": "i2", "name": "merge pr flow", "creTime": newer.Format(time.RFC3339)},
		{"id": "b3", "instance_id": "", "name": "无关记录", "creTime": ""},
	}}
	mux := bizMux(t, store)

	code, body := callBizs(t, mux, "?name=PR")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body=%v", code, body)
	}
	if !strings.Contains(store.query, "ILIKE $1") {
		t.Fatalf("match should be pushed down with ILIKE, query=%q", store.query)
	}
	if len(store.args) != 1 || store.args[0] != "%PR%" {
		t.Fatalf("pattern arg = %v, want [%%PR%%]", store.args)
	}
	if got := bizNames(t, body); len(got) != 3 || got[0] != "merge pr flow" || got[1] != "Create-PR-Flow" || got[2] != "无关记录" {
		t.Fatalf("sort mismatch: %v", got)
	}
	if body["total"].(float64) != 3 || body["limit"].(float64) != 50 {
		t.Fatalf("total/limit mismatch: %v", body)
	}
}

// 空关键字等同于不过滤：参数退化为 "%"。
func TestListBizs_EmptyKeywordPattern(t *testing.T) {
	store := &fakeBizStore{rows: []map[string]any{
		{"id": "b1", "instance_id": "i1", "name": "inst-1", "creTime": time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
	}}
	mux := bizMux(t, store)

	if code, body := callBizs(t, mux, "?name=%20"); code != http.StatusOK || body["total"].(float64) != 1 {
		t.Fatalf("status=%d body=%v", code, body)
	}
	if len(store.args) != 1 || store.args[0] != "%" {
		t.Fatalf("empty keyword pattern = %v, want %%", store.args)
	}
}

// limit 缺省 50、上限 200；截断只影响 list，total 保留命中总数。
func TestListBizs_Limit(t *testing.T) {
	rows := make([]map[string]any, 0, 5)
	for i := 0; i < 5; i++ {
		rows = append(rows, map[string]any{
			"id":          "b" + string(rune('1'+i)),
			"instance_id": "i" + string(rune('1'+i)),
			"name":        "flow-" + string(rune('1'+i)),
			"creTime":     time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC),
		})
	}
	mux := bizMux(t, &fakeBizStore{rows: rows})

	code, body := callBizs(t, mux, "?limit=2")
	if code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	// 倒序后为 flow-5..flow-1，截断取最新两条。
	if got := bizNames(t, body); len(got) != 2 || got[0] != "flow-5" || got[1] != "flow-4" {
		t.Fatalf("truncate mismatch: %v", got)
	}
	if body["total"].(float64) != 5 || body["limit"].(float64) != 2 {
		t.Fatalf("total/limit mismatch: %v", body)
	}

	cases := []struct {
		query string
		want  int
	}{
		{"", 50},
		{"?limit=abc", 50},
		{"?limit=0", 50},
		{"?limit=-3", 50},
		{"?limit=999", 200},
		{"?limit=7", 7},
	}
	for _, tc := range cases {
		code, body := callBizs(t, mux, tc.query)
		if code != http.StatusOK {
			t.Fatalf("%q status = %d", tc.query, code)
		}
		if body["limit"].(float64) != float64(tc.want) {
			t.Fatalf("%q limit echo = %v, want %d", tc.query, body["limit"], tc.want)
		}
	}
}

// 未配置业务存储时明确报错，而不是返回空列表掩盖问题。
func TestListBizs_NoStore(t *testing.T) {
	mux := bizMux(t, nil)
	code, body := callBizs(t, mux, "")
	if code != http.StatusInternalServerError {
		t.Fatalf("status = %d, body=%v", code, body)
	}
	if body["error"] == nil {
		t.Fatalf("expected error message, got %v", body)
	}
}

// 存储报错原样上抛。
func TestListBizs_StoreError(t *testing.T) {
	mux := bizMux(t, &fakeBizStore{err: errors.New("db down")})
	code, body := callBizs(t, mux, "")
	if code != http.StatusInternalServerError {
		t.Fatalf("status = %d, body=%v", code, body)
	}
	if body["error"] != "db down" {
		t.Fatalf("error = %v", body["error"])
	}
}
