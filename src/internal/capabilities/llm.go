package capabilities

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

// OllamaDefaultURL 本地 Ollama 的默认地址（`OLLAMA_DEFAULT_URL`，逐字）。
const OllamaDefaultURL = "http://localhost:11434/v1"

const OllamaTimeoutS = 1.0

// placeholderKeys 与 `llm/gateway.py` 同一占位符集合（`_PLACEHOLDER_KEYS`）：
// 占位符时回退环境变量 `DEPLOYFIX_API_KEY`。
var placeholderKeys = map[string]bool{"": true, "sk-...": true}

type ProbeOllama func(baseURL string, timeoutSeconds float64) bool

type LLMDeps struct {
	ProbeOllama ProbeOllama
}

func (d LLMDeps) require() LLMDeps {
	if d.ProbeOllama == nil {
		panic("capabilities: LLMDeps 缺 ProbeOllama（LLM 探测面必须注入，不许回落到真网络）")
	}
	return d
}

func ProviderConfigured(provider any, environ map[string]string, name string) bool {
	table, _ := dictTable(provider)
	key := strOrEmpty(table.get("api_key"))
	if key != "" && !placeholderKeys[key] {
		return true
	}
	if placeholderKeys[key] && environ["DEPLOYFIX_API_KEY"] != "" {
		return true
	}
	return name == "ollama"
}

func OllamaURL(rawProviders []any) string {
	for _, raw := range rawProviders {
		table, ok := dictTable(raw)
		if !ok {
			continue
		}
		base := strOrEmpty(table.get("base_url"))
		name := strings.ToLower(strOrEmpty(table.get("name")))
		if strings.Contains(base, "11434") || name == "ollama" ||
			strings.Contains(base, "localhost") || strings.Contains(base, "127.0.0.1") {
			if trimmed := strings.TrimRight(base, "/"); trimmed != "" {
				return trimmed
			}
			return OllamaDefaultURL
		}
	}
	return OllamaDefaultURL
}

func LLM(deps LLMDeps, config any, environ map[string]string) *pyjson.Object {
	deps = deps.require()
	root := asTable(config)
	rawProviders := listOf(asTable(root.get("llm")).get("providers"))

	providers := []any{}
	for _, raw := range rawProviders {
		table, ok := dictTable(raw)
		if !ok {
			continue // `isinstance(raw, dict)` 过滤掉非表项
		}
		name := strOrEmpty(table.get("name"))
		providers = append(providers, pyjson.NewObjectFrom(
			pyjson.F("name", name),
			pyjson.F("model", strOrEmpty(table.get("model"))),
			pyjson.F("configured", ProviderConfigured(raw, environ, name)),
		))
	}
	return pyjson.NewObjectFrom(
		pyjson.F("providers", providers),
		pyjson.F("local_ollama", deps.ProbeOllama(OllamaURL(rawProviders), OllamaTimeoutS)),
		pyjson.F("key_env", environ["DEPLOYFIX_API_KEY"] != ""),
	)
}

func strOrEmpty(value any) string {
	if !truthy(value) {
		value = ""
	}
	return pyStr(value)
}

func listOf(value any) []any {
	if items := pyjson.AsList(value); items != nil {
		return items
	}
	return []any{}
}
