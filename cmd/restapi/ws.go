package main

import (
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
	"vipex.cc/wkf/internal/engine"
)

// upgrader 跨域默认全放行：CheckOrigin 一律允许；生产环境可收紧 Origin 校验。
var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

const (
	writeTimeout = 10 * time.Second
	pingPeriod   = 30 * time.Second
	// pongWait 为读侧兜底超时：超过该时长未收到对端 pong（或任何消息），
	// 判定为半开连接并主动清理。须大于 pingPeriod，避免正常心跳被误判。
	pongWait    = 60 * time.Second
	eventBuffer = 16
)

type server struct {
	bus    v1.EventBus
	audit  v1.AuditLogger
	engine *engine.Engine
	auth   Authenticator
}

// handle 升级 WebSocket 连接：鉴权钩子 → 补发历史 → 实时推送。
// 所有写操作集中在主循环，保证连接写安全；读泵仅处理关闭与 pong。
func (s *server) handle(w http.ResponseWriter, r *http.Request) {
	if s.auth != nil {
		if err := s.auth(r); err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	f := parseFilter(r)
	since := parseSince(r.URL.Query().Get("since"))

	ch := make(chan *v1.Event, eventBuffer)
	sub := s.bus.Subscribe(ch)
	defer s.bus.Unsubscribe(sub)

	// 断线重连补发：先推送历史事件，再进入实时循环。
	s.replay(conn, f, since)

	go readPump(conn)

	ticker := time.NewTicker(pingPeriod)
	defer ticker.Stop()

	for {
		select {
		case evt := <-ch:
			if !f.match(evt) {
				continue
			}
			_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			if err := conn.WriteJSON(evt); err != nil {
				log.Printf("ws write event: %v", err)
				return
			}
		case <-ticker.C:
			// Ping 前同样刷新写截止时间，避免复用事件分支定格的过期 deadline 导致写超时。
			_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				log.Printf("ws write ping: %v", err)
				return
			}
		}
	}
}

// eventFilter 订阅过滤条件：实例 / 节点 / 事件类型为 AND 关系。
type eventFilter struct {
	instance string
	node     string
	types    map[v1.EventType]bool
}

func parseFilter(r *http.Request) eventFilter {
	q := r.URL.Query()
	f := eventFilter{instance: q.Get("instance"), node: q.Get("node")}
	if t := q.Get("type"); t != "" {
		f.types = make(map[v1.EventType]bool)
		for _, typ := range strings.Split(t, ",") {
			typ = strings.TrimSpace(typ)
			if typ != "" {
				f.types[v1.EventType(typ)] = true
			}
		}
	}
	return f
}

func (f eventFilter) match(e *v1.Event) bool {
	if f.instance != "" && string(e.InstanceID) != f.instance {
		return false
	}
	if f.node != "" && string(e.NodeID) != f.node {
		return false
	}
	if len(f.types) > 0 && !f.types[e.Type] {
		return false
	}
	return true
}

// replay 从审计历史补发满足过滤条件的事件；since 为零值则不补发。
func (s *server) replay(conn *websocket.Conn, f eventFilter, since time.Time) {
	if since.IsZero() {
		return
	}
	events, err := s.audit.Query(v1.AuditQuery{
		InstanceID: v1.InstanceID(f.instance),
		Start:      since,
	})
	if err != nil {
		return
	}
	for _, evt := range events {
		if !f.match(evt) {
			continue
		}
		_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		if err := conn.WriteJSON(evt); err != nil {
			return
		}
	}
}

func parseSince(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func readPump(conn *websocket.Conn) {
	// 读侧兜底：收到 pong 即刷新截止时间；超时未收到则判定半开并清理连接。
	_ = conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error {
		_ = conn.SetReadDeadline(time.Now().Add(pongWait))
		return nil
	})
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			log.Printf("ws read: %v", err)
			_ = conn.Close()
			return
		}
	}
}
