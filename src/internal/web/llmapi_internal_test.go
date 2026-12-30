package web

// 用户第 3 条：`/api/v1/llm/models`（联网取模型）与 `/api/v1/llm/verify`（补迁移）的判据层。
//
// 这一层只判"**要问谁、带哪把钥匙、结论怎么折**"三件；"真出网"那一段在 `internal/llm`
// （闸门与落痕哨兵都在那儿，`models_test.go` 已钉）。

import (
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/doctor"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
)

// webModelsFakeHTTP 记下每一次出网（真出网原语在这一层被替换成假件）。
type webModelsFakeHTTP struct {
	response llm.Response
	calls    []llm.Exchange
}

func (f *webModelsFakeHTTP) Do(request llm.Exchange) (llm.Response, error) {
	f.calls = append(f.calls, request)
	return f.response, nil
}

func webModelsGateway(gate string, fake *webModelsFakeHTTP) func(llm.ProviderConfig) *llm.Gateway {
	return func(provider llm.ProviderConfig) *llm.Gateway {
		deps := llm.Deps{
			LoadConfig: func() (map[string]any, error) { return map[string]any{}, nil },
			ConfigPath: func() string { return "/tmp/config.toml" },
			SetAPIKey:  func(string, string, string) (string, error) { return "", nil },
			Environ:    func(name string) string { return "" },
			HTTP:       fake,
			Sleep:      func(float64) {},
			GateEnv:    func(string) string { return gate },
		}.Require()
		return llm.NewGateway(deps, []llm.ProviderConfig{provider},
			llm.ListModelsTimeout, llm.GatewayForConfigRetries)
	}
}

func modelsJSON(t *testing.T, text string) llm.Response {
	t.Helper()
	value, err := pyjson.Decode([]byte(text))
	if err != nil {
		t.Fatalf("测试用 JSON 写错了：%v", err)
	}
	return llm.Response{StatusCode: 200, Text: text, JSON: value}
}

func strFieldOf(t *testing.T, obj *pyjson.Object, key string) string {
	t.Helper()
	value, present := obj.Get(key)
	if !present {
		t.Fatalf("载荷里没有 %q：%#v", key, obj.Fields())
	}
	text, _ := value.(string)
	return text
}

func TestLLMModelsPrefersThePresetBaseURLAndUsesTheTypedKey(t *testing.T) {
	fake := &webModelsFakeHTTP{response: modelsJSON(t, `{"data":[{"id":"deepseek-chat"}]}`)}
	payload, err := LLMModels(LLMModelsDeps{
		LoadConfig: func() (map[string]any, error) {
			return map[string]any{"configured": true}, nil
		},
		ProvidersFromConfig: func(map[string]any) ([]llm.ProviderConfig, error) {
			return nil, nil
		},
		NewGateway: webModelsGateway("1", fake),
	}, "deepseek", "", "sk-typed-1234567890")
	if err != nil {
		t.Fatalf("LLMModels 出错：%v", err)
	}
	if ok, _ := payload.Get("ok"); ok != true {
		t.Fatalf("应当成功：%#v", payload.Fields())
	}
	if got := strFieldOf(t, payload, "base_url"); got != "https://api.deepseek.com/v1" {
		t.Errorf("选中预设时应当用预设的地址，实际 %q", got)
	}
	if len(fake.calls) != 1 || fake.calls[0].URL != "https://api.deepseek.com/v1/models" {
		t.Fatalf("请求地址不对：%+v", fake.calls)
	}
	value, _ := fake.calls[0].Headers.Get("Authorization")
	if value != "Bearer sk-typed-1234567890" {
		t.Errorf("界面刚粘贴、还没保存的 key 要能参与这次请求，实际 %#v", value)
	}
	// 回显里**不许**出现 key（这条响应会进界面）。
	raw, _ := pyjson.Serialize(payload)
	if strings.Contains(raw, "sk-typed-1234567890") {
		t.Errorf("响应体里回显了密钥：%s", raw)
	}
}

