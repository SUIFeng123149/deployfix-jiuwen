package registry

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// Field 是一个字段的声明（名字 + 默认值工厂），顺序 = Python dataclass 的字段声明序。
type Field struct {
	Name    string
	Default func() any
}

func str0() any     { return "" }
func int0() any     { return 0 }
func float0() any   { return float64(0) }
func anyList() any  { return []any{} }
func strLists() any { return []any{} }
func mapList() any  { return []any{} }

var DeployedFields = []Field{
	{"id", str0}, {"name", str0}, {"form", func() any { return "compose" }}, {"root", str0},
	{"entry", str0}, {"port", int0}, {"url", str0}, {"images", anyList}, {"source", str0},
	{"commit", str0}, {"deployed_at", str0}, {"last_result", str0}, {"last_message", str0},
	{"session_id", str0}, {"target", str0}, {"tags", anyList},
	{"start_cmd", anyList}, {"start_cwd", str0}, {"log_hint", str0},
	{"start_cmds", strLists}, {"ports", anyList}, {"env_patches", mapList},
}

// ProcFields 对应 Python `Proc` 的 12 个字段。
var ProcFields = []Field{
	{"pid", int0}, {"root", str0}, {"cwd", str0}, {"argv", anyList}, {"cmdline", str0},
	{"created", float0}, {"registered", float0}, {"session_id", str0}, {"session_dir", str0},
	{"port", int0}, {"label", str0}, {"log_path", str0},
}

type Kind struct {
	Name   string // deployed | procs
	File   string // deployed.json | procs.json
	RowKey string // 信封里的数组键：deployed | procs
	Fields []Field
}

var (
	Deployed = Kind{Name: "deployed", File: "deployed.json", RowKey: "deployed", Fields: DeployedFields}
	Procs    = Kind{Name: "procs", File: "procs.json", RowKey: "procs", Fields: ProcFields}
)

func (k Kind) Path(home string) string {
	if home == "" {
		home = os.Getenv("DEPLOYFIX_HOME")
	}
	if home == "" {
		if userHome, err := os.UserHomeDir(); err == nil {
			home = filepath.Join(userHome, ".deployfix")
		}
	}
	return filepath.Join(home, k.File)
}

type Item struct {
	kind   Kind
	values map[string]any
	order  []string
}

func NewItem(kind Kind) *Item {
	return &Item{kind: kind, values: map[string]any{}}
}

func ItemFrom(kind Kind, obj *pyjson.Object) *Item {
	item := NewItem(kind)
	if obj == nil {
		return item
	}
	known := map[string]bool{}
	for _, field := range kind.Fields {
		known[field.Name] = true
	}
	for _, f := range obj.Fields() {
		if known[f.Key] {
			item.Set(f.Key, f.Value)
		}
	}
	return item
}

func (it *Item) Set(key string, value any) {
	if _, ok := it.values[key]; !ok {
		it.order = append(it.order, key)
	}
	it.values[key] = value
}

// Get 读一个字段的原始值。
func (it *Item) Get(key string) (any, bool) {
	value, ok := it.values[key]
	return value, ok
}

// Has 这个字段在文件里出现过吗（不是"有默认值"）。
func (it *Item) Has(key string) bool { _, ok := it.values[key]; return ok }

func (it *Item) Str(key string) string {
	value, ok := it.values[key]
	if !ok || value == nil {
		return ""
	}
	return pyStr(value)
}

func (it *Item) Int(key string) int {
	value, ok := it.values[key]
	if !ok {
		return 0
	}
	number, ok := asInt(value)
	if !ok {
		return 0
	}
	return number
}

func AsFloat(value any) (float64, bool) {
	switch x := value.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		parsed, err := strconv.ParseFloat(x.String(), 64)
		return parsed, err == nil
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return parsed, err == nil
	}
	return 0, false
}

func (it *Item) Float(key string) float64 {
	value, ok := it.values[key]
	if !ok {
		return 0
	}
	number, _ := AsFloat(value)
	return number
}

