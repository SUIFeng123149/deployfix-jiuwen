// Package settings 是「设置项目录」的行为等价迁移（`src/deployfix/settings.py`，v0.43.0）。
//
// **用户诉求原文**：「目前客户端中并没有设计一个设置页面，其中 LLM 的名称，密钥配置，还有是否启用
// 容器化部署方式等等，这几个基础选项都不存在」。这一层是**客户端设置页 / `deployfix config get|set` /
// `PATCH /api/v1/settings` 三方共用的唯一事实来源**：
//
//   - **白名单**：只有这里登记过的路径能被改（乱写路径 = 400，不会把用户的 `config.toml` 改坏）；
//   - **每一项都写清"生效范围"**：`session`（新会话生效）/ `engine`（需重启）；
//   - **密钥只回掩码**：`api_key` 永远不回显；提交空值表示"不改"（**绝不用空值覆盖已配置的 key**）；
//   - **默认值来自 `config.DEFAULTS`**：界面能显示"当前值 vs 默认值"。
//
// 目录本体（40+ 项的标签/提示/范围）由 regen 从参考实现导出成 `catalog.json`（`//go:embed`，
// sha256 进金标）—— 中文文案不手抄，同 `kb/known/issues.json` 的做法。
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
	Path     string
	Label    string
	Kind     string // bool | int | float | str | choice | list | providers | secret
	Hint     string
	Choices  []string
	Minimum  *float64
	Maximum  *float64
	Scope    string
	Aliases  []string
	groupKey string
	// goDefault 是 **Go-only overlay 项**的默认值（参考实现那份目录里没有它 ⇒ 不能进
	// `config.DEFAULTS`）。为 nil 表示"这一项的默认值来自配置层"（`deps.Defaults`）。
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
	// Items 路径 → 项（白名单查找表）。
	Items = buildItems(catalog)
)

// loadCatalog 解析嵌入的目录（数据由 regen 导出，**不要手改**）。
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
	// ★ Go 侧 overlay：参考实现那份目录里没有的项（`overlay.go`，理由写在那里）。
	// 追加在**末尾** ⇒ 参考实现那几组的位置/顺序一个字节不变（金标只多出尾部这一段）。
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

// Scopes `生效范围` 的文案表（**只含参考实现那两格** —— 它是金标对平的对象，别往里加 Go-only 的）。
func Scopes() map[string]string { return catalog.Scopes }

// ScopeText 取某一格生效范围的**界面文案**（含 Go-only overlay 的 `history`）。
//
// 为什么另开一个导出入口而不是往 `Scopes()` 里加：那张表与参考实现逐字节对平（settings 域金标），
// 加一格就等于改契约；而界面/测试要的只是"这句话怎么显示"。
func ScopeText(scope string) string { return scopeText(scope) }

// CatalogGroups 组数（金标用：目录内容由 sha256 兜住，这里只比结构）。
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

// Error 设置项非法（未知路径 / 类型不符 / 超范围）—— 调用方转成 400 并**原样展示**。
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
				// v0.56.104（用户第 2 条的同族）：`approval.tier3` 的目录里一直摆着
				// `auto` 这个选项，而策略层（`sandbox.DecideApproval`）对 T3 是**永不自动
				// 放行**的硬判据（无快照 deny、有快照必须显式确认）⇒ 选了 `auto` 保存成功、
				// 行为却一点不变，正是用户说的"设置保存了却不生效"。
				// 这里把那个死选项**当面拒掉**（宁可选不了，也不要让人以为生效了）。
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

// NormalizeProviders 校验并归一化 provider 列表：空 `api_key` = **保持原值**（绝不用空值覆盖）。
//
// **v0.50.0 的安全网**（真机事故：界面采集到空数组 → 已配好的供应商被整片抹掉）：
// 空列表且原本有供应商 → **直接拒绝**并给出可行动原因。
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

// Deps 这一层的注入点（生产 = `internal/config`；金标 = 假实现）。
type Deps struct {
	LoadConfig func() map[string]any
	Defaults   map[string]any
	ConfigPath func() string
	// WriteValues 写配置（对应 `config.write_config_values`）；返回**真的改动了**的路径表。
	WriteValues func(scalars []Scalar, providers []any) ([]string, error)
}

// Scalar 一个标量改动（`(section, key, value)` —— 与参考实现的三元组同序）。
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

// Apply 应用一批设置改动（一次落盘）→ `{changed, requested, scopes, config_path, backup}`。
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
		// Go-only overlay 项：配置层没有它的默认值（不在 `config.DEFAULTS` 里）⇒ 用本层这一格。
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

// lookupPath 从一张嵌套表里按点分路径取值（取不到 → nil，与参考实现同口径）。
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

// providerRows 把当前 provider 列表转成界面用的行（**密钥只给掩码**）。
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

// userExplicitSet 解析**用户配置文件**，得到"哪些路径是用户显式写过的"。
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
		return map[string]any{} // 解析不了就当没显式设置（参考实现同口径）
	}
	return parsed
}

