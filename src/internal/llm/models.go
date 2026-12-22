package llm

import (
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 「动态联网取该供应商当前提供的模型」（用户第 3 条的后半句）。
//
// # 三条纪律
//
//  1. **复用同一道闸门与同一个落痕哨兵**：走 `Gateway.exchange` ⇒ 真出网要
//     `DEPLOYFIX_LLM_ALLOW_NETWORK=1`，且 `ExternalCalls()` 照样记账 —— **零新闸门**
//     （于是 `cmd/deployfix-client` 那 30 道闸门名单与守卫一个字都不用改）。
//  2. **绝不落盘**：模型清单是一次性的展示数据，缓存/落盘只会多一道写闸门、多一处过期数据。
//  3. **错误要能直接给用户看**：正文按 `ErrorTextLimit` 截断 + `MaskKey` 脱敏
//     （网关回的错误里可能带着我们发出去的 key 片段）。
type ModelsResult struct {
	// Models 模型 id 列表（**按名字排序、去重**：OpenRouter 这类会回几百条，排序后
	// 下拉框/datalist 里好找；排序也让判据可复现）。
	Models []string
	// Shape 认出来的响应形状（`openai` / `ollama`；只用于界面上一句话说明）。
	Shape string
}

// ListModelsTimeout 取模型清单的超时（它是"顺手看一眼"，不该等满 `[llm].timeout_s` 那 240s）。
const ListModelsTimeout = 30.0

// OllamaTagsURL 算 Ollama 的就绪度/模型清单地址（`GET <根>/api/tags`）。
//
// ⚠ 与 `OllamaModelStatus` 里那句 `base + "/api/tags"` **故意不同**：Ollama 的
// OpenAI 兼容前缀是 `/v1`（chat 走 `<base>/chat/completions`），而 `/api/tags` 挂在**根**上
// —— `http://localhost:11434/v1/api/tags` 是 404。所以这里先把末尾的 `/v1` 去掉再拼。
// （`OllamaModelStatus` 那一条是参考实现的逐字口径，被金标冻着，**不动**。）
func OllamaTagsURL(baseURL string) string {
	root := trimSlash(strings.TrimSpace(baseURL))
	if strings.HasSuffix(root, "/v1") {
		root = trimSlash(strings.TrimSuffix(root, "/v1"))
	}
	return root + "/api/tags"
}

// ListModels 取这家供应商当前提供的模型。
//
// 形状：OpenAI 兼容 → `GET <base>/models`（`{"data":[{"id":…}]}`）；
// Ollama → `GET <根>/api/tags`（`{"models":[{"name":…}]}`）。
func (g *Gateway) ListModels(provider ProviderConfig) (ModelsResult, error) {
	if !gateenv.On(g.Deps.GateEnv, EnvAllowNetwork) {
		return ModelsResult{}, ErrNetworkGateClosed
	}
	key := provider.APIKey
	if IsPlaceholderKey(key) {
		key = g.Deps.Environ(APIKeyEnv)
	}
	ollama := IsOllamaProvider(provider)
	url := trimSlash(strings.TrimSpace(provider.BaseURL)) + "/models"
	if ollama {
		url = OllamaTagsURL(provider.BaseURL)
	}
	headers := pyjson.NewObject()
	if key != "" && !ollama {
		headers.Set("Authorization", "Bearer "+key)
	}
	response, err := g.exchange(Exchange{
		Method: "GET", URL: url, Headers: headers,
		Timeout: g.Timeout, ConnectTimeout: DefaultConnectTimeout, TrustEnv: true,
	})
	if err != nil {
		return ModelsResult{}, &Error{Message: maskSecret(err.Error(), key)}
	}
	if response.StatusCode != 200 {
		return ModelsResult{}, &Error{Message: "HTTP " + strconv.Itoa(response.StatusCode) +
			": " + maskSecret(pytext.TruncateRunes(response.Text, ErrorTextLimit), key)}
	}
	return parseModels(response.JSON, ollama, key)
}

// parseModels 认两种形状（OpenAI 的 `data[].id` / Ollama 的 `models[].name`）。
//
// **认不出就响亮报错**（绝不回一个空列表装作"这家没有模型" —— 那是假结论）。
func parseModels(value any, ollama bool, key string) (ModelsResult, error) {
	root, ok := mapOf(value)
	if !ok {
		return ModelsResult{}, &Error{Message: "模型清单不是 JSON 对象（是不是被网关/代理拦了？）"}
	}
	pick := func(field string, listKey string) []string {
		out := []string{}
		seen := map[string]bool{}
		for _, raw := range listOrEmpty(root[listKey]) {
			item, ok := mapOf(raw)
			if !ok {
				continue
			}
			name, _ := item[field].(string)
			name = strings.TrimSpace(name)
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, name)
		}
		return out
	}
	if ollama {
		if names := pick("name", "models"); len(names) > 0 {
			sort.Strings(names)
			return ModelsResult{Models: names, Shape: "ollama"}, nil
		}
	} else {
		if names := pick("id", "data"); len(names) > 0 {
			sort.Strings(names)
			return ModelsResult{Models: names, Shape: "openai"}, nil
		}
	}
	// 兜底：拿另一边的形状再试一次（有的兼容服务两边都给；顺序仍是"先认自己那一半"）。
	if names := pick("id", "data"); len(names) > 0 {
		sort.Strings(names)
		return ModelsResult{Models: names, Shape: "openai"}, nil
	}
	if names := pick("name", "models"); len(names) > 0 {
		sort.Strings(names)
		return ModelsResult{Models: names, Shape: "ollama"}, nil
	}
	return ModelsResult{}, &Error{Message: "响应里没有模型清单（既不是 OpenAI 的 data[].id、" +
		"也不是 Ollama 的 models[].name）：" +
		maskSecret(pytext.TruncateRunes(truncateForHint(root), ErrorTextLimit), key)}
}

// truncateForHint 把认不出的响应体折成一句能看的提示（键名列表足够定位问题）。
func truncateForHint(root map[string]any) string {
	keys := make([]string, 0, len(root))
	for key := range root {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return "（空对象）"
	}
	return "顶层键：" + strings.Join(keys, "、")
}

// maskSecret 把消息里可能出现的密钥换成掩码（**兜底**：宁可多换，不可漏）。
func maskSecret(message string, secret string) string {
	if secret == "" {
		return message
	}
	out := message
	for _, candidate := range []string{secret, strings.TrimPrefix(secret, "Bearer ")} {
		if candidate == "" {
			continue
		}
		out = strings.ReplaceAll(out, candidate, "sk-***")
	}
	return out
}
