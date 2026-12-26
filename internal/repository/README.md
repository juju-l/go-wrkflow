# repository 仓储实现

仓储契约定义在 `app/vipex.cc/wkf/v1/contract.go` 的 `Repository` 接口；当前内置内存实现 `memory.go` 与本地 JSON 文件实现 `file.go`。模板、实例/节点/动作，以及**事件审计留存**（`SaveEvent / QueryEvents`）都纳入同一仓储。本文件给出 **PostgreSQL + GORM** 后端的落地参考：建表 SQL、GORM 模型与 `Repository` 实现骨架。引擎编排只依赖 `Repository` 接口，替换后端不改 engine。

> 下文代码为接入参考，尚未落库到 `internal/repository`；确认方案后按此实现。

## 1. 依赖引入

```bash
go get gorm.io/gorm
go get gorm.io/driver/postgres
go get gorm.io/datatypes
```

## 2. 建表 SQL（PostgreSQL）

记录分层为 `模板 / 实例 / 节点 / 动作 / 事件` 五张表（前四张承载最新态，`wkf_events` 承载审计时间线）；`map[string]any` 与 `Output` 用 `jsonb` 存储。

```sql
-- 模板：三键 (id, version, description) 唯一
CREATE TABLE IF NOT EXISTS wkf_templates (
    id            VARCHAR(64)  NOT NULL,
    api_version   VARCHAR(32)  NOT NULL DEFAULT '',
    kind          VARCHAR(32)  NOT NULL DEFAULT '',
    version       VARCHAR(32)  NOT NULL DEFAULT '',
    description   VARCHAR(255) NOT NULL DEFAULT '',
    spec          JSONB        NOT NULL DEFAULT '{}'::jsonb,
    cre_time      TIMESTAMPTZ  NOT NULL,
    up_time       TIMESTAMPTZ  NOT NULL,
    dlv_time      TIMESTAMPTZ  NOT NULL,
    PRIMARY KEY (id, version, description)
);

-- 实例
CREATE TABLE IF NOT EXISTS wkf_instances (
    id               VARCHAR(64)  NOT NULL PRIMARY KEY,
    api_version      VARCHAR(32)  NOT NULL DEFAULT '',
    template_id      VARCHAR(64)  NOT NULL DEFAULT '',
    template_version VARCHAR(32)  NOT NULL DEFAULT '',
    description      VARCHAR(255) NOT NULL DEFAULT '',
    status           VARCHAR(24)  NOT NULL DEFAULT '',
    is_pause         BOOLEAN      NOT NULL DEFAULT FALSE,
    vars             JSONB        NOT NULL DEFAULT '{}'::jsonb,
    reason           VARCHAR(255) NOT NULL DEFAULT '',
    cre_time         TIMESTAMPTZ  NOT NULL,
    up_time          TIMESTAMPTZ  NOT NULL,
    dlv_time         TIMESTAMPTZ  NOT NULL
);
CREATE INDEX idx_wkf_instances_template ON wkf_instances (template_id);
CREATE INDEX idx_wkf_instances_status   ON wkf_instances (status);

-- 节点
CREATE TABLE IF NOT EXISTS wkf_nodes (
    instance_id VARCHAR(64)  NOT NULL,
    id          VARCHAR(64)  NOT NULL PRIMARY KEY,
    parent_id   VARCHAR(64)  NOT NULL DEFAULT '',
    level       VARCHAR(16)  NOT NULL DEFAULT '',
    template_id VARCHAR(64)  NOT NULL DEFAULT '',
    status      VARCHAR(24)  NOT NULL DEFAULT '',
    is_pause    BOOLEAN      NOT NULL DEFAULT FALSE,
    is_resume   BOOLEAN      NOT NULL DEFAULT FALSE,
    input       JSONB        NOT NULL DEFAULT '{}'::jsonb,
    output      JSONB        NOT NULL DEFAULT '{}'::jsonb,
    retry_count INTEGER      NOT NULL DEFAULT 0,
    err         VARCHAR(255) NOT NULL DEFAULT '',
    cost_ms     BIGINT       NOT NULL DEFAULT 0,
    cre_time     TIMESTAMPTZ  NOT NULL,
    up_time     TIMESTAMPTZ  NOT NULL,
    dlv_time    TIMESTAMPTZ  NOT NULL
);
CREATE INDEX idx_wkf_nodes_instance ON wkf_nodes (instance_id);

-- 动作（归属节点）
CREATE TABLE IF NOT EXISTS wkf_acts (
    id          BIGSERIAL    PRIMARY KEY,
    instance_id VARCHAR(64)  NOT NULL,
    node_id     VARCHAR(64)  NOT NULL,
    kind        VARCHAR(16)  NOT NULL DEFAULT '',
    name        VARCHAR(64)  NOT NULL DEFAULT '',
    input       JSONB        NOT NULL DEFAULT '{}'::jsonb,
    output      JSONB        NOT NULL DEFAULT '{}'::jsonb,
    status      VARCHAR(24)  NOT NULL DEFAULT '',
    err         VARCHAR(255) NOT NULL DEFAULT '',
    cost_ms     BIGINT       NOT NULL DEFAULT 0,
    retry_count INTEGER      NOT NULL DEFAULT 0,
    cre_time     TIMESTAMPTZ  NOT NULL,
    up_time     TIMESTAMPTZ  NOT NULL,
    dlv_time     TIMESTAMPTZ  NOT NULL
);
CREATE INDEX idx_wkf_acts_node      ON wkf_acts (node_id);
CREATE INDEX idx_wkf_acts_instance   ON wkf_acts (instance_id);

-- 事件审计留存（路线 B，事件纳入仓储；只写与按条件查询，不参与恢复）
CREATE TABLE IF NOT EXISTS wkf_events (
    id          VARCHAR(128)  NOT NULL PRIMARY KEY,
    type        VARCHAR(32)   NOT NULL DEFAULT '',
    instance_id VARCHAR(64)  NOT NULL DEFAULT '',
    node_id     VARCHAR(64)   NOT NULL DEFAULT '',
    act_kind    VARCHAR(16)   NOT NULL DEFAULT '',
    operator    VARCHAR(64)   NOT NULL DEFAULT '',
    host        VARCHAR(128)  NOT NULL DEFAULT '',
    payload     JSONB         NOT NULL DEFAULT '{}'::jsonb,
    cre_time    TIMESTAMPTZ   NOT NULL,
    up_time     TIMESTAMPTZ   NOT NULL,
    dlv_time    TIMESTAMPTZ   NOT NULL
);
CREATE INDEX idx_wkf_events_instance ON wkf_events (instance_id);
CREATE INDEX idx_wkf_events_operator ON wkf_events (operator);
CREATE INDEX idx_wkf_events_time     ON wkf_events (cre_time);
```

