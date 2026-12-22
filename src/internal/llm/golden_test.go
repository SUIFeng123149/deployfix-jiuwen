package llm

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
)

// LLM 网关 + 提示词（`llm/gateway.py` + `llm/prompts.py`）金标重放（P2 第十五块）。
//
// 这一层冻的是**用户看得见的那条路**：provider 链怎么选（sticky 顺位 / 代理链 / 直连回退）、
// 重试与退避、全失败时的汇总文案（含代理提示与本地模型就绪度）、流式逐段回调与 tool_calls
// 分片拼接、Ollama 就绪度四条文案、`/api/v1/llm` 的状态载荷（**永不回显完整 key**）、
// 首条用户消息的逐字文本。
//
// 注入面与 regen 侧一一对应：假 HTTP 原语（**一次真连接都不发**）/ 假 environ /
// 假 `load_config`（**读了几次**也进契约）/ 假时钟（退避）。**密钥永不进金标**。
//
// 为什么这个文件是**内部测试**（`package llm`）：`_cursor`（sticky 顺位）与 `_no_proxy`
// （直连记忆）是跨调用的状态，regen 侧直接摆了起始位置；Go 侧同样直接摆
// （导出 setter 只为测试而存在，反而会让人以为生产也该用）。
func TestGoldenLLM(t *testing.T) {
	cases, expected, err := golden.Load("llm")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	allowed, err := golden.LoadAllowed("llm")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	groups := []struct{ casesGroup, expectedGroup string }{
		{"provider_cases", "providers_from_config"},
		{"gateway_config_cases", "gateway_for_config"},
		{"is_ollama_cases", "is_ollama"},
		{"ollama_status_cases", "ollama_status"},
		{"toolcall_cases", "parse_tool_calls"},
		{"chat_cases", "chat"},
		{"stream_cases", "stream"},
		{"prompt_cases", "prompt"},
	}
	seen := 0
	for _, group := range groups {
		bucket := golden.Obj(golden.Value(expected, group.expectedGroup))
		if bucket == nil {
			t.Fatalf("金标里没有 %s", group.expectedGroup)
		}
		for _, raw := range golden.Arr(cases, group.casesGroup) {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			want := golden.Obj(golden.Value(bucket, id))
			if want == nil {
				t.Fatalf("%s/%s 在金标里没有期望值", group.casesGroup, id)
			}
			seen++
			got := runLLMCase(t, c)
			if diff, overridden := allowed[id]; overridden {
				// 被批准的差异：只要求 Go 的结果等于"批准的结果"（不再比规范化文本）。
				if diff.GoResult == "error" && caseErr(got) == "" {
					t.Errorf("%s 已批准差异（%s），但 Go 没有报错：%s", id,
						firstN(diff.Reason, 40), pyjson.CanonicalString(got))
				}
				continue
			}
			gotCanon := pyjson.CanonicalString(got)
			wantCanon := pyjson.CanonicalString(want)
			if gotCanon != wantCanon {
				t.Errorf("%s/%s 不一致\n  参考: %s\n  Go  : %s", group.casesGroup, id,
					firstN(wantCanon, 900), firstN(gotCanon, 900))
			}
		}
	}
	if seen != 87 {
		t.Errorf("金标里共有 87 条用例，实际遍历到 %d 条", seen)
	}
}

