package main

import (
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
	"go-wrkflow/util/ext"
)

// RegisterSleep 向注册表注册 sleep 延时动作，供 config 模板的演示链路跑通。
// 业务侧接入自有 Executor 后可替换；sleep 仅用于演示长运行进度观测。
func RegisterSleep(reg v1.Registry) {
	reg.Register(&v1.FuncExecutor{Action: "sleep", Run: sleepRun})
}

// sleepSlice 分段粒度：拆分等待以便及时响应暂停/取消，避免长时间睡死。
const sleepSlice = 200 * time.Millisecond

// sleepRun 按参数等待指定时长，等待可被上下文取消/超时打断，并在暂停态挂起。
// 支持参数：duration/delay（如 2s / 1500ms）、seconds（数值秒）。
func sleepRun(ctx *ext.AsynCtx, act v1.Act, log v1.Logger) (v1.Output, error) {
	d := sleepDuration(act.Params)
	if d > 0 {
		if ctx == nil {
			time.Sleep(d)
		} else if err := sleepPausable(ctx, d); err != nil {
			return nil, err
		}
	}
	return v1.Output{"slept_ms": d.Milliseconds()}, nil
}

// sleepPausable 分段等待总时长 d：每段开始前检查取消并等待恢复；
// 暂停期间不计入已等待时长，恢复后继续剩余部分。
func sleepPausable(ctx *ext.AsynCtx, d time.Duration) error {
	remain := d
	for remain > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := ctx.WaitPause(); err != nil {
			return err
		}
		slice := remain
		if slice > sleepSlice {
			slice = sleepSlice
		}
		select {
		case <-time.After(slice):
			remain -= slice
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// sleepDuration 解析休眠时长：优先 duration/delay 字符串，其次 seconds 数值；无法解析返回 0。
func sleepDuration(p map[string]any) time.Duration {
	if p == nil {
		return 0
	}
	for _, key := range []string{"duration", "delay"} {
		if v, ok := p[key]; ok {
			if d, ok := asDuration(v); ok {
				return d
			}
		}
	}
	if v, ok := p["seconds"]; ok {
		if d, ok := asDuration(v); ok {
			return d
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
