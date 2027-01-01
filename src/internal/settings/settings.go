package settings

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"deployfix/src/internal/pyjson"
)

//go:embed catalog.json
var catalogJSON []byte

// ProvidersPath 模型供应商那一项的特殊路径（它的值是"列表"而不是标量）。
const ProvidersPath = "llm.providers"

// Item 一项设置。
type Item struct {
	Path      string
	Label     string
	Kind      string // bool | int | float | str | choice | list | providers | secret
	Hint      string
	Choices   []string
	Minimum   *float64
	Maximum   *float64
	Scope     string
	Aliases   []string
	groupKey  string
	goDefault any
}

// Group 一组设置（界面按组渲染）。
type Group struct {
	Key   string
	Title string
	Hint  string
	Items []Item
}

// Catalog 整份白名单目录。
type Catalog struct {
	Groups []Group
	Scopes map[string]string
}

var (
	catalog = loadCatalog()
	Items   = buildItems(catalog)
)

func loadCatalog() Catalog {
	type rawItem struct {
		Path    string   `json:"path"`
		Label   string   `json:"label"`
		Kind    string   `json:"kind"`
		Hint    string   `json:"hint"`
		Scope   string   `json:"scope"`
		Choices []string `json:"choices"`
		Minimum *float64 `json:"minimum"`
		Maximum *float64 `json:"maximum"`
		Aliases []string `json:"aliases"`
	}
	type rawGroup struct {
		Key   string    `json:"key"`
		Title string    `json:"title"`
		Hint  string    `json:"hint"`
		Items []rawItem `json:"items"`
	}
	var raw struct {
		Groups  []rawGroup        `json:"groups"`
		Scopes  map[string]string `json:"scopes"`
		Catalog string            `json:"providers_path"`
	}
	if err := json.Unmarshal(catalogJSON, &raw); err != nil {
		panic("settings: catalog.json 解析失败：" + err.Error())
	}
	out := Catalog{Scopes: raw.Scopes}
	for _, group := range raw.Groups {
		converted := Group{Key: group.Key, Title: group.Title, Hint: group.Hint}
		for _, item := range group.Items {
			converted.Items = append(converted.Items, Item{
				Path: item.Path, Label: item.Label, Kind: item.Kind, Hint: item.Hint,
				Choices: item.Choices, Minimum: item.Minimum, Maximum: item.Maximum,
				Scope: item.Scope, Aliases: item.Aliases, groupKey: group.Key,
			})
		}
		out.Groups = append(out.Groups, converted)
	}
	out.Groups = append(out.Groups, extraGroups()...)
	return out
}

func buildItems(cat Catalog) map[string]Item {
	out := map[string]Item{}
	for _, group := range cat.Groups {
		for _, item := range group.Items {
			out[item.Path] = item
		}
	}
	return out
}

func Scopes() map[string]string { return catalog.Scopes }

func ScopeText(scope string) string { return scopeText(scope) }

func CatalogGroups() []Group { return catalog.Groups }

// GroupItems 某一组的项数（同上）。
func GroupItems(key string) []Item {
	for _, group := range catalog.Groups {
		if group.Key == key {
			return group.Items
		}
	}
	return nil
}

type Error struct{ Message string }

func (e *Error) Error() string { return e.Message }

func newError(format string, args ...any) *Error {
	return &Error{Message: fmt.Sprintf(format, args...)}
}