// providersOf 从配置里取 provider 行 —— **两种形状都要认**（2026-09-20 修的真实缺陷）：
//
//   - `[]any`：**用户输入 / JSON 那一侧**的形状。`pyjson` 解出的假配置、HTTP
//     `PATCH /api/v1/settings` 提交的 body、金标用例里的 `config` 都是这个；
//   - `[]map[string]any`：**真 TOML 解码器的形状** —— `internal/config` 的
//     `toml.Decode` 把 `[[llm.providers]]`（数组表）解成 `[]map[string]any`
//     （**不是** `[]any`；对标量数组如 `[kb] github_repos` 才是 `[]any`）。
//
// 只认前者时，真机上 `llm.providers.value` 会**静默塌成空表**
// （CLI `config list` 的「当前值」列 / `GET /api/v1/settings` 都读它，表宽 80→71），
// 且 `NormalizeProviders` 的"空 api_key = 保持原值"安全网（v0.50.0）也会一起失效
// （`old` 表恒空 → 界面保存时把已配好的 key 抹掉）。**两个分支都不许删。**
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

// pyPriority 复刻 `int(row.get("priority") or idx)`：假值（0/""/None）回落到下标。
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

// pyNumber 复刻 Python 的 `int(v)` / `float(v)`（字符串要先能解析成数字）。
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

// formatNumber 报错文案里的数字（int 打印整数、float 按 Python str 的样子）。
//
// **为什么 float 这一档不许用 `formatG`**（P3 第九块顺手发现并修的第二处判据分叉）：
// 参考实现是 `raise SettingsError(f"{item.label}：不能小于 {item.minimum:g}（收到 {number}）")`
// （`src/deployfix/settings.py:212/214`）—— 同一个 f-string 里**两个不同的判据**：
//
//   - `{item.minimum:g}` 有格式说明符 `g` ⇒ `f"{x:g}"`（**precision 6** 的 'g' 格式）→ `formatG`；
//   - `{number}` **没有**格式说明符 ⇒ `str(number)`，而 `kind == "float"` 时 `number = float(...)`
//     ⇒ **Python `str(float)` == `repr(float)`**（PEP 3141 起 `str`/`repr` 同形）→ `pyjson.FormatRepr`。
//
// 这两层在 `|exp| >= 6` 与"多于 6 位有效数字"上**真的不同**（实测：`str(1700000000.5)` 是
// `1700000000.5`，而 `f"{1700000000.5:g}"` 是 `1.7e+09`）—— 原来这里一律走 `formatG`，
// 于是 float 档的"收到 xxx"用错了判据（`go-lessons.md` 第 198 条的同族：**一个助手同时服务
// 两个判据**，比"两份实现"更隐蔽）。
func formatNumber(kind string, number float64) string {
	if kind == "int" {
		return strconv.Itoa(int(number))
	}
	return pyjson.FormatRepr(number)
}

// formatG 复刻 Python 的 `{value:g}`（**precision 6** 的 'g' 格式，整数值不带小数点）。
//
// **为什么这里不该用 `pyjson.FormatFloat` / `pyjson.FormatRepr`**（判据不同，不许硬改）：
// `{value:g}` 是**格式化说明符**，不是 `repr` —— 它把数字四舍五入到 **6 位有效数字**，
// 并按 "exp < -4 或 exp >= 6" 决定定/指数（`repr` 是"最短往返 + 阈值 16"）。实测分叉：
//
//	1700000000.5    repr=1700000000.5       {:g}=1.7e+09
//	1234.5678       repr=1234.5678          {:g}=1234.57
//	1234567.89      repr=1234567.89         {:g}=1.23457e+06
//	1e15            repr=1000000000000000.0 {:g}=1e+15
//	5e-324          repr=5e-324             {:g}=4.94066e-324
//
// Go 的 `strconv.FormatFloat(v, 'g', 6, 64)` 与 `f"{v:g}"` 逐字节一致（'g' 档同一条阈值规则 +
// 同样去掉尾随零），所以它就是这一处判据的**唯一实现**（守卫：`formatg_test.go` 用真解释器
// 量出来的表钉住它）。原先的实现是 `'g'` + `-1`（= 最短往返）**再叠一个整数特例** ——
// 前者在 >6 位有效数字上给错位数、后者在 `1e15`/`1e16` 这类"整数值大浮点"上给错形状
// （Python `f"{1e16:g}"` 是 `1e+16`，不是 `10000000000000000`）。
// 当前目录里所有 `minimum`/`maximum` 都是 int 档（`catalog.json`）⇒ 分叉是**潜在**的；
// 修它 + 加守卫 = 把它从"不可达但会咬人"变成"有判据、有断言"。
func formatG(value float64) string {
	// 非有限值那一档：实测 `f"{float('nan'):g}"` == `str(float('nan'))` == `nan`
	// （`inf` / `-inf` 同理）—— `{:g}` 与 `repr` 在**这一档恰好同形**，所以复用共享原语，
	// 不再自己写第三遍小写分支（Go 的 `strconv.FormatFloat(NaN,'g',…)` 给的是 `NaN`/`+Inf`）。
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return pyjson.FormatRepr(value)
	}
	return strconv.FormatFloat(value, 'g', 6, 64)
}

// pyStr 复刻 Python 的 `str(value)`（报错文案里要原样出现用户给的值）。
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

// pyRepr 复刻 Python 的 `repr(value)`（列表里的元素按 repr 拼）。
func pyRepr(value any) string {
	if text, ok := value.(string); ok {
		return "'" + text + "'"
	}
	return pyStr(value)
}
