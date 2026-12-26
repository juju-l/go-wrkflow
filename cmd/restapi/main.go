package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"

	"go-wrkflow/internal/audit"
	"go-wrkflow/internal/engine"
	"go-wrkflow/internal/eventbus"
	"go-wrkflow/internal/executor"
	"go-wrkflow/internal/repository"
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
	// 业务/认证数据走文件存储：data/bizs 与 data/auths 各一行一个 JSON。
	store, err := repository.NewFileStore(*dataDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "init file store:", err)
		os.Exit(1)
	}
	// 首次启动写入 admin 认证记录，已存在则复用；业务行按用户名查询其 ID。
	adminID, created, err := store.SeedAdminAuth()
	if err != nil {
		fmt.Fprintln(os.Stderr, "seed admin auth:", err)
		os.Exit(1)
	}
	if created {
		fmt.Println("seeded admin auth:", adminID)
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
		engine.WithBizStore(store),
		engine.WithAuthStore(store),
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

	// api 为纯 REST 路由集：HTTP 直连与 CLI 协议共用这一份业务实现。
	api := http.NewServeMux()
	api.HandleFunc("GET /api/v1/templates", listTemplates(e))
	api.HandleFunc("GET /api/v1/templates/{id}", getTemplate(e))
	// 实例名序号按已落库实例数续接，避免重启后 name 重复。
	bizSeq.Store(instanceTotal(e))
	api.HandleFunc("POST /api/v1/instances", createInstance(e))
	api.HandleFunc("GET /api/v1/instances", listInstances(e))
	api.HandleFunc("GET /api/v1/instances/{id}", getInstance(e))
	// 业务名反查：只查 biz 记录，不进入实例视图，保持状态机对业务字段零侵入。
	api.HandleFunc("GET /api/v1/instances/{id}/name", instanceName(e))
	// 业务名搜索：右栏业务面板按 name 模糊查询 biz 记录，点击结果只在中间流程区回显。
	api.HandleFunc("GET /api/v1/bizs", listBizs(e))
	// 控制面
	api.HandleFunc("POST /api/v1/instances/{id}/resume", resumeInstance(e))
	api.HandleFunc("POST /api/v1/instances/{id}/pause", pauseInstance(e))
	api.HandleFunc("POST /api/v1/instances/{id}/terminate", terminateInstance(e))

	// root 承载三套协议：HTTP（REST）、WebSocket（/ws/events）、CLI（/cli）。
	root := http.NewServeMux()
	root.Handle("/api/", api)
	root.HandleFunc("GET /ws/events", s.handle)
	root.HandleFunc("GET /cli", cliEndpoint(api, nil))

	_ = http.ListenAndServe(*addr, cors(authMiddleware(nil, root)))
}
