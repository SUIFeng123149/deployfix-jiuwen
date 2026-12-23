// Package llm 是「LLM 网关 + 提示词」那一层（**行为等价**迁移自
// `src/deployfix/llm/gateway.py` 402 行 + `llm/prompts.py` 227 行）。
//
// 一句话：把"[llm.providers] 里那串 provider"变成"一次能用的 chat 调用" ——
// OpenAI 兼容协议、按 `priority` 顺序试、失败自动降级下一个、成功后**记忆顺位**（sticky）、
// 代理/直连**双路由**回退、流式（SSE）逐段回调；全失败时抛出**用户能照着修**的汇总文案。
//
// # 它是三个地方的地基
//
//   - `/api/v1/llm`（配置现状，**永不回显完整 key**）与 `POST /api/v1/llm/key`
//     （写 key，落 `config.toml`；`internal/config.SetLLMAPIKey`）；
//   - `internal/intake` 那两处"响亮登记的未迁移"里的 `Gateway`
//     （`generate_with_llm` 的兜底生成 —— 见 `intake.System`）；
//   - 引擎的 Agent 循环（P3），以及 `deployfix doctor` 的 verify 那一步
//     （`POST /api/v1/llm/verify` 仍是未接线：它要**真连** provider，见 http 金标的
//     `known_uncovered`）。
//
// # 本包搬了什么、没搬什么（诚实登记）
//
// **搬完了**：`ProviderConfig` / `ToolCall` / `LLMResult`、`_parse_tool_calls`、
// `_providers_from_config`、`gateway_for_config`、`is_ollama_provider`、
// `ollama_model_status`、`LLMGateway`（`chat` / `_chat_chain` / `_chat_once` /
// `_chat_once_stream` / `_retryable` / `_proxy_hint` / `_has_proxy_env`）、
// `_PLACEHOLDER_KEYS` / `_PROXY_ENV_KEYS` / `_PROXY_HINT_KEYS`、
// `prompts.SYSTEM_PROMPT_V1` / `SYSTEM_PROMPT_UP` / `build_context_message`。
//
// **没搬的（登记给下一轮）**：`deployfix doctor` 的 `run()`（`POST /api/v1/llm/verify`
// 要它；那是"真连 provider 的健康检查"，与 Agent 循环同一批）——
// **没有任何静默返回成功值的桩**：那个端点这一轮压根不注册（404），不假装成功。
//
// # 一条安全闸门（用户明令，违反 = 这一轮白干）
//
// 这台机器的 WSL 网络模式见 `DECISIONS` D51（2026-09-19 那次事故当时是 mirrored；2026-09-22 用户已切 NAT）：真出网（真调大模型 / 真流式 / 真探本机 Ollama）
// 把 DSH Desktop 宿主应用打断过网（docs §10.4 第 55 条，代价是重启电脑）。所以本层
// **每一条**会碰网络的路径都挂**显式闸门**，默认关着：
//
//	DEPLOYFIX_LLM_ALLOW_NETWORK=1   真连大模型 / 真探本机 Ollama
//
// 闸门关着时 `Chat` / `OllamaModelStatus` **进门第一步**就返回 `ErrNetworkGateClosed`
// （点名闸门 + 第 55 条）：**不碰 HTTP 原语、不解析响应、不写盘**，也**不返回**参考实现里
// "所有 provider 都试过、都失败了"那个 `LLMError` 汇总 —— 那是"试过、没成"，而我们
// **一次都没试**（两者在用户那里必须分得开，§10.4 第 55 / 72 条）。
// 只读配置 / 只读环境变量（`Status`）**不挂闸门**。
//
// # 生产装配
//
// `System(SystemOptions)` 一处集中装配（照 `internal/capabilities` / `internal/toolchain`
// 的模式），7 个注入点由 `Deps.Require()` **逐个点名**：缺哪个 panic 哪个。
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

// ── 常量（都是参考实现里写死的产品行为，逐字照抄）──────────────────────────────

// EnvAllowNetwork 闸门：真连大模型 / 真探本机 Ollama。
const EnvAllowNetwork = "DEPLOYFIX_LLM_ALLOW_NETWORK"

// APIKeyEnv 是 api_key 为空/占位时的环境变量兜底（key 可以不落盘）。
const APIKeyEnv = "DEPLOYFIX_API_KEY"

// DefaultTimeout 单次请求超时（`[llm].timeout_s` 缺省值，也是 `LLMGateway()` 的默认）。
const DefaultTimeout = 240.0

// DefaultConnectTimeout 建连超时（参考实现写死 `connect=10.0`）。
const DefaultConnectTimeout = 10.0

// DefaultRetriesPerProvider `LLMGateway()` 的默认重试次数（同一 provider 内的瞬态重试）。
const DefaultRetriesPerProvider = 3

// GatewayForConfigRetries `gateway_for_config()` 的默认重试次数（**与上一条故意不同**）。
const GatewayForConfigRetries = 1

