package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"

	"vipex.cc/wkf/internal/audit"
	"vipex.cc/wkf/internal/engine"
	"vipex.cc/wkf/internal/eventbus"
	"vipex.cc/wkf/internal/executor"
	"vipex.cc/wkf/internal/repository"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	dataDir := flag.String("data", "./data", "persist data directory (instances/templates)")
	configDir := flag.String("config", "./config", "template directory scanned at startup (.yml/.yaml)")
	flag.Parse()

	repo, err := repository.NewFile(*dataDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "init repository:", err)
		os.Exit(1)
	}
	// 注册表：内置 sleep 演示动作供 config 模板跑通；业务侧经 WithRegistry 注入自有 Executor。
	reg := executor.New()
	RegisterSleep(reg)
	bus := eventbus.New()
	au := audit.New(repo)
	// 同一总线与审计器注入引擎：引擎发布的事件由 WS 端点订阅推送，由 audit 落历史。
	e := engine.New(
		engine.WithRegistry(reg),
		engine.WithRepository(repo),
		engine.WithEventBus(bus),
		engine.WithAudit(au),
	)

	// 启动时加载配置目录下全部模板入库；模板不再由请求体上传。
	if err := e.ImportTemplateDir(*configDir); err != nil {
		fmt.Fprintln(os.Stderr, "import templates:", err)
		os.Exit(1)
	}

	// 启动恢复：续跑上次未完成的实例。
	if err := e.Recover(); err != nil {
		fmt.Fprintln(os.Stderr, "recover:", err)
		os.Exit(1)
	}

	s := &server{bus: bus, audit: au, engine: e}
	mux := http.NewServeMux()

	// REST 资源面
	mux.HandleFunc("GET /api/v1/templates", listTemplates(e))
	mux.HandleFunc("GET /api/v1/templates/{id}", getTemplate(e))
	mux.HandleFunc("POST /api/v1/instances", createInstance(e))
	mux.HandleFunc("GET /api/v1/instances", listInstances(e))
	mux.HandleFunc("GET /api/v1/instances/{id}", getInstance(e))
	// 控制面
	mux.HandleFunc("POST /api/v1/instances/{id}/resume", resumeInstance(e))
	mux.HandleFunc("POST /api/v1/instances/{id}/pause", pauseInstance(e))
	mux.HandleFunc("POST /api/v1/instances/{id}/terminate", terminateInstance(e))
	// WS 事件推送面
	mux.HandleFunc("GET /ws/events", s.handle)

	_ = http.ListenAndServe(*addr, cors(authMiddleware(nil, mux)))
}