// TestEmbeddedPromptsMatchGolden 两份系统提示词的**逐字节副本**必须与参考实现一致
// （sha256 冻在 `constants` 里）。提示词是产品行为：改一个字符都要重新生成金标。
func TestEmbeddedPromptsMatchGolden(t *testing.T) {
	_, expected, err := golden.Load("llm")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	constants := golden.Obj(golden.Value(expected, "constants"))
	wantSHAs := golden.Obj(golden.Value(constants, "resources_sha256"))
	for _, name := range PromptFiles() {
		sum := sha256.Sum256([]byte(ReadPrompt(name)))
		if got := hex.EncodeToString(sum[:]); got != golden.Str(wantSHAs, name) {
			t.Errorf("%s 的 sha256 不一致：got %s want %s", name, got, golden.Str(wantSHAs, name))
		}
	}
	if got, want := sha256Text(SystemPromptV1()),
		golden.Str(constants, "SYSTEM_PROMPT_V1_SHA256"); got != want {
		t.Errorf("SYSTEM_PROMPT_V1 的 sha256 不一致：got %s want %s", got, want)
	}
	if got, want := sha256Text(SystemPromptUp()),
		golden.Str(constants, "SYSTEM_PROMPT_UP_SHA256"); got != want {
		t.Errorf("SYSTEM_PROMPT_UP 的 sha256 不一致：got %s want %s", got, want)
	}
}

// TestGoldenLLMNeverLeaksSecrets 用例里出现过的**每一个真 key** 都不许出现在 expected.json 里
// （铁律 6：密钥永不落盘）。probe 脚本改掉掩码函数 → 这一条立刻红。
func TestGoldenLLMNeverLeaksSecrets(t *testing.T) {
	cases, _, err := golden.Load("llm")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	data, err := os.ReadFile(filepath.Join(golden.Dir("llm"), "expected.json"))
	if err != nil {
		t.Fatalf("读 expected.json 失败：%v", err)
	}
	text := string(data)
	secrets := map[string]bool{}
	collect := func(c *pyjson.Object) {
		for _, raw := range golden.Arr(c, "providers") {
			provider := golden.Obj(raw)
			if key := golden.Str(provider, "api_key"); key != "" && !IsPlaceholderKey(key) {
				secrets[key] = true
			}
		}
		if env := golden.Obj(golden.Value(c, "env")); env != nil {
			if key := golden.Str(env, APIKeyEnv); key != "" {
				secrets[key] = true
			}
		}
	}
	for _, group := range []string{"chat_cases", "stream_cases"} {
		for _, raw := range golden.Arr(cases, group) {
			collect(golden.Obj(raw))
		}
	}
	if len(secrets) == 0 {
		t.Fatal("用例里一个真 key 都没有 —— 这条守卫就成了摆设")
	}
	for secret := range secrets {
		if strings.Contains(text, secret) {
			t.Errorf("密钥泄漏进金标了（%s…）：它出现在 expected.json 里", secret[:4])
		}
	}
}

// TestStatusKeepsKeyOrder `/api/v1/llm` 的响应体是**用户可见文本**，键序是契约
// （`CanonicalString` 键排序看不见顺序，§10.4 第 49 条）。
//
// 顺序 = 参考实现的 dict 字面量顺序，末尾三个是 `payload.update({...})` **追加**进来的
// （`dict.update` 对新键是追加，对老键是就地替换）。
func TestStatusKeepsKeyOrder(t *testing.T) {
	deps := statusDeps()
	deps.LoadConfig = func() (map[string]any, error) {
		return map[string]any{"llm": map[string]any{"providers": []any{
			map[string]any{"name": "api", "model": "fast-1", "api_key": "sk-live-AAA111bbb222"},
		}}}, nil
	}
	payload := deps.Status()
	want := []string{"configured", "provider", "key_source", "config_path", "providers",
		"env_var", "hint", "model", "base_url", "key_hint"}
	got := fieldNames(payload)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("状态载荷的键序不一致：\n  got  %v\n  want %v", got, want)
	}
	// 未配置时**没有**那三个摊平键（`if not primary` 之外什么都没加）。
	deps.LoadConfig = func() (map[string]any, error) { return map[string]any{}, nil }
	empty := fieldNames(deps.Status())
	if strings.Contains(strings.Join(empty, ","), "key_hint") {
		t.Errorf("未配置时不该有 key_hint：%v", empty)
	}
}

