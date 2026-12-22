// Package capabilities 是「能力表」的第一块（`src/deployfix/capabilities.py`，1077 行）。
//
// **本包只做"纯派生"那一半**：从一张 `caps` 表算出
//   - `Missing`：§2.4 的 `capabilities_missing` —— **只放"可行动的缺口"**（`block` 做不下去 /
//     `warn` 能继续但会疼 / k8s 未安装这类可装可跳过的 `info`），按 **block → warn → info** 稳定排序；
//   - `Advisories`：**非阻断提示**（k8s 已就绪、提权被禁、只有本地 Ollama 兜底、工具链走容器…）。
//
// 为什么先做这两个：它们是**纯函数**（只读 caps、不做任何探测），也正是用户看得见的部分 ——
// `deployfix setup` 的"缺项（N）"、`/api/v1/capabilities` 的 `capabilities_missing`、
// `summarize()` 的"提示"段都出自这里。探侧面（`build_capabilities`：容器后端 / 工具链 / LLM /
// KB / 平台）是下一批，注入点最多，按"每张探测面一张注入表"分小批做。
//
// **入参为什么是 `any` 而不是 `map[string]any`**：参考实现按**字典插入序**遍历 `toolchains`
// （顺序是用户可见的：缺项与提示的排列），而 Go 的 map 无序 —— 所以这里接受 `*pyjson.Object`
// （保序）并按字段序遍历，普通 map 则退化成按键排序（记录在案的有意差异，§10.4 第 49 条的同一件事）。
package capabilities

import (
	"encoding/json"
	"sort"

	"deployfix/src/internal/pyjson"
)

// 严重度：block（做不下去）→ warn（能继续但会疼）→ info（可装可跳过）。
var severityRank = map[string]int{"block": 0, "warn": 1, "info": 2}

// SeverityRank 严重度排序表（金标 `constants` 比它）。
func SeverityRank() map[string]int { return severityRank }

// Missing 从能力表派生「缺什么 + 怎么办」。
func Missing(caps any) []any {
	root := asTable(caps)
	items := []any{}
	if item := containerMissing(asTable(root.get("container"))); item != nil {
		items = append(items, item)
	}
	if item := composeMissing(root); item != nil {
		items = append(items, item)
	}
	items = append(items, llmMissing(root)...)
	items = append(items, toolchainMissing(root)...)
	if item := k8sAbsent(root); item != nil {
		items = append(items, item)
	}
	items = append(items, platformMissing(root)...)
	if item := kbVectorMissing(root); item != nil {
		items = append(items, item)
	}
	sort.SliceStable(items, func(left, right int) bool {
		return rankOf(items[left]) < rankOf(items[right])
	})
	return items
}

