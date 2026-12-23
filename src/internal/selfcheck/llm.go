package selfcheck

import (
	"strings"
	"unicode/utf8"

	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
)

// 本文件是 LLM 就绪那一段（参考实现的 `_model_available` / `_effective_api_key` / `_check_llm`）。
//
// 判据逐条照抄：**有效密钥（配置或环境变量，长度 >= 20）→ OK**；
// 否则**自动探测本地 Ollama**（`/v1/models`）——探不通、没有模型、模型对不上都是 BLOCK + 手动步骤
// （密钥无法代填）。

// ModelAvailable 复刻 `_model_available(wanted, ids)`：
// 配置的模型是否在本地可用（`"qwen2.5"` 可命中 `"qwen2.5:14b"`）。
//
// `wanted` 为空时：只要有模型就算可用，并回第一个（`(bool(ids), ids[0] if ids else "")`）。
func ModelAvailable(wanted string, ids []string) (bool, string) {
	if wanted == "" {
		if len(ids) > 0 {
			return true, ids[0]
		}
		return false, ""
	}
	for _, modelID := range ids {
		if modelID == wanted || strings.HasPrefix(modelID, wanted+":") {
			return true, modelID
		}
	}
	return false, ""
}

// EffectiveAPIKey 复刻 `_effective_api_key(provider, env_key)`：
// provider 的**实际**密钥 —— 占位符时回退 `DEPLOYFIX_API_KEY`（与网关同一规则）。
//
// 只看配置会误判：实测用户把 key 放在 shell 的环境变量里、配置里是 `"sk-..."`，
// 自检若只读配置就会把一次本来能成功的部署拦下来。
func EffectiveAPIKey(provider *pyjson.Object, envKey string) string {
	key := ""
	if provider != nil {
		if value, present := provider.Get("api_key"); present {
			key = pyStr(pyOr(value, ""))
		}
	}
	if llm.IsPlaceholderKey(key) {
		return envKey
	}
	return key
}

