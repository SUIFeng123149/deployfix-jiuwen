// Package pyjson 提供与 Python `json` 模块**逐字节一致**的序列化/解析原语。
//
// 为什么需要它：协议帧、金标对账、清单文件都要求"Go 的输出与 Python 的输出不可区分"，
// 而 Go 的 `encoding/json` 有三处与 Python 不同（都是合法但不同的自由度）：
//
//  1. **HTML 转义**：Go 默认把 `<` `>` `&` 转成 `\u003c` 等；Python 原样输出；
//  2. **U+2028/U+2029**：Go 总是转义（JSONP 安全），Python 原样输出 —— 而协议层正是靠
//     "帧里出现裸 U+2028 就拒绝"这条不变量工作，转义后这条检查就永远不触发（行为不等价）；
//  3. **对象键序**：Go 的 map 无序，Python 的 dict 保插入序 —— 帧的形状（字段顺序）是契约，
//     所以这里用保序的 `*Object` 而不是 map。
//
// 另外提供**保序解析**（`Decode`）：对象 → `*Object`，数字 → `json.Number`（不丢整数精度）。
package pyjson

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// Field 是对象里的一个键值对（保序）。
type Field struct {
	Key   string
	Value any
}

// Object 是保序的 JSON 对象（替代 map 用于"形状是契约"的场合）。
type Object struct {
	fields []Field
}

// NewObject 建一个空对象。
func NewObject() *Object { return &Object{} }

// NewObjectFrom 按传入顺序建对象。
func NewObjectFrom(fields ...Field) *Object {
	obj := &Object{}
	for _, f := range fields {
		obj.Set(f.Key, f.Value)
	}
	return obj
}

// F 是 Field 的简写。
func F(key string, value any) Field { return Field{Key: key, Value: value} }

// Set 设置键值：键已存在则**就地替换**（保持原位置，与 Python dict.update 一致），
// 否则追加到末尾。返回自身以便链式调用。
func (o *Object) Set(key string, value any) *Object {
	for i := range o.fields {
		if o.fields[i].Key == key {
			o.fields[i].Value = value
			return o
		}
	}
	o.fields = append(o.fields, Field{Key: key, Value: value})
	return o
}

// Get 取值。
func (o *Object) Get(key string) (any, bool) {
	for _, f := range o.fields {
		if f.Key == key {
			return f.Value, true
		}
	}
	return nil, false
}

// Len 返回字段个数。
func (o *Object) Len() int { return len(o.fields) }

// Fields 返回字段切片（只读使用，别改）。
func (o *Object) Fields() []Field { return o.fields }

// Delete 删掉键（Python 的 `del d[k]`）。
func (o *Object) Delete(key string) {
	for i := range o.fields {
		if o.fields[i].Key == key {
			o.fields = append(o.fields[:i], o.fields[i+1:]...)
			return
		}
	}
}

// IsNil 判断值是否是"空"（None / nil）—— 协议层用它丢弃 null 字段。
func IsNil(v any) bool { return v == nil }

// Quote 按 Python `json.dumps(s, ensure_ascii=False)` 的规则转义字符串：
// 只转义 `"` `\` 与 <0x20 的控制字符（\b\f\n\r\t 用短转义，其余 \u00XX），
// 不转义非 ASCII、`<>&`、U+2028/U+2029。
func Quote(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				const hex = "0123456789abcdef"
				b.WriteString(`\u00`)
				b.WriteByte(hex[(r>>4)&0xf])
				b.WriteByte(hex[r&0xf])
				continue
			}
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// FormatFloat 与 Python `json.dumps` 的**浮点分支**逐字节一致。
//
// CPython `json/encoder.py` 的 `floatstr` 分两段，这里两段都跟：
//
//   - **有限值** → `float.__repr__`（`Python/pystrtod.c` 的 `format_float_short(..., 'r', ...)`）；
//   - **非有限值** → `NaN` / `Infinity` / `-Infinity`（`allow_nan=True` 的默认字面量）。
//
// 注意后一段**不是** `repr()` 的写法（`repr(float('nan'))` 是小写 `'nan'`）—— 两层契约不同，
// 本函数服务的是 `Serialize` / `Indent`（它们等价于 `json.dumps`），所以跟 `json.dumps`。
// `json.dumps(..., allow_nan=False)` 的 `ValueError` 分支不在本函数里（本层没有那个开关）。
func FormatFloat(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	return formatFiniteFloat(f)
}