> 外键（`wkf_nodes.instance_id → wkf_instances.id`、`wkf_acts.node_id → wkf_nodes.id`）可按一致性要求补充；若采用下文"整树删旧插新"的级联策略，需注意删除顺序。生产环境建议用上面的 SQL 初始化，`AutoMigrate` 仅作开发期便利。

## 3. GORM 模型与仓储实现

`internal/repository/pgsql.go`（参考）：

> 时间归属：`Save*` 必须由仓储保证 `CreTime` 非空——新建时零值补 `time.Now()`，更新时保留库中原值；`UpTime / DlvTime` 由引擎写入，仓储不改。

```go
package repository

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/datatypes"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"go-wrkflow/app/vipex.cc/wkf/v1"
)

// ---------- 模型 ----------

type templateModel struct {
	ID          string         `gorm:"column:id;primaryKey"`
	APIVersion  string         `gorm:"column:api_version"`
	Kind        string         `gorm:"column:kind"`
	Version     string         `gorm:"column:version"`
	Description string         `gorm:"column:description"`
	Spec        datatypes.JSON `gorm:"column:spec"`
	CreTime     time.Time      `gorm:"column:cre_time"`
	UpTime      time.Time      `gorm:"column:up_time"`
	DlvTime     time.Time      `gorm:"column:dlv_time"`
}

func (templateModel) TableName() string { return "wkf_templates" }

type actModel struct {
	ID         uint           `gorm:"column:id;primaryKey;autoIncrement"`
	InstanceID string         `gorm:"column:instance_id"`
	NodeID     string         `gorm:"column:node_id"`
	Kind       string         `gorm:"column:kind"`
	Name       string         `gorm:"column:name"`
	Input      datatypes.JSON `gorm:"column:input"`
	Output     datatypes.JSON `gorm:"column:output"`
	Status     string         `gorm:"column:status"`
	Err        string         `gorm:"column:err"`
	CostMS     int64          `gorm:"column:cost_ms"`
	RetryCount int            `gorm:"column:retry_count"`
	CreTime    time.Time      `gorm:"column:cre_time"`
	UpTime     time.Time      `gorm:"column:up_time"`
	DlvTime    time.Time      `gorm:"column:dlv_time"`
}

func (actModel) TableName() string { return "wkf_acts" }

type nodeModel struct {
	InstanceID string         `gorm:"column:instance_id;index"`
	ID         string         `gorm:"column:id;primaryKey"`
	ParentID   string         `gorm:"column:parent_id"`
	Level      string         `gorm:"column:level"`
	TemplateID string         `gorm:"column:template_id"`
	Status     string         `gorm:"column:status"`
	IsPause    bool           `gorm:"column:is_pause"`
	IsResume   bool           `gorm:"column:is_resume"`
	Input      datatypes.JSON `gorm:"column:input"`
	Output     datatypes.JSON `gorm:"column:output"`
	Acts       []*actModel    `gorm:"foreignKey:NodeID;references:ID"`
	RetryCount int            `gorm:"column:retry_count"`
	Err        string         `gorm:"column:err"`
	CostMS     int64          `gorm:"column:cost_ms"`
	CreTime    time.Time      `gorm:"column:cre_time"`
	UpTime     time.Time      `gorm:"column:up_time"`
	DlvTime    time.Time      `gorm:"column:dlv_time"`
}

func (nodeModel) TableName() string { return "wkf_nodes" }

type instanceModel struct {
	ID              string       `gorm:"column:id;primaryKey"`
	APIVersion     string       `gorm:"column:api_version"`
	TemplateID      string       `gorm:"column:template_id"`
	TemplateVersion string       `gorm:"column:template_version"`
	Description     string       `gorm:"column:description"`
	Status          string       `gorm:"column:status"`
	IsPause         bool         `gorm:"column:is_pause"`
	Vars            datatypes.JSON `gorm:"column:vars"`
	Reason          string       `gorm:"column:reason"`
	CreTime         time.Time    `gorm:"column:cre_time"`
	UpTime          time.Time    `gorm:"column:up_time"`
	DlvTime         time.Time    `gorm:"column:dlv_time"`
	Nodes           []*nodeModel `gorm:"foreignKey:InstanceID;references:ID"`
}

func (instanceModel) TableName() string { return "wkf_instances" }

type eventModel struct {
	ID         string         `gorm:"column:id;primaryKey"`
	Type       string         `gorm:"column:type"`
	InstanceID string         `gorm:"column:instance_id;index"`
	NodeID     string         `gorm:"column:node_id"`
	ActKind    string         `gorm:"column:act_kind"`
	Operator   string         `gorm:"column:operator;index"`
	Host       string         `gorm:"column:host"`
	Payload    datatypes.JSON `gorm:"column:payload"`
	CreTime    time.Time      `gorm:"column:cre_time;index"`
	UpTime     time.Time      `gorm:"column:up_time"`
	DlvTime    time.Time      `gorm:"column:dlv_time"`
}

func (eventModel) TableName() string { return "wkf_events" }

// ---------- 仓储 ----------

type PgsqlRepository struct {
	db *gorm.DB
}

func NewPgsql(dsn string) (*PgsqlRepository, error) {
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		return nil, err
	}
	// 生产用 SQL 脚本建表；AutoMigrate 仅开发期便利。
	if err := db.AutoMigrate(&templateModel{}, &instanceModel{}, &nodeModel{}, &actModel{}, &eventModel{}); err != nil {
		return nil, err
	}
	return &PgsqlRepository{db: db}, nil
}

var _ v1.Repository = (*PgsqlRepository)(nil)

// ---- 模板 ----

func (r *PgsqlRepository) SaveTemplate(tpl *v1.TemplateRecord) error {
	if tpl == nil {
		return errors.New("template record is nil")
	}
	// CreTime 归仓储：更新保留原值，新建零值补当前时间。
	var old templateModel
	err := r.db.Where("id = ? AND version = ? AND description = ?", tpl.ID, tpl.Version, tpl.Description).
		First(&old).Error
	switch {
	case err == nil:
		tpl.CreTime = old.CreTime
		return r.db.Save(toTemplateModel(tpl)).Error
	case errors.Is(err, gorm.ErrRecordNotFound):
		if tpl.CreTime.IsZero() {
			tpl.CreTime = time.Now()
		}
		return r.db.Create(toTemplateModel(tpl)).Error
	default:
		return err
	}
}

func (r *PgsqlRepository) LoadTemplate(id v1.TemplateID, version, description string) (*v1.TemplateRecord, error) {
	var m templateModel
	err := r.db.Where("id = ? AND version = ? AND description = ?", id, version, description).
		First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, v1.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return toTemplateRecord(&m), nil
}

func (r *PgsqlRepository) QueryTemplates(id v1.TemplateID) ([]*v1.TemplateRecord, error) {
	var ms []templateModel
	if err := r.db.Where("id = ?", id).Order("cre_time ASC").Find(&ms).Error; err != nil {
		return nil, err
	}
	out := make([]*v1.TemplateRecord, 0, len(ms))
	for i := range ms {
		out = append(out, toTemplateRecord(&ms[i]))
	}
	return out, nil
}

func (r *PgsqlRepository) QueryAllTemplates() ([]*v1.TemplateRecord, error) {
	var ms []templateModel
	if err := r.db.Order("id ASC, cre_time ASC").Find(&ms).Error; err != nil {
		return nil, err
	}
	out := make([]*v1.TemplateRecord, 0, len(ms))
	for i := range ms {
		out = append(out, toTemplateRecord(&ms[i]))
	}
	return out, nil
}

// ---- 实例 ----

func (r *PgsqlRepository) SaveInstance(inst *v1.InstanceRecord) error {
	if inst == nil {
		return errors.New("instance record is nil")
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		if inst.CreTime.IsZero() {
			var old instanceModel
			err := tx.Select("cre_time").First(&old, "id = ?", inst.ID).Error
			switch {
			case err == nil:
				inst.CreTime = old.CreTime
			case errors.Is(err, gorm.ErrRecordNotFound):
				inst.CreTime = time.Now()
			default:
				return err
			}
		}
		m := toInstanceModel(inst)
		if err := tx.Save(m).Error; err != nil {
			return err
		}
		// 整树回写：清掉旧节点/动作后重建，与文件仓储的整树语义一致。
		if err := tx.Where("instance_id = ?", m.ID).Delete(&actModel{}).Error; err != nil {
			return err
		}
		if err := tx.Where("instance_id = ?", m.ID).Delete(&nodeModel{}).Error; err != nil {
			return err
		}
		for _, n := range m.Nodes {
			n.InstanceID = m.ID
			if err := tx.Create(n).Error; err != nil {
				return err
			}
			for _, a := range n.Acts {
				a.InstanceID = m.ID
				a.NodeID = n.ID
				if err := tx.Create(a).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (r *PgsqlRepository) LoadInstance(id v1.InstanceID) (*v1.InstanceRecord, error) {
	var m instanceModel
	err := r.db.Preload("Nodes").Preload("Nodes.Acts").
		First(&m, "id = ?", string(id)).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, v1.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return toInstanceRecord(&m), nil
}

func (r *PgsqlRepository) QueryInstances(q v1.InstanceQuery) ([]*v1.InstanceRecord, error) {
	tx := r.instanceQuery(q)
	if q.Page > 0 && q.Size > 0 {
		tx = tx.Offset((q.Page - 1) * q.Size).Limit(q.Size)
	}
	var ms []instanceModel
	if err := tx.Order("cre_time ASC").Find(&ms).Error; err != nil {
		return nil, err
	}
	out := make([]*v1.InstanceRecord, 0, len(ms))
	for i := range ms {
		out = append(out, toInstanceRecord(&ms[i]))
	}
	return out, nil
}

func (r *PgsqlRepository) CountInstances(q v1.InstanceQuery) (int, error) {
	var cnt int64
	if err := r.instanceQuery(q).Model(&instanceModel{}).Count(&cnt).Error; err != nil {
		return 0, err
	}
	return int(cnt), nil
}

func (r *PgsqlRepository) instanceQuery(q v1.InstanceQuery) *gorm.DB {
	tx := r.db.Model(&instanceModel{})
	if q.TemplateID != "" {
		tx = tx.Where("template_id = ?", q.TemplateID)
	}
	if q.Status != "" {
		tx = tx.Where("status = ?", q.Status)
	}
	if kw := q.Keyword; kw != "" {
		tx = tx.Where("reason ILIKE ?", "%"+kw+"%")
	}
	return tx
}

func (r *PgsqlRepository) SaveNodeState(node *v1.NodeRecord) error {
	if node == nil {
		return errors.New("node record is nil")
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		if node.CreTime.IsZero() {
			var old nodeModel
			err := tx.Select("cre_time").First(&old, "id = ?", node.ID).Error
			switch {
			case err == nil:
				node.CreTime = old.CreTime
			case errors.Is(err, gorm.ErrRecordNotFound):
				node.CreTime = time.Now()
			default:
				return err
			}
		}
		nm := toNodeModel(node)
		var cnt int64
		if err := tx.Model(&nodeModel{}).Where("id = ?", nm.ID).Count(&cnt).Error; err != nil {
			return err
		}
		if cnt > 0 {
			if err := tx.Save(nm).Error; err != nil {
				return err
			}
		} else if err := tx.Create(nm).Error; err != nil {
			return err
		}
		// 动作级联替换
		if err := tx.Where("node_id = ?", nm.ID).Delete(&actModel{}).Error; err != nil {
			return err
		}
		for _, a := range nm.Acts {
			a.InstanceID = nm.InstanceID
			a.NodeID = nm.ID
			if err := tx.Create(a).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *PgsqlRepository) LoadNodeStates(id v1.InstanceID) ([]*v1.NodeRecord, error) {
	var ms []*nodeModel
	if err := r.db.Preload("Acts").Where("instance_id = ?", string(id)).
		Order("cre_time ASC").Find(&ms).Error; err != nil {
		return nil, err
	}
	out := make([]*v1.NodeRecord, 0, len(ms))
	for i := range ms {
		out = append(out, toNodeRecord(ms[i]))
	}
	return out, nil
}

func (r *PgsqlRepository) SaveContext(id v1.InstanceID, vars map[string]any) error {
	cur, err := r.LoadInstance(id)
	if err != nil {
		return err
	}
	if cur.Vars == nil {
		cur.Vars = make(map[string]any)
	}
	for k, v := range vars {
		cur.Vars[k] = v
	}
	return r.db.Model(&instanceModel{}).Where("id = ?", string(id)).
		Update("vars", datatypes.JSON(mustJSON(cur.Vars))).Error
}

// ---- 事件审计 ----

func (r *PgsqlRepository) SaveEvent(evt *v1.Event) error {
	if evt == nil {
		return errors.New("event is nil")
	}
	return r.db.Save(toEventModel(evt)).Error
}

func (r *PgsqlRepository) QueryEvents(q v1.AuditQuery) ([]*v1.Event, error) {
	tx := r.db.Model(&eventModel{})
	if q.InstanceID != "" {
		tx = tx.Where("instance_id = ?", q.InstanceID)
	}
	if q.Operator != "" {
		tx = tx.Where("operator = ?", q.Operator)
	}
	if !q.Start.IsZero() {
		tx = tx.Where("cre_time >= ?", q.Start)
	}
	if !q.End.IsZero() {
		tx = tx.Where("cre_time <= ?", q.End)
	}
	var ms []eventModel
	if err := tx.Order("cre_time ASC").Find(&ms).Error; err != nil {
		return nil, err
	}
	out := make([]*v1.Event, 0, len(ms))
	for i := range ms {
		out = append(out, toEventRecord(&ms[i]))
	}
	return out, nil
}

// ---------- 映射 ----------

func marshalJSON(v any) datatypes.JSON { return datatypes.JSON(mustJSON(v)) }

func mustJSON(v any) []byte {
	b, err := jsonMarshal(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}

func toTemplateModel(t *v1.TemplateRecord) *templateModel {
	return &templateModel{
		ID:          string(t.ID),
		APIVersion:  t.APIVersion,
		Kind:        t.Kind,
		Version:     t.Version,
		Description: t.Description,
		Spec:        marshalJSON(t.Spec),
		CreTime:     t.CreTime,
		UpTime:      t.UpTime,
		DlvTime:     t.DlvTime,
	}
}

func toTemplateRecord(m *templateModel) *v1.TemplateRecord {
	rec := &v1.TemplateRecord{
		ID:          v1.TemplateID(m.ID),
		APIVersion:  m.APIVersion,
		Kind:        m.Kind,
		Version:     m.Version,
		Description: m.Description,
		CreTime:     m.CreTime,
		UpTime:      m.UpTime,
		DlvTime:     m.DlvTime,
	}
	_ = jsonUnmarshal(m.Spec, &rec.Spec) // 读回后由引擎 ToFlowTpl 重组；数值由 CloneSpec 复原为 int
	return rec
}

func toInstanceModel(inst *v1.InstanceRecord) *instanceModel {
	m := &instanceModel{
		ID:              string(inst.ID),
		APIVersion:      inst.APIVersion,
		TemplateID:      string(inst.TemplateID),
		TemplateVersion: inst.TemplateVersion,
		Description:     inst.Description,
		Status:          string(inst.Status),
		IsPause:         inst.IsPause,
		Vars:            marshalJSON(inst.Vars),
		Reason:          inst.Reason,
		CreTime:         inst.CreTime,
		UpTime:          inst.UpTime,
		DlvTime:         inst.DlvTime,
	}
	for _, n := range inst.Nodes {
		m.Nodes = append(m.Nodes, toNodeModel(n))
	}
	return m
}

func toInstanceRecord(m *instanceModel) *v1.InstanceRecord {
	inst := &v1.InstanceRecord{
		ID:              v1.InstanceID(m.ID),
		APIVersion:      m.APIVersion,
		TemplateID:      v1.TemplateID(m.TemplateID),
		TemplateVersion: m.TemplateVersion,
		Description:     m.Description,
		Status:          v1.InstanceStatus(m.Status),
		IsPause:         m.IsPause,
		Vars:            unmarshalMap(m.Vars),
		Reason:          m.Reason,
		CreTime:         m.CreTime,
		UpTime:          m.UpTime,
		DlvTime:         m.DlvTime,
	}
	for _, n := range m.Nodes {
		inst.Nodes = append(inst.Nodes, toNodeRecord(n))
	}
	return inst
}

func toNodeModel(n *v1.NodeRecord) *nodeModel {
	m := &nodeModel{
		InstanceID: string(n.InstanceID),
		ID:         string(n.ID),
		ParentID:   string(n.ParentID),
		Level:      string(n.Level),
		TemplateID: n.TemplateID,
		Status:     string(n.Status),
		IsPause:    n.IsPause,
		IsResume:   n.IsResume,
		Input:      marshalJSON(n.Input),
		Output:     marshalJSON(n.Output),
		RetryCount: n.RetryCount,
		Err:        n.Err,
		CostMS:     n.CostMS,
		CreTime:    n.CreTime,
		UpTime:     n.UpTime,
		DlvTime:    n.DlvTime,
	}
	for _, a := range n.Acts {
		m.Acts = append(m.Acts, toActModel(a))
	}
	return m
}

func toNodeRecord(m *nodeModel) *v1.NodeRecord {
	n := &v1.NodeRecord{
		InstanceID: v1.InstanceID(m.InstanceID),
		ID:         v1.NodeID(m.ID),
		ParentID:   v1.NodeID(m.ParentID),
		Level:      v1.NodeLevel(m.Level),
		TemplateID: m.TemplateID,
		Status:     v1.NodeStatus(m.Status),
		IsPause:    m.IsPause,
		IsResume:   m.IsResume,
		Input:      unmarshalMap(m.Input),
		Output:     unmarshalOutput(m.Output),
		RetryCount: m.RetryCount,
		Err:        m.Err,
		CostMS:     m.CostMS,
		CreTime:    m.CreTime,
		UpTime:     m.UpTime,
		DlvTime:    m.DlvTime,
	}
	for _, a := range m.Acts {
		n.Acts = append(n.Acts, toActState(a))
	}
	return n
}

func toActModel(a *v1.ActState) *actModel {
	return &actModel{
		InstanceID: "", // 由节点/实例回填
		NodeID:     "",
		Kind:       string(a.Kind),
		Name:       string(a.Name),
		Input:      marshalJSON(a.Input),
		Output:     marshalJSON(a.Output),
		Status:     string(a.Status),
		Err:        a.Err,
		CostMS:     a.CostMS,
		RetryCount: a.RetryCount,
		CreTime:    a.CreTime,
		UpTime:     a.UpTime,
		DlvTime:    a.DlvTime,
	}
}

func toActState(m *actModel) *v1.ActState {
	return &v1.ActState{
		Kind:       v1.ActKind(m.Kind),
		Name:       v1.ActionName(m.Name),
		Input:      unmarshalMap(m.Input),
		Output:     unmarshalOutput(m.Output),
		Status:     v1.ActStatus(m.Status),
		Err:        m.Err,
		CostMS:     m.CostMS,
		RetryCount: m.RetryCount,
		CreTime:    m.CreTime,
		UpTime:     m.UpTime,
		DlvTime:    m.DlvTime,
	}
}

func toEventModel(e *v1.Event) *eventModel {
	return &eventModel{
		ID:         e.ID,
		Type:       string(e.Type),
		InstanceID: string(e.InstanceID),
		NodeID:     string(e.NodeID),
		ActKind:    string(e.ActKind),
		Operator:   e.Operator,
		Host:       e.Host,
		Payload:    marshalJSON(e.Payload),
		CreTime:    e.CreTime,
		UpTime:     e.UpTime,
		DlvTime:    e.DlvTime,
	}
}

func toEventRecord(m *eventModel) *v1.Event {
	return &v1.Event{
		ID:         m.ID,
		Type:       v1.EventType(m.Type),
		InstanceID: v1.InstanceID(m.InstanceID),
		NodeID:     v1.NodeID(m.NodeID),
		ActKind:    v1.ActKind(m.ActKind),
		Operator:   m.Operator,
		Host:       m.Host,
		Payload:    unmarshalMap(m.Payload),
		CreTime:    m.CreTime,
		UpTime:     m.UpTime,
		DlvTime:    m.DlvTime,
	}
}
```