// TestStatusNeverLeaksAPIKey 只有掩码与布尔，**完整 key 一个字符都不许出去**。
func TestStatusNeverLeaksAPIKey(t *testing.T) {
	const secret = "sk-live-AAA111bbb222"
	deps := statusDeps()
	deps.LoadConfig = func() (map[string]any, error) {
		return map[string]any{"llm": map[string]any{"providers": []any{
			map[string]any{"name": "api", "model": "fast-1", "api_key": secret},
		}}}, nil
	}
	got := pyjson.CanonicalString(deps.Status())
	if strings.Contains(got, secret) {
		t.Fatalf("完整 key 进了状态载荷：%s", got)
	}
	if !strings.Contains(got, `"key_hint":"sk-l…222"`) {
		t.Errorf("掩码形状不对（应当是首 4 + … + 末 3）：%s", got)
	}
}

// TestMaskKeyMatchesReference 掩码函数的四条边界（`len <= 8` 一律 `****`）。
func TestMaskKeyMatchesReference(t *testing.T) {
	for _, item := range []struct{ in, want string }{
		{"", ""},
		{"short", "****"},
		{"12345678", "****"},
		{"123456789", "1234…789"},
		{"sk-live-AAA111bbb222", "sk-l…222"},
		{"中文密钥中文密钥中文", "中文密钥…钥中文"},
	} {
		if got := MaskKey(item.in); got != item.want {
			t.Errorf("MaskKey(%q) = %q，want %q", item.in, got, item.want)
		}
	}
}

// TestSetKeyValidationMessages 三条校验文案逐字（`/api/v1/llm/key` 的 400）。
func TestSetKeyValidationMessages(t *testing.T) {
	deps := statusDeps()
	cases := []struct {
		key      any
		want     string
		wantKind bool // true = *InvalidKeyError
	}{
		{"", "key 不能为空", true},
		{"  ", "key 不能为空", true},
		{"sk-abc def ghijklmnop", "key 里不该有空格或换行（像是粘贴时多带了字符，请重新复制）", true},
		{"sk-abc\ndefghijklmnop", "key 里不该有空格或换行（像是粘贴时多带了字符，请重新复制）", true},
		{"short", "key 太短（5 位）：像是没复制全，请重新复制", true},
	}
	for _, item := range cases {
		_, err := deps.SetKey(item.key, "")
		if err == nil {
			t.Errorf("SetKey(%q) 应当报错", item.key)
			continue
		}
		var invalid *InvalidKeyError
		if !errors.As(err, &invalid) {
			t.Errorf("SetKey(%q) 应当是 *InvalidKeyError，实际 %T", item.key, err)
			continue
		}
		if err.Error() != item.want {
			t.Errorf("SetKey(%q) 文案不一致：got %q want %q", item.key, err.Error(), item.want)
		}
	}
}

// TestRetryableMatchesReference 4xx 不重试、其余可重试（判据是**消息里的 `HTTP <code>`**）。
func TestRetryableMatchesReference(t *testing.T) {
	for _, item := range []struct {
		message string
		want    bool
	}{
		{"HTTP 401: invalid api key", false},
		{"HTTP 422: bad params", false},
		{"HTTP 404: nope", false},
		{"HTTP 500: boom", true},
		{"HTTP 429: slow down", true},
		{"ConnectError: refused", true},
		// 判据是**子串**：`HTTP 400` 出现在 `HTTP 4001` 里 → 参考实现也判"不重试"。
		{"HTTP 4001: not a code", false},
	} {
		if got := Retryable(errors.New(item.message)); got != item.want {
			t.Errorf("Retryable(%q) = %v，want %v", item.message, got, item.want)
		}
	}
}

// ── 金标重放：与 regen 侧的 `dispatch` 一一对应 ──────────────────────────────

// : 会抛异常的 fn（与 regen 的 `RAISING_FNS` 一字不差）。
var raisingFns = map[string]bool{
	"providers_from_config": true, "gateway_for_config": true, "ollama_status": true,
	"chat": true, "stream": true, "prompt": true,
}

func runLLMCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	fake := newFakeLLM(t, c)
	deps := fake.deps()
	fn := golden.Str(c, "fn")
	call := func() (any, error) { return dispatchLLMCase(t, deps, fake, c, fn) }
	var result any
	if raisingFns[fn] {
		result = wrapRaising(call)
	} else {
		value, err := call()
		if err != nil {
			t.Fatalf("%s 不该抛异常：%v", fn, err)
		}
		result = value
	}
	return pyjson.NewObjectFrom(
		pyjson.F("result", result),
		pyjson.F("calls", fake.calls),
	)
}

func wrapRaising(call func() (any, error)) any {
	value, err := call()
	if err != nil {
		return pyjson.NewObjectFrom(pyjson.F("value", nil), pyjson.F("error", err.Error()))
	}
	return pyjson.NewObjectFrom(pyjson.F("value", value), pyjson.F("error", nil))
}

func dispatchLLMCase(t *testing.T, deps Deps, fake *fakeLLM, c *pyjson.Object,
	fn string) (any, error) {
	t.Helper()
	switch fn {
	case "providers_from_config":
		var providers []ProviderConfig
		var err error
		if golden.Has(c, "cfg") {
			providers, err = deps.ProvidersFromConfig(objectToMap(golden.Value(c, "cfg")))
		} else {
			providers, err = deps.ProvidersFromConfig(nil)
		}
		if err != nil {
			return nil, err
		}
		rows := []any{}
		for _, provider := range providers {
			rows = append(rows, providerDump(provider))
		}
		return pyjson.NewObjectFrom(
			pyjson.F("providers", rows),
			pyjson.F("config_reads", fake.configReads),
		), nil
	case "gateway_for_config":
		opts := ForConfigOptions{}
		if golden.Has(c, "retries_per_provider") {
			value := int(golden.Int(c, "retries_per_provider"))
			opts.RetriesPerProvider = &value
		}
		if golden.Has(c, "timeout") {
			value := floatOf(golden.Value(c, "timeout"))
			opts.Timeout = &value
		}
		if golden.Has(c, "transport") {
			opts.Transport = golden.Value(c, "transport")
		}
		var cfg map[string]any
		if golden.Has(c, "cfg") {
			cfg = objectToMap(golden.Value(c, "cfg"))
		}
		gateway, err := deps.ForConfig(cfg, opts)
		if err != nil {
			return nil, err
		}
		rows := []any{}
		for _, provider := range gateway.Providers {
			rows = append(rows, providerDump(provider))
		}
		return pyjson.NewObjectFrom(
			pyjson.F("providers", rows),
			pyjson.F("timeout", gateway.Timeout),
			pyjson.F("retries", gateway.RetriesPerProvider),
			pyjson.F("config_reads", fake.configReads),
		), nil
	case "is_ollama":
		return IsOllamaProvider(providerFrom(golden.Obj(golden.Value(c, "provider")))), nil
	case "ollama_status":
		gateway := gatewayFrom(c, deps)
		status, err := gateway.OllamaModelStatus(providerFrom(golden.Obj(golden.Value(c, "provider"))))
		if err != nil {
			return nil, err
		}
		return status, nil
	case "parse_tool_calls":
		calls := []any{}
		for _, call := range ParseToolCalls(golden.Arr(c, "calls")) {
			calls = append(calls, pyjson.NewObjectFrom(
				pyjson.F("id", call.ID), pyjson.F("name", call.Name),
				pyjson.F("arguments", call.Arguments),
				pyjson.F("parsed_arguments", call.ParsedArguments)))
		}
		return calls, nil
	case "chat":
		gateway := gatewayFrom(c, deps)
		result, err := gateway.Chat(golden.Arr(c, "messages"), chatOptions(c, fake))
		if err != nil {
			return nil, err
		}
		out := resultDump(result)
		addGatewayState(out, gateway)
		return out, nil
	case "stream":
		gateway := gatewayFrom(c, deps)
		options := chatOptions(c, fake)
		options.Stream = true
		options.OnDelta = func(text string) { fake.deltas = append(fake.deltas, text) }
		result, err := gateway.Chat(golden.Arr(c, "messages"), options)
		if err != nil {
			return nil, err
		}
		out := resultDump(result)
		addGatewayState(out, gateway)
		deltas := []any{}
		for _, item := range fake.deltas {
			deltas = append(deltas, item)
		}
		return pyjson.NewObjectFrom(pyjson.F("result", out), pyjson.F("deltas", deltas)), nil
	case "prompt":
		return BuildContextMessage(golden.Value(c, "context"))
	}
	t.Fatalf("未知 fn：%s", fn)
	return nil, nil
}

