package llm

import (
	"strconv"
	"strings"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/pytext"
)

func (g *Gateway) OllamaModelStatus(provider ProviderConfig) (string, error) {
	if !IsOllamaProvider(provider) {
		return "", nil
	}
	if !gateenv.On(g.Deps.GateEnv, EnvAllowNetwork) {
		return "", ErrNetworkGateClosed
	}
	url := strings.TrimRight(provider.BaseURL, "/") + "/api/tags"
	response, err := g.exchange(Exchange{Method: "GET", URL: url,
		Timeout: OllamaStatusTimeout, ConnectTimeout: OllamaStatusConnectTimeout,
		TrustEnv: false})
	if err != nil {
		return ollamaUnreachable(err), nil
	}
	if response.StatusCode != 200 {
		return "Ollama 响应 HTTP " + strconv.Itoa(response.StatusCode) + "（服务异常？）", nil
	}
	root, _ := mapOf(response.JSON)
	names := []string{}
	for _, raw := range listOrEmpty(root["models"]) {
		model, _ := mapOf(raw)
		name, _ := model["name"].(string)
		names = append(names, name)
	}
	if len(names) == 0 {
		return "无任何本地模型（请运行 ollama pull " + provider.Model + "）", nil
	}
	for _, name := range names {
		if strings.Contains(name, provider.Model) ||
			baseName(provider.Model) == baseName(name) {
			return "", nil
		}
	}
	return "模型未拉取（请运行 ollama pull " + provider.Model + "）", nil
}

func baseName(name string) string {
	if index := strings.Index(name, ":"); index >= 0 {
		return name[:index]
	}
	return name
}

func ollamaUnreachable(err error) string {
	return "Ollama 未运行/不可达（" + ExcMask + ": " +
		pytext.TruncateRunes(err.Error(), 80) + "）"
}
