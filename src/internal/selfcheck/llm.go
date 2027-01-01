package selfcheck

import (
	"strings"
	"unicode/utf8"

	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
)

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
