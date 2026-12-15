package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
	"go-wrkflow/internal/engine"
	"go-wrkflow/util/id"
)

// currentAuthName 当前登录用户名：暂时硬编码 admin。
// 接入真实登录后改为从 JWT 里取（见 README「REST 侧业务规则与 auth_id」），
// 其余逻辑不用改：仍是「按用户名查 auth.id，再写进 biz.auth_id」。
const currentAuthName = "admin"

// bizInsertSQL REST 侧业务落库语句；文件存储与 PostgreSQL 共用同一份 SQL。
const bizInsertSQL = `INSERT INTO biz (id, auth_id, instance_id, name, creTime, upTime, dlvTime)
        VALUES ($1, $2, $3, $4, $5, $6, $7)`

// bizSeq 实例名序号（inst-<n>）：启动时按已落库实例数续接，失败不回退、允许跳号。
var bizSeq atomic.Int64

// resolveAuthID 按用户名查 auth 存储拿 auth_id；SQL 与文件存储通用。
func resolveAuthID(ctx context.Context, store v1.AuthStore, name string) (string, error) {
	if store == nil {
		return "", errors.New("auth store is not configured")
	}
	res, err := store.Run(ctx, "SELECT id FROM auth WHERE name = $1", name)
	if err != nil {
		return "", fmt.Errorf("query auth by name %q: %w", name, err)
	}
	if len(res.Rows) == 0 {
		return "", fmt.Errorf("auth user %q not found", name)
	}
	authID, _ := res.Rows[0]["id"].(string)
	if authID == "" {
		return "", fmt.Errorf("auth user %q has empty id", name)
	}
	return authID, nil
}

// instanceTotal 取当前实例总数，用于重启后实例名序号续接。
func instanceTotal(e *engine.Engine) int64 {
	page, err := e.ListInstances(v1.PageQuery{Page: 1, Size: 1})
	if err != nil {
		return 0
	}
	return int64(page.Total)
}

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
		// 当前登录用户 → auth_id；真实业务这里换成 JWT 解析出的用户名。
		authID, err := resolveAuthID(r.Context(), e.AuthStore(), currentAuthName)
		if err != nil {
			writeJSON(w, nil, err)
			return
		}
		// REST 侧规则：name 暂用 inst-<序号>，其余字段取请求与当前时间。
		save := func(in map[string]any) (string, []any, error) {
			instID, _ := in["instanceId"].(string)
			now := time.Now().UTC()
			name := fmt.Sprintf("inst-%d", bizSeq.Add(1))
			return bizInsertSQL, []any{id.New(), authID, instID, name, now, now, nil}, nil
		}
		instID, err := e.RunByTemplateID(v1.TemplateID(req.TemplateID), save, req.Vars)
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

// instanceName 用实例 ID 反查业务名：GET /api/v1/instances/{id}/name。
// 名称只存在于 biz 记录，View 投影不携带该字段，真正做到状态机对业务字段零侵入；
// 查不到（无 biz 记录）时返回 200 与空字符串，由调用方自行回退显示。
func instanceName(e *engine.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		name := ""
		store := e.BizStore()
		if store != nil && id != "" {
			res, err := store.Run(r.Context(), `SELECT name FROM biz WHERE instance_id = $1`, id)
			if err != nil {
				writeJSON(w, nil, err)
				return
			}
			if len(res.Rows) > 0 {
				name, _ = res.Rows[0]["name"].(string)
			}
		}
		writeJSON(w, map[string]string{"instanceId": id, "name": name}, nil)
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

// statusFor 把领域错误映射为合适的 HTTP 状态码：
// 资源不存在 → 404，状态冲突（暂停/恢复/取消时机不对）→ 409，其余 → 500。
func statusFor(err error) int {
	switch {
	case errors.Is(err, v1.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, v1.ErrSuspended),
		errors.Is(err, v1.ErrNodeNotRunning),
		errors.Is(err, v1.ErrAlreadyResumed),
		errors.Is(err, v1.ErrTerminated):
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}

func writeJSON(w http.ResponseWriter, data any, err error) {
	if err != nil {
		status := statusFor(err)
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(data)
}
