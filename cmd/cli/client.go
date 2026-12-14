package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
)

// Client 纯 HTTP 客户端：只经 REST 与 restapi 服务端交互，不持有引擎或总线。
type Client struct {
	baseURL string
	hc      *http.Client
}

func NewClient(baseURL string) *Client {
	return &Client{baseURL: baseURL, hc: &http.Client{Timeout: 10 * time.Second}}
}

// terminalSet 视为终态、停止轮询的实例状态集合。Suspended 等待人工 Resume，也算本轮终止。
var terminalSet = map[v1.InstanceStatus]bool{
	v1.InstanceCompleted:  true,
	v1.InstanceFailed:     true,
	v1.InstanceTerminated: true,
	v1.InstanceSuspended:  true,
}

func (c *Client) do(method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = io.NopCloser(bytes.NewReader(b))
	}

	req, err := http.NewRequest(method, c.baseURL+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var perr struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &perr)
		if perr.Error == "" {
			perr.Error = string(data)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, perr.Error)
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return err
		}
	}
	return nil
}

// CreateInstance 按模板 ID 拉起实例，返回实例 ID。
func (c *Client) CreateInstance(tplID string, vars map[string]any) (string, error) {
	var resp struct {
		InstanceID string `json:"instanceId"`
	}
	err := c.do(http.MethodPost, "/api/v1/instances", map[string]any{
		"templateId": tplID,
		"vars":       vars,
	}, &resp)
	if err != nil {
		return "", err
	}
	return resp.InstanceID, nil
}

func (c *Client) ListTemplates() ([]v1.TemplateView, error) {
	var list []v1.TemplateView
	err := c.do(http.MethodGet, "/api/v1/templates", nil, &list)
	return list, err
}

func (c *Client) GetTemplate(id string) (*v1.TemplateDetailView, error) {
	var detail v1.TemplateDetailView
	err := c.do(http.MethodGet, "/api/v1/templates/"+id, nil, &detail)
	return &detail, err
}

func (c *Client) ListInstances(page, size int) (*v1.PageResult, error) {
	var res v1.PageResult
	path := fmt.Sprintf("/api/v1/instances?page=%d&size=%d", page, size)
	err := c.do(http.MethodGet, path, nil, &res)
	return &res, err
}

func (c *Client) GetInstance(id string) (*v1.InstanceDetailView, error) {
	var detail v1.InstanceDetailView
	err := c.do(http.MethodGet, "/api/v1/instances/"+id, nil, &detail)
	return &detail, err
}

func (c *Client) Resume(id, nodeID string) error {
	return c.do(http.MethodPost, "/api/v1/instances/"+id+"/resume", map[string]any{"nodeId": nodeID}, nil)
}

// Pause 暂停实例根（nodeID 为空）或指定节点作用域及其全部后代。
func (c *Client) Pause(id, nodeID string) error {
	body := map[string]any{}
	if nodeID != "" {
		body["nodeId"] = nodeID
	}
	return c.do(http.MethodPost, "/api/v1/instances/"+id+"/pause", body, nil)
}

func (c *Client) Terminate(id, reason string) error {
	return c.do(http.MethodPost, "/api/v1/instances/"+id+"/terminate", map[string]any{"reason": reason}, nil)
}

// WaitInstance 轮询实例详情直到进入终态；progress 每轮回调当前详情用于增量打印。
// interval 为轮询间隔，timeout 为最大等待时长；超时返回错误。
func (c *Client) WaitInstance(id string, timeout, interval time.Duration, progress func(*v1.InstanceDetailView)) (*v1.InstanceDetailView, error) {
	deadline := time.Now().Add(timeout)
	var last *v1.InstanceDetailView
	for {
		detail, err := c.GetInstance(id)
		if err != nil {
			return last, err
		}
		last = detail
		if progress != nil {
			progress(detail)
		}
		if terminalSet[detail.Status] {
			return detail, nil
		}
		if time.Now().After(deadline) {
			return last, fmt.Errorf("wait instance %s timeout after %s", id, timeout)
		}
		time.Sleep(interval)
	}
}
