package repository

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go-wrkflow/app/vipex.cc/wkf/v1"
	"go-wrkflow/util/id"
)

// 文件存储的目录与文件名约定：
//   - <root>/bizs/<id>.json  ：业务记录，由引擎派发前的 BizSaveFunc 产出、仅支持 INSERT；
//   - <root>/auths/<id>.json ：认证记录，只支持等值查询；写入返回 v1.ErrNotImplemented。
const (
	dirBiz  = "bizs"
	dirAuth = "auths"

	// keyColumn 作为文件名的主键列，auth 与 biz 都以 id 命名文件。
	keyColumn = "id"
)

// 语句只解析到能覆盖「一条 INSERT（列名 + $n 占位）」的最小集合。
var (
	insertRe   = regexp.MustCompile(`(?is)^insert\s+into\s+("?[A-Za-z_][\w.]*"?)\s*\(([^)]*)\)\s*values\s*\(([^)]*)\)\s*;?$`)
	selectRe   = regexp.MustCompile(`(?is)^select\s+(.+?)\s+from\s+("?[A-Za-z_][\w.]*"?)(?:\s+where\s+(.+?))?\s*;?$`)
	condRe     = regexp.MustCompile(`(?is)^([A-Za-z_][A-Za-z0-9_]*)\s*(=|ilike)\s*(.+)$`)
	andSplitRe = regexp.MustCompile(`(?i)\s+and\s+`)
	identRe    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	safeNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// FileStore 以「一行一个 JSON 文件」承载业务与认证数据，同时实现 BizStore 与 AuthStore。
//
// 有意做成极简实现：只认 INSERT（biz），不追求 SQL 兼容；接入 PostgreSQL 时
// 换成 SQLStore 即可，BizSaveFunc 的形状不变。
type FileStore struct {
	root string
	mu   sync.Mutex
}

var (
	_ v1.BizStore  = (*FileStore)(nil)
	_ v1.AuthStore = (*FileStore)(nil)
)

// NewFileStore 初始化根目录下的 bizs / auths 两个子目录。
func NewFileStore(root string) (*FileStore, error) {
	for _, d := range []string{dirBiz, dirAuth} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			return nil, fmt.Errorf("init file store: %w", err)
		}
	}
	return &FileStore{root: root}, nil
}

// Run 执行一条语句：INSERT 落一个 JSON 文件；SELECT 支持等值过滤查询；其余不支持。
func (s *FileStore) Run(ctx context.Context, query string, args ...any) (*v1.SQLResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stmt := strings.TrimSpace(stripSQLComments(query))
	if stmt == "" {
		return nil, errors.New("file store: empty statement")
	}
	switch kw := firstKeyword(stmt); kw {
	case "INSERT":
		return s.insert(stmt, args)
	case "SELECT":
		return s.selectRows(stmt, args)
	default:
		return nil, fmt.Errorf("file store: unsupported statement %q, only INSERT is supported", kw)
	}
}

// selectRows 支持 `SELECT <cols> FROM <tbl> [WHERE c1 = $1 AND c2 ILIKE $2]`：
// 遍历目录逐条 JSON 过滤，列名按查询顺序投影，`*` 取全部列（按字典序）。
// 条件算子只有等值与 ILIKE（后者大小写不敏感，只解释首尾 %，见 matchILike）。
func (s *FileStore) selectRows(stmt string, args []any) (*v1.SQLResult, error) {
	m := selectRe.FindStringSubmatch(stmt)
	if m == nil {
		return nil, errors.New("file store: only `SELECT <cols> FROM <tbl> [WHERE ...]` is supported")
	}
	dir, err := tableDir(m[2])
	if err != nil {
		return nil, err
	}
	cols, star, err := selectColumns(m[1])
	if err != nil {
		return nil, err
	}
	conds, err := parseConds(m[3], args)
	if err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(filepath.Join(s.root, dir))
	if err != nil {
		return nil, fmt.Errorf("file store: read %s: %w", dir, err)
	}
	rows := make([]map[string]any, 0, len(entries))
	allCols := map[string]struct{}{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.root, dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("file store: read %s: %w", e.Name(), err)
		}
		var rec map[string]any
		if err := json.Unmarshal(raw, &rec); err != nil {
			continue // 损坏文件跳过，与种子扫描口径一致
		}
		if !matchConds(rec, conds) {
			continue
		}
		for k := range rec {
			allCols[k] = struct{}{}
		}
		rows = append(rows, rec)
	}

	if star {
		cols = make([]string, 0, len(allCols))
		for k := range allCols {
			cols = append(cols, k)
		}
		sort.Strings(cols)
	}
	out := make([]map[string]any, 0, len(rows))
	for _, rec := range rows {
		row := make(map[string]any, len(cols))
		for _, c := range cols {
			row[c] = rec[c]
		}
		out = append(out, row)
	}
	return &v1.SQLResult{Columns: cols, Rows: out, RowsAffected: int64(len(out))}, nil
}

