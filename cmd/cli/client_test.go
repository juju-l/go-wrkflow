package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
)

// newMockServer 起一个只服务 cli 协议的测试服务器：握手后把请求帧还原成
// HTTP 请求交给 h，再把响应包成 RES 帧。客户端侧因此按真实协议被测。
func newMockServer(t *testing.T, h http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	api := http.NewServeMux()
	api.HandleFunc("/", h)
	ts := httptest.NewServer(cliTestServer(api))
	t.Cleanup(ts.Close)
	c := NewClient(ts.URL)
	t.Cleanup(c.Close)
	return c, ts
}

// cliTestServer 是测试用的协议服务端实现（与 restapi 的 cliEndpoint 独立，
// 避免测试依赖被测实现本身）。
func cliTestServer(api http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), CLIUpgradeToken) {
			w.Header().Set("Upgrade", CLIUpgradeToken)
			http.Error(w, "cli protocol required", http.StatusUpgradeRequired)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "no hijack", http.StatusInternalServerError)
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		if _, err := rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: " + CLIUpgradeToken + "\r\n\r\n"); err != nil {
			return
		}
		if err := rw.Flush(); err != nil {
			return
		}
		br := bufio.NewReader(rw)
		for {
			typ, payload, err := readCLIFrame(br)
			if err != nil {
				return
			}
			switch typ {
			case cliFrameClose:
				return
			case cliFramePing:
				if err := writeCLIFrame(rw, cliFramePong, nil); err != nil {
					return
				}
			case cliFrameRequest:
				var req cliRequest
				if err := json.Unmarshal(payload, &req); err != nil {
					return
				}
				httpReq := httptest.NewRequest(req.Method, req.Path, bytes.NewReader(req.Body))
				rec := httptest.NewRecorder()
				api.ServeHTTP(rec, httpReq)
				body := rec.Body.Bytes()
				res := cliResponse{ID: req.ID, Status: rec.Code}
				if len(body) > 0 {
					if json.Valid(body) {
						res.Body = body
					} else {
						res.Text = string(body)
					}
				}
				if err := writeCLIMessage(rw, cliFrameResponse, res); err != nil {
					return
				}
			}
			if err := rw.Flush(); err != nil {
				return
			}
		}
	})
}

func TestCreateInstance(t *testing.T) {
	c, ts := newMockServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/instances" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var req struct {
			TemplateID string         `json:"templateId"`
			Vars       map[string]any `json:"vars"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.TemplateID != "tpl-1" {
			t.Errorf("templateId = %q", req.TemplateID)
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"instanceId": "inst-1"})
	})
	defer ts.Close()

	id, err := c.CreateInstance("tpl-1", map[string]any{"k": "v"})
	if err != nil {
		t.Fatal(err)
	}
	if id != "inst-1" {
		t.Fatalf("instanceId = %s", id)
	}
}

func TestListTemplates(t *testing.T) {
	c, ts := newMockServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]v1.TemplateView{
			{ID: "tpl-1", Version: "1.0.0", Description: "demo"},
		})
	})
	defer ts.Close()

	list, err := c.ListTemplates()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != "tpl-1" || list[0].Description != "demo" {
		t.Fatalf("mismatch: %+v", list)
	}
}

func TestGetTemplate(t *testing.T) {
	c, ts := newMockServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(v1.TemplateDetailView{
			TemplateView: v1.TemplateView{ID: "tpl-1"},
			Spec: v1.Spec{Stages: []v1.Stage{{
				Meta: v1.Meta{ID: "s1", Description: "阶段"},
			}}},
		})
	})
	defer ts.Close()

	d, err := c.GetTemplate("tpl-1")
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "tpl-1" || len(d.Spec.Stages) != 1 || d.Spec.Stages[0].Meta.ID != "s1" {
		t.Fatalf("mismatch: %+v", d)
	}
}

func TestListInstances(t *testing.T) {
	c, ts := newMockServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(v1.PageResult{
			List:  []v1.InstanceView{{ID: "inst-1", Status: v1.InstanceRunning}},
			Total: 1, Page: 1, Size: 10,
		})
	})
	defer ts.Close()

	res, err := c.ListInstances(1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 1 || len(res.List) != 1 || res.List[0].Status != v1.InstanceRunning {
		t.Fatalf("mismatch: %+v", res)
	}
}

func TestGetInstance(t *testing.T) {
	c, ts := newMockServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(v1.InstanceDetailView{
			InstanceView: v1.InstanceView{ID: "inst-1", Status: v1.InstanceCompleted},
			Nodes:        []v1.NodeView{{ID: "n1", Status: v1.NodeSucceeded}},
		})
	})
	defer ts.Close()

	d, err := c.GetInstance("inst-1")
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "inst-1" || d.Status != v1.InstanceCompleted || len(d.Nodes) != 1 {
		t.Fatalf("mismatch: %+v", d)
	}
}

func TestControlActions(t *testing.T) {
	var paths []string
	c, ts := newMockServer(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	defer ts.Close()

	if err := c.Resume("inst-1", "n1"); err != nil {
		t.Fatal(err)
	}
	// 不传节点即整实例暂停，传节点则只停该子树，覆盖两种请求体。
	if err := c.Pause("inst-1", ""); err != nil {
		t.Fatal(err)
	}
	if err := c.Pause("inst-1", "n1"); err != nil {
		t.Fatal(err)
	}
	if err := c.Terminate("inst-1", "manual"); err != nil {
		t.Fatal(err)
	}
	if len(paths) != 4 {
		t.Fatalf("paths = %v", paths)
	}
}

func TestHTTPError(t *testing.T) {
	c, ts := newMockServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "instance not found"})
	})
	defer ts.Close()

	_, err := c.GetInstance("missing")
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestWaitInstanceTerminal(t *testing.T) {
	c, ts := newMockServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(v1.InstanceDetailView{
			InstanceView: v1.InstanceView{ID: "inst-1", Status: v1.InstanceCompleted},
		})
	})
	defer ts.Close()

	d, err := c.WaitInstance("inst-1", 2*time.Second, 10*time.Millisecond, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d.Status != v1.InstanceCompleted {
		t.Fatalf("status = %s", d.Status)
	}
}

// TestClientUpgradeRejected 服务端不支持 cli/v1 时直接报错，不做 HTTP 回退；
// 普通 HTTP 响应体（可能是 HTML/二进制）只保留可打印片段。
func TestClientUpgradeRejected(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("hello\x00\x01world"))
	}))
	defer ts.Close()

	c := NewClient(ts.URL)
	t.Cleanup(c.Close)
	err := c.do(http.MethodGet, "/api/v1/templates", nil, nil)
	if err == nil {
		t.Fatal("expected upgrade error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "upgrade rejected") || !strings.Contains(msg, CLIUpgradeToken) {
		t.Fatalf("error = %q", msg)
	}
	if strings.ContainsRune(msg, 0) || strings.Contains(msg, "\x01") {
		t.Fatalf("error should not carry control bytes: %q", msg)
	}
	if !strings.Contains(msg, "helloworld") {
		t.Fatalf("printable text should be kept: %q", msg)
	}
}
