package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
	"vipex.cc/wkf/internal/engine"
)

const demoYaml = `
apiVersion: v1
kind: Flow
metadata:
  id: flow-demo
  description: 演示
  version: 1.0.0
spec:
  stages:
    - id: s1
      steps:
        - id: st1
          tasks:
            - id: t1
              action:
                - name: noop
`

// importDemoTemplate 把 demoYaml 写入临时目录并导入引擎仓储，返回模板 ID。
func importDemoTemplate(t *testing.T, e *engine.Engine) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "flow.yaml"), []byte(demoYaml), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.ImportTemplateDir(dir); err != nil {
		t.Fatal(err)
	}
	return "flow-demo"
}

func newMux() http.Handler {
	e := engine.New()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/instances", listInstances(e))
	mux.HandleFunc("GET /api/v1/instances/{id}", getInstance(e))
	return mux
}

func TestListInstances(t *testing.T) {
	e := engine.New()
	tpl, err := e.ParseTemplate(strings.NewReader(demoYaml))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	instID, _ := e.Run(tpl, nil)
	if err := e.WaitInstance(instID, 5*time.Second); err != nil {
		t.Fatalf("wait: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/instances", listInstances(e))

	req := httptest.NewRequest("GET", "/api/v1/instances?page=1&size=10", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var page v1.PageResult
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if page.Total != 1 || len(page.List) != 1 {
		t.Fatalf("list mismatch: %+v", page)
	}
}

func TestGetInstanceNotFound(t *testing.T) {
	mux := newMux()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/instances/00000000-0000-4000-8000-000000000099", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
}

func TestGetInstanceOK(t *testing.T) {
	e := engine.New()
	tpl, _ := e.ParseTemplate(strings.NewReader(demoYaml))
	instID, _ := e.Run(tpl, nil)
	if err := e.WaitInstance(instID, 5*time.Second); err != nil {
		t.Fatalf("wait: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/instances/{id}", getInstance(e))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/instances/"+string(instID), nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var detail v1.InstanceDetailView
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if detail.ID != instID || len(detail.Nodes) == 0 {
		t.Fatalf("detail mismatch: %+v", detail)
	}
}

func TestCreateInstance(t *testing.T) {
	e := engine.New()
	tplID := importDemoTemplate(t, e)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/instances", createInstance(e))

	body := `{"templateId":"` + tplID + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/instances", strings.NewReader(body))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		InstanceID string `json:"instanceId"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.InstanceID == "" {
		t.Fatal("instanceId should not be empty")
	}
	if err := e.WaitInstance(v1.InstanceID(resp.InstanceID), 5*time.Second); err != nil {
		t.Fatalf("wait: %v", err)
	}
}

func TestCreateInstance_MissingTemplateID(t *testing.T) {
	e := engine.New()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/instances", createInstance(e))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/instances", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
}

func TestListTemplates(t *testing.T) {
	e := engine.New()
	tplID := importDemoTemplate(t, e)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/templates", listTemplates(e))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/templates", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var list []v1.TemplateView
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(list) != 1 || list[0].ID != v1.TemplateID(tplID) {
		t.Fatalf("template list mismatch: %+v", list)
	}
}

func TestGetTemplateOK(t *testing.T) {
	e := engine.New()
	tplID := importDemoTemplate(t, e)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/templates/{id}", getTemplate(e))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/templates/"+tplID, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var detail v1.TemplateDetailView
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if detail.ID != v1.TemplateID(tplID) || detail.Content == "" {
		t.Fatalf("template detail mismatch: %+v", detail)
	}
}

func TestGetTemplateNotFound(t *testing.T) {
	e := engine.New()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/templates/{id}", getTemplate(e))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/templates/nope", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
}

func TestAuthReject(t *testing.T) {
	e := engine.New()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/instances", listInstances(e))
	h := authMiddleware(func(r *http.Request) error { return errors.New("deny") }, mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/instances", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestCORSHeaders(t *testing.T) {
	h := cors(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))

	req := httptest.NewRequest(http.MethodOptions, "/api/v1/instances", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("allow-origin = %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}
	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d, want 204", rec.Code)
	}
}
