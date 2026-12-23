package llm

import (
	"fmt"
	"strings"
	"sync"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// ToolCall 是一次工具调用（`arguments` 是**原始 JSON 字符串**，由注册中心容错解析）。
type ToolCall struct {
	// ID 供应商给的调用 id（缺 → 空串）。
	ID string
	// Name 工具名（缺 → 空串）。
	Name string
	// Arguments 原始 JSON 字符串（缺/空 → `"{}"`）。
	Arguments string
	// ParsedArguments 解析出的参数字典；**非法 JSON 时留空**（参考实现的口径：不抛）。
	ParsedArguments *pyjson.Object
}

// Result 是一次 chat 调用的结果（对应参考实现的 `LLMResult`）。
type Result struct {
	// Content 正文；**nil = 参考实现的 `None`**（与空串不是同一件事）。
	Content *string
	// ToolCalls 工具调用（顺序 = 供应商给的顺序）。
	ToolCalls []ToolCall
	// Provider `"<name>:<model>"`（**用户可见**，用于"这次是谁答的"）。
	Provider string
	// Usage 供应商给的用量（原样透传；缺 → 空对象）。
	Usage any
}

// ContentOrEmpty 复刻 `result.content or ""`。
func (r Result) ContentOrEmpty() string {
	if r.Content == nil {
		return ""
	}
	return *r.Content
}

// StringOrNil 把"可能是 nil 的字符串"折成 Go 的 `*string`（Python 的 None vs ""）。
func StringOrNil(value any) *string {
	text, ok := value.(string)
	if !ok {
		return nil
	}
	return &text
}

// ChatOptions 是一次 `chat()` 的可选入参。
type ChatOptions struct {
	// Tools 工具定义（原样进请求体；**空 = 不带 `tools` 键**）。
	Tools []any
	// Temperature 采样温度。
	Temperature float64
	// Stream 是否流式（**还要 `OnDelta != nil` 才真走 SSE**：参考实现的条件是两者同时成立）。
	Stream bool
	// OnDelta 逐段文本回调（流式的打字机效果）。
	OnDelta func(string)
}

// Gateway 是同步 OpenAI 兼容网关（对应参考实现的 `LLMGateway`）。
//
// # 代理/直连双路由（v0.8.12 重构，逐字照抄）
//
//   - `TrustEnv=true` 就是"遵守环境代理"，`false` 是"直连"——**不修改全局环境变量**
//     （原实现 `os.environ.pop` 在 Web 多线程下会污染并发请求）；
//   - 首次"代理链失败 → 直连成功"后记忆 `noProxy`：后续调用直连优先，
//     不再每次重复死代理的全链代价；直连失败且环境代理仍在 → 回试代理链（可能恢复），
//     成功则回到代理优先。
//
// **登记在案的差异**：参考实现靠 GIL 保证状态更新的原子性，Go 侧加一把**互斥锁**
// 把整次 `Chat`（含出网）串行化 —— 与 `internal/capabilities.BuildState` 同一条口径。
type Gateway struct {
	// Deps 这一层的注入面（出网原语 / 环境变量 / 时钟 / 闸门）。
	Deps Deps
	// Providers provider 链（按 priority 升序）。
	Providers []ProviderConfig
	// Timeout 单次请求总超时（秒）。
	Timeout float64
	// RetriesPerProvider 同一 provider 内的瞬态重试次数。
	RetriesPerProvider int
	// Transport 参考实现里那个 `httpx.BaseTransport`（Go 侧整层注入了 HTTP，故不参与行为）。
	Transport any
	// Cancel 取消信号（v0.56.109，架构审查 P0-①）；nil = 永不取消。
	//
	// 生产由 `agent.llmChat` 按会话的取消通道装上；金标/准入装配不设它 ⇒ 行为逐字节不变。
	// 「进门查一次、下次重试前再查、在途请求靠 `Cancel` 通道掐掉」三处都读它。
	Cancel <-chan struct{}

	mu             sync.Mutex
	cursor         int
	failures       map[string]int
	fellBackDirect bool
	noProxy        bool
}

// NewGateway 建一个网关（等价 `LLMGateway(providers=…, timeout=…, retries_per_provider=…)`）。
func NewGateway(deps Deps, providers []ProviderConfig, timeout float64, retries int) *Gateway {
	return &Gateway{Deps: deps, Providers: providers, Timeout: timeout,
		RetriesPerProvider: retries, failures: map[string]int{}}
}

// Chat 复刻 `LLMGateway.chat`：`stream=true` + `on_delta` 时逐段回调文本增量。
//
// 流式失败且**尚未产出任何增量**时自动退回非流式（部分 provider 不支持 / 格式不同），
// 保证行为不回退；已经吐字后失败则如实报错（前端已显示内容，不能静默重来）。
//
// # 进门第一件事是查闸门
//
// `DEPLOYFIX_LLM_ALLOW_NETWORK=1` 才真出网。关着时立刻回 `ErrNetworkGateClosed`
// （点名闸门 + §10.4 第 55 条）：**不碰 HTTP 原语、不解析响应、不写盘**，也不返回
// "所有 provider 都失败"那个汇总形状 —— 那是"试过、没成"，而我们一次都没试。
func (g *Gateway) Chat(messages []any, opts ChatOptions) (Result, error) {
	if !gateenv.On(g.Deps.GateEnv, EnvAllowNetwork) {
		return Result{}, ErrNetworkGateClosed
	}
	// v0.56.109（P0-①）：进门先看一次取消 —— 用户在上一次工具调用期间就点了停止时，
	// 不该再白花一次出网（金标里 Cancel == nil ⇒ 这一句恒不命中）。
	if g.cancelled() {
		return Result{}, ErrCancelled
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.noProxy {
		result, err := g.chatChain(messages, opts, true)
		if err == nil {
			return result, nil
		}
		if g.hasProxyEnv() {
			if recovered, err2 := g.chatChain(messages, opts, false); err2 == nil {
				g.noProxy = false // 代理已恢复 → 回到代理优先
				return recovered, nil
			}
		}
		return Result{}, err
	}
	first, err := g.chatChain(messages, opts, false)
	if err == nil {
		return first, nil
	}
	// 双路由回退：环境代理全失败 → 直连再试一遍（网络常横跳，自动适配）。
	if g.hasProxyEnv() {
		result, fallbackErr := g.chatChain(messages, opts, true)
		if fallbackErr == nil {
			g.noProxy = true // 直连可行 → 记忆（不再改动全局环境）
			g.fellBackDirect = true
			return result, nil
		}
		if hasHTTP4xx(fallbackErr) {
			// 直连可达（认证/参数错误 = 网络通了）→ 保持无代理，报直连真实错误。
			g.noProxy = true
			g.fellBackDirect = true
			return Result{}, fallbackErr
		}
		// `raise first_err from fallback_err`：用户看到的是**代理链**那条错误。
		return Result{}, err
	}
	return Result{}, err
}

// chatChain 复刻 `_chat_chain`：按 sticky 顺位遍历 provider，逐条重试，全失败给汇总文案。
func (g *Gateway) chatChain(messages []any, opts ChatOptions, direct bool) (Result, error) {
	if len(g.Providers) == 0 {
		return Result{}, &Error{Message: "未配置任何 LLM provider（运行 deployfix init 并在 [llm.providers] 填写）"}
	}
	failuresText := []string{}
	order := make([]int, 0, len(g.Providers))
	for index := g.cursor; index < len(g.Providers); index++ {
		order = append(order, index)
	}
	for index := 0; index < g.cursor && index < len(g.Providers); index++ {
		order = append(order, index)
	}
	for _, index := range order {
		provider := g.Providers[index]
		for attempt := 0; attempt < g.RetriesPerProvider; attempt++ {
			// v0.56.109（P0-①）：重试之前也看一眼 —— 取消之后不该再开新请求。
			if g.cancelled() {
				return Result{}, ErrCancelled
			}
			result, err := g.chatOnce(provider, messages, opts, direct)
			if err == nil {
				g.cursor = index // sticky：下次从本次成功者开始（原 `idx+1` 是写反的）
				return result, nil
			}
			if Retryable(err) && attempt < g.RetriesPerProvider-1 {
				g.Deps.Sleep(RetryBackoffBase * float64(attempt+1)) // 瞬态重试（1.5s / 3s）
				continue
			}
			failuresText = append(failuresText,
				fmt.Sprintf("%s(%s): %s", provider.Name, provider.Model, ExcText(err)))
			g.failures[provider.Name] = g.failures[provider.Name] + 1
			break
		}
	}
	note := ""
	if g.fellBackDirect {
		note = "（已尝试剥离代理直连仍失败）"
	}
	// 本地模型专项提示：失败的 Ollama provider 附带就绪度探测（秒级、纯本地）。
	for _, provider := range g.Providers {
		if g.failures[provider.Name] > 0 && IsOllamaProvider(provider) {
			if status, err := g.OllamaModelStatus(provider); err == nil && status != "" {
				note += fmt.Sprintf("\n本地模型就绪度 %s(%s): %s",
					provider.Name, provider.Model, status)
			}
		}
	}
	return Result{}, &Error{Message: "所有 LLM provider 均失败：\n" +
		strings.Join(failuresText, "\n") + note + g.proxyHint()}
}

// hasProxyEnv 复刻 `_has_proxy_env`。
func (g *Gateway) hasProxyEnv() bool {
	for _, key := range ProxyEnvKeys {
		if g.Deps.Environ(key) != "" {
			return true
		}
	}
	return false
}

// proxyHint 复刻 `_proxy_hint`：环境存在代理变量但全部失败时给出提示
// （`Connection refused` 常见于代理未启动）。
func (g *Gateway) proxyHint() string {
	proxy := ""
	for _, key := range ProxyHintKeys {
		if value := g.Deps.Environ(key); value != "" {
			proxy = value
			break
		}
	}
	if proxy == "" {
		return ""
	}
	return fmt.Sprintf("\n\n提示：环境存在代理变量 %s——若错误多为 Connection refused，"+
		"说明代理未运行：请启动代理客户端，或 unset http_proxy https_proxy all_proxy 直连重试。",
		pytext.Repr(proxy))
}

// hasHTTP4xx 复刻 `any(f"HTTP {code}" in str(err) for code in (400, 401, …))`。
func hasHTTP4xx(err error) bool {
	message := err.Error()
	for _, code := range []int{400, 401, 402, 403, 404, 422} {
		if strings.Contains(message, fmt.Sprintf("HTTP %d", code)) {
			return true
		}
	}
	return false
}

// chatOnce 复刻 `_chat_once`：一次非流式请求（流式先行 + 未吐字时退回）。
func (g *Gateway) chatOnce(provider ProviderConfig, messages []any, opts ChatOptions,
	direct bool) (Result, error) {
	if opts.Stream && opts.OnDelta != nil {
		emitted := false
		emit := func(text string) {
			emitted = true
			opts.OnDelta(text)
		}
		result, err := g.chatOnceStream(provider, messages, opts, direct, emit)
		if err == nil {
			return result, nil
		}
		if emitted {
			return Result{}, err // 已吐字：不能静默重来（前端已显示）
		}
		// 未收到任何增量 → 退回非流式（provider 不支持 stream / 格式不同）
	}
	headers, body := g.requestParts(provider, messages, opts, false)
	url := strings.TrimRight(provider.BaseURL, "/") + "/chat/completions"
	response, err := g.exchange(Exchange{Method: "POST", URL: url, Headers: headers, Body: body,
		Timeout: g.Timeout, ConnectTimeout: DefaultConnectTimeout,
		TrustEnv: !direct, Stream: false})
	if err != nil {
		return Result{}, err
	}
	if response.StatusCode >= 400 {
		return Result{}, &Error{Message: fmt.Sprintf("HTTP %d: %s",
			response.StatusCode, pytext.TruncateRunes(response.Text, ErrorTextLimit))}
	}
	data, _ := mapOf(response.JSON)
	choice := firstOf(data["choices"])
	message, _ := mapOf(choice["message"])
	return Result{
		Content:   StringOrNil(message["content"]),
		ToolCalls: ParseToolCalls(listOrEmpty(message["tool_calls"])),
		Provider:  provider.Name + ":" + provider.Model,
		Usage:     usageOrEmpty(data["usage"]),
	}, nil
}

// chatOnceStream 复刻 `_chat_once_stream`：OpenAI 兼容的 SSE 流式调用 —— 逐段回调 content，
// 按 `index` 拼接 `tool_calls` 分片。
func (g *Gateway) chatOnceStream(provider ProviderConfig, messages []any, opts ChatOptions,
	direct bool, onDelta func(string)) (Result, error) {
	headers, body := g.requestParts(provider, messages, opts, true)
	url := strings.TrimRight(provider.BaseURL, "/") + "/chat/completions"
	response, err := g.exchange(Exchange{Method: "POST", URL: url, Headers: headers, Body: body,
		Timeout: g.Timeout, ConnectTimeout: DefaultConnectTimeout,
		TrustEnv: !direct, Stream: true})
	if err != nil {
		return Result{}, err
	}
	if response.StatusCode >= 400 {
		return Result{}, &Error{Message: fmt.Sprintf("HTTP %d: %s",
			response.StatusCode, pytext.TruncateRunes(response.Text, ErrorTextLimit))}
	}
	pieces := []string{}
	fragments := map[int]*pyjson.Object{}
	usage := any(pyjson.NewObject())
	done := false
	for _, line := range response.Lines {
		if line == "" || !strings.HasPrefix(line, "data:") {
			continue
		}
		chunk := strings.TrimSpace(line[5:])
		if chunk == "[DONE]" {
			done = true
			break
		}
		data, _ := mapOf(decodeChunk(chunk))
		if data == nil {
			continue
		}
		if truthy(data["usage"]) {
			usage = data["usage"]
		}
		for _, rawChoice := range listOrEmpty(data["choices"]) {
			choice, _ := mapOf(rawChoice)
			delta, _ := mapOf(choice["delta"])
			if piece, ok := delta["content"].(string); ok && piece != "" {
				pieces = append(pieces, piece)
				onDelta(piece)
			}
			for _, rawFragment := range listOrEmpty(delta["tool_calls"]) {
				fragment, _ := mapOf(rawFragment)
				index := 0
				if parsed, ok := intValue(fragment["index"]); ok {
					index = parsed
				}
				slot, has := fragments[index]
				if !has {
					slot = pyjson.NewObjectFrom(
						pyjson.F("id", ""), pyjson.F("name", ""), pyjson.F("arguments", ""))
					fragments[index] = slot
				}
				if id, ok := fragment["id"].(string); ok && id != "" {
					slot.Set("id", id)
				}
				function, _ := mapOf(fragment["function"])
				if name, ok := function["name"].(string); ok && name != "" {
					slot.Set("name", name)
				}
				if arguments, ok := function["arguments"].(string); ok && arguments != "" {
					previous, _ := slot.Get("arguments")
					slot.Set("arguments", pyStr(previous)+arguments)
				}
			}
		}
	}
	rawCalls := []any{}
	for _, index := range sortedKeys(fragments) {
		slot := fragments[index]
		id, _ := slot.Get("id")
		name, _ := slot.Get("name")
		arguments, _ := slot.Get("arguments")
		if pyStr(arguments) == "" {
			arguments = "{}"
		}
		rawCalls = append(rawCalls, pyjson.NewObjectFrom(
			pyjson.F("id", pyStr(id)),
			pyjson.F("function", pyjson.NewObjectFrom(
				pyjson.F("name", pyStr(name)), pyjson.F("arguments", arguments)))))
	}
	var content *string
	if len(pieces) > 0 {
		joined := strings.Join(pieces, "")
		content = &joined
	}
	// 流读到一半断了：已吐出去的字照常算数，读完再如实报错
	// （`[DONE]` 已经正常收尾的话就忽略它 —— 参考实现 `break` 之后不会再迭代）。
	if response.LinesError != nil && !done {
		return Result{}, response.LinesError
	}
	return Result{
		Content:   content,
		ToolCalls: ParseToolCalls(rawCalls),
		Provider:  provider.Name + ":" + provider.Model,
		Usage:     usage,
	}, nil
}

// requestParts 拼出请求头与请求体（非流式与流式**各拼一次**，与参考实现一致）。
func (g *Gateway) requestParts(provider ProviderConfig, messages []any, opts ChatOptions,
	stream bool) (*pyjson.Object, *pyjson.Object) {
	apiKey := provider.APIKey
	if IsPlaceholderKey(apiKey) {
		apiKey = g.Deps.Environ(APIKeyEnv) // 环境变量兜底，key 可不落盘
	}
	headers := pyjson.NewObjectFrom(pyjson.F("Content-Type", "application/json"))
	if apiKey != "" {
		headers.Set("Authorization", "Bearer "+apiKey)
	}
	body := pyjson.NewObjectFrom(
		pyjson.F("model", provider.Model),
		pyjson.F("messages", messages),
		pyjson.F("temperature", opts.Temperature))
	if len(opts.Tools) > 0 {
		body.Set("tools", opts.Tools)
	}
	if stream {
		body.Set("stream", true)
		// 拿 usage；不支持则回退非流式。
		body.Set("stream_options", pyjson.NewObjectFrom(pyjson.F("include_usage", true)))
	}
	return headers, body
}

// exchange 是"出网"的**唯一**出口：碰原语就记一次落痕（闸门被绕开的观测点）。
func (g *Gateway) exchange(request Exchange) (Response, error) {
	// v0.56.109（P0-①）：把取消通道带进这一次交换 —— 生产侧 `systemHTTP.Do` 用它做
	// `context.WithCancel` + 轮询，于是"在途的那次 HTTP"能被掐掉；金标里 Cancel == nil。
	request.Cancel = g.Cancel
	externalCalls.Add(1)
	response, err := g.Deps.HTTP.Do(request)
	if err != nil {
		return Response{}, err
	}
	return response, nil
}

// cancelled 读一次取消信号（nil 通道 = 永不取消）。
func (g *Gateway) cancelled() bool {
	if g.Cancel == nil {
		return false
	}
	select {
	case <-g.Cancel:
		return true
	default:
		return false
	}
}

// ParseToolCalls 复刻 `_parse_tool_calls`：把 OpenAI 格式的 tool_calls 解析成 ToolCall
// （`arguments` 非法 JSON 时留空字典）。
func ParseToolCalls(rawCalls []any) []ToolCall {
	calls := []ToolCall{}
	for _, raw := range rawCalls {
		call, _ := mapOf(raw)
		function, _ := mapOf(call["function"])
		arguments := "{}"
		if text, ok := function["arguments"].(string); ok && text != "" {
			arguments = text
		}
		parsed := pyjson.NewObject()
		if value, err := pyjson.Decode([]byte(arguments)); err == nil {
			if object, ok := value.(*pyjson.Object); ok {
				parsed = object
			}
		}
		id, _ := call["id"].(string)
		name, _ := function["name"].(string)
		calls = append(calls, ToolCall{ID: id, Name: name, Arguments: arguments,
			ParsedArguments: parsed})
	}
	return calls
}

// decodeChunk 复刻流式里那一次 `json.loads(chunk)`：坏 JSON 返回 nil（**跳过这一行**）。
func decodeChunk(chunk string) any {
	value, err := pyjson.Decode([]byte(chunk))
	if err != nil {
		return nil
	}
	return value
}

// firstOf 复刻 `(x or [{}])[0]`：空/缺失 → 空对象。
func firstOf(value any) map[string]any {
	items, ok := listOf(value)
	if !ok || len(items) == 0 {
		return map[string]any{}
	}
	first, _ := mapOf(items[0])
	if first == nil {
		return map[string]any{}
	}
	return first
}

// listOrEmpty 复刻 `x or []`（**非切片一律当空**：参考实现里 `for … in` 会抛，真数据不会）。
func listOrEmpty(value any) []any {
	items, ok := listOf(value)
	if !ok {
		return nil
	}
	return items
}

// usageOrEmpty 复刻 `data.get("usage") or {}`。
func usageOrEmpty(value any) any {
	if !truthy(value) {
		return pyjson.NewObject()
	}
	return value
}

// sortedKeys 按键升序（参考实现 `sorted(fragments.items())`）。
func sortedKeys[T any](source map[int]T) []int {
	keys := make([]int, 0, len(source))
	for key := range source {
		keys = append(keys, key)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}

// truncateRunes 复刻 Python 的 `s[:n]`（按**字符**切，不是字节）——
// 直接用 `pytext.TruncateRunes`（同一条语义只写一份）。

// pyRepr 用 `pytext.Repr`（`repr(str)` 的同一份实现，见 `internal/pytext`）。
