package main

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// cliConn 一条 CLI 协议连接：HTTP/1.1 升级到 cli/v1 后，串行收发帧。
// 串行是协议约定（一问一答），因此不需要请求表，seq 只用于校验响应归属。
type cliConn struct {
	conn net.Conn
	br   *bufio.Reader
	seq  uint64
}

// dialCLI 建立并升级连接；失败直接返回错误，不做 HTTP 回退。
func dialCLI(baseURL string) (*cliConn, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("parse server url: %w", err)
	}
	host := u.Host
	if host == "" {
		return nil, fmt.Errorf("server url %q has no host", baseURL)
	}
	addr := host
	if u.Port() == "" {
		if u.Scheme == "https" {
			addr = net.JoinHostPort(u.Hostname(), "443")
		} else {
			addr = net.JoinHostPort(u.Hostname(), "80")
		}
	}

	raw, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", addr, err)
	}
	if u.Scheme == "https" {
		tlsConn := tls.Client(raw, &tls.Config{ServerName: u.Hostname()})
		if err := tlsConn.Handshake(); err != nil {
			raw.Close()
			return nil, fmt.Errorf("tls handshake: %w", err)
		}
		raw = tlsConn
	}

	req := fmt.Sprintf("GET /cli HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: %s\r\n\r\n",
		host, CLIUpgradeToken)
	if _, err := io.WriteString(raw, req); err != nil {
		raw.Close()
		return nil, fmt.Errorf("send upgrade request: %w", err)
	}

	br := bufio.NewReader(raw)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		raw.Close()
		return nil, fmt.Errorf("read upgrade response: %w", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols || !strings.EqualFold(resp.Header.Get("Upgrade"), CLIUpgradeToken) {
		// 只取少量可打印文本做提示：普通 HTTP 服务的响应体可能是 HTML 甚至二进制。
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		resp.Body.Close()
		raw.Close()
		msg := fmt.Sprintf("HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
		if text := printable(body); text != "" {
			msg += ": " + text
		}
		return nil, fmt.Errorf("cli protocol upgrade rejected: %s (server must speak %s, no HTTP fallback)", msg, CLIUpgradeToken)
	}
	return &cliConn{conn: raw, br: br}, nil
}

// do 发送一个请求并等待对应响应；同一时刻只有一个在途请求。
func (c *cliConn) do(method, path string, body any, out any) error {
	c.seq++
	var rawBody json.RawMessage
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rawBody = b
	}
	req := cliRequest{ID: c.seq, Method: method, Path: path, Body: rawBody}
	if err := writeCLIMessage(c.conn, cliFrameRequest, req); err != nil {
		return fmt.Errorf("send request: %w", err)
	}

	for {
		typ, payload, err := readCLIFrame(c.br)
		if err != nil {
			return fmt.Errorf("read response: %w", err)
		}
		switch typ {
		case cliFramePong:
			continue
		case cliFrameError:
			var e cliError
			_ = json.Unmarshal(payload, &e)
			return fmt.Errorf("cli protocol error %s: %s", e.Code, e.Message)
		case cliFrameClose:
			var cc cliClose
			_ = json.Unmarshal(payload, &cc)
			return fmt.Errorf("cli connection closed by server (code=%d reason=%q)", cc.Code, cc.Reason)
		case cliFrameResponse:
			var res cliResponse
			if err := json.Unmarshal(payload, &res); err != nil {
				return fmt.Errorf("decode response: %w", err)
			}
			if res.ID != c.seq {
				continue // 串行协议下不应出现，容错跳过
			}
			if res.Status < 200 || res.Status >= 300 {
				return fmt.Errorf("HTTP %d: %s", res.Status, resErrorText(res))
			}
			if out != nil && len(res.Body) > 0 {
				if err := json.Unmarshal(res.Body, out); err != nil {
					return err
				}
			}
			return nil
		default:
			continue // 未知帧类型忽略，保持与服务端的向前兼容
		}
	}
}

// Close 发送关闭帧并断开连接；错误忽略（进程退出前的清理）。
func (c *cliConn) Close() {
	_ = writeCLIMessage(c.conn, cliFrameClose, cliClose{Code: 0, Reason: "client done"})
	_ = c.conn.Close()
}

// printable 只保留 ASCII 可打印字符（换行/制表转空格），避免把二进制响应体
// 打进错误信息；普通 HTTP 服务可能直接回二进制。
func printable(b []byte) string {
	var sb strings.Builder
	for _, c := range b {
		switch {
		case c == '\n' || c == '\r' || c == '\t':
			sb.WriteByte(' ')
		case c >= 0x20 && c < 0x7f:
			sb.WriteByte(c)
		}
		if sb.Len() >= 120 {
			break
		}
	}
	return strings.TrimSpace(sb.String())
}

// resErrorText 取错误文案：优先非 JSON 文本，其次 {"error":"..."}，最后整段 body。
func resErrorText(res cliResponse) string {
	if res.Text != "" {
		return strings.TrimSpace(res.Text)
	}
	if len(res.Body) > 0 {
		var perr struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(res.Body, &perr); err == nil && perr.Error != "" {
			return perr.Error
		}
		return string(res.Body)
	}
	return ""
}
