package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
	"vipex.cc/wkf/cmd/demoexec"
	"vipex.cc/wkf/internal/engine"
	"vipex.cc/wkf/internal/executor"
	"vipex.cc/wkf/internal/repository"
)

// Authenticator 请求鉴权钩子；nil 表示放行。生产环境可注入 token / 凭证校验。
type Authenticator func(r *http.Request) error

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	dataDir := flag.String("data", "./data", "persist data directory (instances/templates)")
	flag.Parse()

	repo, err := repository.NewFile(*dataDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "init repository:", err)
		os.Exit(1)
	}
	reg := executor.New()
	demoexec.Register(reg)
	e := engine.New(engine.WithRegistry(reg), engine.WithRepository(repo))

	// 启动恢复：续跑上次未完成的实例。
	if err := e.Recover(); err != nil {
		fmt.Fprintln(os.Stderr, "recover:", err)
		os.Exit(1)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/instances", createInstance(e))
	mux.HandleFunc("GET /api/v1/instances", listInstances(e))
	mux.HandleFunc("GET /api/v1/instances/", getInstance(e))

	_ = http.ListenAndServe(*addr, cors(authMiddleware(nil, mux)))
}

// authMiddleware 鉴权钩子：auth 为 nil 直接放行；否则校验失败返回 401。
func authMiddleware(auth Authenticator, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth != nil {
			if err := auth(r); err != nil {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// cors 跨域默认全放行：允许任意来源、常用方法与头，并直接响应 OPTIONS 预检。
func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Requested-With")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// createInstance 异步触发一个新实例：请求体为 Flow 模板 YAML，解析后立即返回实例 ID，
// 实例在后台 goroutine 编排；调用方再经 GET 查询状态或订阅 WS 事件观察进度。
func createInstance(e *engine.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			writeJSON(w, nil, err)
			return
		}
		tpl, err := e.ParseTemplate(bytes.NewReader(body))
		if err != nil {
			writeJSON(w, nil, err)
			return
		}
		instID, err := e.Run(tpl, nil)
		if err != nil {
			writeJSON(w, nil, err)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"instanceId": string(instID)})
	}
}

func listInstances(e *engine.Engine) http.HandlerFunc {	return func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		size, _ := strconv.Atoi(r.URL.Query().Get("size"))
		res, err := e.ListInstances(v1.PageQuery{Page: page, Size: size})
		writeJSON(w, res, err)
	}
}

func getInstance(e *engine.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/instances/")
		detail, err := e.GetInstance(v1.InstanceID(id))
		writeJSON(w, detail, err)
	}
}

func writeJSON(w http.ResponseWriter, data any, err error) {
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, v1.ErrNotFound) {
			status = http.StatusNotFound
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(data)
}
