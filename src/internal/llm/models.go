package llm

import (
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

type ModelsResult struct {
	Models []string
	// Shape 认出来的响应形状（`openai` / `ollama`；只用于界面上一句话说明）。
	Shape string
}

// ListModelsTimeout 取模型清单的超时（它是"顺手看一眼"，不该等满 `[llm].timeout_s` 那 240s）。
const ListModelsTimeout = 30.0

func OllamaTagsURL(baseURL string) string {
	root := trimSlash(strings.TrimSpace(baseURL))
	if strings.HasSuffix(root, "/v1") {
		root = trimSlash(strings.TrimSuffix(root, "/v1"))
	}
	return root + "/api/tags"
}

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
