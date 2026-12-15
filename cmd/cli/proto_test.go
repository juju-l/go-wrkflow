package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"testing"
)

// TestCLIFrameGolden 客户端侧同样固定帧字节：与 restapi/proto_test.go 的期望值
// 完全一致，任何一侧改了字段名/类型字节/长度语义，两边测试会同时报错。
func TestCLIFrameGolden(t *testing.T) {
	req := cliRequest{ID: 1, Method: "GET", Path: "/api/v1/x"}
	payload, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	const wantReq = `{"id":1,"method":"GET","path":"/api/v1/x"}`
	if string(payload) != wantReq {
		t.Fatalf("request payload = %s, want %s", payload, wantReq)
	}

	var buf bytes.Buffer
	if err := writeCLIMessage(&buf, cliFrameRequest, req); err != nil {
		t.Fatalf("write: %v", err)
	}
	raw := buf.Bytes()
	if len(raw) != 5+len(wantReq) {
		t.Fatalf("frame len = %d, want %d", len(raw), 5+len(wantReq))
	}
	if got := binary.BigEndian.Uint32(raw[:4]); got != uint32(1+len(wantReq)) {
		t.Fatalf("length prefix = %d, want %d", got, 1+len(wantReq))
	}
	if raw[4] != cliFrameRequest {
		t.Fatalf("type byte = 0x%02x, want 0x01", raw[4])
	}

	typ, back, err := readCLIFrame(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if typ != cliFrameRequest || string(back) != wantReq {
		t.Fatalf("round trip = 0x%02x %s", typ, back)
	}

	res := cliResponse{ID: 1, Status: 200, Body: json.RawMessage(`{"ok":true}`)}
	buf.Reset()
	if err := writeCLIMessage(&buf, cliFrameResponse, res); err != nil {
		t.Fatalf("write response: %v", err)
	}
	const wantRes = `{"id":1,"status":200,"body":{"ok":true}}`
	if got := string(buf.Bytes()[5:]); got != wantRes {
		t.Fatalf("response payload = %s, want %s", got, wantRes)
	}
}

// TestCLIFrameLimits 长度 0 与超限都要报错，避免按恶意长度分配内存。
func TestCLIFrameLimits(t *testing.T) {
	zero := make([]byte, 5)
	if _, _, err := readCLIFrame(bytes.NewReader(zero)); err == nil {
		t.Fatal("zero length should fail")
	}
	big := make([]byte, 5)
	binary.BigEndian.PutUint32(big, cliMaxFrame+1)
	if _, _, err := readCLIFrame(bytes.NewReader(big)); err == nil {
		t.Fatal("oversized frame should fail")
	}
	if err := writeCLIFrame(&bytes.Buffer{}, cliFrameRequest, make([]byte, cliMaxFrame)); err == nil {
		t.Fatal("write oversize should fail")
	}
}
