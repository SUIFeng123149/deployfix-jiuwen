// Package registry 是**两份跨进程登记表**的读写层（行为等价迁移自 src/deployfix/deployed.py 与
// src/deployfix/procs.py 的文件部分）：
//
//   - `$DEPLOYFIX_HOME/deployed.json` —— "部署过的东西"（compose / local 两种形态）；
//   - `$DEPLOYFIX_HOME/procs.json`    —— "本项目名下的后台进程"（pid 复用两道锁要用）。
//
// 为什么它值得单独一层：这两份文件是**跨语言数据合同** —— Go 引擎起来之后，Python 写的表它要能读、
// 它写的表 Python 还要能读（用户升级/回滚时两份实现可能交替跑）。所以：
//
//   - **容错优先**：文件不在 / JSON 坏了 → 空表（管理页要能打开，绝不抛）；非 dict 的行跳过；
//     未知键**丢掉**（只认自己的字段）；
//   - **不校验类型**：Python 侧是 `Deployed(**已知键)`，不转换也不报错 —— 手改过的
//     `"port": "8080"` 会**原样留住**，读取时由派生函数（`KnownPorts`）去解释。
//     所以这里也用保序对象存值（`*pyjson.Object`），只在 `Dump()` 时补齐字段与默认值；
//   - **写出来的字节形状是契约**：`json.dumps(..., ensure_ascii=False, indent=2)`，且
//     `procs.json` 用**原子替换**（先写 `.json.tmp` 再 rename，写到一半崩了不毁旧表）。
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

// DeployedFields 对应 Python `Deployed` 的 22 个字段（顺序必须一致：`Dump()` 按它输出）。
//
// **默认值也要一致**：`form` 的默认是 `"compose"`（不是空串）—— Go 的零值不是 Python 的默认值，
// 这个坑在 services（`HealthCheck.retries`）已经踩过一次。金标用例 `deployed_unknown_and_dirty`
// 里那条只写了 `{"id": "minimal"}` 的行正是靠它抓出来的。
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

// Kind 是登记表种类。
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

// Path 返回登记表路径（跟随 `DEPLOYFIX_HOME`；**调用时解析**，别做成包级变量 ——
// Python 侧的 `config.APP_DIR` 就是导入期常量，换 home 时会报陈旧路径，见 go-architecture §10.4/18）。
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

// Item 是一行登记：**保序**存值（键序无关紧要，值不强制类型），字段序由 Kind.Fields 决定。
type Item struct {
	kind   Kind
	values map[string]any
	order  []string
}

// NewItem 建一行空登记（默认值在 `Dump()` 时补齐，与 Python dataclass 默认值一致）。
func NewItem(kind Kind) *Item {
	return &Item{kind: kind, values: map[string]any{}}
}

// ItemFrom 用一份对象建行（未知键丢掉 —— 与 Python `Deployed(**{k:v for k in known})` 一致）。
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

// Set 写一个字段（值不做任何转换 —— Python 也不做）。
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

// Str 读字符串字段（缺失 → ""；非字符串 → Python 的 `str(x) or ""` 语义，见 pyStr）。
func (it *Item) Str(key string) string {
	value, ok := it.values[key]
	if !ok || value == nil {
		return ""
	}
	return pyStr(value)
}

// Int 读整数字段（缺失/不可解析 → 0，与 Python 的 `int(x or 0)` 容错一致）。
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

// AsFloat 读一个浮点值（与 `Item.Float` 同一套类型口径；给调用方复用）。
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

// Float 读浮点字段（缺失/不可解析 → 0）。
func (it *Item) Float(key string) float64 {
	value, ok := it.values[key]
	if !ok {
		return 0
	}
	number, _ := AsFloat(value)
	return number
}

// List 读数组字段（不是数组 → 空）。
func (it *Item) List(key string) []any {
	items, _ := it.values[key].([]any)
	return items
}

// StrList 读字符串数组（逐项 `str(x)`，与 Python 的 `[str(a) for a in x]` 一致）。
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

// Dump 输出这一行的完整字段（**按声明序补默认值** —— 与 Python 的 `asdict()` 一致：缺的字段
// 也会写出来）。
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

// Load 读登记表（**容错**：文件不在 / 坏了 / 不是对象也不是数组 → 空表，绝不报错）。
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

// Save 写登记表：`{"schema": 1, "updated_at": <ISO>, "deployed|procs": [...]}`，
// `ensure_ascii=False` + `indent=2`（Python 侧同款）；`procs` 走**原子替换**。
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
		// Python 侧 procs.save 用 `.json.tmp` + replace（写到一半崩了不毁旧表）；
		// deployed.save 则是就地覆盖 —— 两边都照抄，别"顺手统一"。
		tmp := strings.TrimSuffix(path, ".json") + ".json.tmp"
		if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
			return err
		}
		return os.Rename(tmp, path)
	}
	return os.WriteFile(path, []byte(text), 0o644)
}

// pyStr 复刻 Python 的 `str(value)`（`start_commands`/`known_ports` 里到处是 `str(a)`）。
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

// AsInt 复刻 Python 的 `int(x or 0)`（能解析字符串、浮点截断；不能解析 → ok=false）。
//
// 导出给 `internal/procs` 用（`int(item.get("ProcessId") or 0)` 这种读 CIM 的写法到处是）。
func AsInt(value any) (int, bool) { return asInt(value) }

// asInt 复刻 Python 的 `int(x or 0)`（能解析字符串、浮点截断；不能解析 → 失败）。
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