// FormatRepr 与 Python `repr(float)` / `str(float)` 逐字节一致（**P3 第九块新增的导出助手**）。
//
// 与 `FormatFloat` 只差**非有限值**那一档：
//
//   - `repr(float('nan'))` == `str(float('nan'))` == `"nan"`；`json.dumps` 是 `"NaN"`；
//   - `inf` / `-inf` 同理（`json.dumps` 是 `Infinity` / `-Infinity`）；
//   - **有限值两者完全相同** —— Python 3 起 `str(float)` 就是 `repr(float)`（最短往返 + 同一个
//     定点/指数阈值）⇒ 有限值直接复用 `formatFiniteFloat`，判据仍然只有一份实现。
//
// 为什么需要这个助手（`go-lessons.md` 第 198 条 = `DECISIONS.md` D36 的待收敛清单）：
// `float → 用户可见文本` 在本仓库有 9 处实现，其中 **6 处服务的是 `str()` / `repr()` 语义**
// （`internal/web` 的 `pyTextValue`、`internal/httpapi` 的 `pythonFloatText`、
// `internal/store` 的 `pyFloatStr`、`internal/settings` 的 `formatNumber`（float 档）、
// `internal/llm` 的 `pyStr`、`internal/cli` 的 `formatPyFloat`）—— 它们各自把"非有限值走小写"
// 重写了一遍，**其中 4 处还写错了**：`strconv.FormatFloat(NaN,'g',…)` 给的是 `NaN` / `+Inf`，
// Python 给的是 `nan` / `inf`；有限值那一档也用了 Go `'g'` 档的阈值 6（第 196 条）。
// 另有两处判据**本来就不同，不许硬改**：`internal/settings` 的 `formatG`（`f"{x:g}"`，
// precision 6）与 `internal/deps` 的 `representScalar`（PyYAML `repr(x).lower()` + `.0e`）——
// 它们各自在原地写了"为什么不用 FormatRepr/FormatFloat"，并各自有守卫。
// 收敛到这一处之后，"再分叉就红"由各包的跨包一致性守卫
// （`== pyjson.FormatRepr(...)`）当场兜住。
func FormatRepr(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	return formatFiniteFloat(f)
}

const (
	// CPython `format_float_short` 的 `'r'` 档判据（`decpt <= reprDecptMin || decpt > reprDecptMax`
	// ⇒ 走指数形式）。`decpt` = 第一个有效数字的左边隔几位 = 十进制指数 + 1：
	// `1e15` → decpt=16（定点）、`1e16` → decpt=17（指数）；`1e-4` → decpt=-3（定点）、
	// `1e-5` → decpt=-4（指数）。
	reprDecptMin = -4
	reprDecptMax = 16
)

// formatFiniteFloat 复刻 CPython `float.__repr__`（`format_float_short` 的 `'r'` 档）。
//
// 三条判据（都是从真解释器量出来的，量法见 `_scratch/round_p3_7/probe_ref_float.py`）：
//
//  1. **数字串**：最短且能往返 —— `_Py_dg_dtoa` 的 mode 0 == Go 的
//     `strconv.FormatFloat(f, 'e', -1, 64)`（两者都按"最短、同长取最近"的规则选位）；
//  2. **定/指数**：`decpt <= -4 || decpt > 16` 走指数（等价说法：`exp < -4` 或 `exp >= 16`）；
//  3. **写法**：指数是 `e` + 符号 + **至少两位**数字（`e+09` / `e-05` / `e+308`，不是 `e+9`）；
//     定点档**整数值补 `.0`**（`2.0` 而不是 `2`），指数档**不补**（`1e+16` 而不是 `1.0e+16`）。
//
// `-0.0` 靠符号位保住（`'e'` 档会写 `-0e+00`）。**不能**拿 `'g'` 档的结果直接用：Go 在
// `shortest && 'g'` 下把指数阈值定成 **6**（`go-lessons.md` 第 196 条），与 Python 的 16 差一档。
func formatFiniteFloat(f float64) string {
	// `'e'` 档的输出形状固定为 `[-]d[.ddd]e±dd`（指数至少两位）⇒
	// "最短数字串"与"指数写法"一次拿全（指数段原样复用，别再自己补零）。
	scientific := strconv.FormatFloat(f, 'e', -1, 64)
	negative := scientific[0] == '-'
	if negative {
		scientific = scientific[1:]
	}
	mark := strings.IndexByte(scientific, 'e')
	mantissa := scientific[:mark]
	exponent := scientific[mark+1:]  // 已带符号 + 至少两位：`+09` / `-05` / `+308`
	exp, _ := strconv.Atoi(exponent) // `'e'` 档不可能失败
	digits := strings.Replace(mantissa, ".", "", 1)
	decpt := exp + 1

	var out string
	switch {
	case decpt <= reprDecptMin || decpt > reprDecptMax: // 指数档：不补 `.0`
		out = digits[:1]
		if len(digits) > 1 {
			out += "." + digits[1:]
		}
		out += "e" + exponent
	case decpt <= 0: // 0.000ddd
		out = "0." + strings.Repeat("0", -decpt) + digits
	case decpt >= len(digits): // ddd000.0
		out = digits + strings.Repeat("0", decpt-len(digits)) + ".0"
	default: // dd.ddd
		out = digits[:decpt] + "." + digits[decpt:]
	}
	if negative {
		return "-" + out
	}
	return out
}

