package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
)

// CLI 专用协议客户端侧的帧编解码。
//
// 与 cmd/restapi/proto.go 保持字节级一致（同一份协议两处实现，因为 restapi 是
// package main，客户端无法 import）。两边的 proto_test.go 用相同的期望字节做
// 黄金样本，任何一侧改动都会立刻被测试打回。
//
// 帧布局：
//
//	+---------+--------+------------------+
//	| len(4B) | type(1B)| payload (JSON)   |
//	+---------+--------+------------------+
//
// 帧布局：4 字节大端长度（覆盖类型 + 载荷）+ 1 字节类型 + JSON 载荷。
const (
	CLIProtocol     = "cli"
	CLIVersion      = "v1"
	CLIUpgradeToken = CLIProtocol + "/" + CLIVersion

	// cliMaxFrame 单帧上限（含类型字节），防止对端用超大长度打爆内存。
	cliMaxFrame = 8 << 20
)

// 帧类型。请求/响应走业务语义，ERROR/CLOSE 只用于协议层。
const (
	cliFrameRequest  byte = 0x01
	cliFrameResponse byte = 0x02
	cliFramePing     byte = 0x03
	cliFramePong     byte = 0x04
	cliFrameError    byte = 0x05
	cliFrameClose    byte = 0x06
)

// cliRequest 客户端请求：Path 为 REST 路径（含查询串），Body 原样透传给 handler。
type cliRequest struct {
	ID     uint64          `json:"id"`
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Body   json.RawMessage `json:"body,omitempty"`
}

// cliResponse 服务端响应：Body 与 Text 二选一，前者是可解析的 JSON，
// 后者是 handler 写出的非 JSON 文本（如 mux 的 404 页）。
type cliResponse struct {
	ID     uint64          `json:"id"`
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body,omitempty"`
	Text   string          `json:"text,omitempty"`
}

// cliError 协议级错误：帧损坏、版本不匹配、路径越界等，与业务状态码无关。
type cliError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// cliClose 关闭帧：携带退出码与原因，便于客户端区分主动关闭与断链。
type cliClose struct {
	Code   int    `json:"code"`
	Reason string `json:"reason,omitempty"`
}

// writeCLIFrame 写一帧并立即返回底层错误；调用方负责 Flush 与写超时。
func writeCLIFrame(w io.Writer, typ byte, payload []byte) error {
	if len(payload)+1 > cliMaxFrame {
		return fmt.Errorf("cli: frame too large (%d bytes)", len(payload)+1)
	}
	buf := make([]byte, 5+len(payload))
	binary.BigEndian.PutUint32(buf, uint32(len(payload)+1))
	buf[4] = typ
	copy(buf[5:], payload)
	_, err := w.Write(buf)
	return err
}

// readCLIFrame 读一帧；长度为 0 或超过上限时直接报错，避免按恶意长度分配内存。
func readCLIFrame(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:4])
	if n == 0 || n > cliMaxFrame {
		return 0, nil, fmt.Errorf("cli: invalid frame length %d", n)
	}
	payload := make([]byte, n-1)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return hdr[4], payload, nil
}

// writeCLIMessage 序列化后写帧，避免调用点重复 marshal。
func writeCLIMessage(w io.Writer, typ byte, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeCLIFrame(w, typ, data)
}
