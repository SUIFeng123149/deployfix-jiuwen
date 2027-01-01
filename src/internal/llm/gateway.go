package llm

import (
	"fmt"
	"strings"
	"sync"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

type ToolCall struct {
	ID              string
	Name            string
	Arguments       string
	ParsedArguments *pyjson.Object
}

type Result struct {
	Content *string
	// ToolCalls 工具调用（顺序 = 供应商给的顺序）。
	ToolCalls []ToolCall
	Provider  string
	Usage     any
}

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
	Tools []any
	// Temperature 采样温度。
	Temperature float64
	Stream      bool
	// OnDelta 逐段文本回调（流式的打字机效果）。
	OnDelta func(string)
}

type Gateway struct {
	// Deps 这一层的注入面（出网原语 / 环境变量 / 时钟 / 闸门）。
	Deps Deps
	// Providers provider 链（按 priority 升序）。
	Providers []ProviderConfig
	// Timeout 单次请求总超时（秒）。
	Timeout float64
	// RetriesPerProvider 同一 provider 内的瞬态重试次数。
	RetriesPerProvider int
	Transport          any
	Cancel             <-chan struct{}

	mu             sync.Mutex
	cursor         int
	failures       map[string]int
	fellBackDirect bool
	noProxy        bool
}

func NewGateway(deps Deps, providers []ProviderConfig, timeout float64, retries int) *Gateway {
	return &Gateway{Deps: deps, Providers: providers, Timeout: timeout,
		RetriesPerProvider: retries, failures: map[string]int{}}
}

func (g *Gateway) Chat(messages []any, opts ChatOptions) (Result, error) {
	if !gateenv.On(g.Deps.GateEnv, EnvAllowNetwork) {
		return Result{}, ErrNetworkGateClosed
	}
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
				g.noProxy = false
				return recovered, nil
			}
		}
		return Result{}, err
	}
	first, err := g.chatChain(messages, opts, false)
	if err == nil {
		return first, nil
	}
	if g.hasProxyEnv() {
		result, fallbackErr := g.chatChain(messages, opts, true)
		if fallbackErr == nil {
			g.noProxy = true
			g.fellBackDirect = true
			return result, nil
		}
		if hasHTTP4xx(fallbackErr) {
			g.noProxy = true
			g.fellBackDirect = true
			return Result{}, fallbackErr
		}
		return Result{}, err
	}
	return Result{}, err
}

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

func (g *Gateway) hasProxyEnv() bool {
	for _, key := range ProxyEnvKeys {
		if g.Deps.Environ(key) != "" {
			return true
		}
	}
	return false
}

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

func hasHTTP4xx(err error) bool {
	message := err.Error()
	for _, code := range []int{400, 401, 402, 403, 404, 422} {
		if strings.Contains(message, fmt.Sprintf("HTTP %d", code)) {
			return true
		}
	}
	return false
}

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

func (g *Gateway) exchange(request Exchange) (Response, error) {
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

func decodeChunk(chunk string) any {
	value, err := pyjson.Decode([]byte(chunk))
	if err != nil {
		return nil
	}
	return value
}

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

func listOrEmpty(value any) []any {
	items, ok := listOf(value)
	if !ok {
		return nil
	}
	return items
}

func usageOrEmpty(value any) any {
	if !truthy(value) {
		return pyjson.NewObject()
	}
	return value
}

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
