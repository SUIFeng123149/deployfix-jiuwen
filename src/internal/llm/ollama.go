package llm

import (
	"strconv"
	"strings"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/pytext"
)

// OllamaModelStatus 复刻 `ollama_model_status`：Ollama 就绪度探测（`GET /api/tags`，
// 秒级、纯本地、**不走代理**）。
//
// 返回 `""` = 就绪（服务可达且模型已拉取）；否则给出精确提示：
// 服务未运行 / 模型未拉取（含 `ollama pull` 命令）/ HTTP 异常。
//
// # 这也是"出网"：闸门关着时进门第一步就回点名闸门的 error
//
// 参考实现的第一句是 `if not is_ollama_provider(provider): return ""` —— 非 Ollama provider
// **一次连接都不发**（金标 `remote_provider_returns_empty_without_http` 钉住 `calls` 为空）。
// 那一半不挂闸门（它本来就不出网）；真要去探本地端口时先查 `DEPLOYFIX_LLM_ALLOW_NETWORK`。
// 探测**失败**不返回 error（参考实现把任何异常都折成"未运行/不可达"那句文案）——
// 只有**闸门关着**才回 error，因为那时我们压根没探过。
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

// baseName 复刻 `name.split(":")[0]`。
func baseName(name string) string {
	if index := strings.Index(name, ":"); index >= 0 {
		return name[:index]
	}
	return name
}

// ollamaUnreachable 复刻 `f"Ollama 未运行/不可达（{type(exc).__name__}: {str(exc)[:80]}）"`
// —— 异常类名走 `<EXC>`（docs §10.2），消息正文按**字符**截到 80。
func ollamaUnreachable(err error) string {
	return "Ollama 未运行/不可达（" + ExcMask + ": " +
		pytext.TruncateRunes(err.Error(), 80) + "）"
}
