package llm

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/pyjson"
)

// EnvAllowNetwork 闸门：真连大模型 / 真探本机 Ollama。
const EnvAllowNetwork = "DEPLOYFIX_LLM_ALLOW_NETWORK"

// APIKeyEnv 是 api_key 为空/占位时的环境变量兜底（key 可以不落盘）。
const APIKeyEnv = "DEPLOYFIX_API_KEY"

// DefaultTimeout 单次请求超时（`[llm].timeout_s` 缺省值，也是 `LLMGateway()` 的默认）。
const DefaultTimeout = 240.0

const DefaultConnectTimeout = 10.0

// DefaultRetriesPerProvider `LLMGateway()` 的默认重试次数（同一 provider 内的瞬态重试）。
const DefaultRetriesPerProvider = 3

const GatewayForConfigRetries = 1

// RetryBackoffBase 瞬态重试的退避基数：`1.5 * (attempt + 1)` 秒。
const RetryBackoffBase = 1.5

const CancelPollInterval = 0.2

const (
	OllamaStatusTimeout        = 3.0
	OllamaStatusConnectTimeout = 2.0
)

const ErrorTextLimit = 300

var PlaceholderKeys = []string{"", "sk-..."}

var ProxyEnvKeys = []string{"http_proxy", "https_proxy", "all_proxy",
	"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"}

var ProxyHintKeys = []string{"https_proxy", "http_proxy", "all_proxy"}

func IsPlaceholderKey(key string) bool {
	for _, item := range PlaceholderKeys {
		if key == item {
			return true
		}
	}
	return false
}

// ── 错误 ────────────────────────────────────────────────────────────────────

var ErrNetworkGateClosed = errors.New(
	"LLM 网关未出网（闸门未开：" + EnvAllowNetwork + "=1 —— 真调大模型 / 真探本机 Ollama 都是真出网，" +
		"默认关着是政策（DECISIONS D49/D51），不随网络模式放开；历史上真探测曾在 mirrored 模式下" +
		"把宿主应用断网，见 docs/go-architecture.md §10.4 第 55 条）")

var ErrCancelled = errors.New("LLM 调用已被用户取消")

type Error struct{ Message string }

func (e *Error) Error() string { return e.Message }

const ExcMask = "<EXC>"

func ExcText(err error) string {
	if err == nil {
		return ""
	}
	return ExcMask + ": " + err.Error()
}

func Retryable(err error) bool {
	message := err.Error()
	for _, code := range []int{400, 401, 402, 403, 404, 422} {
		if strings.Contains(message, fmt.Sprintf("HTTP %d", code)) {
			return false
		}
	}
	return true
}

var externalCalls atomic.Int64

// ExternalCalls 返回生产 HTTP 原语被调用的累计次数（落痕哨兵）。
func ExternalCalls() int64 { return externalCalls.Load() }

func ResetExternalCalls() { externalCalls.Store(0) }

// ── 注入点 ──────────────────────────────────────────────────────────────────

type Exchange struct {
	// Method HTTP 方法（`POST` = chat/completions；`GET` = Ollama `/api/tags`）。
	Method string
	// URL 完整地址（`base_url.rstrip("/") + "/chat/completions"`）。
	URL     string
	Headers *pyjson.Object
	// Body 请求体（保序对象；`GET` 时 nil）。
	Body *pyjson.Object
	// Timeout 总超时（秒）。
	Timeout float64
	// ConnectTimeout 建连超时（秒）。
	ConnectTimeout float64
	// TrustEnv 是否遵守环境代理（`not direct`）。
	TrustEnv bool
	// Stream 是否流式（SSE）。
	Stream bool
	Cancel <-chan struct{}
}

type Response struct {
	// StatusCode HTTP 状态码。
	StatusCode int
	// Text 响应正文（错误分支只取前 `ErrorTextLimit` 个字符）。
	Text string
	JSON any
	// Lines 流式响应的 SSE 行（已去掉行尾换行；非流式为空）。
	Lines      []string
	LinesError error
}

type HTTP interface {
	Do(Exchange) (Response, error)
}

type Deps struct {
	// LoadConfig `config.load_config()`（provider 链 + `[llm].timeout_s` 的来源）。
	LoadConfig func() (map[string]any, error)
	// ConfigPath `config.config_path()`（`/api/v1/llm` 里如实报出去的路径）。
	ConfigPath func() string
	SetAPIKey  func(apiKey, path, provider string) (string, error)
	Environ    func(string) string
	HTTP       HTTP
	Sleep      func(float64)
	GateEnv    func(string) string
}

func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.LoadConfig == nil, "LoadConfig")
	add(d.ConfigPath == nil, "ConfigPath")
	add(d.SetAPIKey == nil, "SetAPIKey")
	add(d.Environ == nil, "Environ")
	add(d.HTTP == nil, "HTTP")
	add(d.Sleep == nil, "Sleep")
	add(d.GateEnv == nil, "GateEnv")
	if len(missing) > 0 {
		panic("llm: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（这一层没有安全兜底：缺 LoadConfig 整条 provider 链为空 = 一切调用都失败、" +
			"缺 HTTP 出网原语静默不可用、缺 GateEnv 闸门判定失效 —— 全是假结论）")
	}
	return d
}

func GateClosedNetwork(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowNetwork)
}

func envOrOS(getenv func(string) string) func(string) string {
	if getenv == nil {
		return os.Getenv
	}
	return getenv
}