JSON 辅助函数（`encoding/json` 薄封装）：

```go
func jsonMarshal(v any) ([]byte, error) {
	if v == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(v)
}

func jsonUnmarshal(b datatypes.JSON, v any) error {
	if len(b) == 0 {
		return nil
	}
	return json.Unmarshal(b, v)
}

func unmarshalMap(b datatypes.JSON) map[string]any {
	if len(b) == 0 {
		return nil
	}
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

func unmarshalOutput(b datatypes.JSON) v1.Output {
	if len(b) == 0 {
		return nil
	}
	var out v1.Output
	_ = json.Unmarshal(b, &out)
	return out
}
```

> `unmarshalMap` 反序列化到 `map[string]any`，`unmarshalOutput` 反序列化到 `v1.Output`（同为 `map[string]any`），空值返回 `nil`。文件头需引入 `encoding/json`。

## 4. 装配替换

`cmd/restapi/main.go` 中把文件仓储替换为 PG 后端（DSN 按环境配置）：

```go
repo, err := repository.NewPgsql("host=127.0.0.1 user=wkf password=*** dbname=wkf port=5432 sslmode=disable")
if err != nil {
	fmt.Fprintln(os.Stderr, "init repository:", err)
	os.Exit(1)
}
```

引擎装配 `engine.WithRepository(repo)` 不变。

