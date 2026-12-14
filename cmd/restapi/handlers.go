package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"go-wrkflow/app/vipex.cc/wkf/v1"
	"go-wrkflow/internal/engine"
)

// Authenticator 请求鉴权钩子；nil 表示放行。生产环境可注入 token / 凭证校验。
type Authenticator func(r *http.Request) error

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

// createInstance 异步触发一个新实例：请求体为模板 ID（与可选 vars），
// 引擎按 ID 取已入库模板后立即返回实例 ID，实例在后台 goroutine 编排。
func createInstance(e *engine.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TemplateID string         `json:"templateId"`
			Vars       map[string]any `json:"vars"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, nil, err)
			return
		}
		if strings.TrimSpace(req.TemplateID) == "" {
			writeJSON(w, nil, errors.New("templateId is required"))
			return
		}
		instID, err := e.RunByTemplateID(v1.TemplateID(req.TemplateID), req.Vars)
		if err != nil {
			writeJSON(w, nil, err)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"instanceId": string(instID)})
	}
}

func listTemplates(e *engine.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		res, err := e.ListTemplates()
		writeJSON(w, res, err)
	}
}

func getTemplate(e *engine.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		detail, err := e.GetTemplate(v1.TemplateID(r.PathValue("id")))
		writeJSON(w, detail, err)
	}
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
		detail, err := e.GetInstance(v1.InstanceID(r.PathValue("id")))
		writeJSON(w, detail, err)
	}
}

// resumeInstance 恢复指定作用域：请求体 {"nodeId":"..."}，nodeId 省略表示实例根。
func resumeInstance(e *engine.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			NodeID string `json:"nodeId"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		err := e.Resume(v1.InstanceID(r.PathValue("id")), v1.NodeID(strings.TrimSpace(req.NodeID)))
		writeJSON(w, map[string]string{"status": "resumed"}, err)
	}
}

// pauseInstance 暂停指定作用域及其全部后代：请求体 {"nodeId":"..."}，省略表示实例根。
func pauseInstance(e *engine.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			NodeID string `json:"nodeId"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		err := e.Pause(v1.InstanceID(r.PathValue("id")), v1.NodeID(strings.TrimSpace(req.NodeID)))
		writeJSON(w, map[string]string{"status": "paused"}, err)
	}
}

// terminateInstance 终止实例：请求体 {"reason":"..."}。
func terminateInstance(e *engine.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Reason string `json:"reason"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		err := e.Terminate(v1.InstanceID(r.PathValue("id")), req.Reason)
		writeJSON(w, map[string]string{"status": "terminated"}, err)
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