func chatOptions(c *pyjson.Object, fake *fakeLLM) ChatOptions {
	options := ChatOptions{}
	if golden.Has(c, "tools") {
		options.Tools = golden.Arr(c, "tools")
	}
	if golden.Has(c, "temperature") {
		options.Temperature = floatOf(golden.Value(c, "temperature"))
	}
	if golden.Has(c, "stream") {
		options.Stream = golden.Bool(c, "stream")
	}
	return options
}

func gatewayFrom(c *pyjson.Object, deps Deps) *Gateway {
	providers := []ProviderConfig{}
	for _, raw := range golden.Arr(c, "providers") {
		providers = append(providers, providerFrom(golden.Obj(raw)))
	}
	timeout := 240.0
	if golden.Has(c, "timeout") {
		timeout = floatOf(golden.Value(c, "timeout"))
	}
	retries := 3
	if golden.Has(c, "retries") {
		retries = int(golden.Int(c, "retries"))
	}
	gateway := NewGateway(deps, providers, timeout, retries)
	// sticky 顺位与直连记忆都是**跨调用状态**，用例显式摆起始位置（与 regen 一一对应）。
	if golden.Has(c, "cursor") {
		gateway.cursor = int(golden.Int(c, "cursor"))
	}
	if golden.Has(c, "no_proxy") {
		gateway.noProxy = golden.Bool(c, "no_proxy")
	}
	return gateway
}

func providerFrom(obj *pyjson.Object) ProviderConfig {
	if obj == nil {
		return ProviderConfig{Name: "api", Priority: 1}
	}
	priority := 1
	if golden.Has(obj, "priority") {
		priority = int(golden.Int(obj, "priority"))
	}
	name := golden.Str(obj, "name")
	if name == "" {
		name = "api"
	}
	return ProviderConfig{
		Name:     name,
		BaseURL:  golden.Str(obj, "base_url"),
		Model:    golden.Str(obj, "model"),
		APIKey:   golden.Str(obj, "api_key"),
		Priority: priority,
	}
}

// providerDump 与 regen 的 `provider_dump` 一字不差：**api_key 值绝不进金标**。
func providerDump(provider ProviderConfig) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("name", provider.Name),
		pyjson.F("base_url", provider.BaseURL),
		pyjson.F("model", provider.Model),
		pyjson.F("priority", provider.Priority),
		pyjson.F("has_api_key", provider.APIKey != ""),
	)
}

func resultDump(result Result) *pyjson.Object {
	toolCalls := []any{}
	for _, call := range result.ToolCalls {
		toolCalls = append(toolCalls, pyjson.NewObjectFrom(
			pyjson.F("id", call.ID), pyjson.F("name", call.Name),
			pyjson.F("arguments", call.Arguments),
			pyjson.F("parsed_arguments", call.ParsedArguments)))
	}
	var content any
	if result.Content != nil {
		content = *result.Content
	}
	return pyjson.NewObjectFrom(
		pyjson.F("content", content),
		pyjson.F("provider", result.Provider),
		pyjson.F("usage", result.Usage),
		pyjson.F("tool_calls", toolCalls),
	)
}