## 5. 事件审计留存（已落地）与快照结论

### 已落地决策

- **路线 B**：事件纳入 `Repository`，契约新增 `SaveEvent / QueryEvents`；`internal/audit` 作为适配层转发仓储，`AuditLogger` 接口保持不变。
- **file 后端**：`data/events/<eventId>.json`，**一条事件一个文件**，平铺在 `events/` 下，文件名即事件 ID（`id.New()` 生成的 UUID），写入走临时文件 + `rename` 保证单条原子可见；启动时只扫描 `events` 根目录的 `*.json` 回填内存，查询复用内存过滤结果；子目录与非 `*.json` 文件一律忽略（不再兼容旧格式）。事件的 `instanceId` 为空时 `SaveEvent` 直接返回 `event instance id is required`，既不入内存也不落盘（审计记录必须能归属到实例，否则直接拒绝）。
- **同步写**：`Record` 内直接落盘，无异步缓冲与批量刷写。
- **不清理**：当前不做过期归档或删除，事件长期保留。
- **容错**：加载时单个事件文件解析失败会被跳过，不再因为一行坏 JSON 导致整个仓储初始化失败。
- **不做快照**：不落整树历史版本，不提供 `LoadSnapshot` 一类的恢复读取方法。

### 事件排序的已知限制

