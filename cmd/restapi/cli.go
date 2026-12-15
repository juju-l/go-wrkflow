package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	// cliIdleTimeout 读侧兜底：超过该时长没有任何帧（含 PING），判定对端失联。
	cliIdleTimeout = 2 * time.Minute
	// cliRequestTimeout 单个业务请求的处理上限，避免慢查询把连接卡死。
	cliRequestTimeout = 30 * time.Second
)

// cliEndpoint 处理 CLI 专用协议：校验 Upgrade → 101 → 帧循环 → 复用 REST 路由。
// api 传 SEMI 路由集（仅 /api/v1/...），业务逻辑与 HTTP 完全共用一份实现。
func cliEndpoint(api http.Handler, auth Authenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// 鉴权必须在 hijack 之前完成：101 之后常规中间件不再生效。
		if auth != nil {
			if err := auth(r); err != nil {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "cli protocol requires GET", http.StatusMethodNotAllowed)
			return
		}
		if r.ContentLength > 0 || len(r.TransferEncoding) > 0 {
			http.Error(w, "cli protocol upgrade must not carry a body", http.StatusBadRequest)
			return
		}
		if !headerHasToken(r.Header, "Connection", "upgrade") {
			w.Header().Set("Upgrade", CLIUpgradeToken)
			http.Error(w, "cli protocol requires Connection: Upgrade", http.StatusUpgradeRequired)
			return
		}
		if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), CLIUpgradeToken) {
			w.Header().Set("Upgrade", CLIUpgradeToken)
			http.Error(w, fmt.Sprintf("unsupported cli protocol %q", r.Header.Get("Upgrade")), http.StatusUpgradeRequired)
			return
		}

		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "connection does not support hijacking", http.StatusInternalServerError)
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			log.Printf("cli: hijack failed: %v", err)
			return
		}
		defer conn.Close()
		// 101 响应之后进入自定义协议：不再有 HTTP 语义。
		if _, err := rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: " + CLIUpgradeToken + "\r\n\r\n"); err != nil {
			return
		}
		if err := rw.Flush(); err != nil {
			return
		}

		for {
			_ = conn.SetReadDeadline(time.Now().Add(cliIdleTimeout))
			typ, payload, err := readCLIFrame(rw)
			if err != nil {
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			switch typ {
			case cliFramePing:
				if err := writeCLIFrame(rw, cliFramePong, nil); err != nil {
					return
				}
			case cliFrameClose:
				var c cliClose
				_ = json.Unmarshal(payload, &c)
				_ = writeCLIMessage(rw, cliFrameClose, cliClose{Code: c.Code, Reason: c.Reason})
				_ = rw.Flush()
				return
			case cliFrameRequest:
				var req cliRequest
				if err := json.Unmarshal(payload, &req); err != nil {
					_ = writeCLIMessage(rw, cliFrameError, cliError{Code: "bad_request", Message: "malformed request frame"})
					_ = rw.Flush()
					return
				}
				res, perr := serveCLIRequest(r.Context(), api, conn, &req)
				if perr != nil {
					_ = writeCLIMessage(rw, cliFrameError, *perr)
				} else {
					_ = writeCLIMessage(rw, cliFrameResponse, res)
				}
			default:
				_ = writeCLIMessage(rw, cliFrameError, cliError{
					Code:    "bad_frame",
					Message: fmt.Sprintf("unsupported frame type 0x%02x", typ),
				})
				_ = rw.Flush()
				return
			}
			if err := rw.Flush(); err != nil {
				return
			}
		}
	}
}

// serveCLIRequest 把 CLI 帧还原成一次内部 HTTP 请求，走同一套 mux/handler。
// 返回协议级错误（路径越界、请求构造失败）与业务响应的区分结果是刻意的：
// 前者客户端应终止连接，后者是正常业务码（含 4xx/5xx）。
func serveCLIRequest(ctx context.Context, api http.Handler, conn net.Conn, req *cliRequest) (cliResponse, *cliError) {
	if !strings.HasPrefix(req.Path, "/api/") {
		return cliResponse{}, &cliError{
			Code:    "unsupported_path",
			Message: fmt.Sprintf("cli protocol only serves /api/ paths, got %q", req.Path),
		}
	}
	if req.Method == "" {
		return cliResponse{}, &cliError{Code: "bad_request", Message: "method is required"}
	}

	ctx, cancel := context.WithTimeout(ctx, cliRequestTimeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(ctx, req.Method, req.Path, bytes.NewReader(req.Body))
	if err != nil {
		return cliResponse{}, &cliError{Code: "bad_request", Message: err.Error()}
	}
	httpReq.RemoteAddr = conn.RemoteAddr().String()
	httpReq.Host = conn.LocalAddr().String()

	capture := newResponseCapture()
	api.ServeHTTP(capture, httpReq)

	body := capture.body.Bytes()
	res := cliResponse{ID: req.ID, Status: capture.status}
	if len(body) > 0 {
		if json.Valid(body) {
			res.Body = body
		} else {
			res.Text = string(body)
		}
	}
	return res, nil
}

// responseCapture 最小 ResponseWriter：记录状态码与响应体，供 CLI 帧回传。
// 不实现 Flusher/Hijacker——CLI 通道只服务普通 JSON 接口。
type responseCapture struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newResponseCapture() *responseCapture {
	return &responseCapture{header: http.Header{}, status: http.StatusOK}
}

func (c *responseCapture) Header() http.Header { return c.header }

func (c *responseCapture) WriteHeader(code int) { c.status = code }

func (c *responseCapture) Write(p []byte) (int, error) { return c.body.Write(p) }

// headerHasToken 判断逗号分隔的头里是否包含某个 token（大小写不敏感）。
func headerHasToken(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}