// CheckLLM 复刻 `_check_llm(config, prober, env_key="")`。
//
// **闸门**：闸门关着时**先一步**如实回"本地兜底未探测（闸门未开：…）"，
// 而不是把"没探"写成"未就绪"（后者是一个**没量过的结论**，见 docs §10.4 第 72/82 条）。
// 三态与手动修复建议照抄（阻断 + `manual`）。
func CheckLLM(d Deps, config map[string]any, envKey string) Check {
	providers := providerListOf(config)
	if envKey == "" {
		envKey = d.Environ()["DEPLOYFIX_API_KEY"]
	}
	for _, raw := range providers {
		provider := objectOf(raw)
		if utf8.RuneCountInString(EffectiveAPIKey(provider, envKey)) >= 20 {
			source := "环境变量 DEPLOYFIX_API_KEY"
			if utf8.RuneCountInString(objectStringOf(provider, "api_key")) >= 20 {
				source = "配置文件"
			}
			return Check{Key: "llm", Title: "LLM 就绪", Status: OK,
				Detail: "provider「" + objectStringOf(provider, "name") + "」密钥可用（来源：" + source + "）"}
		}
	}
	local := []*pyjson.Object{}
	for _, raw := range providers {
		provider := objectOf(raw)
		baseURL := objectStringOf(provider, "base_url")
		if strings.Contains(baseURL, "localhost") || strings.Contains(baseURL, "127.0.0.1") {
			local = append(local, provider)
		}
	}
	if len(local) == 0 {
		return Check{Key: "llm", Title: "LLM 就绪", Status: BLOCK,
			Detail: "没有可用的 LLM provider（api_key 是占位符且无本地兜底）",
			Fix: "在 ~/.deployfix/config.toml 填 api_key，或加一个本地 Ollama provider 后 " +
				"deployfix doctor（密钥无法代填，故需人工）",
			Manual: true}
	}
	provider := local[0]
	name := pyStr(pyOr(objectValueOf(provider, "name"), "local"))
	wanted := pyStr(pyOr(objectValueOf(provider, "model"), ""))
	if GateClosedNetwork(d.GateEnv) {
		return Check{Key: "llm", Title: "LLM 就绪", Status: BLOCK,
			Detail: "主 provider 的 api_key 是占位符，本地兜底**未探测**（闸门未开：" +
				EnvAllowNetwork + "=1）：无法确认「" + name + "」是否可用",
			Fix: "二选一：① 在 ~/.deployfix/config.toml 填 api_key（或 export DEPLOYFIX_API_KEY=…）；" +
				"② 启动 Ollama 并 ollama pull <模型>。然后 deployfix doctor 复验",
			Manual: true}
	}
	status, body := d.Prober(pyStr(pyOr(objectValueOf(provider, "base_url"), "")))
	if status != 200 || pyStrip(body) == "" {
		return Check{Key: "llm", Title: "LLM 就绪", Status: BLOCK,
			Detail: "主 provider 的 api_key 是占位符，本地兜底也未就绪",
			Fix: "二选一：① 在 ~/.deployfix/config.toml 填 api_key（或 export DEPLOYFIX_API_KEY=…）；" +
				"② 启动 Ollama 并 ollama pull <模型>。然后 deployfix doctor 复验",
			Manual: true}
	}
	ids := modelIDsOf(body)
	if len(ids) == 0 {
		fix := "ollama pull <模型>"
		if wanted != "" {
			fix = "ollama pull " + wanted
		}
		return Check{Key: "llm", Title: "LLM 就绪", Status: BLOCK,
			Detail: "本地兜底「" + name + "」在跑，但没有可用模型", Fix: fix, Manual: true}
	}
	matched, hit := ModelAvailable(wanted, ids)
	if !matched {
		shown := ids
		if len(shown) > 3 {
			shown = shown[:3]
		}
		return Check{Key: "llm", Title: "LLM 就绪", Status: BLOCK,
			Detail: "本地兜底「" + name + "」在跑，但没有配置的模型 " + wanted +
				"（现有：" + pyStr(pyjson.AsList(shown)) + "）",
			Fix:    "ollama pull " + wanted + "（或把 config 的 model 改成现有模型，如 " + ids[0] + "）",
			Manual: true}
	}
	return Check{Key: "llm", Title: "LLM 就绪", Status: OK,
		Detail: "本地兜底「" + name + "」可用（模型 " + pyStr(pyOr(hit, wanted)) + "）"}
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

// providerListOf 取 `((config or {}).get("llm") or {}).get("providers") or []`。
//
// ⚠ **必须认 TOML 的数组表形状**（`[]map[string]any`）：真 `config.toml` 里
// `[[llm.providers]]` 解出来就是它，而金标/单测喂的是手写 `[]any`。只认后者的话，
// **真机上 providers 恒空** ⇒ 用户存了 api_key 也永远看到「没有可用的 LLM provider」
// （第十九条轨道：`acceptance/68` ③.2 真机第一次跑就红了；`docs/dev/go-lessons.md` 第 169 条）。
func providerListOf(config map[string]any) []any {
	if config == nil {
		return nil
	}
	section := objectOf(config["llm"])
	value := objectValueOf(section, "providers")
	if isFalsy(value) {
		return nil
	}
	return pyjson.AsList(value)
}

// objectOf 复刻 `x or {}` 之后当映射用的那一半：不是映射就给个空对象。
func objectOf(value any) *pyjson.Object {
	if object, ok := value.(*pyjson.Object); ok && object != nil {
		return object
	}
	if table, ok := value.(map[string]any); ok {
		object := pyjson.NewObjectFrom()
		for key, item := range table {
			object.Set(key, item)
		}
		return object
	}
	return pyjson.NewObjectFrom()
}

// objectValueOf 是 `obj.get(key)`（缺键 → nil）。
func objectValueOf(object *pyjson.Object, key string) any {
	if object == nil {
		return nil
	}
	value, _ := object.Get(key)
	return value
}

// objectStringOf 是 `str(obj.get(key) or "")`。
func objectStringOf(object *pyjson.Object, key string) string {
	return pyStr(pyOr(objectValueOf(object, key), ""))
}

// modelIDsOf 复刻 `[str(item["id"]) for item in (json.loads(body) or {}).get("data") or []
// if isinstance(item, dict) and item.get("id")]`。
//
// **登记在案**：`json.loads(body)` 是列表时参考实现会 `AttributeError`（未捕获），
// Go 侧如实返回空表；`ValueError` 那一条（非法 JSON）两侧一致地给空表。
func modelIDsOf(body string) []string {
	decoded, err := pyjson.Decode([]byte(body))
	if err != nil {
		return nil
	}
	root, ok := decoded.(*pyjson.Object)
	if !ok {
		return nil
	}
	dataValue := objectValueOf(root, "data")
	if isFalsy(dataValue) {
		return nil
	}
	items, ok := dataValue.([]any)
	if !ok {
		return nil
	}
	ids := []string{}
	for _, item := range items {
		entry, ok := item.(*pyjson.Object)
		if !ok {
			continue
		}
		if id, present := entry.Get("id"); present && !isFalsy(id) {
			ids = append(ids, pyStr(id))
		}
	}
	return ids
}