`QueryEvents` 仅按 `CreTime` 升序排序，**没有稳定的次级排序键**：

- 同一毫秒/微秒内产生的多条事件（例如一个 Task 完成后连带触发的 Stage 汇总、后继派发）时间戳可能相同，返回顺序在内存切片与文件加载之间不保证一致；
- 文件布局为"一条一个文件"且平铺，落盘顺序不再天然保留（不再有追加式日志的写入顺序），只能依赖时间戳；
- 事件 ID 为 UUID v4，不含时间信息，不能作为排序依据。

当前处理：接受该限制，调用方如需严格的同刻顺序，可在 `Payload` 中自行写入业务序号后按该字段二次排序。后续若需要强顺序，建议给 `wkf_events` 增加自增 `seq` 列（SQL 后端）或在 `Event` 结构上补一个单调序号字段。

### 留存边界（不做快照的固有损失）

事件记录的是"谁、何时、对哪个实例/节点、触发了什么类型的流转、来自哪台主机"，`Payload` 多为空。它**回答不了**：

- 某时点整棵树各节点的完整输入 / 输出 / 上下文 vars；
- 失败现场的完整入参与返回值；
- 历史版本的整树状态（仓储只存最新态，历史被覆盖）。

若后续需要回溯完整现场，再另立快照方案：在契约补 `SaveSnapshot / QuerySnapshots`（仍不做恢复 load），并在 PG 落地快照表与实现。

