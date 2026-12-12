package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
	"vipex.cc/wkf/internal/audit"
	"vipex.cc/wkf/internal/eventbus"
)

func newTestServer(auth Authenticator) (*server, *httptest.Server) {
	bus := eventbus.New()
	au := audit.New(nil)
	s := &server{bus: bus, audit: au, auth: auth}
	ts := httptest.NewServer(http.HandlerFunc(s.handle))
	return s, ts
}

func dial(t *testing.T, ts *httptest.Server, query string) *websocket.Conn {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/events"
	if query != "" {
		wsURL += "?" + query
	}
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	return conn
}

func decodeEvent(t *testing.T, msg []byte) v1.Event {
	t.Helper()
	var evt v1.Event
	if err := json.Unmarshal(msg, &evt); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return evt
}

// waitSubscribed 等待服务端 handle 完成总线订阅登记，避免测试主 goroutine
// 在订阅就绪前 Publish 导致事件无订阅者被丢弃。
func waitSubscribed(t *testing.T, s *server) {
	t.Helper()
	bus := s.bus.(*eventbus.Bus)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if bus.Subscribers() >= 1 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("bus subscribe not ready")
}

func TestWssBroadcast(t *testing.T) {
	s, ts := newTestServer(nil)
	defer ts.Close()

	conn := dial(t, ts, "")
	defer conn.Close()
	waitSubscribed(t, s)

	s.bus.Publish(&v1.Event{ID: "e1", InstanceID: "inst-1"})

	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, msg, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	evt := decodeEvent(t, msg)
	if evt.ID != "e1" || evt.InstanceID != "inst-1" {
		t.Fatalf("event mismatch: %+v", evt)
	}
}

func TestWssFilterByInstance(t *testing.T) {
	s, ts := newTestServer(nil)
	defer ts.Close()

	conn := dial(t, ts, "instance=inst-A")
	defer conn.Close()
	waitSubscribed(t, s)

	s.bus.Publish(&v1.Event{ID: "a1", InstanceID: "inst-A"})
	s.bus.Publish(&v1.Event{ID: "b1", InstanceID: "inst-B"})

	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, msg, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read first: %v", err)
	}
	first := decodeEvent(t, msg)
	if first.InstanceID != "inst-A" {
		t.Fatalf("should only receive inst-A, got %s", first.InstanceID)
	}

	// 第二条属于其他实例，应被服务端过滤
	conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("inst-B event should be filtered out")
	}
}

func TestWssFilterByType(t *testing.T) {
	s, ts := newTestServer(nil)
	defer ts.Close()

	conn := dial(t, ts, "type=NodeSucceeded,NodeFailed")
	defer conn.Close()
	waitSubscribed(t, s)

	s.bus.Publish(&v1.Event{ID: "ok", Type: v1.EventNodeSucceeded, InstanceID: "i1"})
	s.bus.Publish(&v1.Event{ID: "skip", Type: v1.EventNodeRunning, InstanceID: "i1"})
	s.bus.Publish(&v1.Event{ID: "fail", Type: v1.EventNodeFailed, InstanceID: "i1"})

	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, msg, _ := conn.ReadMessage()
	if evt := decodeEvent(t, msg); evt.ID != "ok" {
		t.Fatalf("first should be ok, got %+v", evt)
	}
	_, msg, _ = conn.ReadMessage()
	if evt := decodeEvent(t, msg); evt.ID != "fail" {
		t.Fatalf("second should be fail, got %+v", evt)
	}

	// Running 类型应被过滤
	conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("running event should be filtered out")
	}
}

func TestWssReplay(t *testing.T) {
	s, ts := newTestServer(nil)
	defer ts.Close()

	past := time.Now().Add(-1 * time.Hour)
	s.audit.Record(&v1.Event{ID: "old-a", InstanceID: "inst-A", NodeID: "t1", Type: v1.EventNodeSucceeded, Timestamp: past})
	s.audit.Record(&v1.Event{ID: "old-b", InstanceID: "inst-B", NodeID: "t1", Type: v1.EventNodeSucceeded, Timestamp: past})

	since := past.Add(-time.Minute).Format(time.RFC3339)
	conn := dial(t, ts, "instance=inst-A&since="+url.QueryEscape(since))
	defer conn.Close()

	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, msg, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read replay: %v", err)
	}
	evt := decodeEvent(t, msg)
	if evt.ID != "old-a" {
		t.Fatalf("replay mismatch: %+v", evt)
	}
}

func TestWssAuthReject(t *testing.T) {
	_, ts := newTestServer(func(r *http.Request) error { return errors.New("deny") })
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/events"
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err == nil {
		_ = conn.Close()
		t.Fatal("connection should be rejected")
	}
	if resp != nil && resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
}