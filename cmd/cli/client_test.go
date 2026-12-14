package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
)

func newMockServer(t *testing.T, h http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	ts := httptest.NewServer(h)
	return NewClient(ts.URL), ts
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
			Content:      "apiVersion: v1",
		})
	})
	defer ts.Close()

	d, err := c.GetTemplate("tpl-1")
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "tpl-1" || d.Content != "apiVersion: v1" {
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