### 快照评估结论（当前不做）

| 用途 | 是否需要快照表 | 说明 |
| --- | --- | --- |
| 故障恢复 / 断点续跑 | 不需要 | 节点级最新态持久化已支撑 `Recover` 续跑，快照表不解决续跑问题。 |
| 审计回溯 / 时点复盘 / 流程重放 | 需要 | 要还原某时点完整状态，必须固化当时实例树（含节点/动作/输出）；事件流不足以重建全貌。 |
| 人工回滚到历史状态 | 需要 | 依赖历史快照作为回滚数据源。 |

当前阶段目标是续跑与最新态观测，最新态记录已满足；每动作快照会显著放大写入量与存储，故暂不引入。未来重启快照时，建议**只在控制点落快照**（实例终态、暂停、恢复、终止、失败），而非每个节点/动作变更都写。

## 6. 原生 SQL 执行器（BizStore / AuthStore 参考实现）

业务数据与认证数据的两个 SQL 执行口定义在 v1 包：

| 接口 | 文件 | 用途 |
| --- | --- | --- |
| `v1.BizStore` | `app/vipex.cc/wkf/v1/biz_store.go` | 纯业务数据读写 |
| `v1.AuthStore` | `app/vipex.cc/wkf/v1/auth_store.go` | 用户/凭证/会话等认证数据 |