func addGatewayState(out *pyjson.Object, gateway *Gateway) {
	failures := pyjson.NewObject()
	for name, count := range gateway.failures {
		failures.Set(name, count)
	}
	out.Set("cursor", gateway.cursor)
	out.Set("no_proxy", gateway.noProxy)
	out.Set("fell_back_direct", gateway.fellBackDirect)
	out.Set("failures", failures)
}

// ── 假件（与 regen 的注入面一一对应）────────────────────────────────────────

type fakeLLM struct {
	t           *testing.T
	script      []any
	index       int
	env         map[string]string
	config      map[string]any
	raise       string
	configReads int
	calls       []any
	deltas      []string
}

func newFakeLLM(t *testing.T, c *pyjson.Object) *fakeLLM {
	fake := &fakeLLM{t: t, env: map[string]string{}, config: map[string]any{}}
	fake.script = golden.Arr(c, "http")
	if env := golden.Obj(golden.Value(c, "env")); env != nil {
		for _, field := range env.Fields() {
			fake.env[field.Key] = pyStr(field.Value)
		}
	}
	if golden.Has(c, "config") {
		fake.config = objectToMap(golden.Value(c, "config"))
	}
	fake.raise = golden.Str(c, "config_raise")
	return fake
}

func (f *fakeLLM) deps() Deps {
	return Deps{
		LoadConfig: func() (map[string]any, error) {
			f.configReads++
			if f.raise != "" {
				return nil, errors.New(scriptedMessage(f.raise))
			}
			return f.config, nil
		},
		ConfigPath: func() string { return "/tmp/deployfix/config.toml" },
		SetAPIKey:  func(apiKey, path, provider string) (string, error) { return path, nil },
		Environ: func(name string) string {
			if value, ok := f.env[name]; ok {
				return value
			}
			return ""
		},
		HTTP:  f,
		Sleep: func(seconds float64) { f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F("sleep", seconds))) },
		// 金标冻的是**参考实现**的逻辑，而参考实现**没有闸门**（闸门是 Go 侧的安全加法，
		// 见 docs §10.4 第 55 条）→ 金标重放这一路把闸门当作"开着"。
		// 闸门**关着**时那条路（以及"一个外部原语都不许碰"的落痕哨兵）另有单测。
		GateEnv: func(name string) string {
			if name == EnvAllowNetwork {
				return "1"
			}
			return ""
		},
	}
}

// Do 是假 HTTP 原语：把每次交换逐字记进 `calls`，应答来自用例脚本（**一次真连接都不发**）。
func (f *fakeLLM) Do(request Exchange) (Response, error) {
	entry := f.nextEntry()
	record := pyjson.NewObjectFrom(
		pyjson.F("method", request.Method),
		pyjson.F("url", request.URL),
		pyjson.F("stream", request.Stream),
		pyjson.F("trust_env", request.TrustEnv),
		pyjson.F("timeout", pyjson.NewObjectFrom(
			pyjson.F("total", request.Timeout),
			pyjson.F("connect", request.ConnectTimeout))),
	)
	if request.Headers != nil {
		// 与 regen 侧施加**同一个**掩码（`Authorization: Bearer <token>` → `<MASKED>`）：
		// 金标里保存的是掩码后的那一份，两侧必须用同一条规则 —— 真实值由
		// `TestGoldenLLMNeverLeaksSecrets` 与 `TestStatusNeverLeaksAPIKey` 盯着。
		record.Set("headers", maskHeaders(request.Headers))
	}
	if request.Body != nil {
		record.Set("json", request.Body)
	}
	f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F("http", record)))
	if raise := golden.Str(entry, "raise"); raise != "" {
		return Response{}, errors.New(scriptedMessage(raise))
	}
	response := Response{StatusCode: int(golden.Int(entry, "status"))}
	if golden.Has(entry, "json") {
		response.JSON = golden.Value(entry, "json")
	}
	if text := golden.Str(entry, "text"); text != "" {
		response.Text = text
	} else if response.JSON != nil {
		encoded, err := pyjson.SerializeCompact(response.JSON)
		if err == nil {
			response.Text = encoded
		}
	}
	if golden.Has(entry, "lines") {
		for _, line := range golden.Arr(entry, "lines") {
			response.Lines = append(response.Lines, pyStr(line))
		}
	}
	if raise := golden.Str(entry, "lines_raise"); raise != "" {
		response.LinesError = errors.New(scriptedMessage(raise))
	}
	return response, nil
}

