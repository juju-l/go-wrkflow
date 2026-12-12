package engine

import (
	"time"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
	"vipex.cc/wkf/util/ext"
)

// runActionChain 执行节点的 Before/Main/After 链。
// Before 失败中断 Main；After 无论 Main 成败都执行。
// 返回节点终结状态与错误信息。
func (e *Engine) runActionChain(node *v1.NodeRecord, ext *v1.Ext, async *ext.AsynCtx) (v1.NodeStatus, string) {
	// BeforeAct：前置检查/预处理，任一失败中断 Main
	for i := range ext.BeforeAct {
		act := &ext.BeforeAct[i]
		rec := e.execAct(node, act, &ext.Retry, v1.ActBefore, async)
		node.Acts = append(node.Acts, rec)
		if rec.Status == v1.ActFailed {
			return v1.NodeFailed, rec.Err
		}
	}

	// Main Action
	var mainRec *v1.ActRecord
	for i := range ext.Action {
		act := &ext.Action[i]
		mainRec = e.execAct(node, act, &ext.Retry, v1.ActMain, async)
		node.Acts = append(node.Acts, mainRec)
	}
	if mainRec != nil && mainRec.Status == v1.ActFailed {
		return v1.NodeFailed, mainRec.Err
	}
	// 节点输出取 Main 动作输出；Before/After 不进入节点输出
	if mainRec != nil {
		node.Output = mainRec.Output
	}

	// AfterAct：始终执行，失败不改变主状态
	for i := range ext.AfterAct {
		act := &ext.AfterAct[i]
		rec := e.execAct(node, act, &ext.Retry, v1.ActAfter, async)
		node.Acts = append(node.Acts, rec)
	}

	return v1.NodeSucceeded, ""
}

// execAct 执行单个动作，套动作级重试；超时/取消由节点子上下文承载，写入 ActRecord。
func (e *Engine) execAct(node *v1.NodeRecord, act *v1.Act, retry *v1.Retry, kind v1.ActKind, async *ext.AsynCtx) *v1.ActRecord {
	rec := &v1.ActRecord{
		Kind:    kind,
		Name:    actName(act),
		Input:   copyParams(act.Params),
		Status:  v1.ActRunning,
		CreTime: time.Now(),
	}
	e.publish(v1.EventActStarted, node.InstanceID, node.ID, kind, "", nil)

	exec, err := e.registry.Get(rec.Name)
	if err != nil {
		rec.Status = v1.ActFailed
		rec.Err = err.Error()
		rec.UpTime = time.Now()
		rec.DlvTime = time.Now()
		e.publish(v1.EventActFailed, node.InstanceID, node.ID, kind, "", nil)
		return rec
	}

	maxAttempts := 1
	interval := time.Duration(0)
	if retry.Count > 0 {
		maxAttempts = retry.Count + 1
	}
	if retry.Interval != "" {
		if d, err := time.ParseDuration(retry.Interval); err == nil {
			interval = d
		}
	}

	start := time.Now()
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := async.Err(); err != nil {
			lastErr = err
			break
		}
		out, err := e.executeWithTimeout(exec, act, async)
		if err == nil {
			rec.Output = out
			rec.Status = v1.ActSucceeded
			rec.RetryCount = attempt
			rec.CostMS = time.Since(start).Milliseconds()
			rec.UpTime = time.Now()
			rec.DlvTime = time.Now()
			e.publish(v1.EventActSucceeded, node.InstanceID, node.ID, kind, "", nil)
			return rec
		}
		lastErr = err
		rec.RetryCount = attempt
		if attempt < maxAttempts-1 && interval > 0 {
			time.Sleep(interval)
		}
	}

	rec.Status = v1.ActFailed
	rec.Err = lastErr.Error()
	rec.CostMS = time.Since(start).Milliseconds()
	rec.UpTime = time.Now()
	rec.DlvTime = time.Now()
	e.publish(v1.EventActFailed, node.InstanceID, node.ID, kind, "", nil)
	return rec
}

// executeWithTimeout 执行动作：节点子上下文取消/到期即返回错误，放弃后台 goroutine。
func (e *Engine) executeWithTimeout(exec v1.Executor, act *v1.Act, async *ext.AsynCtx) (v1.Output, error) {
	type result struct {
		out v1.Output
		err error
	}
	ch := make(chan result, 1)
	go func() {
		out, err := exec.Execute(async, *act, e.log)
		ch <- result{out: out, err: err}
	}()

	select {
	case r := <-ch:
		return r.out, r.err
	case <-async.Done():
		return nil, async.Err()
	}
}

func actName(act *v1.Act) v1.ActionName {
	if act == nil {
		return ""
	}
	return v1.ActionName(act.Name)
}

func copyParams(p map[string]any) map[string]any {
	if p == nil {
		return nil
	}
	out := make(map[string]any, len(p))
	for k, v := range p {
		out[k] = v
	}
	return out
}

func parseDuration(p string) time.Duration {
	if p == "" {
		return 0
	}
	d, err := time.ParseDuration(p)
	if err != nil {
		return 0
	}
	return d
}