func TestLLMModelsFallsBackToTheConfiguredProvider(t *testing.T) {
	fake := &webModelsFakeHTTP{response: modelsJSON(t, `{"data":[{"id":"m"}]}`)}
	configured := []llm.ProviderConfig{{Name: "my-api", BaseURL: "https://api.example.com/v1",
		Model: "m", APIKey: "sk-configured-1234567890"}}
	payload, err := LLMModels(LLMModelsDeps{
		LoadConfig: func() (map[string]any, error) {
			return map[string]any{"configured": true}, nil
		},
		ProvidersFromConfig: func(map[string]any) ([]llm.ProviderConfig, error) {
			return configured, nil
		},
		NewGateway: webModelsGateway("1", fake),
	}, "my-api", "", "")
	if err != nil {
		t.Fatalf("LLMModels 出错：%v", err)
	}
	if got := strFieldOf(t, payload, "base_url"); got != "https://api.example.com/v1" {
		t.Errorf("应当回落到已配置那条的地址，实际 %q", got)
	}
	value, _ := fake.calls[0].Headers.Get("Authorization")
	if value != "Bearer sk-configured-1234567890" {
		t.Errorf("应当用已配置那条的 key，实际 %#v", value)
	}
}

func TestLLMModelsUsesTheStoredEndpointForKeyForTheSameProvider(t *testing.T) {
	fake := &webModelsFakeHTTP{response: modelsJSON(t, `{"data":[{"id":"m"}]}`)}
	configured := []llm.ProviderConfig{{
		Name: "api", BaseURL: "https://api.deepseek.com/v1",
		Model: "m", APIKey: "sk-configured-1234567890",
	}}
	payload, err := LLMModels(LLMModelsDeps{
		LoadConfig: func() (map[string]any, error) { return map[string]any{"configured": true}, nil },
		ProvidersFromConfig: func(map[string]any) ([]llm.ProviderConfig, error) {
			return configured, nil
		},
		NewGateway: webModelsGateway("1", fake),
	}, "api", "", "")
	if err != nil {
		t.Fatalf("LLMModels 出错：%v", err)
	}
	if ok, _ := payload.Get("ok"); ok != true {
		t.Fatalf("应当成功：%#v", payload.Fields())
	}
	if len(fake.calls) != 1 ||
		fake.calls[0].URL != "https://api.deepseek.com/v1/models" {
		t.Fatalf("同一供应商回填已存密钥时必须用已存地址，实际 %+v", fake.calls)
	}
	key, _ := fake.calls[0].Headers.Get("Authorization")
	if key != "Bearer sk-configured-1234567890" {
		t.Errorf("应当使用已存密钥，实际 %q", key)
	}
}

func TestLLMModelsDoesNotSendStoredKeyToAnotherPreset(t *testing.T) {
	fake := &webModelsFakeHTTP{response: modelsJSON(t, `{"data":[{"id":"m"}]}`)}
	configured := []llm.ProviderConfig{{
		Name: "api", BaseURL: "https://api.deepseek.com/v1",
		Model: "deepseek-chat", APIKey: "sk-configured-1234567890",
	}}
	payload, err := LLMModels(LLMModelsDeps{
		LoadConfig: func() (map[string]any, error) {
			return map[string]any{"configured": true}, nil
		},
		ProvidersFromConfig: func(map[string]any) ([]llm.ProviderConfig, error) {
			return configured, nil
		},
		NewGateway: webModelsGateway("1", fake),
	}, "siliconflow", "", "")
	if err != nil {
		t.Fatalf("LLMModels 出错：%v", err)
	}
	if ok, _ := payload.Get("ok"); ok != false {
		t.Errorf("没有填写新供应商的密钥时不能假装成功：%#v", payload.Fields())
	}
	if len(fake.calls) != 0 {
		t.Fatalf("不能把已存的 deepseek 密钥发到别的主机：%+v", fake.calls)
	}
	if detail := strFieldOf(t, payload, "detail"); !strings.Contains(detail, "没有单独填写密钥") {
		t.Errorf("要说清为什么没有联网：%q", detail)
	}
}

