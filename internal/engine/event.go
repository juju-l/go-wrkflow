package engine

import (
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
	"go-wrkflow/util/id"
)

// publish 构造事件并双发：写入事件总线订阅，同时记录审计。
// operator 记录触发操作的人/系统；host 标识处理实例的机器。
func (e *Engine) publish(typ v1.EventType, instID v1.InstanceID, nodeID v1.NodeID, actKind v1.ActKind, operator string, payload map[string]any) {
	evt := &v1.Event{
		ID:         id.New(),
		Type:       typ,
		InstanceID: instID,
		NodeID:     nodeID,
		ActKind:    actKind,
		CreTime:    time.Now(),
		Operator:   operator,
		Host:       e.host,
		Payload:    payload,
	}
	e.bus.Publish(evt)
	e.audit.Record(evt)
}
