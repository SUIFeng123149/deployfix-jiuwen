package llm

// 用户第 3 条后半句："能动态联网获取该供应商当前提供的模型"。
//
// 三条判据各自挡一类假结论：
//  ① **闸门关着时一个包都不发**（`ExternalCalls()` 与假件计数都为 0）+ 回点名闸门的 error
//     —— 绝不回空列表装作"这家没有模型"；
//  ② 两种真实形状（OpenAI 的 `data[].id` / Ollama 的 `models[].name`）都认得；
//  ③ 认不出的响应 / 错误正文**要脱敏**（密钥不许出现在给用户看的文案里）。

import (
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

// modelsFakeHTTP 记下每一次出网（并被 `Gateway.exchange` 计入落痕哨兵）。
type modelsFakeHTTP struct {
	response Response
	err      error
	calls    []Exchange
}

func (f *modelsFakeHTTP) Do(request Exchange) (Response, error) {
	f.calls = append(f.calls, request)
	if f.err != nil {
		return Response{}, f.err
	}
	return f.response, nil
}

func modelsTestGateway(t *testing.T, gate string, fake *modelsFakeHTTP) *Gateway {
	t.Helper()
	deps := Deps{
		LoadConfig: func() (map[string]any, error) { return map[string]any{}, nil },
		ConfigPath: func() string { return "/tmp/config.toml" },
		SetAPIKey:  func(string, string, string) (string, error) { return "", nil },
		Environ:    func(string) string { return "" },
		HTTP:       fake,
		Sleep:      func(float64) {},
		GateEnv:    func(name string) string { return gate },
	}
	return NewGateway(deps.Require(), nil, ListModelsTimeout, GatewayForConfigRetries)
}

func jsonResponse(status int, text string) Response {
	value, err := pyjson.Decode([]byte(text))
	if err != nil {
		panic("测试用的 JSON 写错了：" + err.Error())
	}
	return Response{StatusCode: status, Text: text, JSON: value}
}

func TestListModelsRefusesToTouchTheNetworkWhenTheGateIsClosed(t *testing.T) {
	ResetExternalCalls()
	fake := &modelsFakeHTTP{response: jsonResponse(200, `{"data":[]}`)}
	gateway := modelsTestGateway(t, "", fake)
	_, err := gateway.ListModels(ProviderConfig{Name: "api",
		BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat", APIKey: "sk-secret-1234567890"})
	if !errors.Is(err, ErrNetworkGateClosed) {
		t.Fatalf("闸门关着时应当回 ErrNetworkGateClosed，实际 %v", err)
	}
	if len(fake.calls) != 0 {
		t.Errorf("闸门关着时**一个请求都不该发**，实际发了 %d 个", len(fake.calls))
	}
	if got := ExternalCalls(); got != 0 {
		t.Errorf("落痕哨兵该是 0（闸门被绕开了？），实际 %d", got)
	}
	if !strings.Contains(err.Error(), EnvAllowNetwork) {
		t.Errorf("报错要点名闸门：%v", err)
	}
}

func TestListModelsParsesTheOpenAIShape(t *testing.T) {
	ResetExternalCalls()
	fake := &modelsFakeHTTP{response: jsonResponse(200,
		`{"object":"list","data":[{"id":"deepseek-reasoner"},{"id":"deepseek-chat"},`+
			`{"id":"deepseek-chat"},{"id":""},{"id":123}]}`)}
	gateway := modelsTestGateway(t, "1", fake)
	result, err := gateway.ListModels(ProviderConfig{Name: "api",
		BaseURL: "https://api.deepseek.com/v1/", Model: "deepseek-chat",
		APIKey: "sk-secret-1234567890"})
	if err != nil {
		t.Fatalf("取模型失败：%v", err)
	}
	if strings.Join(result.Models, ",") != "deepseek-chat,deepseek-reasoner" {
		t.Errorf("模型清单不对（应当排序 + 去重 + 丢掉空/非字符串）：%v", result.Models)
	}
	if result.Shape != "openai" {
		t.Errorf("形状应当是 openai，实际 %q", result.Shape)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("应当正好发一次请求，实际 %d 次", len(fake.calls))
	}
	call := fake.calls[0]
	if call.Method != "GET" {
		t.Errorf("方法应当是 GET，实际 %q", call.Method)
	}
	if call.URL != "https://api.deepseek.com/v1/models" {
		t.Errorf("地址应当是 `…/v1/models`（末尾斜杠只留一个），实际 %q", call.URL)
	}
	if got := headerOf(call, "Authorization"); got != "Bearer sk-secret-1234567890" {
		t.Errorf("Authorization 头不对：%q", got)
	}
	if got := ExternalCalls(); got != 1 {
		t.Errorf("落痕哨兵应当是 1，实际 %d", got)
	}
}

func TestListModelsParsesTheOllamaShape(t *testing.T) {
	fake := &modelsFakeHTTP{response: jsonResponse(200,
		`{"models":[{"name":"qwen2.5:7b","size":1},{"name":"llama3:8b"},{"name":"qwen2.5:7b"}]}`)}
	gateway := modelsTestGateway(t, "1", fake)
	result, err := gateway.ListModels(ProviderConfig{Name: "ollama",
		BaseURL: "http://localhost:11434/v1", Model: "qwen2.5:7b"})
	if err != nil {
		t.Fatalf("取 Ollama 模型失败：%v", err)
	}
	if strings.Join(result.Models, ",") != "llama3:8b,qwen2.5:7b" {
		t.Errorf("Ollama 模型清单不对：%v", result.Models)
	}
	if result.Shape != "ollama" {
		t.Errorf("形状应当是 ollama，实际 %q", result.Shape)
	}
	if len(fake.calls) != 1 || fake.calls[0].URL != "http://localhost:11434/api/tags" {
		t.Errorf("Ollama 该走根上的 `/api/tags`：%+v", fake.calls)
	}
	if got := headerOf(fake.calls[0], "Authorization"); got != "" {
		t.Errorf("本地 Ollama 不该带 Authorization（没有密钥）：%q", got)
	}
}

func TestListModelsReportsUnrecognizedShapesInsteadOfAnEmptyList(t *testing.T) {
	fake := &modelsFakeHTTP{response: jsonResponse(200, `{"error":"sk-secret-1234567890 无效"}`)}
	gateway := modelsTestGateway(t, "1", fake)
	_, err := gateway.ListModels(ProviderConfig{Name: "api",
		BaseURL: "https://api.example.com/v1", Model: "m", APIKey: "sk-secret-1234567890"})
	if err == nil {
		t.Fatal("认不出的响应必须报错（回空列表 = 假结论：用户会以为这家没有模型）")
	}
	if !strings.Contains(err.Error(), "没有模型清单") {
		t.Errorf("报错要说清「响应里没有模型清单」：%v", err)
	}
	if !strings.Contains(err.Error(), "顶层键") {
		t.Errorf("报错要带一点定位线索（顶层键）：%v", err)
	}
	if strings.Contains(err.Error(), "sk-secret-1234567890") {
		t.Errorf("报错里**不许**出现密钥：%v", err)
	}
}

func TestListModelsMasksTheKeyInHTTPErrors(t *testing.T) {
	fake := &modelsFakeHTTP{response: jsonResponse(401,
		`{"error":{"message":"Invalid key sk-secret-1234567890"}}`)}
	gateway := modelsTestGateway(t, "1", fake)
	_, err := gateway.ListModels(ProviderConfig{Name: "api",
		BaseURL: "https://api.example.com/v1", Model: "m", APIKey: "sk-secret-1234567890"})
	if err == nil {
		t.Fatal("401 应当报错")
	}
	if !strings.Contains(err.Error(), "HTTP 401") {
		t.Errorf("报错要带状态码：%v", err)
	}
	if strings.Contains(err.Error(), "sk-secret-1234567890") {
		t.Errorf("报错里**不许**出现密钥：%v", err)
	}
	if !strings.Contains(err.Error(), "sk-***") {
		t.Errorf("该把密钥换成掩码记号：%v", err)
	}
}

func TestListModelsFallsBackToTheEnvironmentKey(t *testing.T) {
	fake := &modelsFakeHTTP{response: jsonResponse(200, `{"data":[{"id":"m"}]}`)}
	gateway := modelsTestGateway(t, "1", fake)
	// 占位 key（模板里的 `sk-...`）要走环境变量兜底。
	gateway.Deps.Environ = func(name string) string {
		if name == APIKeyEnv {
			return "sk-from-env-1234567890"
		}
		return ""
	}
	if _, err := gateway.ListModels(ProviderConfig{Name: "api",
		BaseURL: "https://api.example.com/v1", Model: "m", APIKey: "sk-..."}); err != nil {
		t.Fatalf("取模型失败：%v", err)
	}
	if got := headerOf(fake.calls[0], "Authorization"); got != "Bearer sk-from-env-1234567890" {
		t.Errorf("占位 key 应当回落到环境变量：%q", got)
	}
}

func headerOf(call Exchange, key string) string {
	if call.Headers == nil {
		return ""
	}
	value, _ := call.Headers.Get(key)
	text, _ := value.(string)
	return text
}
