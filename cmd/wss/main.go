package main

import (
	"embed"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
	"vipex.cc/wkf/cmd/demoexec"
	"vipex.cc/wkf/internal/audit"
	"vipex.cc/wkf/internal/engine"
	"vipex.cc/wkf/internal/eventbus"
	"vipex.cc/wkf/internal/executor"
	"vipex.cc/wkf/internal/repository"
)

//go:embed static/index.html
var debugPage embed.FS

// upgrader 跨域默认全放行：CheckOrigin 一律允许；生产环境可收紧 Origin 校验。
var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

const (
	writeTimeout = 10 * time.Second
	pingPeriod   = 30 * time.Second
	eventBuffer  = 16
)

// Authenticator 连接鉴权钩子；nil 表示放行。生产环境可注入 token / Origin 校验。
type Authenticator func(r *http.Request) error

type server struct {
	bus    v1.EventBus
	audit  v1.AuditLogger
	engine *engine.Engine
	auth   Authenticator
}

// demoTpl 内置长运行演示模板：节点 Main 动作均为 sleep 延时，供调试台观察实时进度。
const demoTpl = `
apiVersion: v1
kind: Flow
metadata:
  id: long-running
  description: 长运行演示流程
  version: 1.0.0
spec:
  stages:
    - id: prepare
      steps:
        - id: s1
          tasks:
            - id: t1
              action:
                - name: sleep
                  params: { duration: 3s }
            - id: t2
              depends: [t1]
              action:
                - name: sleep
                  params: { duration: 3s }
    - id: process
      steps:
        - id: s2
          tasks:
            - id: t3
              action:
                - name: sleep
                  params: { duration: 3s }
            - id: t4
              depends: [t3]
              action:
                - name: sleep
                  params: { duration: 3s }
    - id: deliver
      steps:
        - id: s3
          tasks:
            - id: t5
              action:
                - name: sleep
                  params: { duration: 3s }
`

func main() {
	addr := flag.String("addr", ":8081", "listen address")
	dataDir := flag.String("data", "./data", "persist data directory (instances/templates)")
	demo := flag.Bool("demo", false, "启动即异步跑一个长运行演示实例，便于调试台观察实时进度")
	flag.Parse()

	bus := eventbus.New()
	au := audit.New()
	repo, err := repository.NewFile(*dataDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "init repository:", err)
		os.Exit(1)
	}
	reg := executor.New()
	demoexec.Register(reg)
	// 同一总线与审计器注入引擎，引擎发布的事件由 wss 订阅、由 audit 落历史。
	e := engine.New(engine.WithEventBus(bus), engine.WithAudit(au), engine.WithRegistry(reg), engine.WithRepository(repo))

	// 启动恢复：续跑上次未完成的实例。
	if err := e.Recover(); err != nil {
		fmt.Fprintln(os.Stderr, "recover:", err)
		os.Exit(1)
	}

	// -demo 时启动即跑一个演示实例，调试台连上即可看到节点 Running 与动作流转；历史事件支持断线补发。
	if *demo {
		if tpl, err := e.ParseTemplate(strings.NewReader(demoTpl)); err == nil {
			_, _ = e.Run(tpl, nil)
		}
	}

	s := &server{bus: bus, audit: au, engine: e}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", debugPageHandler)
	mux.HandleFunc("GET /ws/events", s.handle)
	_ = http.ListenAndServe(*addr, mux)
}

// debugPageHandler 返回内置 HTML 调试台，浏览器访问根路径即可连接查看事件。
func debugPageHandler(w http.ResponseWriter, _ *http.Request) {
	page, err := debugPage.ReadFile("static/index.html")
	if err != nil {
		http.Error(w, "debug page not found", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(page)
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
				return
			}
		case <-ticker.C:
			if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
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
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			_ = conn.Close()
			return
		}
	}
}