// Advisories 非阻断提示（info）：此刻**没有缺口**，但 UI 值得提前告知的事实。
func Advisories(caps any) []any {
	root := asTable(caps)
	notes := []any{}
	forms := asTable(root.get("forms"))
	ready := []string{}
	for _, pair := range [][2]string{{"kubectl", "k8s"}, {"helm", "helm"}} {
		if truthy(forms.get(pair[1])) {
			ready = append(ready, pair[0])
		}
	}
	if len(ready) > 0 {
		notes = append(notes, map[string]any{
			"key": "k8s", "severity": "info",
			"message": joinWith(ready, "、") + " 已就绪：k8s / helm 形态可用；集群连通性属运行时问题，" +
				"连不上时部署会失败（可用 kind 起本地集群）",
			"actions": []any{"verify:cluster"},
		})
	}
	if strOf(asTable(root.get("host")).get("elevation")) == "denied" {
		notes = append(notes, map[string]any{
			"key": "elevation", "severity": "info",
			"message": "提权被策略禁止（sudo/su 一律拒绝）：系统包安装、系统服务/单元安装等步骤" +
				"需要你手动执行，DeployFix 只给命令",
			"actions": []any{"manual:system-steps"},
		})
	}
	kb := asTable(root.get("kb"))
	if !truthy(kb.get("vector_requested")) {
		// 两种情况给不同的话：老用户已有向量索引（说"怎么恢复"），新装则是"怎么开启"。
		message := ""
		actions := []any{}
		if truthy(kb.get("vector_index_present")) && truthy(kb.get("vector_deps")) {
			message = "检测到已有向量索引但未启用：设 [kb].vector = true 即可恢复语义召回" +
				"（当前纯 BM25 关键词检索，仍可正常工作）"
			actions = []any{"config:kb.vector"}
		} else {
			message = "知识库使用纯 BM25 关键词检索（默认，无需额外依赖）：" +
				"需要语义召回时安装 `pip install 'deployfix[vector]'` 并设 [kb].vector = true"
			actions = []any{"install:vector-extras"}
		}
		notes = append(notes, map[string]any{"key": "kb_vector", "severity": "info",
			"message": message, "actions": actions})
	}
	llm := asTable(root.get("llm"))
	providers := tableList(llm.get("providers"))
	if len(providers) > 0 && !truthy(llm.get("key_env")) && !anyConfiguredNonOllama(providers) {
		notes = append(notes, map[string]any{
			"key": "llm_key", "severity": "info",
			"message": "未配置 API key：当前依赖本地 Ollama 兜底（效果弱于在线 API）；" +
				"可填 config.toml 的 api_key 或环境变量 DEPLOYFIX_API_KEY",
			"actions": []any{"config:llm.api_key"},
		})
	}
	toolchains := asTable(root.get("toolchains"))
	for _, key := range toolchains.keys() {
		row := asTable(toolchains.get(key))
		if row.empty() {
			continue
		}
		if strOf(row.get("kind")) == "container" {
			notes = append(notes, map[string]any{
				"key": "toolchain:" + key, "severity": "info",
				"message": "工具链 " + key + " 走容器兜底：" + strOf(row.get("detail")),
				"actions": []any{"continue:container-build:" + key},
			})
		}
	}
	return notes
}

// ── 各条缺项（都是纯函数） ───────────────────────────────────────────────────

func containerMissing(container table) any {
	if truthy(container.get("daemon")) {
		return nil
	}
	candidates := tableList(container.get("candidates"))
	installed := []string{}
	for _, candidate := range candidates {
		if truthy(candidate.get("present")) {
			installed = append(installed, strOf(candidate.get("backend")))
		}
	}
	if len(installed) > 0 {
		return map[string]any{
			"key": "container", "severity": "warn",
			"message": "容器化形态不可用：" + joinWith(installed, "、") + " 已安装但守护进程不可达" +
				"（容器化形态要求守护进程在跑）",
			"actions": []any{"start:" + installed[0], "use:remote-docker", "continue:local-only"},
		}
	}
	return map[string]any{
		"key": "container", "severity": "warn",
		"message": "容器化形态不可用：未检测到容器后端（compose / dockerfile 形态为 false）",
		"actions": []any{"install:" + installPick(candidates), "use:remote-docker",
			"continue:local-only"},
	}
}

func composeMissing(root table) any {
	container := asTable(root.get("container"))
	if !truthy(container.get("daemon")) || truthy(container.get("compose")) {
		return nil
	}
	backend := strOf(container.get("backend"))
	if backend == "" {
		backend = "docker"
	}
	return map[string]any{
		"key": "compose", "severity": "warn",
		"message": "容器后端 " + backend + " 可用，但 compose 兼容层不可用：compose 形态为 false" +
			"（仍可用 dockerfile 形态）",
		"actions": []any{"install:" + backend + "-compose", "use:dockerfile", "continue:local-only"},
	}
}