// RetryBackoffBase 瞬态重试的退避基数：`1.5 * (attempt + 1)` 秒。
const RetryBackoffBase = 1.5

// CancelPollInterval 是"被取消了吗"的轮询间隔（秒）。
//
// v0.56.109（架构审查 P0-①）：用户点「停止」之后，最坏要等满 `DefaultTimeout`（240s）×
// 重试次数才轮得到主循环去查取消 —— 期间界面上什么都不动。这里用一个 200ms 的轮询把
// **在途的那次 HTTP 请求**掐掉，于是取消的感知延迟压到 200ms 量级。
// 取 200ms 是因为它既远小于人眼可感知的"卡住"，又不会让轮询本身成为负担。
const CancelPollInterval = 0.2

// OllamaStatusTimeout / OllamaStatusConnectTimeout 是 Ollama 就绪度探测的超时
// （参考实现：`httpx.Timeout(3.0, connect=2.0)`；秒级、纯本地）。
const (
	OllamaStatusTimeout        = 3.0
	OllamaStatusConnectTimeout = 2.0
)

// ErrorTextLimit 是 HTTP 错误详情的截断长度（`resp.text[:300]`，**按字符**切）。
const ErrorTextLimit = 300

// PlaceholderKeys 是"占位 key"（`config.toml` 模板里的示例值）：识别到占位就尝试
// 环境变量兜底。**`""` 也是占位** —— 没配 key 与配了示例 key 走同一条兜底。
var PlaceholderKeys = []string{"", "sk-..."}

// ProxyEnvKeys 是"环境里有没有代理"的检测口径（小写与大写是**两个不同变量**，Linux 上）。
var ProxyEnvKeys = []string{"http_proxy", "https_proxy", "all_proxy",
	"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"}

// ProxyHintKeys 是提示文案里展示的代理值：按 https → http → all 优先级取第一个非空
// （**只看小写字面量** —— 与 `_PROXY_ENV_KEYS` 的检测口径一致）。
var ProxyHintKeys = []string{"https_proxy", "http_proxy", "all_proxy"}

// IsPlaceholderKey 复刻 `key in _PLACEHOLDER_KEYS`。
func IsPlaceholderKey(key string) bool {
	for _, item := range PlaceholderKeys {
		if key == item {
			return true
		}
	}
	return false
}

// ── 错误 ────────────────────────────────────────────────────────────────────

// ErrNetworkGateClosed 闸门关着时 `Chat` / `OllamaModelStatus` 交回的 error。
//
// 它**不是**"所有 provider 都失败"（参考实现里那条汇总 `LLMError`）：那是"试过、没成"，
// 而这里**一次都没试**。两者在用户那里必须分得开（docs §10.4 第 55 / 72 条）。
var ErrNetworkGateClosed = errors.New(
	"LLM 网关未出网（闸门未开：" + EnvAllowNetwork + "=1 —— 真调大模型 / 真探本机 Ollama 都是真出网，" +
		"默认关着是政策（DECISIONS D49/D51），不随网络模式放开；历史上真探测曾在 mirrored 模式下" +
		"把宿主应用断网，见 docs/go-architecture.md §10.4 第 55 条）")

// ErrCancelled 是"这次调用被用户取消了"（v0.56.109，架构审查 P0-①）。
//
// 它必须与 `ErrNetworkGateClosed` 和"所有 provider 都失败"都分得开：后两者是**失败**，
// 这一条是**用户要求停下**。主循环据此走取消出口（转人工 / CANCELLED），而不是记一次
// LLM 故障再退避重试。
var ErrCancelled = errors.New("LLM 调用已被用户取消")

// Error 是"LLM 调用失败"这一类（对应参考实现的 `LLMError`）。
//
// 迁移口径：参考实现里 `LLMError` 的**类名**会出现在用户看到的汇总文案里
// （`api(fast-1): LLMError: HTTP 503: …`）—— 但类名属实现细节（docs §10.2），
// Go 侧一律用 `ExcText` 折成 `<EXC>: <消息>`（与 `internal/toolchain` 同一条口径，
// 金标里冻的就是这个记号）。
type Error struct{ Message string }

func (e *Error) Error() string { return e.Message }

// ExcMask 是 Python 异常**类名**的掩码记号（docs §10.2：两侧异常体系不同，类名属实现细节）。
const ExcMask = "<EXC>"

// ExcText 把一条 error 折成"用户看到的那一句"（`<EXC>: <消息>`）。
func ExcText(err error) string {
	if err == nil {
		return ""
	}
	return ExcMask + ": " + err.Error()
}

// Retryable 复刻 `_retryable`：4xx（认证/参数）重试无意义；其余（连接/超时/5xx/429）可重试。
//
// 判据是**错误消息里有没有 `HTTP <code>`** —— 那是参考实现的口径（不是状态码对象），
// 照抄（§10.4 第 60 条：判据本身也是契约）。
func Retryable(err error) bool {
	message := err.Error()
	for _, code := range []int{400, 401, 402, 403, 404, 422} {
		if strings.Contains(message, fmt.Sprintf("HTTP %d", code)) {
			return false
		}
	}
	return true
}

