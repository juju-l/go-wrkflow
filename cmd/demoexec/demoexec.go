package demoexec

import (
	"time"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
)

// sampleExec 内置示例执行器：返回确定性输出，不做真实业务，仅供 CLI / REST / WS demo 与自测。
type sampleExec struct {
	name v1.ActionName
	out  v1.Output
}

func (s *sampleExec) Name() v1.ActionName       { return s.name }
func (s *sampleExec) SetName(n v1.ActionName)    { s.name = n }
func (s *sampleExec) Execute(_ v1.Context, _ v1.Act) (v1.Output, error) {
	return s.out, nil
}

// sampleNames 内置示例动作名，覆盖 examples 模板中的常用动作。
var sampleNames = []string{
	"hello", "echo", "noop",
	"log-start", "log-end",
	"check-stock", "lock-stock", "reserve-coupon", "create-order", "ship-order",
}

// sleepExec 延时执行器：按参数休眠指定时长，用于演示长运行、观察进行中进度。
// 支持参数：duration（如 2s / 1500ms）、delay（同 duration）、seconds（数值秒）。
type sleepExec struct{}

func (sleepExec) Name() v1.ActionName { return "sleep" }
func (sleepExec) SetName(v1.ActionName) {}
func (sleepExec) Execute(_ v1.Context, act v1.Act) (v1.Output, error) {
	d := sleepDuration(act.Params)
	if d > 0 {
		time.Sleep(d)
	}
	return v1.Output{"slept_ms": d.Milliseconds()}, nil
}

// Register 向注册表注册内置示例动作与延时动作。
func Register(reg v1.Registry) {
	for _, n := range sampleNames {
		reg.Register(&sampleExec{
			name: v1.ActionName(n),
			out:  v1.Output{"action": n, "status": "ok"},
		})
	}
	reg.Register(sleepExec{})
}

// sleepDuration 解析休眠时长：优先 duration/delay 字符串，其次 seconds 数值。
func sleepDuration(p *map[string]any) time.Duration {
	if p == nil {
		return 0
	}
	m := *p
	for _, key := range []string{"duration", "delay"} {
		if v, ok := m[key]; ok {
			if d, ok := asDuration(v); ok {
				return d
			}
		}
	}
	if v, ok := m["seconds"]; ok {
		switch n := v.(type) {
		case float64:
			return time.Duration(n*1000) * time.Millisecond
		case int:
			return time.Duration(n*1000) * time.Millisecond
		}
	}
	return 0
}

func asDuration(v any) (time.Duration, bool) {
	switch s := v.(type) {
	case string:
		if d, err := time.ParseDuration(s); err == nil {
			return d, true
		}
	case float64:
		return time.Duration(s*1000) * time.Millisecond, true
	case int:
		return time.Duration(s*1000) * time.Millisecond, true
	}
	return 0, false
}