func TestLLMModelsSaysHonestlyWhenThereIsNoBaseURL(t *testing.T) {
	built := 0
	payload, err := LLMModels(LLMModelsDeps{
		LoadConfig: func() (map[string]any, error) { return map[string]any{}, nil },
		ProvidersFromConfig: func(map[string]any) ([]llm.ProviderConfig, error) {
			return []llm.ProviderConfig{}, nil
		},
		NewGateway: func(llm.ProviderConfig) *llm.Gateway {
			built++
			return nil
		},
	}, "custom", "", "")
	if err != nil {
		t.Fatalf("LLMModels 出错：%v", err)
	}
	if ok, _ := payload.Get("ok"); ok != false {
		t.Errorf("没有地址时不该假装成功：%#v", payload.Fields())
	}
	if built != 0 {
		t.Errorf("没有地址时不该去构造网关（会白跑一次），实际构造 %d 次", built)
	}
	detail := strFieldOf(t, payload, "detail")
	if !strings.Contains(detail, "接口地址") {
		t.Errorf("要说清缺的是接口地址：%q", detail)
	}
	models, _ := payload.Get("models")
	list, _ := models.([]any)
	if len(list) != 0 {
		t.Errorf("模型清单应当是空数组：%#v", models)
	}
}

func TestLLMModelsReportsTheClosedGateInsteadOfAnEmptyList(t *testing.T) {
	fake := &webModelsFakeHTTP{response: modelsJSON(t, `{"data":[{"id":"m"}]}`)}
	payload, err := LLMModels(LLMModelsDeps{
		LoadConfig: func() (map[string]any, error) { return map[string]any{}, nil },
		ProvidersFromConfig: func(map[string]any) ([]llm.ProviderConfig, error) {
			return []llm.ProviderConfig{}, nil
		},
		NewGateway: webModelsGateway("", fake), // 闸门关着
	}, "deepseek", "", "sk-x-1234567890")
	if err != nil {
		t.Fatalf("闸门关着不该是「服务端错误」（它是预期结果）：%v", err)
	}
	if gate, _ := payload.Get("gate_closed"); gate != true {
		t.Errorf("闸门关着要如实标出来（界面据此「响亮报闸门未开」）：%#v", payload.Fields())
	}
	if ok, _ := payload.Get("ok"); ok != false {
		t.Errorf("闸门关着时 ok 必须是 false：%#v", payload.Fields())
	}
	if !strings.Contains(strFieldOf(t, payload, "detail"), llm.EnvAllowNetwork) {
		t.Errorf("detail 要点名那道闸门：%q", strFieldOf(t, payload, "detail"))
	}
	if len(fake.calls) != 0 {
		t.Errorf("闸门关着时一个请求都不该发，实际 %d 个", len(fake.calls))
	}
}

func doctorRow(name, model string, ok bool, ms int, detail string) doctor.Row {
	return doctor.Row{Name: name, Model: model, OK: ok, MS: ms, Detail: detail}
}

func TestLLMVerifyMasksSecretsAndPicksTheWorkingProvider(t *testing.T) {
	rows := []doctor.Row{
		doctorRow("api", "m1", false, 12, "认证失败（key sk-secret-1234567890 无效）"),
		doctorRow("backup", "m2", true, 345, "OK"),
	}
	payload, err := LLMVerify(LLMVerifyDeps{
		LoadConfig: func() (map[string]any, error) { return map[string]any{}, nil },
		Run:        func(map[string]any) ([]doctor.Row, error) { return rows, nil },
		RealKeys:   func(map[string]any) []string { return []string{"sk-secret-1234567890"} },
	}, "")
	if err != nil {
		t.Fatalf("LLMVerify 出错：%v", err)
	}
	raw, _ := pyjson.Serialize(payload)
	if strings.Contains(raw, "sk-secret-1234567890") {
		t.Errorf("detail 里的密钥必须被换成掩码：%s", raw)
	}
	if !strings.Contains(raw, MaskedDetail) {
		t.Errorf("该出现掩码记号 %q：%s", MaskedDetail, raw)
	}
	if provider := strFieldOf(t, payload, "provider"); provider != "backup" {
		t.Errorf("最好的那条（第一条 ok）应当被选中，实际 %q", provider)
	}
	if model := strFieldOf(t, payload, "model"); model != "m2" {
		t.Errorf("选中的模型不对：%q", model)
	}
	if ms, _ := payload.Get("ms"); ms != 345 {
		t.Errorf("耗时没带出来：%#v", ms)
	}
	// 键序是这一条响应自己的契约。
	want := "ok,provider,model,ms,detail,results"
	got := []string{}
	for _, field := range payload.Fields() {
		got = append(got, field.Key)
	}
	if strings.Join(got, ",") != want {
		t.Errorf("键序变了：\n got %v\nwant %v", got, want)
	}
	results, _ := payload.Get("results")
	list, _ := results.([]any)
	if len(list) != 2 {
		t.Errorf("results 应当是两条（逐 provider 的结论都要给）：%#v", results)
	}
}