// llmMissing LLM 缺口：没有可用 provider = **block**（Agent 循环起不来）。
func llmMissing(root table) []any {
	llm := asTable(root.get("llm"))
	providers := tableList(llm.get("providers"))
	for _, provider := range providers {
		if truthy(provider.get("configured")) {
			return []any{}
		}
	}
	hint := "（部署托底的 Agent 循环无法启动）"
	if truthy(llm.get("local_ollama")) {
		hint = "（检测到本地 Ollama 在跑：加一个 name = \"ollama\" 的 provider 即可兜底）"
	}
	return []any{map[string]any{
		"key": "llm", "severity": "block",
		"message": "LLM 未配置：providers 里既没有可用 api_key，也没有本地兜底" + hint,
		"actions": []any{"config:llm.api_key", "use:local-ollama",
			"help:https://platform.deepseek.com/api_keys"},
	}}
}

// toolchainMissing 只报"待安装"（可行动）与"不可用"（要决策）；走容器兜底属提示。
func toolchainMissing(root table) []any {
	items := []any{}
	toolchains := asTable(root.get("toolchains"))
	for _, key := range toolchains.keys() {
		row := asTable(toolchains.get(key))
		if row.empty() {
			continue
		}
		kind := strOf(row.get("kind"))
		if kind == "" {
			kind = "none"
		}
		detail := strOf(row.get("detail"))
		switch kind {
		case "install":
			items = append(items, map[string]any{
				"key": "toolchain:" + key, "severity": "warn",
				"message": "工具链 " + key + " 待安装：" + detail +
					"（部署前自检会自动装到 ~/.deployfix/tools，免 root）",
				"actions": []any{"install:" + key, "continue:container-build"},
			})
		case "none":
			items = append(items, map[string]any{
				"key": "toolchain:" + key, "severity": "warn",
				"message": "工具链 " + key + " 不可用：" + detail,
				"actions": []any{"manual-install:" + key, "enable:toolchain.auto_install",
					"continue:local-only"},
			})
		}
	}
	return items
}

// platformMissing 容器环境缺口（v0.45.0 起只报"真的缺什么"：能不能跑 Linux 容器）。
func platformMissing(root table) []any {
	env := asTable(root.get("container_env"))
	if truthy(env.get("ready")) {
		return []any{}
	}
	if strOf(env.get("state")) == "" {
		return []any{}
	}
	headline := strOf(env.get("headline"))
	if headline == "" {
		headline = "容器环境未就绪"
	}
	return []any{map[string]any{
		"key": "container_env", "severity": "warn",
		"message": headline + "：容器/模板形态（compose、dockerfile）现在跑不了；" +
			"本地形态（local/script）不受影响",
		"actions": anyList(env.get("actions")),
		"steps":   anyList(env.get("steps")),
	}}
}

// k8sAbsent kubectl/helm 都没有 → info（可行动：可装；k8s 对多数用户只是可选形态）。
func k8sAbsent(root table) any {
	forms := asTable(root.get("forms"))
	if truthy(forms.get("k8s")) || truthy(forms.get("helm")) {
		return nil
	}
	return map[string]any{
		"key": "k8s", "severity": "info",
		"message": "未检测到 kubectl / helm：k8s 与 helm 形态为 false（容器 / 本地形态不受影响）",
		"actions": []any{"install:kubectl", "install:helm", "continue:without-k8s"},
	}
}

// kbVectorMissing 用户开了 `[kb].vector` 但向量检索没生效（缺可选依赖 / 没建索引）。
func kbVectorMissing(root table) any {
	kb := asTable(root.get("kb"))
	if !truthy(kb.get("vector_requested")) || truthy(kb.get("vector")) {
		return nil
	}
	message := strOf(kb.get("vector_error"))
	if message == "" {
		message = "已开启 [kb].vector 但向量检索未生效"
	}
	return map[string]any{
		"key": "kb_vector", "severity": "warn", "message": message,
		"actions": []any{"install:vector-extras", "run:kb-reindex", "continue:bm25-only"},
	}
}