// Serialize 与 Python `json.dumps(v, ensure_ascii=False, separators=(", ", ": "))` 等价。
// 支持：nil/bool/string/各整数类型/float64/json.Number/*Object/map[string]any/[]any。
// map 会被**按键排序**（无法保序；要保序请用 *Object —— 帧的形状是契约）。
func Serialize(v any) (string, error) {
	return serializeWith(v, ", ", ": ")
}

// SerializeCompact 与 Starlette `JSONResponse` 的 `separators=(",", ":")` 等价 —— HTTP 面的
// 响应体就用它（紧凑、无空格）。键序规则与 `Serialize` 一样：`*Object` 保序、map 按键排序。
func SerializeCompact(v any) (string, error) {
	return serializeWith(v, ",", ":")
}

func serializeWith(v any, itemSep string, keySep string) (string, error) {
	var b strings.Builder
	if err := writeValue(&b, v, itemSep, keySep); err != nil {
		return "", err
	}
	return b.String(), nil
}

func writeValue(b *strings.Builder, v any, itemSep string, keySep string) error {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if x {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case string:
		b.WriteString(Quote(x))
	case json.Number:
		b.WriteString(x.String()) // 保留原字面量（整数不丢精度）
	case int:
		b.WriteString(strconv.Itoa(x))
	case int32:
		b.WriteString(strconv.FormatInt(int64(x), 10))
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case uint64:
		b.WriteString(strconv.FormatUint(x, 10))
	case float64:
		b.WriteString(FormatFloat(x))
	case float32:
		b.WriteString(FormatFloat(float64(x)))
	case *Object:
		if x == nil {
			b.WriteString("null")
			return nil
		}
		b.WriteByte('{')
		for i, f := range x.fields {
			if i > 0 {
				b.WriteString(itemSep)
			}
			b.WriteString(Quote(f.Key))
			b.WriteString(keySep)
			if err := writeValue(b, f.Value, itemSep, keySep); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteString(itemSep)
			}
			b.WriteString(Quote(k))
			b.WriteString(keySep)
			if err := writeValue(b, x[k], itemSep, keySep); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				b.WriteString(itemSep)
			}
			if err := writeValue(b, item, itemSep, keySep); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	case []string:
		b.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				b.WriteString(itemSep)
			}
			b.WriteString(Quote(item))
		}
		b.WriteByte(']')
	case []map[string]any:
		b.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				b.WriteString(itemSep)
			}
			if err := writeValue(b, item, itemSep, keySep); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	default:
		if converted, ok := reflectJSONish(v); ok {
			return writeValue(b, converted, itemSep, keySep)
		}
		return fmt.Errorf("不能序列化的类型 %T", v)
	}
	return nil
}

// AsList 把"Go 侧可能拿到的列表形状"折成 `[]any`：`[]any`（JSON / pyjson）/ `[]map[string]any`
// （**TOML 的数组表**—— 真 `config.toml` 走的就是这一条）/ `[]string` / `[]*Object`。
//
// 为什么要有它（第十九条轨道，**真机验收**抓到的）：`config.LoadConfig` 用 BurntSushi/toml 解
// `[[llm.providers]]` ⇒ 拿到的是 `[]map[string]any`；而金标与单测喂的是手写 `[]any`
// （`docs/dev/go-lessons.md` 第 158⑤/169 条那一族："回归要走真解码器，别喂手写形状"）。
// 只认 `[]any` 的读者在**真机上**看到的是空表 —— 用户存了 api_key，界面照样说
// 「没有可用的 LLM provider（api_key 是占位符且无本地兜底）」。
//
// 不是列表（标量 / map / nil）⇒ 回 nil：调用方按"空表"处理，与 Python 的 `x or []` 同义。
func AsList(value any) []any {
	switch item := value.(type) {
	case []any:
		return item
	case []map[string]any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out
	case []string:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out
	case []int:
		// 2026-11-03：全树曾有 3 份 intsToAny / intsToAnyList / intsToAnyValues
		// 逐字节相同地各写一遍这段，收敛到这里。
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out
	case []*Object:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out
	}
	return nil
}