// Coerce 按 spec 校验 / 归一化一个值；非法抛 `*Error`（消息给人看）。
func Coerce(item Item, value any) (any, error) {
	switch item.Kind {
	case "bool":
		if boolean, ok := value.(bool); ok {
			return boolean, nil
		}
		text := strings.ToLower(strings.TrimSpace(pyStr(value)))
		if text == "true" || text == "1" || text == "yes" || text == "on" ||
			text == "是" || text == "开" {
			return true, nil
		}
		if text == "false" || text == "0" || text == "no" || text == "off" ||
			text == "否" || text == "关" {
			return false, nil
		}
		return nil, newError("%s：只接受 开/关（收到「%s」）", item.Label, pyStr(value))
	case "int", "float":
		number, err := pyNumber(item.Kind, value)
		if err != nil {
			return nil, newError("%s：要填数字（收到「%s」）", item.Label, pyStr(value))
		}
		if item.Minimum != nil && number < *item.Minimum {
			return nil, newError("%s：不能小于 %s（收到 %s）", item.Label,
				formatG(*item.Minimum), formatNumber(item.Kind, number))
		}
		if item.Maximum != nil && number > *item.Maximum {
			return nil, newError("%s：不能大于 %s（收到 %s）", item.Label,
				formatG(*item.Maximum), formatNumber(item.Kind, number))
		}
		if item.Kind == "int" {
			return int(number), nil
		}
		return number, nil
	case "choice":
		text := strings.TrimSpace(pyStr(value))
		for _, choice := range item.Choices {
			if text == choice {
				if item.Path == "approval.tier3" && text == "auto" {
					return nil, newError("%s：T3 是危险操作档，**永不自动放行**"+
						"（只接受 danger / confirm-always）", item.Label)
				}
				return text, nil
			}
		}
		return nil, newError("%s：只能选 %s（收到「%s」）", item.Label,
			strings.Join(item.Choices, " / "), text)
	case "list":
		rows := []string{}
		if list, ok := value.([]any); ok {
			for _, entry := range list {
				rows = append(rows, strings.TrimSpace(pyStr(entry)))
			}
		} else {
			text := strings.ReplaceAll(pyStr(value), "，", ",")
			for _, part := range strings.Split(text, ",") {
				rows = append(rows, strings.TrimSpace(part))
			}
		}
		out := []any{}
		for _, row := range rows {
			if row != "" {
				out = append(out, row)
			}
		}
		return out, nil
	}
	return strings.TrimSpace(pyStr(value)), nil
}

func NormalizeProviders(rows any, current map[string]any) ([]any, error) {
	list, ok := rows.([]any)
	if !ok {
		return nil, newError("模型供应商必须是一个列表")
	}
	oldProviders := providersOf(current)
	if len(list) == 0 && len(oldProviders) > 0 {
		return nil, newError("至少要保留一个模型供应商（收到空列表，且当前已配置 %d 个）——"+
			"若你是在设置页点保存看到的，多半是界面没读到供应商行：刷新页面重试；"+
			"确实要清空请手动编辑 config.toml", len(oldProviders))
	}
	old := map[string]string{}
	for _, provider := range oldProviders {
		old[strField(provider, "name")] = strField(provider, "api_key")
	}
	out := []any{}
	for index, entry := range list {
		row, ok := entry.(map[string]any)
		if !ok {
			return nil, newError("模型供应商每一项都要是对象（name/base_url/model…）")
		}
		name := strings.TrimSpace(strField(row, "name"))
		model := strings.TrimSpace(strField(row, "model"))
		if name == "" {
			return nil, newError("第 %d 个供应商缺少 name（例如 api / ollama）", index+1)
		}
		if model == "" {
			return nil, newError("供应商「%s」缺少 model（例如 deepseek-chat）", name)
		}
		apiKey := strings.TrimSpace(strField(row, "api_key"))
		if apiKey == "" {
			apiKey = old[name] // 回退到原值；新供应商没填就是空
		}
		priority, err := pyPriority(row["priority"], index+1)
		if err != nil {
			return nil, newError("供应商「%s」的 priority 要填数字", name)
		}
		item := map[string]any{"name": name, "base_url": strings.TrimSpace(strField(row, "base_url")),
			"model": model, "api_key": apiKey, "priority": priority}
		out = append(out, item)
	}
	if len(out) == 0 {
		return nil, newError("至少要保留一个模型供应商，否则 Agent 无法工作")
	}
	sort.SliceStable(out, func(left, right int) bool {
		return intField(out[left], "priority") < intField(out[right], "priority")
	})
	return out, nil
}

type Deps struct {
	LoadConfig  func() map[string]any
	Defaults    map[string]any
	ConfigPath  func() string
	WriteValues func(scalars []Scalar, providers []any) ([]string, error)
}

