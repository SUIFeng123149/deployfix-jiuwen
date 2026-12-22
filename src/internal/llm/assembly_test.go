package llm

import (
	"errors"
	"os"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/pyjson"
)

// 生产装配的守卫（金标冻不住装配）。
//
// 为什么要单独一组：金标与 `TestGoldenLLM` 里的注入点**永远是注入的**，于是
// "生产装配漏一处"在它们眼里完全看不见 —— 兜底桩会给出"看着像成功"的假结论
// （缺 `LoadConfig` → provider 链恒为空 = 每次调用都失败、缺 `HTTP` → 静默不可用、
// 缺 `GateEnv` → 闸门判定失效）。§10.4 第 33 / 43 条。
func TestProductionDepsHasEveryInjectionPoint(t *testing.T) {
	deps := System(SystemOptions{GateEnv: func(string) string { return "" }})
	// **逐项写 `== nil`**，不能装进 `any` 再判空：Go 里"值为 nil 的函数/接口"装箱进接口后
	// **不等于 nil**（类型有了），那样这份清单会静默失效（§10.4 第 69 / 80 条）。
	checks := []struct {
		name  string
		value any
		bad   bool
	}{
		{"LoadConfig", deps.LoadConfig, deps.LoadConfig == nil},
		{"ConfigPath", deps.ConfigPath, deps.ConfigPath == nil},
		{"SetAPIKey", deps.SetAPIKey, deps.SetAPIKey == nil},
		{"Environ", deps.Environ, deps.Environ == nil},
		{"HTTP", deps.HTTP, deps.HTTP == nil},
		{"Sleep", deps.Sleep, deps.Sleep == nil},
		{"GateEnv", deps.GateEnv, deps.GateEnv == nil},
	}
	for _, check := range checks {
		if check.bad {
			t.Errorf("生产装配缺 %s（%T）", check.name, check.value)
		}
		if assemblyguard.InjectionMissing(check.value) {
			// 这一条看着与上面重复，防的是另一种写法：`any(nilFunc) == nil` 为 **false**，
			// 所以"装箱后判空"会把缺装配的项放过去（第 69 / 80 条）。
			t.Errorf("%s 装箱后是 nil —— 装配清单本身写错了", check.name)
		}
	}
	// 闸门默认关着（这是**事实**，不是配置）：`System` 不带 GateEnv 时读环境变量。
	if os.Getenv(EnvAllowNetwork) == "" {
		production := System(SystemOptions{})
		if !GateClosedNetwork(production.GateEnv) {
			t.Error("默认应当闸门关着")
		}
	}
}

// TestSystemRequiresEveryInjectionPoint 逐项 drop：缺哪个必须 panic 并且**点名**哪个。
func TestSystemRequiresEveryInjectionPoint(t *testing.T) {
	drops := []struct {
		name string
		drop func(deps *Deps)
	}{
		{"LoadConfig", func(d *Deps) { d.LoadConfig = nil }},
		{"ConfigPath", func(d *Deps) { d.ConfigPath = nil }},
		{"SetAPIKey", func(d *Deps) { d.SetAPIKey = nil }},
		{"Environ", func(d *Deps) { d.Environ = nil }},
		{"HTTP", func(d *Deps) { d.HTTP = nil }},
		{"Sleep", func(d *Deps) { d.Sleep = nil }},
		{"GateEnv", func(d *Deps) { d.GateEnv = nil }},
	}
	for _, item := range drops {
		t.Run(item.name, func(t *testing.T) {
			deps := System(SystemOptions{GateEnv: func(string) string { return "" }})
			item.drop(&deps)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Fatalf("缺 %s 时 Require() 应当 panic（装配缺口不许静默降级）", item.name)
				}
				text, ok := recovered.(string)
				if !ok || !strings.Contains(text, item.name) {
					t.Fatalf("panic 文案必须点名 %s，实际：%v", item.name, recovered)
				}
			}()
			deps.Require()
		})
	}
}