// nextEntry 取下一条脚本化应答（**用完后复用最后一条** —— `calls` 已经把次数冻住了）。
func (f *fakeLLM) nextEntry() *pyjson.Object {
	if len(f.script) == 0 {
		f.t.Fatalf("HTTP 脚本为空（用例没写 http 段）")
	}
	index := f.index
	if index >= len(f.script) {
		index = len(f.script) - 1
	}
	f.index++
	return golden.Obj(f.script[index])
}

// scriptedMessage 复刻 regen 的 `_raise_from`：只保留 `类名: ` 之后的消息正文
// （Go 侧不模仿 CPython 的异常类名 —— 它由 `ExcText` 统一折成 `<EXC>`）。
func scriptedMessage(text string) string {
	if _, message, found := strings.Cut(text, ": "); found {
		return message
	}
	return text
}

// maskHeaders 复刻 regen 的 `mask_headers`：`Authorization: Bearer <token>` → `Bearer <MASKED>`。
func maskHeaders(headers *pyjson.Object) *pyjson.Object {
	out := pyjson.NewObject()
	for _, field := range headers.Fields() {
		value := pyStr(field.Value)
		if strings.EqualFold(field.Key, "Authorization") {
			if scheme, _, found := strings.Cut(value, " "); found {
				value = scheme + " <MASKED>"
			}
		}
		out.Set(field.Key, value)
	}
	return out
}

// ── 小工具 ─────────────────────────────────────────────────────────────────

func objectToMap(value any) map[string]any {
	out := map[string]any{}
	switch item := value.(type) {
	case *pyjson.Object:
		for _, field := range item.Fields() {
			out[field.Key] = field.Value
		}
	case map[string]any:
		for key, entry := range item {
			out[key] = entry
		}
	}
	return out
}

func fieldNames(obj *pyjson.Object) []string {
	out := []string{}
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	return out
}

func caseErr(got any) string {
	obj := golden.Obj(got)
	if obj == nil {
		return ""
	}
	result := golden.Obj(golden.Value(obj, "result"))
	if result == nil {
		return ""
	}
	if value := golden.Value(result, "error"); value != nil {
		if text, ok := value.(string); ok {
			return text
		}
	}
	return ""
}

func floatOf(value any) float64 {
	switch item := value.(type) {
	case interface{ Float64() (float64, error) }:
		number, err := item.Float64()
		if err == nil {
			return number
		}
	case float64:
		return item
	case int:
		return float64(item)
	case int64:
		return float64(item)
	}
	return 0
}

func sha256Text(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func firstN(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit] + fmt.Sprintf("…（截断，原长 %d）", len(text))
}

// statusDeps 造一份"读写都可注入"的 Deps（`Status` / `SetKey` 的守卫用）。
func statusDeps() Deps {
	return Deps{
		LoadConfig: func() (map[string]any, error) { return map[string]any{}, nil },
		ConfigPath: func() string { return "/tmp/deployfix/config.toml" },
		SetAPIKey:  func(apiKey, path, provider string) (string, error) { return path, nil },
		Environ:    func(string) string { return "" },
		HTTP:       failingHTTP{},
		Sleep:      func(float64) {},
		GateEnv:    func(string) string { return "" },
	}
}

// failingHTTP 是"绝不该被调到"的出网原语（守卫用）。
type failingHTTP struct{}

func (failingHTTP) Do(Exchange) (Response, error) {
	return Response{}, errors.New("守卫测试里不该真的出网")
}
