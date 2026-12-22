package capabilities

import (
	"reflect"
	"strings"

	"deployfix/src/internal/pyjson"
)

// 工具链探测面 —— `src/deployfix/capabilities.py` 的第三批（后半）：
// `_toolchain_row` / `_toolchain_rows` / `_resolve_row`。
//
// 三件事：
//  1. 把"注入值"规范成 §2.4 的 `{kind, detail, installable}` —— 入参可能是同形 dict，也可能是
//     `toolchain.Plan` 这类**对象**（两条分支的语义**不一样**：dict 分支写的是
//     `str(value.get("kind") or "none")`，对象分支写的是 `str(getattr(value, "kind", "none"))`
//     —— 对象上 `kind = None` 会渲染成 `"None"`，金标 `row_obj_kind_null_is_literal_none` 钉住）；
//  2. 按 **maven → gradle →（注入表里的其它 key，按插入序）** 组装整张表；
//  3. 没有注入值时问 `toolchain.resolve`（**注入点 `Resolver`** —— `internal/toolchain` 还没迁，
//     本批只冻"失败/缺项"两条文案与调用形状）。
//
// **顺序是用户可见的**（缺项与提示都按这张表的顺序排），所以入参是 `any` 而不是
// `map[string]any`：`*pyjson.Object` 走字段序，普通 map 退化成按键排序（同 §12.5 的登记）。

// toolchainKeys 是 `TOOLCHAIN_KEYS`：先按这个顺序建表，注入表里的**其它** key 再接在后面。
var toolchainKeys = []string{"maven", "gradle"}

// Resolver 是 `toolchain.resolve(key, root, config) -> Plan | None` 的注入点。
//
//   - 返回 `(nil, nil)` = 参考实现的 `resolve` 返回 None（该 key 不在工具链表里）→
//     `"<key> 未纳入工具链表"`；
//   - 返回 `(anything, err)` = 解析抛异常 → `"工具链解析失败（按不可用处理）：<err>"`；
//   - `root` 恒为 nil：能力表这一路只做"无项目根"的解析，参考实现传的就是 `None`。
//
// **登记在案的有意差异**：参考实现只吞 `OSError/RuntimeError/ValueError/KeyError`，其它异常
// 类型会**冒泡**出 `_resolve_row`；Go 这边把**任何** error 都按"吞掉"处理。真表下 `resolve`
// 只会抛 `RuntimeError`（`load_specs` 的表读不出来）与 `OSError`，所以未进金标。
type Resolver func(key string, root *string, config map[string]any) (any, error)

// ToolchainRow 规范化一行（`_toolchain_row`）。
//
// 与容器后端的 `tableOf` 口径一致：`*pyjson.Object` / `map[string]any` 算 dict，其它值走
// "对象"分支（字段缺失 = 用缺省值；字段存在但为 null = `str(None)`）。
func ToolchainRow(key string, value any) *pyjson.Object {
	if table, ok := dictTable(value); ok {
		return rowFromTable(table)
	}
	return rowFromObject(value)
}

// rowFromTable 复刻 `str(value.get("kind") or "none")` 那一支。
//
// `installable` 的缺省**只对"缺键"生效**：`{"kind": "install"}` → true；
// `{"kind": "install", "installable": null}` → **false**（`bool(None)`）。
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

// rowFromObject 复刻 `str(getattr(value, "kind", "none"))` 那一支（`toolchain.Plan` 走这里）。
//
// 与 dict 分支的差别就是**没有 `or` 兜底**：对象上 `kind = None` → `"None"`。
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

// ToolchainRows 组装整张工具链表（`_toolchain_rows`）。
//
// 顺序 = **maven、gradle**（注入优先，否则 `ResolveRow`）→ 再按**注入表的插入序**补上其它 key
// （`if str(key) not in rows` 去重）。`*pyjson.Object` 的字段序就是插入序；普通 map 会退化成
// 按键排序 —— 这是记录在案的有意差异（§10.4 第 49 条 / §12.5），所以生产装配要给保序对象。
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

// pyGetAttr 是 Python `getattr(value, name, <缺省>)` 的忠实翻译：只认**结构体 / 结构体指针**的
// 导出字段（字段名大小写不敏感，也认 `py:"name"` 标签）；其它类型（None / bool / 数字 / 字符串）
// 一律"没有这个属性"。
//
// 为什么用反射而不是要求某个接口：`_toolchain_row` 的对象分支吃的是 `toolchain.Plan`（还没迁），
// 而这一批必须能把"字段缺失"与"字段为 None"分开（后者渲染成 `"None"`）——
// `internal/toolchain` 的 `Plan` 只要把字段照这个名字导出（`Kind` / `Detail` / `Installable`），
// 装配时就能直接吃进来，不用改本包。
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