参考实现在 `internal/repository/sql_store.go`（只依赖 `database/sql`，驱动由调用方注册）：

```go
db, _ := sql.Open("pgx", dsn)
bizStore := repository.NewSQLStore(db)
```

- 只负责执行调用方传入的 SQL，不做表名白名单、字段映射、事务编排；风险与缓解见项目根 `README.md`「业务 SQL 存取接口（BizStore / AuthStore）」。
- 建议业务数据放独立 schema（如 `biz`）并单独授权，避免动作访问到本文档第 2 节列出的引擎表。
- 单次调用为单语句原子；多语句事务封装为数据库函数后一次调用。
- 不做行数限制与隐式截断，分页由调用方在 SQL 中自带 `LIMIT/OFFSET` 与 `ORDER BY`。

## 7. 文件存储实现（FileStore：bizs / auths）

尚未接数据库时用文件实现，一个 `FileStore` 同时满足 `v1.BizStore` 与 `v1.AuthStore`：

```go
store, _ := repository.NewFileStore(dataDir) // 确保 <data>/bizs、<data>/auths 存在
if id, created, _ := store.SeedAdminAuth(); created {
    log.Println("seeded admin auth:", id)
}
eng := engine.New(engine.WithBizStore(store), engine.WithAuthStore(store))
```

