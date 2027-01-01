package capabilities

import (
	"reflect"
	"strings"

	"deployfix/src/internal/pyjson"
)

var toolchainKeys = []string{"maven", "gradle"}

type Resolver func(key string, root *string, config map[string]any) (any, error)

func ToolchainRow(key string, value any) *pyjson.Object {
	if table, ok := dictTable(value); ok {
		return rowFromTable(table)
	}
	return rowFromObject(value)
}

func rowFromTable(table table) *pyjson.Object {
	kind := "none"
	if value, ok := table.lookupOK("kind"); ok && truthy(value) {
		kind = pyStr(value)
	}
	detail := ""
	if value, ok := table.lookupOK("detail"); ok && truthy(value) {
		detail = pyStr(value)
	}
	installable := kind == "install"
	if value, ok := table.lookupOK("installable"); ok {
		installable = truthy(value)
	}
	return toolchainRowObject(kind, detail, installable)
}

func rowFromObject(value any) *pyjson.Object {
	kind := "none"
	if raw, ok := pyGetAttr(value, "kind"); ok {
		kind = pyStr(raw)
	}
	detail := ""
	if raw, ok := pyGetAttr(value, "detail"); ok && truthy(raw) {
		detail = pyStr(raw)
	}
	installable := false
	if raw, ok := pyGetAttr(value, "installable"); ok {
		installable = truthy(raw)
	}
	return toolchainRowObject(kind, detail, installable)
}

func toolchainRowObject(kind string, detail string, installable bool) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("kind", kind),
		pyjson.F("detail", detail),
		pyjson.F("installable", installable),
	)
}

// ResolveRow 问一次 `toolchain.resolve` 并折成一行（`_resolve_row`）。
func ResolveRow(key string, config map[string]any, resolve Resolver) *pyjson.Object {
	if resolve == nil {
		panic("capabilities: ResolveRow 缺 Resolver（装配缺口；工具链解析必须注入）")
	}
	plan, err := resolve(key, nil, config)
	if err != nil {
		return toolchainRowObject("none", "工具链解析失败（按不可用处理）："+err.Error(), false)
	}
	if plan == nil {
		return toolchainRowObject("none", key+" 未纳入工具链表", false)
	}
	return ToolchainRow(key, plan)
}

func ToolchainRows(config map[string]any, toolchains any, resolve Resolver) *pyjson.Object {
	if resolve == nil {
		panic("capabilities: ToolchainRows 缺 Resolver（装配缺口；工具链解析必须注入）")
	}
	rows := pyjson.NewObject()
	injected, _ := dictTable(toolchains)
	for _, key := range toolchainKeys {
		if value, ok := injected.lookupOK(key); ok {
			rows.Set(key, ToolchainRow(key, value))
			continue
		}
		rows.Set(key, ResolveRow(key, config, resolve))
	}
	for _, key := range injected.keys() {
		if _, exists := rows.Get(key); exists {
			continue
		}
		rows.Set(key, ToolchainRow(key, injected.get(key)))
	}
	return rows
}

func pyGetAttr(value any, name string) (any, bool) {
	current := reflect.ValueOf(value)
	for current.Kind() == reflect.Pointer || current.Kind() == reflect.Interface {
		if current.IsNil() {
			return nil, false
		}
		current = current.Elem()
	}
	if current.Kind() != reflect.Struct {
		return nil, false
	}
	typ := current.Type()
	for index := 0; index < typ.NumField(); index++ {
		field := typ.Field(index)
		if !field.IsExported() {
			continue
		}
		if strings.EqualFold(field.Name, name) || field.Tag.Get("py") == name {
			return current.Field(index).Interface(), true
		}
	}
	return nil, false
}
