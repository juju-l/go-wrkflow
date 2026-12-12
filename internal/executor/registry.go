package executor

import (
	"sort"
	"sync"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
)

// Registry 执行器注册表实现：注册/注销/查找/更名
type Registry struct {
	mu    sync.RWMutex
	execs map[v1.ActionName]v1.Executor
}

func New() *Registry {
	return &Registry{execs: make(map[v1.ActionName]v1.Executor)}
}

var _ v1.Registry = (*Registry)(nil)

// Register 注册执行器；同名已存在时覆盖映射（动作名为路由键，
// 如需冲突报错可在此扩展 RegisterE）。线程安全。
func (r *Registry) Register(exec v1.Executor) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.execs[exec.Name()] = exec
}

// Unregister 注销执行器；不存在返回 v1.ErrExecutorNotFound，不静默。
func (r *Registry) Unregister(name v1.ActionName) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.execs[name]; !ok {
		return v1.ErrExecutorNotFound
	}
	delete(r.execs, name)
	return nil
}

// Get 按名查找；不存在返回 v1.ErrExecutorNotFound。
func (r *Registry) Get(name v1.ActionName) (v1.Executor, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	exec, ok := r.execs[name]
	if !ok {
		return nil, v1.ErrExecutorNotFound
	}
	return exec, nil
}

// List 返回全部已注册动作名，按字典序排序，输出确定。
func (r *Registry) List() []v1.ActionName {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]v1.ActionName, 0, len(r.execs))
	for n := range r.execs {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool { return names[i] < names[j] })
	return names
}

// Rename TODO: 更名映射同步：迁移 old→new 映射并调用 exec.SetName(new)。
// 当前 SetName 为占位方法，更名业务暂不实现；引擎经 v1.Registry 接口持有，
// 如需暴露更名需在 v1 接口补充方法。