// installPick 无容器后端时"推荐装哪个"：优先 podman（许可干净），否则第一个没装的本地后端。
func installPick(candidates []table) string {
	absent := []string{}
	for _, candidate := range candidates {
		if !truthy(candidate.get("present")) && strOf(candidate.get("backend")) != "remote" {
			absent = append(absent, strOf(candidate.get("backend")))
		}
	}
	for _, name := range absent {
		if name == "podman" {
			return "podman"
		}
	}
	if len(absent) > 0 {
		return absent[0]
	}
	return "podman"
}

// ── 保序小表（`*pyjson.Object` 走字段序；普通 map 退化成按键排序） ─────────────

type table struct {
	fields []pyjson.Field
	lookup map[string]any
}

func asTable(value any) table {
	switch item := value.(type) {
	case *pyjson.Object:
		if item == nil {
			return table{}
		}
		out := table{fields: item.Fields(), lookup: map[string]any{}}
		for _, field := range item.Fields() {
			out.lookup[field.Key] = field.Value
		}
		return out
	case map[string]any:
		keys := make([]string, 0, len(item))
		for key := range item {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out := table{lookup: item}
		for _, key := range keys {
			out.fields = append(out.fields, pyjson.Field{Key: key, Value: item[key]})
		}
		return out
	}
	return table{}
}

func (t table) empty() bool { return len(t.lookup) == 0 }

func (t table) get(key string) any { return t.lookup[key] }

func (t table) keys() []string {
	out := make([]string, 0, len(t.fields))
	for _, field := range t.fields {
		out = append(out, field.Key)
	}
	return out
}

// tableList 复刻 Python 的 `for item in (x or []) if isinstance(item, dict)`。
//
// ⚠ **必须认 TOML 的数组表形状**（`[]map[string]any`）：真 `config.toml` 的
// `[[llm.providers]]` 解出来就是它（金标喂的是手写 `[]any`）。只认后者的话，
// 能力表里的 `llm.providers` 与"LLM 缺口"在**真机上**看到的都是空表 ——
// 用户存了 api_key，界面照样报「LLM 未配置」（第十九条轨道，教训第 169 条）。
func tableList(value any) []table {
	list := pyjson.AsList(value)
	if list == nil {
		return nil
	}
	out := []table{}
	for _, entry := range list {
		if mapped, ok := entry.(map[string]any); ok {
			out = append(out, asTable(mapped))
			continue
		}
		if obj, ok := entry.(*pyjson.Object); ok {
			out = append(out, asTable(obj))
		}
	}
	return out
}

// ── 小工具（Python 假值语义） ────────────────────────────────────────────────

func rankOf(item any) int {
	table, ok := item.(map[string]any)
	if !ok {
		return 9
	}
	if rank, found := severityRank[strOf(table["severity"])]; found {
		return rank
	}
	return 9
}

func anyConfiguredNonOllama(providers []table) bool {
	for _, provider := range providers {
		if strOf(provider.get("name")) != "ollama" && truthy(provider.get("configured")) {
			return true
		}
	}
	return false
}

func anyList(value any) []any {
	if list, ok := value.([]any); ok {
		return list
	}
	return []any{}
}

func strOf(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// truthy 等价 Python 的 `bool(x)`（空串 / 0 / 空容器 / None 都是假值）。
//
// `json.Number` 必须**按数值**判（金标里的数字一律走 json.Number）：`bool(json.loads("0"))`
// 是 False —— 少了这一支，`0` 会被当成本批的 "有个值"（金标 `row_dict_kind_zero_is_none`
// 就是这么抓到第一版的）。
func truthy(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != ""
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return number != 0
		}
		if number, err := item.Float64(); err == nil {
			return number != 0
		}
		return item.String() != ""
	case float64:
		return item != 0
	case int:
		return item != 0
	case int64:
		return item != 0
	case []any:
		return len(item) > 0
	case map[string]any:
		return len(item) > 0
	case *pyjson.Object:
		return item != nil && item.Len() > 0
	}
	return true
}

func joinWith(items []string, sep string) string {
	out := ""
	for index, item := range items {
		if index > 0 {
			out += sep
		}
		out += item
	}
	return out
}