func TestLLMVerifyFilterFallsBackToEveryProvider(t *testing.T) {
	rows := []doctor.Row{doctorRow("api", "m", true, 5, "OK")}
	payload, err := LLMVerify(LLMVerifyDeps{
		LoadConfig: func() (map[string]any, error) { return map[string]any{}, nil },
		Run:        func(map[string]any) ([]doctor.Row, error) { return rows, nil },
	}, "no-such-provider")
	if err != nil {
		t.Fatalf("LLMVerify 出错：%v", err)
	}
	results, _ := payload.Get("results")
	list, _ := results.([]any)
	if len(list) != 1 {
		t.Errorf("点名了一个不存在的 provider 时要回落到全部（参考实现是 `or results`）：%#v", results)
	}
}

func TestLLMVerifyKeepsTheShapeWhenThereIsNothingToCheck(t *testing.T) {
	payload, err := LLMVerify(LLMVerifyDeps{
		LoadConfig: func() (map[string]any, error) { return map[string]any{}, nil },
		Run:        func(map[string]any) ([]doctor.Row, error) { return nil, nil },
	}, "")
	if err != nil {
		t.Fatalf("LLMVerify 出错：%v", err)
	}
	if ok, _ := payload.Get("ok"); ok != false {
		t.Errorf("没有结论时 ok 应当是 false：%#v", payload.Fields())
	}
	if provider := strFieldOf(t, payload, "provider"); provider != "" {
		t.Errorf("provider 应当是空串：%q", provider)
	}
	if ms, present := payload.Get("ms"); !present || ms != nil {
		t.Errorf("ms 应当是 null（参考实现的 `best.get(\"ms\")`）：%#v", ms)
	}
}

func TestLLMVerifyPropagatesFailures(t *testing.T) {
	boom := errors.New("[llm] 段不是表")
	_, err := LLMVerify(LLMVerifyDeps{
		LoadConfig: func() (map[string]any, error) { return nil, boom },
	}, "")
	if !errors.Is(err, boom) {
		t.Errorf("读配置失败要如实交回（路由转 500）：%v", err)
	}
	_, err = LLMVerify(LLMVerifyDeps{
		LoadConfig: func() (map[string]any, error) { return map[string]any{}, nil },
		Run:        func(map[string]any) ([]doctor.Row, error) { return nil, boom },
	}, "")
	if !errors.Is(err, boom) {
		t.Errorf("体检失败要如实交回：%v", err)
	}
}

func TestRealKeysFromProvidersSkipsPlaceholders(t *testing.T) {
	keys := RealKeysFromProviders([]llm.ProviderConfig{
		{Name: "a", APIKey: "sk-real-1234567890"},
		{Name: "b", APIKey: "sk-..."},
		{Name: "c", APIKey: ""},
	}, "sk-env-1234567890")
	want := "sk-real-1234567890,sk-env-1234567890"
	if strings.Join(keys, ",") != want {
		t.Errorf("真密钥清单不对（占位值/空串不算秘密）：%v", keys)
	}
}
