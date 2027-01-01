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
	reprDecptMin = -4
	reprDecptMax = 16
)

func formatFiniteFloat(f float64) string {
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

func Serialize(v any) (string, error) {
	return serializeWith(v, ", ", ": ")
}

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
