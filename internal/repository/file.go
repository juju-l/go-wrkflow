package repository

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"vipex.cc/wkf/app/vipex.cc/wkf/v1"
)

// FileRepository 基于本地 JSON 文件的持久化仓储：记录先写内存（复用 MemoryRepository 的过滤/分页），
// 再同步落盘；进程启动时从文件加载回内存。后续可替换为 DB/Redis 后端，无需改动引擎编排。
type FileRepository struct {
	*MemoryRepository
	dir string
	mu  sync.Mutex
}

// NewFile 初始化文件仓储，确保模板/实例/事件目录存在并加载历史记录。
func NewFile(dir string) (*FileRepository, error) {
	tplDir := filepath.Join(dir, "templates")
	instDir := filepath.Join(dir, "instances")
	evtDir := filepath.Join(dir, "events")
	if err := os.MkdirAll(tplDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(instDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(evtDir, 0o755); err != nil {
		return nil, err
	}
	r := &FileRepository{MemoryRepository: NewMemory(), dir: dir}
	if err := r.loadTemplates(); err != nil {
		return nil, err
	}
	if err := r.loadInstances(); err != nil {
		return nil, err
	}
	if err := r.loadEvents(); err != nil {
		return nil, err
	}
	return r, nil
}

// SaveTemplate 按三键 (ID, Description, Version) upsert 并落盘模板。
func (r *FileRepository) SaveTemplate(tpl *v1.TemplateRecord) error {
	if err := r.MemoryRepository.SaveTemplate(tpl); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.writeTemplate(tpl)
}

// SaveInstance upsert 实例并落盘。
func (r *FileRepository) SaveInstance(inst *v1.InstanceRecord) error {
	if err := r.MemoryRepository.SaveInstance(inst); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.writeInstance(inst)
}

// SaveNodeState 按节点 ID 更新/追加节点，并回写所属实例文件。
func (r *FileRepository) SaveNodeState(node *v1.NodeRecord) error {
	if err := r.MemoryRepository.SaveNodeState(node); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	inst, err := r.MemoryRepository.LoadInstance(node.InstanceID)
	if err != nil {
		return err
	}
	return r.writeInstance(inst)
}

// SaveContext 合并上下文变量并回写实例文件。
func (r *FileRepository) SaveContext(id v1.InstanceID, vars map[string]any) error {
	if err := r.MemoryRepository.SaveContext(id, vars); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	inst, err := r.MemoryRepository.LoadInstance(id)
	if err != nil {
		return err
	}
	return r.writeInstance(inst)
}

// SaveEvent 追加事件到内存，并按实例分文件追加写 JSONL。
func (r *FileRepository) SaveEvent(evt *v1.Event) error {
	if err := r.MemoryRepository.SaveEvent(evt); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.writeEvent(evt)
}

// writeEvent 将单条事件序列化为一行 JSON 追加到对应实例的 JSONL 文件。
func (r *FileRepository) writeEvent(evt *v1.Event) error {
	data, err := json.Marshal(evt)
	if err != nil {
		return err
	}
	name := safeName(string(evt.InstanceID))
	if name == "" {
		name = "_system"
	}
	f, err := os.OpenFile(filepath.Join(r.dir, "events", name+".jsonl"),
		os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(data, '\n'))
	return err
}

// loadEvents 启动时扫描事件目录，逐行回填内存；查询复用内存过滤结果。
func (r *FileRepository) loadEvents() error {
	entries, err := os.ReadDir(filepath.Join(r.dir, "events"))
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(r.dir, "events", e.Name()))
		if err != nil {
			return err
		}
		scanner := bufio.NewScanner(bytes.NewReader(data))
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}
			var evt v1.Event
			if err := json.Unmarshal(line, &evt); err != nil {
				return err
			}
			if err := r.MemoryRepository.SaveEvent(&evt); err != nil {
				return err
			}
		}
		if err := scanner.Err(); err != nil {
			return err
		}
	}
	return nil
}

// writeTemplate 序列化模板到文件；文件名由三键安全化生成。
func (r *FileRepository) writeTemplate(tpl *v1.TemplateRecord) error {
	name := safeName(string(tpl.ID)) + "__" + safeName(tpl.Version) + "__" + safeName(tpl.Description) + ".json"
	data, err := json.MarshalIndent(tpl, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(r.dir, "templates", name), data, 0o644)
}

// writeInstance 序列化实例（含节点与动作树）到文件。
func (r *FileRepository) writeInstance(inst *v1.InstanceRecord) error {
	data, err := json.MarshalIndent(inst, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(r.dir, "instances", safeName(string(inst.ID))+".json"), data, 0o644)
}

// loadTemplates 启动时扫描模板目录，反序列化并按三键回填内存。
func (r *FileRepository) loadTemplates() error {
	entries, err := os.ReadDir(filepath.Join(r.dir, "templates"))
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(r.dir, "templates", e.Name()))
		if err != nil {
			return err
		}
		var rec v1.TemplateRecord
		if err := json.Unmarshal(data, &rec); err != nil {
			return err
		}
		if err := r.MemoryRepository.SaveTemplate(&rec); err != nil {
			return err
		}
	}
	return nil
}

// loadInstances 启动时扫描实例目录，反序列化并回填内存。
func (r *FileRepository) loadInstances() error {
	entries, err := os.ReadDir(filepath.Join(r.dir, "instances"))
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(r.dir, "instances", e.Name()))
		if err != nil {
			return err
		}
		var inst v1.InstanceRecord
		if err := json.Unmarshal(data, &inst); err != nil {
			return err
		}
		if err := r.MemoryRepository.SaveInstance(&inst); err != nil {
			return err
		}
	}
	return nil
}

// safeName 将文件名非法字符替换为下划线，保留字母数字、点与连字符。
func safeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return b.String()
}
