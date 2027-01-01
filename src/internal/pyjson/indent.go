package pyjson

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

func Indent(v any, indent string) (string, error) {
	var b strings.Builder
	if err := writeIndent(&b, v, indent, 0); err != nil {
		return "", err
	}
	return b.String(), nil
}

func writeIndent(b *strings.Builder, v any, indent string, level int) error {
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
		b.WriteString(x.String())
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
		if x.Len() == 0 {
			b.WriteString("{}")
			return nil
		}
		b.WriteByte('{')
		for i, f := range x.Fields() {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString("\n")
			b.WriteString(strings.Repeat(indent, level+1))
			b.WriteString(Quote(f.Key))
			b.WriteString(": ")
			if err := writeIndent(b, f.Value, indent, level+1); err != nil {
				return err
			}
		}
		b.WriteString("\n")
		b.WriteString(strings.Repeat(indent, level))
		b.WriteByte('}')
	case map[string]any:
		if len(x) == 0 {
			b.WriteString("{}")
			return nil
		}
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
			b.WriteString("\n")
			b.WriteString(strings.Repeat(indent, level+1))
			b.WriteString(Quote(k))
			b.WriteString(": ")
			if err := writeIndent(b, x[k], indent, level+1); err != nil {
				return err
			}
		}
		b.WriteString("\n")
		b.WriteString(strings.Repeat(indent, level))
		b.WriteByte('}')
	default:
		converted, ok := asIndentList(v)
		if !ok {
			if jsonish, ok := reflectJSONish(v); ok {
				return writeIndent(b, jsonish, indent, level)
			}
			return fmt.Errorf("不能序列化的类型 %T", v)
		}
		if len(converted) == 0 {
			b.WriteString("[]")
			return nil
		}
		b.WriteByte('[')
		for i, item := range converted {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString("\n")
			b.WriteString(strings.Repeat(indent, level+1))
			if err := writeIndent(b, item, indent, level+1); err != nil {
				return err
			}
		}
		b.WriteString("\n")
		b.WriteString(strings.Repeat(indent, level))
		b.WriteByte(']')
	}
	return nil
}

func asIndentList(v any) ([]any, bool) {
	switch x := v.(type) {
	case []any:
		return x, true
	case []string:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = item
		}
		return out, true
	case []map[string]any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = item
		}
		return out, true
	case [][]string:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = item
		}
		return out, true
	}
	return nil, false
}
