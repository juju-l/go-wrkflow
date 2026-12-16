package repository

import (
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
)

// MemoryRepository 内存实现，后续可替换 DB/Redis 后端
type MemoryRepository struct {
	mu        sync.RWMutex
	templates map[v1.TemplateID][]*v1.TemplateRecord
	instances map[v1.InstanceID]*v1.InstanceRecord
	events    []*v1.Event
}

func NewMemory() *MemoryRepository {
	return &MemoryRepository{
		templates: make(map[v1.TemplateID][]*v1.TemplateRecord),
		instances: make(map[v1.InstanceID]*v1.InstanceRecord),
	}
}

var _ v1.Repository = (*MemoryRepository)(nil)

// SaveTemplate 按唯一键 (ID, Description, Version) 写入；已存在则更新 spec 并保留 CreTime。
// CreTime 由仓储在为零时补；UpTime/DlvTime 由调用方维护，仓储不改写。
func (m *MemoryRepository) SaveTemplate(tpl *v1.TemplateRecord) error {
	if tpl == nil {
		return errors.New("template record is nil")
	}
	spec, err := v1.CloneSpec(tpl.Spec)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	cp := *tpl
	cp.Spec = spec
	list := m.templates[cp.ID]
	for _, rec := range list {
		if rec.Description == cp.Description && rec.Version == cp.Version {
			cp.CreTime = rec.CreTime
			*rec = cp
			tpl.CreTime = cp.CreTime // 回填调用方，文件仓储随后写盘的就是同一条真值
			return nil
		}
	}
	if cp.CreTime.IsZero() {
		cp.CreTime = time.Now()
	}
	m.templates[cp.ID] = append(list, &cp)
	tpl.CreTime = cp.CreTime
	return nil
}

// LoadTemplate 按唯一键查询；不存在返回 v1.ErrNotFound。
func (m *MemoryRepository) LoadTemplate(id v1.TemplateID, version string, description string) (*v1.TemplateRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, rec := range m.templates[id] {
		if rec.Version == version && rec.Description == description {
			spec, err := v1.CloneSpec(rec.Spec)
			if err != nil {
				return nil, err
			}
			cp := *rec
			cp.Spec = spec
			return &cp, nil
		}
	}
	return nil, v1.ErrNotFound
}

// QueryTemplates 列出某 ID 的全部历史版本，按创建时间升序。
func (m *MemoryRepository) QueryTemplates(id v1.TemplateID) ([]*v1.TemplateRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := m.templates[id]
	out := make([]*v1.TemplateRecord, 0, len(list))
	for _, rec := range list {
		cp, err := cloneTemplate(rec)
		if err != nil {
			return nil, err
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreTime.Before(out[j].CreTime) })
	return out, nil
}

// QueryAllTemplates 列出全部模板记录（跨 ID），按模板 ID、创建时间升序。
func (m *MemoryRepository) QueryAllTemplates() ([]*v1.TemplateRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*v1.TemplateRecord, 0)
	for _, list := range m.templates {
		for _, rec := range list {
			cp, err := cloneTemplate(rec)
			if err != nil {
				return nil, err
			}
			out = append(out, cp)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ID != out[j].ID {
			return out[i].ID < out[j].ID
		}
		return out[i].CreTime.Before(out[j].CreTime)
	})
	return out, nil
}

// SaveInstance 实例 upsert。
func (m *MemoryRepository) SaveInstance(inst *v1.InstanceRecord) error {
	if inst == nil {
		return errors.New("instance record is nil")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// CreTime 由仓储负责：首次落库补当前时间，后续更新保留原值。
	old, exists := m.instances[inst.ID]
	if exists {
		if old.CreTime.IsZero() {
			old.CreTime = time.Now()
		}
		inst.CreTime = old.CreTime
	} else if inst.CreTime.IsZero() {
		inst.CreTime = time.Now()
	}
	// 整树落库时节点也走同一规则；已有节点按 ID 保留原创建时间。
	for _, n := range inst.Nodes {
		if n == nil {
			continue
		}
		if exists {
			for _, on := range old.Nodes {
				if on != nil && on.ID == n.ID && !on.CreTime.IsZero() {
					n.CreTime = on.CreTime
					break
				}
			}
		}
		if n.CreTime.IsZero() {
			n.CreTime = time.Now()
		}
	}
	m.instances[inst.ID] = inst
	return nil
}

// LoadInstance 按 ID 查询；不存在返回 v1.ErrNotFound。
func (m *MemoryRepository) LoadInstance(id v1.InstanceID) (*v1.InstanceRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inst, ok := m.instances[id]
	if !ok {
		return nil, v1.ErrNotFound
	}
	cp := *inst
	return &cp, nil
}

// QueryInstances 按模板/状态/关键字过滤并分页，按创建时间升序。
func (m *MemoryRepository) QueryInstances(q v1.InstanceQuery) ([]*v1.InstanceRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	filtered := m.filterLocked(q)

	page, size := q.Page, q.Size
	if page <= 0 {
		page = 1
	}
	if size <= 0 {
		size = len(filtered)
	}
	start := (page - 1) * size
	if start > len(filtered) {
		return filtered[:0], nil
	}
	end := start + size
	if end > len(filtered) {
		end = len(filtered)
	}
	return filtered[start:end], nil
}

// CountInstances 返回满足过滤条件的实例总数（不分页）。
func (m *MemoryRepository) CountInstances(q v1.InstanceQuery) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.filterLocked(q)), nil
}

