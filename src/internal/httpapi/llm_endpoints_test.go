package httpapi_test

// 用户第 3 条：三条新路由的**协议面**（请求体校验 + 参数怎么交给业务层 + 错误映射）。
//
// 判据本体在 `internal/llm`（预设表 / 闸门 / 形状解析）与 `internal/web`（选谁、带哪把钥匙、
// 结论怎么折）；这一层只判"路由开着、字段收得对、错误形状对"。

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/pyjson"
)

type llmCall struct {
	presets int
	models  []string
	verify  []string
	failure error
	payload any
}

func llmHandler(t *testing.T, call *llmCall) returner {
	t.Helper()
	return func(method string, path string, body string) *httptest.ResponseRecorder {
		handler := httpapi.New(httpapi.Deps{
			Version: "0.0.0-test",
			Token:   func() string { return "tok" },
			LLMPresets: func() any {
				call.presets++
				if call.failure != nil {
					return nil
				}
				return pyjson.NewObjectFrom(
					pyjson.F("presets", []any{pyjson.NewObjectFrom(pyjson.F("id", "deepseek"))}),
					pyjson.F("default", "deepseek"),
				)
			},
			LLMModels: func(provider string, baseURL string, apiKey string) (any, error) {
				call.models = []string{provider, baseURL, apiKey}
				if call.failure != nil {
					return nil, call.failure
				}
				return pyjson.NewObjectFrom(
					pyjson.F("ok", true),
					pyjson.F("provider", provider),
					pyjson.F("base_url", baseURL),
					pyjson.F("models", []any{"m1", "m2"}),
					pyjson.F("count", 2),
					pyjson.F("gate_closed", false),
					pyjson.F("detail", "已取到 2 个模型"),
				), nil
			},
			LLMVerify: func(provider string) (any, error) {
				call.verify = append(call.verify, provider)
				if call.failure != nil {
					return nil, call.failure
				}
				return pyjson.NewObjectFrom(
					pyjson.F("ok", true),
					pyjson.F("provider", "api"),
					pyjson.F("model", "m"),
					pyjson.F("ms", 12),
					pyjson.F("detail", "OK"),
					pyjson.F("results", []any{}),
				), nil
			},
		}).Handler()
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("X-DeployFix-Token", "tok")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
}

func TestLLMPresetsEndpointServesTheTable(t *testing.T) {
	call := &llmCall{}
	get := llmHandler(t, call)
	recorder := get("GET", "/api/v1/llm/presets", "")
	if recorder.Code != 200 {
		t.Fatalf("GET /api/v1/llm/presets 应当 200，实际 %d：%s",
			recorder.Code, recorder.Body.String())
	}
	if call.presets != 1 {
		t.Errorf("钩子应当被调到一次，实际 %d", call.presets)
	}
	if !strings.Contains(recorder.Body.String(), `"id":"deepseek"`) {
		t.Errorf("响应体里应当有预设表：%s", recorder.Body.String())
	}
}

func TestLLMModelsEndpointValidatesAndPassesTheBody(t *testing.T) {
	call := &llmCall{}
	post := llmHandler(t, call)
	recorder := post("POST", "/api/v1/llm/models",
		`{"provider":"deepseek","base_url":"https://api.deepseek.com/v1","api_key":"sk-typed"}`)
	if recorder.Code != 200 {
		t.Fatalf("正常一路应当 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	if strings.Join(call.models, "|") != "deepseek|https://api.deepseek.com/v1|sk-typed" {
		t.Errorf("钩子收到的三个参数不对：%v", call.models)
	}
	if !strings.Contains(recorder.Body.String(), `"count":2`) {
		t.Errorf("响应体应当是业务层那份：%s", recorder.Body.String())
	}
	// 空 body 合法：回去问已配置的第一条 provider（钩子收到三个空串）。
	call.models = nil
	if code := post("POST", "/api/v1/llm/models", "").Code; code != 200 {
		t.Errorf("空 body 应当仍然 200（回去问已配置的那条），实际 %d", code)
	}
	if strings.Join(call.models, "|") != "||" {
		t.Errorf("空 body 时三个参数都该是空串：%v", call.models)
	}
	// 类型不对 → 422（与 `POST /api/v1/llm/key` 同一套 pydantic 形状）。
	for _, body := range []string{`{"provider":123}`, `{"base_url":[]}`, `{"api_key":{}}`} {
		recorder := post("POST", "/api/v1/llm/models", body)
		if recorder.Code != 422 || !strings.Contains(recorder.Body.String(), `"type":"string_type"`) {
			t.Errorf("body=%s 应当回 422 string_type，实际 %d：%s",
				body, recorder.Code, recorder.Body.String())
		}
	}
}

func TestLLMVerifyEndpointIsRegisteredAndValidates(t *testing.T) {
	call := &llmCall{}
	post := llmHandler(t, call)
	recorder := post("POST", "/api/v1/llm/verify", `{"provider":"api"}`)
	if recorder.Code != 200 {
		t.Fatalf("POST /api/v1/llm/verify 应当 200（**补迁移**：这条以前必然 404），实际 %d：%s",
			recorder.Code, recorder.Body.String())
	}
	if len(call.verify) != 1 || call.verify[0] != "api" {
		t.Errorf("provider 没交到业务层：%v", call.verify)
	}
	for _, anchor := range []string{`"ok":true`, `"provider":"api"`, `"ms":12`, `"results":[]`} {
		if !strings.Contains(recorder.Body.String(), anchor) {
			t.Errorf("响应体缺 %s：%s", anchor, recorder.Body.String())
		}
	}
	// 空 body（界面「测试连接」传的就是 `{}` / 空）也要能用 = 全部 provider。
	if code := post("POST", "/api/v1/llm/verify", "{}").Code; code != 200 {
		t.Errorf("空对象 body 应当 200，实际 %d", code)
	}
	if got := call.verify[len(call.verify)-1]; got != "" {
		t.Errorf("缺 provider 时应当传空串（= 全部），实际 %q", got)
	}
	if code := post("POST", "/api/v1/llm/verify", `{"provider":5}`).Code; code != 422 {
		t.Errorf("provider 类型不对应当 422，实际 %d", code)
	}
}

func TestLLMModelsAndVerifyMapBusinessFailuresTo500(t *testing.T) {
	call := &llmCall{failure: errors.New("boom")}
	post := llmHandler(t, call)
	for _, path := range []string{"/api/v1/llm/models", "/api/v1/llm/verify"} {
		recorder := post("POST", path, "{}")
		if recorder.Code != 500 {
			t.Errorf("%s 遇到业务失败应当 500，实际 %d：%s",
				path, recorder.Code, recorder.Body.String())
		}
		if !strings.Contains(recorder.Body.String(), `"error"`) {
			t.Errorf("%s 的 500 必须走标准错误形状：%s", path, recorder.Body.String())
		}
	}
}
