package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDebugPage(t *testing.T) {
	data, err := page.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(data)
	})
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !contains(ct, "text/html") {
		t.Fatalf("content-type = %q", ct)
	}
	body := rec.Body.String()
	if !contains(body, "wrkflow") {
		t.Fatal("debug page body missing title")
	}
	// 三栏比例与右栏业务面板：搜索框、独立滚动列表、页脚恢复按钮均需在位。
	for _, want := range []string{
		`calc(15.5% - 4px)`,
		`calc(63% - 16px)`,
		`calc(21.5% - 4px)`,
		`id="bizSearch"`,
		`id="bizList"`,
		`id="bizResume"`,
		`/api/v1/bizs?name=`,
		`function fitName`,
		`function resumeLive`,
		`function nodeAction`,
		`function ctrlLabel`,
		`wake: "唤醒"`,
	} {
		if !contains(body, want) {
			t.Fatalf("debug page missing %q", want)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
