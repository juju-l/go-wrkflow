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

	"go-wrkflow/app/vipex.cc/wkf/v1"
	"go-wrkflow/internal/engine"
	"go-wrkflow/internal/repository"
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
	instID, _ := e.Run(tpl, nil, nil)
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
	instID, _ := e.Run(tpl, nil, nil)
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
	root := t.TempDir()
	store, err := repository.NewFileStore(root)
	if err != nil {
		t.Fatalf("new file store: %v", err)
	}
	adminID, _, err := store.SeedAdminAuth()
	if err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	bizSeq.Store(0)
	e := engine.New(engine.WithBizStore(store), engine.WithAuthStore(store))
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

	// 规则方法应落一条 biz 记录，name 为 inst-1。
	files, err := os.ReadDir(filepath.Join(root, "bizs"))
	if err != nil || len(files) != 1 {
		t.Fatalf("want 1 biz file, got %d (err=%v)", len(files), err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "bizs", files[0].Name()))
	if err != nil {
		t.Fatalf("read biz: %v", err)
	}
	var bizRec map[string]any
	if err := json.Unmarshal(raw, &bizRec); err != nil {
		t.Fatalf("decode biz: %v", err)
	}
	if bizRec["name"] != "inst-1" || bizRec["auth_id"] != adminID || bizRec["instance_id"] != resp.InstanceID {
		t.Fatalf("biz record mismatch: %v", bizRec)
	}
	if _, ok := bizRec["template_id"]; ok {
		t.Fatalf("biz record should not carry template_id: %v", bizRec)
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

func TestCreateInstance_AuthUserMissing(t *testing.T) {
	store, err := repository.NewFileStore(t.TempDir())
	if err != nil {
		t.Fatalf("new file store: %v", err)
	}
	bizSeq.Store(0)
	e := engine.New(engine.WithBizStore(store), engine.WithAuthStore(store))
	tplID := importDemoTemplate(t, e)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/instances", createInstance(e))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/instances",
		strings.NewReader(`{"templateId":"`+tplID+`"}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code == http.StatusCreated {
		t.Fatalf("should fail without seeded auth user, body=%s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "not found") {
		t.Fatalf("want not found error, body=%s", rec.Body.String())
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
	if detail.ID != v1.TemplateID(tplID) || len(detail.Spec.Stages) == 0 || detail.Kind != "Flow" {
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

// TestInstanceNameEndpoint 名称走独立接口反查 biz 记录：实例视图里不出现 name 字段，
// 没有 biz 记录时返回空名称，由前端回退显示实例 ID。
func TestInstanceNameEndpoint(t *testing.T) {
	root := t.TempDir()
	store, err := repository.NewFileStore(root)
	if err != nil {
		t.Fatalf("new file store: %v", err)
	}
	if _, _, err := store.SeedAdminAuth(); err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	bizSeq.Store(0)
	e := engine.New(engine.WithBizStore(store), engine.WithAuthStore(store))
	tplID := importDemoTemplate(t, e)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/instances", createInstance(e))
	mux.HandleFunc("GET /api/v1/instances/{id}/name", instanceName(e))
	mux.HandleFunc("GET /api/v1/instances", listInstances(e))

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/instances",
		strings.NewReader(`{"templateId":"`+tplID+`"}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		InstanceID string `json:"instanceId"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	if err := e.WaitInstance(v1.InstanceID(created.InstanceID), 5*time.Second); err != nil {
		t.Fatalf("wait: %v", err)
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/instances/"+created.InstanceID+"/name", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("name status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		InstanceID string `json:"instanceId"`
		Name       string `json:"name"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode name: %v", err)
	}
	if got.InstanceID != created.InstanceID || got.Name != "inst-1" {
		t.Fatalf("name response mismatch: %+v", got)
	}

	// 没有 biz 记录的实例：200 + 空名称。
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/instances/no-such/name", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("missing name status = %d", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode missing name: %v", err)
	}
	if got.Name != "" {
		t.Fatalf("missing name should be empty, got %q", got.Name)
	}

	// 实例视图不得携带 name 字段（保证视图对业务字段零依赖）。
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/instances?page=1&size=10", nil))
	var raw struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(raw.List) == 0 {
		t.Fatalf("list should not be empty")
	}
	if _, ok := raw.List[0]["name"]; ok {
		t.Fatalf("instance view must not carry name: %+v", raw.List[0])
	}
}