// filterLocked 按模板/状态/关键字过滤实例并按创建时间升序；调用方须持读锁。
func (m *MemoryRepository) filterLocked(q v1.InstanceQuery) []*v1.InstanceRecord {
	filtered := make([]*v1.InstanceRecord, 0, len(m.instances))
	kw := strings.ToLower(q.Keyword)
	for _, inst := range m.instances {
		if q.TemplateID != "" && inst.TemplateID != q.TemplateID {
			continue
		}
		if q.Status != "" && inst.Status != q.Status {
			continue
		}
		if kw != "" && !strings.Contains(strings.ToLower(inst.Reason), kw) {
			continue
		}
		cp := *inst
		filtered = append(filtered, &cp)
	}

	sort.Slice(filtered, func(i, j int) bool { return filtered[i].CreTime.Before(filtered[j].CreTime) })
	return filtered
}

// SaveNodeState 定位所属实例，按节点 ID 更新或追加节点；实例不存在返回 v1.ErrNotFound。
func (m *MemoryRepository) SaveNodeState(node *v1.NodeRecord) error {
	if node == nil {
		return errors.New("node record is nil")
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.instances[node.InstanceID]
	if !ok {
		return v1.ErrNotFound
	}
	for i, n := range inst.Nodes {
		if n.ID == node.ID {
			// 节点创建时间同样由仓储守：更新时保留原值，即使调用方传了零值。
			if n.CreTime.IsZero() {
				n.CreTime = time.Now()
			}
			node.CreTime = n.CreTime
			inst.Nodes[i] = node
			return nil
		}
	}
	if node.CreTime.IsZero() {
		node.CreTime = time.Now()
	}
	inst.Nodes = append(inst.Nodes, node)
	return nil
}

// LoadNodeStates 返回实例全部节点；实例不存在返回 v1.ErrNotFound。
func (m *MemoryRepository) LoadNodeStates(id v1.InstanceID) ([]*v1.NodeRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inst, ok := m.instances[id]
	if !ok {
		return nil, v1.ErrNotFound
	}
	out := make([]*v1.NodeRecord, 0, len(inst.Nodes))
	for _, n := range inst.Nodes {
		cp := *n
		out = append(out, &cp)
	}
	return out, nil
}

// SaveContext 合并上下文变量到实例 Vars；实例不存在返回 v1.ErrNotFound。
func (m *MemoryRepository) SaveContext(id v1.InstanceID, vars map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.instances[id]
	if !ok {
		return v1.ErrNotFound
	}
	if inst.Vars == nil {
		inst.Vars = make(map[string]any)
	}
	for k, v := range vars {
		inst.Vars[k] = v
	}
	return nil
}

// SaveEvent 追加一条审计事件；nil 事件或缺少实例 ID 返回错误。
func (m *MemoryRepository) SaveEvent(evt *v1.Event) error {
	if evt == nil {
		return errors.New("event is nil")
	}
	if evt.InstanceID == "" {
		return errors.New("event instance id is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, evt)
	return nil
}

// QueryEvents 按实例/操作人/时间窗过滤事件，按 CreTime 升序返回副本。
func (m *MemoryRepository) QueryEvents(q v1.AuditQuery) ([]*v1.Event, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]*v1.Event, 0, len(m.events))
	for _, evt := range m.events {
		if q.InstanceID != "" && evt.InstanceID != q.InstanceID {
			continue
		}
		if q.Operator != "" && evt.Operator != q.Operator {
			continue
		}
		if !q.Start.IsZero() && evt.CreTime.Before(q.Start) {
			continue
		}
		if !q.End.IsZero() && evt.CreTime.After(q.End) {
			continue
		}
		cp := *evt
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreTime.Before(out[j].CreTime) })
	return out, nil
}

// cloneTemplate 复制模板记录并深拷贝 spec，避免调用方改到仓储内部对象。
func cloneTemplate(rec *v1.TemplateRecord) (*v1.TemplateRecord, error) {
	spec, err := v1.CloneSpec(rec.Spec)
	if err != nil {
		return nil, err
	}
	cp := *rec
	cp.Spec = spec
	return &cp, nil
}