type Scalar struct {
	Section string
	Key     string
	Value   any
}

// Snapshot 给界面/CLI 用的全量视图（分组 + 每项当前值/默认值/来源 + 生效范围）。
func Snapshot(deps Deps) map[string]any {
	config := loadConfig(deps)
	user := userExplicitSet(deps)
	defaults := deps.Defaults
	if defaults == nil {
		defaults = map[string]any{}
	}
	resolved := resolvedValues(config)
	groups := []any{}
	for _, group := range catalog.Groups {
		if group.Key == "jiuwen" {
			continue
		}
		items := []any{}
		for _, item := range group.Items {
			items = append(items, itemPayload(item, config, resolved, user, defaults))
		}
		groups = append(groups, map[string]any{"key": group.Key, "title": group.Title,
			"hint": group.Hint, "items": items})
	}
	if len(GroupItems("jiuwen")) > 0 {
		groups = append(groups, jiuwenPayload(config, resolved, user, defaults))
	}
	return map[string]any{
		"config_path": configPath(deps),
		"groups":      groups,
		"scopes":      catalog.Scopes,
	}
}

func jiuwenPayload(config, resolved, user, defaults map[string]any) map[string]any {
	group := Group{Key: "jiuwen", Title: "openJiuwen", Hint: "沙箱执行与长期记忆"}
	for _, candidate := range catalog.Groups {
		if candidate.Key == "jiuwen" {
			group = candidate
			break
		}
	}
	items := []any{}
	for _, item := range group.Items {
		items = append(items, itemPayload(item, config, resolved, user, defaults))
	}
	return map[string]any{
		"key": group.Key, "title": group.Title, "hint": group.Hint, "items": items,
	}
}

func Apply(items any, deps Deps) (map[string]any, error) {
	list, ok := items.([]any)
	if !ok || len(list) == 0 {
		return nil, newError("没有要改的设置项")
	}
	config := loadConfig(deps)
	scalars := []Scalar{}
	var providers any
	providersSet := false
	touched := []string{}
	for _, entry := range list {
		row, ok := entry.(map[string]any)
		if !ok {
			return nil, newError("每个设置项都要是对象（path/value）")
		}
		rawPath := strings.TrimSpace(strField(row, "path"))
		item, found := Items[rawPath]
		if !found {
			shown := rawPath
			if shown == "" {
				shown = "(空)"
			}
			return nil, newError("未知设置项：%s（可用项见 deployfix config list）", shown)
		}
		if item.Kind == "providers" {
			normalized, err := NormalizeProviders(row["value"], config)
			if err != nil {
				return nil, err
			}
			providers = normalized
			providersSet = true
		} else {
			if item.Kind == "secret" && strings.TrimSpace(strField(row, "value")) == "" {
				touched = append(touched, item.Path)
				continue
			}
			value, err := Coerce(item, row["value"])
			if err != nil {
				return nil, err
			}
			section, key := splitSettingPath(item.Path)
			scalars = append(scalars, Scalar{Section: section, Key: key, Value: value})
		}
		touched = append(touched, item.Path)
	}
	if deps.WriteValues == nil {
		return nil, newError("配置写入器没接线")
	}
	var providerRows []any
	if providersSet {
		providerRows, _ = providers.([]any)
	}
	changed, err := deps.WriteValues(scalars, providerRows)
	if err != nil {
		return nil, err
	}
	scopes := map[string][]string{}
	for _, name := range changed {
		scope := ""
		if item, found := Items[name]; found {
			// 与 `Snapshot` 的 `scope_text` 同一条查找链（`scopeText`）：Go-only overlay 的
			// `history` 取值不在冻结的 `catalog.Scopes` 里，直接查那张表会得到空串。
			scope = scopeText(item.Scope)
		}
		scopes[scope] = append(scopes[scope], name)
	}
	path := configPath(deps)
	return map[string]any{
		"changed":     pyjson.AsList(changed),
		"requested":   pyjson.AsList(touched),
		"scopes":      scopes,
		"config_path": path,
		"backup":      path + ".bak",
	}, nil
}