// TestNetworkGateClosedNeverTouchesHTTPPrimitive 是**落痕哨兵**：闸门关着时
// `Chat` / `OllamaModelStatus` 连 HTTP 原语都不许碰。
//
// 单测拿不到"真的出网了没有"，但拿得到"碰没碰那个原语" —— `Gateway.exchange` 每次
// 都会给 `ExternalCalls()` +1。把闸门那道 `if` 拆掉，这一条立刻红。
func TestNetworkGateClosedNeverTouchesHTTPPrimitive(t *testing.T) {
	deps := System(SystemOptions{GateEnv: func(string) string { return "" },
		Environ: func(string) string { return "" }})
	gateway := NewGateway(deps, []ProviderConfig{
		{Name: "api", BaseURL: "https://api.example.com/v1", Model: "fast-1", APIKey: "sk-x"},
		{Name: "ollama", BaseURL: "http://localhost:11434/v1", Model: "qwen2.5:14b"},
	}, DefaultTimeout, 1)
	ResetExternalCalls()
	result, err := gateway.Chat([]any{pyjson.NewObjectFrom(
		pyjson.F("role", "user"), pyjson.F("content", "hi"))}, ChatOptions{Temperature: 0.2})
	if !errors.Is(err, ErrNetworkGateClosed) {
		t.Fatalf("闸门关着时应当回 ErrNetworkGateClosed，实际 result=%v err=%v", result, err)
	}
	if text := err.Error(); !strings.Contains(text, EnvAllowNetwork) {
		t.Errorf("错误文案必须点名闸门（%s），实际：%s", EnvAllowNetwork, text)
	}
	if strings.Contains(err.Error(), "所有 LLM provider 均失败") {
		t.Error("闸门关着时**不许**返回「试过了都失败」那个形状（我们一次都没试）")
	}
	status, err := gateway.OllamaModelStatus(ProviderConfig{
		Name: "ollama", BaseURL: "http://localhost:11434/v1", Model: "qwen2.5:14b"})
	if !errors.Is(err, ErrNetworkGateClosed) {
		t.Fatalf("Ollama 探测闸门关着时应当回 ErrNetworkGateClosed，实际 %q / %v", status, err)
	}
	// 非 Ollama provider 那一条路本来就不出网 → 照样回空串（不挂闸门）。
	if status, err := gateway.OllamaModelStatus(ProviderConfig{
		Name: "api", BaseURL: "https://api.deepseek.com/v1"}); status != "" || err != nil {
		t.Errorf("非 Ollama provider 不该探测、也不该报错，实际 %q / %v", status, err)
	}
	if calls := ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着时碰了 %d 次 HTTP 原语（落痕哨兵响了）", calls)
	}
}

// TestNetworkGateOpenUsesInjectedPrimitives 闸门**开着**时走注入的原语（假件，零网络）：
// 证明那道闸门不是"写死关着"。
func TestNetworkGateOpenUsesInjectedPrimitives(t *testing.T) {
	fake := &recordingHTTP{response: Response{StatusCode: 200,
		JSON: pyjson.NewObjectFrom(pyjson.F("choices", []any{pyjson.NewObjectFrom(
			pyjson.F("message", pyjson.NewObjectFrom(pyjson.F("content", "hello"))))}))}}
	deps := System(SystemOptions{
		GateEnv: func(name string) string {
			if name == EnvAllowNetwork {
				return "1"
			}
			return ""
		},
		Environ: func(string) string { return "" },
		Sleep:   func(float64) {},
		HTTP:    fake,
	})
	gateway := NewGateway(deps, []ProviderConfig{
		{Name: "api", BaseURL: "https://api.example.com/v1", Model: "fast-1", APIKey: "sk-x"},
	}, DefaultTimeout, 1)
	ResetExternalCalls()
	result, err := gateway.Chat([]any{pyjson.NewObjectFrom(
		pyjson.F("role", "user"), pyjson.F("content", "hi"))}, ChatOptions{Temperature: 0.2})
	if err != nil {
		t.Fatalf("闸门开着时不应当报错：%v", err)
	}
	if result.ContentOrEmpty() != "hello" {
		t.Errorf("内容应当是 hello，实际 %q", result.ContentOrEmpty())
	}
	if len(fake.requests) != 1 || fake.requests[0].URL != "https://api.example.com/v1/chat/completions" {
		t.Errorf("应当恰好发一次请求到 chat/completions，实际 %+v", fake.requests)
	}
	if calls := ExternalCalls(); calls != 1 {
		t.Errorf("闸门开着时应当落一次痕，实际 %d", calls)
	}
}

// TestProductionHTTPRefusesWhenGateClosed 生产 HTTP 原语**自己也挂同一道闸门**
// （第二道防线，不是唯一防线）：关着时连 `http.NewRequest` 都不该发生。
func TestProductionHTTPRefusesWhenGateClosed(t *testing.T) {
	client := GatedHTTP(func(string) string { return "" }, func(string) string { return "" })
	_, err := client.Do(Exchange{Method: "POST", URL: "https://api.example.com/v1/chat/completions",
		Timeout: DefaultTimeout, ConnectTimeout: DefaultConnectTimeout, TrustEnv: true})
	if !errors.Is(err, ErrNetworkGateClosed) {
		t.Fatalf("闸门关着时生产 HTTP 原语应当拒绝，实际 %v", err)
	}
}

// TestSystemPromptsAreTheProductText 提示词是产品行为：两份都在、都不是空壳、
// 关键铁律都还在（逐字由金标 sha256 冻住，这里只防"文件被换成了占位符"）。
func TestSystemPromptsAreTheProductText(t *testing.T) {
	if len(PromptFiles()) != 2 {
		t.Fatalf("应当嵌入两份提示词，实际 %v", PromptFiles())
	}
	if !strings.Contains(SystemPromptV1(), "证据优先") {
		t.Error("排障提示词里应当有「证据优先」那条铁律")
	}
	if !strings.Contains(SystemPromptUp(), "成功部署并运行") {
		t.Error("部署托底提示词里应当有「成功部署并运行」那句目标")
	}
}

// recordingHTTP 是"记下请求、按剧本回答"的假出网原语（零网络）。
type recordingHTTP struct {
	response Response
	requests []Exchange
}

func (f *recordingHTTP) Do(request Exchange) (Response, error) {
	f.requests = append(f.requests, request)
	return f.response, nil
}