// ── 落痕哨兵 ────────────────────────────────────────────────────────────────
//
// 生产装配下 HTTP 原语被调用了几次。闸门关着时它必须恒为 0 —— 这是"闸门被绕开"这件事
// 在单测里的**唯一观测点**（单测拿不到"真的出网了没有"，但拿得到"碰没碰那个原语"）。
var externalCalls atomic.Int64

// ExternalCalls 返回生产 HTTP 原语被调用的累计次数（落痕哨兵）。
func ExternalCalls() int64 { return externalCalls.Load() }

// ResetExternalCalls 把落痕哨兵清零（单测/验收用；生产代码不调它）。
func ResetExternalCalls() { externalCalls.Store(0) }

// ── 注入点 ──────────────────────────────────────────────────────────────────

// Exchange 是**一次** OpenAI 兼容的 HTTP 交换（chat/completions 或 Ollama `/api/tags`）。
//
// 它是本层唯一的"出网"原语，记的是"发出去的那一份"：
// method / url / headers / body / 超时 / 是否遵守环境代理 / 是否流式。
// 于是"直连回退时 `trust_env` 翻转""重试了几次""按什么顺序试了哪条路由"都进契约
// （docs §10.4 第 87 条：注入面要能回答"它读/写了这台机器的什么"）。
type Exchange struct {
	// Method HTTP 方法（`POST` = chat/completions；`GET` = Ollama `/api/tags`）。
	Method string
	// URL 完整地址（`base_url.rstrip("/") + "/chat/completions"`）。
	URL string
	// Headers 请求头（**保序**：Content-Type 在前，Authorization 在后）。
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
	// Cancel 取消信号（v0.56.109，架构审查 P0-①）；nil = 永不取消。
	//
	// ⚠ **不参与金标比对**：`golden_test.go` 里假件的 `Do` 逐字段拼 `record`，本字段不在
	// 那几张表里 —— 加它不会改任何一条 `llm` 金标的字节。
	Cancel <-chan struct{}
}

// Response 是**一次**交换的结果。
type Response struct {
	// StatusCode HTTP 状态码。
	StatusCode int
	// Text 响应正文（错误分支只取前 `ErrorTextLimit` 个字符）。
	Text string
	// JSON 解析好的响应体（`json.loads` 语义：对象是**保序对象**；状态码 >= 400 时为 nil）。
	JSON any
	// Lines 流式响应的 SSE 行（已去掉行尾换行；非流式为空）。
	Lines []string
	// LinesError 是"流式读到一半断了"（对应参考实现里 `iter_lines()` 抛异常）。
	//
	// 已送出的 `Lines` 照常处理（**该吐的字先吐出去**），处理完再把这个 error 交出去 ——
	// 于是"已经吐字后失败"与"一个增量都没吐就失败"是两条**不同**的路径：
	// 前者不许静默退回非流式重来（前端已经显示了半截内容）。
	LinesError error
}

// HTTP 是"发一次 HTTP 请求"的注入点（参考实现里的 `httpx.Client`）。
type HTTP interface {
	Do(Exchange) (Response, error)
}

// Deps 是这一层的注入面（对应参考实现里那些"读/写机器"的模块级名字）。
type Deps struct {
	// LoadConfig `config.load_config()`（provider 链 + `[llm].timeout_s` 的来源）。
	LoadConfig func() (map[string]any, error)
	// ConfigPath `config.config_path()`（`/api/v1/llm` 里如实报出去的路径）。
	ConfigPath func() string
	// SetAPIKey `config.set_llm_api_key(key, provider_name=…)`（**写**配置文件）。
	SetAPIKey func(apiKey, path, provider string) (string, error)
	// Environ 环境变量（代理检测 / 提示 / `DEPLOYFIX_API_KEY` 兜底，§10.4 第 67 条）。
	Environ func(string) string
	// HTTP 出网原语（**只在闸门开着时**才会被调到）。
	HTTP HTTP
	// Sleep 瞬态重试的退避（生产 = `time.Sleep`；金标注入假时钟）。
	Sleep func(float64)
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以只跑关着的那条路）。
	GateEnv func(string) string
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空：Go 里"值为 nil 的函数/接口"
// 装箱进接口后**不等于 nil**（类型有了），那样整张清单会静默失效
// （docs §10.4 第 69 / 80 条，能力表与工具链那两批都踩过）。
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

// GateClosedNetwork 如实回答"出网闸门是不是关着"（验收程序 / 诊断用它说明结论来源）。
func GateClosedNetwork(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowNetwork)
}

// envOrOS 生产用的 GateEnv（`nil` → `os.Getenv`）。
func envOrOS(getenv func(string) string) func(string) string {
	if getenv == nil {
		return os.Getenv
	}
	return getenv
}