// ── 内部 ─────────────────────────────────────────────────────────────────────

func itemPayload(item Item, config, resolved, user, defaults map[string]any) map[string]any {
	payload := map[string]any{
		"path": item.Path, "label": item.Label, "kind": item.Kind, "hint": item.Hint,
		"scope": item.Scope,
	}
	payload["scope_text"] = scopeText(item.Scope)
	source := "default"
	if pathHas(user, item.Path) {
		source = "user"
	}
	payload["source"] = source
	if len(item.Choices) > 0 {
		payload["choices"] = pyjson.AsList(item.Choices)
	}
	if item.Minimum != nil {
		payload["minimum"] = *item.Minimum
	}
	if item.Maximum != nil {
		payload["maximum"] = *item.Maximum
	}
	payload["default"] = lookupPath(defaults, item.Path)
	if payload["default"] == nil && item.goDefault != nil {
		payload["default"] = item.goDefault
	}
	if item.Kind == "providers" {
		payload["value"] = providerRows(config)
	} else if value, found := resolved[item.Path]; found {
		if item.Kind == "secret" {
			text := strings.TrimSpace(pyStr(value))
			payload["value"] = ""
			payload["has_value"] = text != ""
			if text != "" {
				payload["value_hint"] = MaskKey(text)
			}
		} else {
			payload["value"] = value
		}
	} else if item.goDefault != nil {
		if item.Kind == "secret" {
			payload["value"] = ""
			payload["has_value"] = false
		} else {
			payload["value"] = item.goDefault
		}
	} else {
		payload["value"] = resolved[item.Path]
	}
	return payload
}

// pathHas 某个点分路径在表里存在吗（用来区分"改过"与"默认值"）。
func pathHas(table map[string]any, path string) bool {
	var node any = table
	for _, part := range strings.Split(path, ".") {
		asMap, ok := node.(map[string]any)
		if !ok {
			return false
		}
		next, found := asMap[part]
		if !found {
			return false
		}
		node = next
	}
	return true
}

func lookupPath(table map[string]any, path string) any {
	var node any = table
	for _, part := range strings.Split(path, ".") {
		asMap, ok := node.(map[string]any)
		if !ok {
			return nil
		}
		next, found := asMap[part]
		if !found {
			return nil
		}
		node = next
	}
	return node
}

func scopeText(scope string) string {
	if text, ok := catalog.Scopes[scope]; ok {
		return text
	}
	// Go-only overlay 的生效范围（`catalog.json` 的 scopes 是冻结的，加不进去）。
	if text, ok := overlayScopes[scope]; ok {
		return text
	}
	return scope
}

func resolvedValues(config map[string]any) map[string]any {
	out := map[string]any{}
	for path := range Items {
		if path == ProvidersPath {
			continue
		}
		if value := lookupPath(config, path); value != nil {
			out[path] = value
		}
	}
	return out
}

// splitSettingPath 把最后一段作为 key，前面的部分整体作为 TOML 表路径。
func splitSettingPath(path string) (string, string) {
	index := strings.LastIndex(path, ".")
	if index < 0 {
		return path, ""
	}
	return path[:index], path[index+1:]
}

func providerRows(config map[string]any) []any {
	rows := []any{}
	for index, provider := range providersOf(config) {
		key := strField(provider, "api_key")
		placeholder := key == "" || key == "sk-..."
		priority := intField(provider, "priority")
		if priority == 0 {
			priority = index + 1
		}
		row := map[string]any{
			"name": strField(provider, "name"), "base_url": strField(provider, "base_url"),
			"model": strField(provider, "model"), "priority": priority,
			"api_key": "", // 永不回显
			"has_key": key != "" && !placeholder,
		}
		hint := ""
		if !placeholder {
			hint = MaskKey(key)
		}
		row["key_hint"] = hint
		rows = append(rows, row)
	}
	return rows
}

