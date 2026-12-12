package main

import (
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"strconv"
	"strings"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
	"vipex.cc/wkf/internal/engine"
)

// Authenticator 请求鉴权钩子；nil 表示放行。生产环境可注入 token / 凭证校验。
type Authenticator func(r *http.Request) error

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	flag.Parse()

	e := engine.New()

	mux := http.NewServeMux()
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

func listInstances(e *engine.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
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
