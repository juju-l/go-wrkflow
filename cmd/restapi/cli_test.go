package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// startCLI 启一个只服务 cli 协议的测试服务器，返回 host:port。
func startCLI(t *testing.T, api http.Handler) string {
	t.Helper()
	ts := httptest.NewServer(cliEndpoint(api, nil))
	t.Cleanup(ts.Close)
	return strings.TrimPrefix(ts.URL, "http://")
}

// dialCLIUpgrade 发起升级请求并返回连接、读缓冲与握手响应。
func dialCLIUpgrade(t *testing.T, addr, upgrade string) (net.Conn, *bufio.Reader, *http.Response) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	req := fmt.Sprintf("GET /cli HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: %s\r\n\r\n", addr, upgrade)
	if _, err := io.WriteString(conn, req); err != nil {
		t.Fatalf("write upgrade: %v", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("read upgrade response: %v", err)
	}
	return conn, br, resp
}

func mockAPI() http.Handler {
	api := http.NewServeMux()
	api.HandleFunc("GET /api/v1/mock", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "q": r.URL.Query().Get("q")})
	})
	return api
}

// TestCLIProtocolRoundTrip 升级后一问一答：请求帧原样交给 mux，响应帧带回状态与 body。
func TestCLIProtocolRoundTrip(t *testing.T) {
	addr := startCLI(t, mockAPI())
	conn, br, resp := dialCLIUpgrade(t, addr, CLIUpgradeToken)
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status = %d, want 101", resp.StatusCode)
	}
	if got := resp.Header.Get("Upgrade"); got != CLIUpgradeToken {
		t.Fatalf("upgrade header = %q, want %q", got, CLIUpgradeToken)
	}

	if err := writeCLIMessage(conn, cliFrameRequest, cliRequest{
		ID: 7, Method: http.MethodGet, Path: "/api/v1/mock?q=hi",
	}); err != nil {
		t.Fatalf("write request: %v", err)
	}
	typ, payload, err := readCLIFrame(br)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if typ != cliFrameResponse {
		t.Fatalf("frame type = 0x%02x, want response", typ)
	}
	var got cliResponse
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.ID != 7 || got.Status != http.StatusOK {
		t.Fatalf("response = %+v", got)
	}
	var body struct {
		OK bool   `json:"ok"`
		Q  string `json:"q"`
	}
	if err := json.Unmarshal(got.Body, &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if !body.OK || body.Q != "hi" {
		t.Fatalf("body = %+v", body)
	}
}

// TestCLIProtocolBusinessStatus 业务 404 走正常响应帧（含非 JSON 文本），不是协议错误。
func TestCLIProtocolBusinessStatus(t *testing.T) {
	addr := startCLI(t, mockAPI())
	conn, br, _ := dialCLIUpgrade(t, addr, CLIUpgradeToken)

	if err := writeCLIMessage(conn, cliFrameRequest, cliRequest{
		ID: 1, Method: http.MethodGet, Path: "/api/v1/nope",
	}); err != nil {
		t.Fatalf("write: %v", err)
	}
	typ, payload, err := readCLIFrame(br)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if typ != cliFrameResponse {
		t.Fatalf("frame type = 0x%02x", typ)
	}
	var res cliResponse
	if err := json.Unmarshal(payload, &res); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if res.Status != http.StatusNotFound || !strings.Contains(res.Text, "404") {
		t.Fatalf("response = %+v", res)
	}
}

// TestCLIProtocolRejectsWrongVersion 版本不符返回 426，并回带服务端支持的协议名。
func TestCLIProtocolRejectsWrongVersion(t *testing.T) {
	addr := startCLI(t, mockAPI())
	_, _, resp := dialCLIUpgrade(t, addr, "cli/v9")
	if resp.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("status = %d, want 426", resp.StatusCode)
	}
	if got := resp.Header.Get("Upgrade"); got != CLIUpgradeToken {
		t.Fatalf("upgrade header = %q", got)
	}
}

// TestCLIProtocolRejectsPlainGET 缺少 Connection/Upgrade 头时按普通 HTTP 拒绝。
func TestCLIProtocolRejectsPlainGET(t *testing.T) {
	ts := httptest.NewServer(cliEndpoint(mockAPI(), nil))
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/cli")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("status = %d, want 426", resp.StatusCode)
	}
}

// TestCLIProtocolRejectsUpgradeBody 升级请求带 body 直接 400。
func TestCLIProtocolRejectsUpgradeBody(t *testing.T) {
	ts := httptest.NewServer(cliEndpoint(mockAPI(), nil))
	defer ts.Close()

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/cli", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", CLIUpgradeToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

// TestCLIProtocolRejectsNonAPIPath 只允许 /api/ 路径，越界返回协议级 ERROR 帧。
func TestCLIProtocolRejectsNonAPIPath(t *testing.T) {
	addr := startCLI(t, mockAPI())
	conn, br, _ := dialCLIUpgrade(t, addr, CLIUpgradeToken)

	if err := writeCLIMessage(conn, cliFrameRequest, cliRequest{
		ID: 3, Method: http.MethodGet, Path: "/ws/events",
	}); err != nil {
		t.Fatalf("write: %v", err)
	}
	typ, payload, err := readCLIFrame(br)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if typ != cliFrameError {
		t.Fatalf("frame type = 0x%02x, want error", typ)
	}
	var e cliError
	if err := json.Unmarshal(payload, &e); err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if e.Code != "unsupported_path" {
		t.Fatalf("error = %+v", e)
	}
}

// TestCLIProtocolPingPong PING 帧回 PONG，连接保持可用。
func TestCLIProtocolPingPong(t *testing.T) {
	addr := startCLI(t, mockAPI())
	conn, br, _ := dialCLIUpgrade(t, addr, CLIUpgradeToken)

	if err := writeCLIFrame(conn, cliFramePing, nil); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	typ, _, err := readCLIFrame(br)
	if err != nil {
		t.Fatalf("read pong: %v", err)
	}
	if typ != cliFramePong {
		t.Fatalf("frame type = 0x%02x, want pong", typ)
	}

	if err := writeCLIMessage(conn, cliFrameRequest, cliRequest{ID: 1, Method: http.MethodGet, Path: "/api/v1/mock"}); err != nil {
		t.Fatalf("write request: %v", err)
	}
	if typ, _, err := readCLIFrame(br); err != nil || typ != cliFrameResponse {
		t.Fatalf("after ping: type=0x%02x err=%v", typ, err)
	}
}