// MaskKey 密钥掩码（首 6 + 末 4；太短就全掩）。
func MaskKey(value string) string {
	runes := []rune(value)
	if len(runes) == 0 {
		return ""
	}
	if len(runes) <= 8 {
		return strings.Repeat("•", len(runes))
	}
	return string(runes[:6]) + "…" + string(runes[len(runes)-4:])
}

func userExplicitSet(deps Deps) map[string]any {
	path := configPath(deps)
	if path == "" {
		return map[string]any{}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return map[string]any{}
	}
	parsed := map[string]any{}
	if _, err := toml.Decode(string(raw), &parsed); err != nil {
		return map[string]any{}
	}
	return parsed
}

func providersOf(config map[string]any) []map[string]any {
	out := []map[string]any{}
	node, ok := config["llm"].(map[string]any)
	if !ok {
		return out
	}
	switch list := node["providers"].(type) {
	case []any: // 用户输入 / JSON（pyjson）那一侧
		for _, entry := range list {
			if row, ok := entry.(map[string]any); ok {
				out = append(out, row)
			}
		}
	case []map[string]any: // 真 TOML 解码器（`[[llm.providers]]`）那一侧
		out = append(out, list...)
	}
	return out
}

func loadConfig(deps Deps) map[string]any {
	if deps.LoadConfig == nil {
		return map[string]any{}
	}
	config := deps.LoadConfig()
	if config == nil {
		return map[string]any{}
	}
	return config
}

func configPath(deps Deps) string {
	if deps.ConfigPath == nil {
		return ""
	}
	return deps.ConfigPath()
}

func strField(row map[string]any, key string) string {
	value, found := row[key]
	if !found || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return pyStr(value)
}

func intField(row any, key string) int {
	table, ok := row.(map[string]any)
	if !ok {
		return 0
	}
	value, found := table[key]
	if !found {
		return 0
	}
	number, err := pyNumber("int", value)
	if err != nil {
		return 0
	}
	return int(number)
}

func pyPriority(value any, fallback int) (int, error) {
	if value == nil {
		return fallback, nil
	}
	if text, ok := value.(string); ok && strings.TrimSpace(text) == "" {
		return fallback, nil
	}
	number, err := pyNumber("int", value)
	if err != nil {
		return 0, err
	}
	if number == 0 {
		return fallback, nil
	}
	return int(number), nil
}

func pyNumber(kind string, value any) (float64, error) {
	switch item := value.(type) {
	case bool:
		if item {
			return 1, nil
		}
		return 0, nil
	case int:
		return float64(item), nil
	case int64:
		return float64(item), nil
	case float64:
		if kind == "int" {
			return float64(int64(item)), nil
		}
		return item, nil
	case json.Number:
		if kind == "int" {
			number, err := item.Int64()
			if err != nil {
				return 0, err
			}
			return float64(number), nil
		}
		return item.Float64()
	case string:
		text := strings.TrimSpace(item)
		if kind == "int" {
			number, err := strconv.ParseInt(text, 10, 64)
			if err != nil {
				return 0, err
			}
			return float64(number), nil
		}
		number, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return 0, err
		}
		return number, nil
	}
	return 0, fmt.Errorf("不是数字")
}

func formatNumber(kind string, number float64) string {
	if kind == "int" {
		return strconv.Itoa(int(number))
	}
	return pyjson.FormatRepr(number)
}

func formatG(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return pyjson.FormatRepr(value)
	}
	return strconv.FormatFloat(value, 'g', 6, 64)
}

func pyStr(value any) string {
	switch item := value.(type) {
	case nil:
		return "None"
	case bool:
		if item {
			return "True"
		}
		return "False"
	case string:
		return item
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	case float64:
		return strconv.FormatFloat(item, 'g', -1, 64)
	case json.Number:
		return item.String()
	case []any:
		parts := []string{}
		for _, entry := range item {
			parts = append(parts, pyRepr(entry))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return fmt.Sprint(value)
}

func pyRepr(value any) string {
	if text, ok := value.(string); ok {
		return "'" + text + "'"
	}
	return pyStr(value)
}
