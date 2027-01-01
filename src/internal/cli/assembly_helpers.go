package cli

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"deployfix/src/internal/hostpath"
)

func hostJoin(base string, name string) string { return hostpath.Join(base, name) }

func floatOf(value any) float64 {
	switch item := value.(type) {
	case nil:
		return 0
	case float64:
		return item
	case float32:
		return float64(item)
	case int:
		return float64(item)
	case int64:
		return float64(item)
	case json.Number:
		if parsed, err := item.Float64(); err == nil {
			return parsed
		}
		return 0
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(item), 64)
		if err != nil {
			return 0
		}
		return parsed
	}
	return 0
}

func errorTypeName(err error) string {
	if err == nil {
		return ""
	}
	if named, ok := err.(interface{ PyTypeName() string }); ok {
		return named.PyTypeName()
	}
	name := fmt.Sprintf("%T", err)
	if index := strings.LastIndex(name, "."); index >= 0 {
		name = name[index+1:]
	}
	return strings.TrimPrefix(name, "*")
}

func orderedText(value any) string {
	switch item := value.(type) {
	case nil:
		return ""
	case string:
		return item
	case bool:
		if item {
			return "True"
		}
		return "False"
	}
	return pyStr(value)
}