func selectColumns(raw string) ([]string, bool, error) {
	if strings.TrimSpace(raw) == "*" {
		return nil, true, nil
	}
	cols, err := columnList(raw)
	if err != nil {
		return nil, false, err
	}
	return cols, false, nil
}

// condOp WHERE 支持的算子。
type condOp uint8

const (
	opEqual condOp = iota
	opILike
)

// cond 一条 WHERE 条件：列、算子与比较值。
type cond struct {
	column string
	op     condOp
	value  any
}

// parseConds 解析 WHERE 条件；支持 `col = $n|'lit'` 与 `col ILIKE $n|'lit'`，多条件用 AND。
func parseConds(raw string, args []any) ([]cond, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var out []cond
	for _, term := range andSplitRe.Split(raw, -1) {
		m := condRe.FindStringSubmatch(strings.TrimSpace(term))
		if m == nil {
			return nil, fmt.Errorf("file store: unsupported where term %q, only `col = value` / `col ILIKE value` is supported", term)
		}
		v, err := value(strings.TrimSpace(m[3]), args)
		if err != nil {
			return nil, err
		}
		op := opEqual
		if strings.EqualFold(m[2], "ilike") {
			op = opILike
		}
		out = append(out, cond{column: m[1], op: op, value: v})
	}
	return out, nil
}

func matchConds(rec map[string]any, conds []cond) bool {
	for _, c := range conds {
		got, ok := rec[c.column]
		if !ok {
			return false
		}
		if c.op == opILike {
			if !matchILike(got, c.value) {
				return false
			}
			continue
		}
		if fmt.Sprint(got) != fmt.Sprint(c.value) {
			return false
		}
	}
	return true
}

// matchILike 大小写不敏感的 LIKE：只解释首尾 %（包含/后缀/前缀/全等四种），
// 中间的 % 与 _ 按字面处理——与 PostgreSQL 的通配语义有差异，见 README「业务 SQL 存取接口」。
func matchILike(got, want any) bool {
	s, ok := got.(string)
	if !ok {
		return false
	}
	pat, ok := want.(string)
	if !ok {
		return false
	}
	head := strings.HasPrefix(pat, "%")
	tail := strings.HasSuffix(pat, "%")
	body := strings.ToLower(strings.Trim(pat, "%"))
	if body == "" {
		return true // 只有 % 时等于不过滤
	}
	s = strings.ToLower(s)
	switch {
	case head && tail:
		return strings.Contains(s, body)
	case head:
		return strings.HasSuffix(s, body)
	case tail:
		return strings.HasPrefix(s, body)
	default:
		return s == body
	}
}

func (s *FileStore) insert(stmt string, args []any) (*v1.SQLResult, error) {
	m := insertRe.FindStringSubmatch(stmt)
	if m == nil {
		return nil, errors.New("file store: only `INSERT INTO <tbl> (cols) VALUES (...)` is supported")
	}
	dir, err := tableDir(m[1])
	if err != nil {
		return nil, err
	}
	if dir == dirAuth {
		return nil, v1.ErrNotImplemented // auth 只开放查询，写入由认证流程负责
	}
	cols, err := columnList(m[2])
	if err != nil {
		return nil, err
	}
	toks, err := splitList(m[3])
	if err != nil {
		return nil, err
	}
	if len(cols) != len(toks) {
		return nil, fmt.Errorf("file store: column count %d != value count %d", len(cols), len(toks))
	}

	record := make(map[string]any, len(cols))
	for i, c := range cols {
		v, err := value(toks[i], args)
		if err != nil {
			return nil, err
		}
		record[c] = v
	}

	key, ok := record[keyColumn]
	if !ok {
		return nil, fmt.Errorf("file store: %s insert requires %q column", m[1], keyColumn)
	}
	name := fmt.Sprint(key)
	if !safeNameRe.MatchString(name) {
		return nil, fmt.Errorf("file store: invalid %q value %q", keyColumn, name)
	}

	data, err := marshalOrdered(cols, record)
	if err != nil {
		return nil, err
	}
	if err := s.writeAtomic(dir, name+".json", data); err != nil {
		return nil, err
	}
	return &v1.SQLResult{RowsAffected: 1}, nil
}

func (s *FileStore) writeAtomic(dir, name string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	dirPath := filepath.Join(s.root, dir)
	tmp, err := os.CreateTemp(dirPath, ".tmp-*")
	if err != nil {
		return fmt.Errorf("file store: create temp: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("file store: write temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("file store: close temp: %w", err)
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("file store: chmod temp: %w", err)
	}
	if err := os.Rename(tmpName, filepath.Join(dirPath, name)); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("file store: rename: %w", err)
	}
	return nil
}

// AuthRecord 是 auths/<id>.json 的一行；DlvTime 为 null 表示未投递。
type AuthRecord struct {
	ID      string     `json:"id"`
	Name    string     `json:"name"`
	CreTime time.Time  `json:"creTime"`
	UpTime  time.Time  `json:"upTime"`
	DlvTime *time.Time `json:"dlvTime"`
}