// reflectJSONish 把"TOML/JSON 解码出来的常见容器类型"（如 []map[string]any、map[string]string）
// 归一到本包认识的 map/[]any 形态；不认识的值返回 false（调用方报错）。
func reflectJSONish(v any) (any, bool) {
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		out := make([]any, 0, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			out = append(out, rv.Index(i).Interface())
		}
		return out, true
	case reflect.Map:
		out := map[string]any{}
		iter := rv.MapRange()
		for iter.Next() {
			key, ok := iter.Key().Interface().(string)
			if !ok {
				return nil, false
			}
			out[key] = iter.Value().Interface()
		}
		return out, true
	default:
		return nil, false
	}
}

// Decode 保序解析：对象 → `*Object`（**保留键的原始顺序**，重复键保留首次位置、取最后值 ——
// 与 Python dict 一致），数组 → `[]any`，数字 → `json.Number`（不丢整数精度）。
// 语法错误、尾随内容 → error（与 Python `json.loads` 一致）。
func Decode(data []byte) (any, error) {
	text := strings.ToValidUTF8(string(data), "\uFFFD")
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	value, err := decodeOrdered(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("尾随内容不是合法 JSON")
	}
	return value, nil
}

// decodeOrdered 用 token 流重建顺序（`json.Unmarshal` 到 map 会丢键序，这里必须走 token）。
func decodeOrdered(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, isDelim := tok.(json.Delim)
	if !isDelim {
		return tok, nil // string / json.Number / bool / nil
	}
	switch delim {
	case '{':
		obj := NewObject()
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := keyTok.(string)
			if !ok {
				return nil, fmt.Errorf("对象键必须是字符串")
			}
			value, err := decodeOrdered(dec)
			if err != nil {
				return nil, err
			}
			obj.Set(key, value)
		}
		if _, err := dec.Token(); err != nil { // 吃掉 '}'
			return nil, err
		}
		return obj, nil
	case '[':
		arr := []any{}
		for dec.More() {
			value, err := decodeOrdered(dec)
			if err != nil {
				return nil, err
			}
			arr = append(arr, value)
		}
		if _, err := dec.Token(); err != nil { // 吃掉 ']'
			return nil, err
		}
		return arr, nil
	default:
		return nil, fmt.Errorf("意外的分隔符 %q", delim)
	}
}

// DecodeObject 解析并断言顶层是对象。
func DecodeObject(data []byte) (*Object, error) {
	v, err := Decode(data)
	if err != nil {
		return nil, err
	}
	obj, ok := v.(*Object)
	if !ok {
		return nil, fmt.Errorf("顶层不是 JSON 对象")
	}
	return obj, nil
}

// IntLiteral 把 JSON 整数字面量解析成 big.Int（跨语言比数字时用；失败返回 nil）。
func IntLiteral(literal string) *big.Int {
	if strings.ContainsAny(literal, ".eE") {
		return nil
	}
	n, ok := new(big.Int).SetString(literal, 10)
	if !ok {
		return nil
	}
	return n
}

// EqualValue 比较两个 JSON 值是否"等价"（数字按值比，忽略字面量差异与键序）。
func EqualValue(a, b any) bool {
	return CanonicalString(a) == CanonicalString(b)
}

// CanonicalString 值的规范化文本（键排序、数字按值、字符串 Python 风格转义）。
func CanonicalString(v any) string {
	var b bytes.Buffer
	writeCanon(&b, v)
	return b.String()
}

func writeCanon(b *bytes.Buffer, v any) {
	switch x := v.(type) {
	case *Object:
		fields := append([]Field(nil), x.fields...)
		sort.Slice(fields, func(i, j int) bool { return fields[i].Key < fields[j].Key })
		b.WriteByte('{')
		for i, f := range fields {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(Quote(f.Key))
			b.WriteByte(':')
			writeCanon(b, f.Value)
		}
		b.WriteByte('}')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(Quote(k))
			b.WriteByte(':')
			writeCanon(b, x[k])
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			writeCanon(b, item)
		}
		b.WriteByte(']')
	case json.Number:
		lit := x.String()
		if n := IntLiteral(lit); n != nil {
			b.WriteString(n.String())
			return
		}
		f, err := strconv.ParseFloat(lit, 64)
		if err != nil {
			b.WriteString(lit)
			return
		}
		writeCanonFloat(b, f)
	case float64:
		writeCanonFloat(b, x)
	case string:
		b.WriteString(Quote(x))
	default:
		if converted, ok := reflectJSONish(v); ok {
			writeCanon(b, converted)
			return
		}
		text, err := Serialize(v)
		if err != nil {
			b.WriteString("<uncanonical>")
			return
		}
		b.WriteString(text)
	}
}

func writeCanonFloat(b *bytes.Buffer, f float64) {
	switch {
	case math.IsNaN(f):
		b.WriteString("nan")
	case math.IsInf(f, 1):
		b.WriteString("inf")
	case math.IsInf(f, -1):
		b.WriteString("-inf")
	default:
		b.WriteString(strconv.FormatFloat(f, 'g', 17, 64))
	}
}
