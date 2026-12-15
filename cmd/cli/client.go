package main

import (
	"fmt"
	"net/http"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
)

// Client CLI 协议客户端：与 restapi 建立一条 cli/v1 连接，按一问一答串行收发，
// 不持有引擎或总线。连接懒建立，首次请求时拨号升级。
type Client struct {
	baseURL string
	conn    *cliConn
}

func NewClient(baseURL string) *Client {
	return &Client{baseURL: baseURL}
}

// Close 主动关闭协议连接；进程退出的常规场景可省略。
func (c *Client) Close() {
	if c.conn != nil {
		c.conn.Close()
		c.conn = nil
	}
}

// terminalSet 视为终态、停止轮询的实例状态集合。Suspended 等待人工 Resume，也算本轮终止。
var terminalSet = map[v1.InstanceStatus]bool{
	v1.InstanceCompleted:  true,
	v1.InstanceFailed:     true,
	v1.InstanceTerminated: true,
	v1.InstanceSuspended:  true,
}

func (c *Client) do(method, path string, body any, out any) error {
	if c.conn == nil {
		conn, err := dialCLI(c.baseURL)
		if err != nil {
			return err
		}
		c.conn = conn
	}
	if err := c.conn.do(method, path, body, out); err != nil {
		// 连接已不可用：丢掉句柄，避免后续请求复用一个半死连接。
		c.conn = nil
		return err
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