// SeedAdminAuth 确保 auths 目录存在 name=admin 的记录，返回其 ID 与是否新建。
// 幂等：已存在则直接返回已有 ID，便于每次启动调用。
func (s *FileStore) SeedAdminAuth() (string, bool, error) {
	if existsID, err := s.authIDByName("admin"); err != nil {
		return "", false, err
	} else if existsID != "" {
		return existsID, false, nil
	}
	now := time.Now().UTC()
	rec := AuthRecord{ID: id.New(), Name: "admin", CreTime: now, UpTime: now}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return "", false, fmt.Errorf("seed admin: marshal: %w", err)
	}
	if err := s.writeAtomic(dirAuth, rec.ID+".json", data); err != nil {
		return "", false, err
	}
	return rec.ID, true, nil
}

// authIDByName 按 name 查 auths 记录 ID；不存在返回空串。
func (s *FileStore) authIDByName(name string) (string, error) {
	entries, err := os.ReadDir(filepath.Join(s.root, dirAuth))
	if err != nil {
		return "", fmt.Errorf("seed admin: read dir: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.root, dirAuth, e.Name()))
		if err != nil {
			return "", fmt.Errorf("seed admin: read %s: %w", e.Name(), err)
		}
		var rec AuthRecord
		if err := json.Unmarshal(data, &rec); err != nil {
			continue // 损坏文件跳过，不阻塞启动
		}
		if rec.Name == name {
			return rec.ID, nil
		}
	}
	return "", nil
}

// tableDir 把 SQL 里的表名映射到目录；写 auth 的拦截在 insert 里做。
func tableDir(tbl string) (string, error) {
	switch strings.ToLower(strings.Trim(tbl, `"`)) {
	case "biz", dirBiz:
		return dirBiz, nil
	case "auth", dirAuth:
		return dirAuth, nil
	default:
		return "", fmt.Errorf("file store: unknown table %q", tbl)
	}
}

func columnList(s string) ([]string, error) {
	raw, err := splitList(s)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(raw))
	for _, c := range raw {
		c = strings.Trim(strings.TrimSpace(c), `"`)
		if !identRe.MatchString(c) {
			return nil, fmt.Errorf("file store: invalid column %q", c)
		}
		out = append(out, c)
	}
	return out, nil
}

// splitList 按逗号切分，忽略单引号内的逗号，并支持 ” 转义。
func splitList(s string) ([]string, error) {
	var (
		out     []string
		b       strings.Builder
		inQuote bool
	)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\'':
			b.WriteByte(c)
			if inQuote && i+1 < len(s) && s[i+1] == '\'' {
				b.WriteByte('\'')
				i++
				continue
			}
			inQuote = !inQuote
		case c == ',' && !inQuote:
			out = append(out, strings.TrimSpace(b.String()))
			b.Reset()
		default:
			b.WriteByte(c)
		}
	}
	if inQuote {
		return nil, errors.New("file store: unterminated string literal")
	}
	out = append(out, strings.TrimSpace(b.String()))
	return out, nil
}

// value 解析一个取值：$n 占位、NULL、布尔、单引号字符串或数字。
func value(tok string, args []any) (any, error) {
	if strings.HasPrefix(tok, "$") {
		n, err := strconv.Atoi(tok[1:])
		if err != nil || n < 1 || n > len(args) {
			return nil, fmt.Errorf("file store: bad placeholder %q (args=%d)", tok, len(args))
		}
		return args[n-1], nil
	}
	switch strings.ToUpper(tok) {
	case "NULL":
		return nil, nil
	case "TRUE":
		return true, nil
	case "FALSE":
		return false, nil
	}
	if len(tok) >= 2 && strings.HasPrefix(tok, "'") && strings.HasSuffix(tok, "'") {
		return strings.ReplaceAll(tok[1:len(tok)-1], "''", "'"), nil
	}
	if i, err := strconv.ParseInt(tok, 10, 64); err == nil {
		return i, nil
	}
	if f, err := strconv.ParseFloat(tok, 64); err == nil {
		return f, nil
	}
	return nil, fmt.Errorf("file store: unsupported value %q, use $n or a literal", tok)
}

// marshalOrdered 按 SQL 列顺序输出 JSON，保证文件前后稳定、便于 diff。
func marshalOrdered(cols []string, record map[string]any) ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, c := range cols {
		if i > 0 {
			b.WriteByte(',')
		}
		k, err := json.Marshal(c)
		if err != nil {
			return nil, fmt.Errorf("file store: marshal column: %w", err)
		}
		b.Write(k)
		b.WriteByte(':')
		v, err := json.Marshal(record[c])
		if err != nil {
			return nil, fmt.Errorf("file store: marshal value of %q: %w", c, err)
		}
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func stripSQLComments(q string) string {
	for {
		q = strings.TrimSpace(q)
		if !strings.HasPrefix(q, "--") {
			return q
		}
		if i := strings.IndexByte(q, '\n'); i >= 0 {
			q = q[i+1:]
			continue
		}
		return ""
	}
}

func firstKeyword(stmt string) string {
	if i := strings.IndexAny(stmt, " \t\r\n"); i > 0 {
		return strings.ToUpper(stmt[:i])
	}
	return strings.ToUpper(stmt)
}