func (it *Item) List(key string) []any {
	items, _ := it.values[key].([]any)
	return items
}

func (it *Item) StrList(key string) []string {
	out := []string{}
	for _, item := range it.List(key) {
		out = append(out, pyStr(item))
	}
	return out
}

// StrLists 读"数组的数组"（`start_cmds`）。
func (it *Item) StrLists(key string) [][]string {
	out := [][]string{}
	for _, raw := range it.List(key) {
		inner, ok := raw.([]any)
		if !ok {
			continue
		}
		row := make([]string, 0, len(inner))
		for _, token := range inner {
			row = append(row, pyStr(token))
		}
		out = append(out, row)
	}
	return out
}

func (it *Item) Dump() *pyjson.Object {
	fields := make([]pyjson.Field, 0, len(it.kind.Fields))
	for _, spec := range it.kind.Fields {
		if value, ok := it.values[spec.Name]; ok {
			fields = append(fields, pyjson.F(spec.Name, value))
			continue
		}
		fields = append(fields, pyjson.F(spec.Name, spec.Default()))
	}
	return pyjson.NewObjectFrom(fields...)
}

func (k Kind) Load(home string) ([]*Item, error) {
	raw, err := os.ReadFile(k.Path(home))
	if err != nil {
		return []*Item{}, nil
	}
	decoded, err := pyjson.Decode(raw)
	if err != nil {
		return []*Item{}, nil
	}
	var rows []any
	switch value := decoded.(type) {
	case *pyjson.Object:
		if inner, ok := value.Get(k.RowKey); ok {
			rows, _ = inner.([]any)
		}
	case []any:
		rows = value // 裸列表（老版本/手写）也认
	}
	out := []*Item{}
	for _, raw := range rows {
		obj, ok := raw.(*pyjson.Object)
		if !ok {
			continue // 非 dict 的行跳过，不整表作废
		}
		out = append(out, ItemFrom(k, obj))
	}
	return out, nil
}

func (k Kind) Save(home string, items []*Item, updatedAt string) error {
	rows := make([]any, 0, len(items))
	for _, item := range items {
		rows = append(rows, item.Dump())
	}
	payload := pyjson.NewObjectFrom(
		pyjson.F("schema", 1),
		pyjson.F("updated_at", updatedAt),
		pyjson.F(k.RowKey, rows),
	)
	text, err := pyjson.Indent(payload, "  ")
	if err != nil {
		return err
	}
	path := k.Path(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if k.Name == Procs.Name {
		tmp := strings.TrimSuffix(path, ".json") + ".json.tmp"
		if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
			return err
		}
		return os.Rename(tmp, path)
	}
	return os.WriteFile(path, []byte(text), 0o644)
}

func pyStr(value any) string {
	switch x := value.(type) {
	case nil:
		return "None"
	case string:
		return x
	case bool:
		if x {
			return "True"
		}
		return "False"
	case json.Number:
		return x.String()
	case float64:
		return pyjson.FormatFloat(x)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	}
	text, err := pyjson.Serialize(value)
	if err != nil {
		return fmt.Sprintf("%v", value)
	}
	return text
}

func AsInt(value any) (int, bool) { return asInt(value) }

func asInt(value any) (int, bool) {
	switch x := value.(type) {
	case nil:
		return 0, true
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case int:
		return x, true
	case int32:
		return int(x), true
	case int64:
		return int(x), true
	case float64:
		return int(x), true
	case float32:
		return int(x), true
	case json.Number:
		if number, err := strconv.ParseInt(x.String(), 10, 64); err == nil {
			return int(number), true
		}
		if parsed, err := strconv.ParseFloat(x.String(), 64); err == nil {
			return int(parsed), true
		}
		return 0, false
	case string:
		text := strings.TrimSpace(x)
		if text == "" {
			return 0, true
		}
		if number, err := strconv.ParseInt(text, 10, 64); err == nil {
			return int(number), true
		}
		if parsed, err := strconv.ParseFloat(text, 64); err == nil {
			return int(parsed), true
		}
		return 0, false
	}
	return 0, false
}