目录与文件约定：

| 表 | 目录 | 文件名 | 支持的操作 |
| --- | --- | --- | --- |
| `biz` / `bizs` | `<data>/bizs` | `<id>.json` | `INSERT`（一条语句一个文件，按 `id` 覆盖写）；模糊查询 `SELECT <cols> FROM biz WHERE name ILIKE $1` |
| `auth` / `auths` | `<data>/auths` | `<id>.json` | 等值查询：`SELECT id FROM auth WHERE name = $1`；写入返回 `v1.ErrNotImplemented` |

- 只解析 `INSERT INTO <tbl> (cols) VALUES ($1,$2,...)` 与 `SELECT <cols|*> FROM <tbl> [WHERE c1 = $1 AND c2 = 'x']`；取值支持 `$n`、`NULL`、布尔、单引号字符串（`''` 转义）、数字；
- 查询逐条读 JSON 过滤，列按 SQL 顺序投影（`*` 按字典序），查不到返回空结果而非错误；`WHERE` 支持 `=`、`ILIKE` 与 `AND`，其余操作符报错；
- `ILIKE` 大小写不敏感，但只解释模式**首尾**的 `%`（前缀 / 后缀 / 包含 / 全等四种），`_` 与中间的 `%` 一律按字面字符比较；模式剥掉首尾 `%` 后为空即“命中全部”（等价于不过滤）。`ORDER BY` / `LIMIT` / `OFFSET` 不解析，由调用方在内存完成排序与截断——与 PostgreSQL 的完整 `ILIKE` 语义存在差异，切库前需复核调用方 SQL；
- 不支持 `UPDATE/DELETE/JOIN/聚合/now()`，遇到即报错；时间由回调通过 `args` 传入（UTC RFC3339 序列化）；
- 文件按 SQL 列顺序序列化，写入走「临时文件 + rename」原子替换，进程内加锁；
- `SeedAdminAuth` 幂等：`auths` 下已存在 `name=admin` 的记录就跳过，内容为 `id/name/creTime/upTime/dlvTime(null)`，文件名即 `id`。

切 PostgreSQL 时把 `WithBizStore` / `WithAuthStore` 换成 `SQLStore` 实例即可，`BizSaveFunc` 与调用方代码不改。
