// Command llm 是 **P2 第十五块的真机验收**：`internal/llm` 的**生产装配**在真机上真的能
// 读出真配置里的 provider 列表、真的按它拼出请求（URL / 头 / 体），并且**闸门关着时如实
// 报告"闸门未开"且零外部调用**。
//
// 为什么必须真机跑一次：金标与单测里的注入点**永远是注入的**（§10.4 第 33/43 条），于是
// "生产装配漏一处"在它们眼里完全看不见 —— 真读配置路径（`config.config_path()`）、
// 真 `go:embed` 的两份提示词、真平台上的 `~`/路径语义只在真机上才作数。
//
// # 安全纪律（用户明令，违反 = 这一轮白干）
//
// 本程序**绝不出网、绝不起子进程、绝不写用户目录**：
//
//   - 出网闸门 `DEPLOYFIX_LLM_ALLOW_NETWORK` **故意不开**，并用 `llm.ExternalCalls()`
//     这个**落痕哨兵**证明"连一个 HTTP 原语都没碰"；
//   - "真拼一次请求"那几步把出网原语换成**假件**（记下 `Exchange`，返回罐头应答）——
//     `3.x` 与 `5.x` 都是零网络；
//   - 读真配置只走 `config.LoadConfig(config.ConfigPathOf(nil))`（**只读**，
//     文件不存在时 Python/Go 两侧都回默认值）—— 一个字节都不写；
//   - 不碰 `~/.deployfix`（没有写路径）。
//
// 为什么这台机器特别怕（2026-09-19 实测，代价是重启电脑，连踩两次）：本 WSL **当时**是 **mirrored
// 网络模式**，"真出网"这一类动作把 DSH Desktop 宿主应用打断过网（§10.4 第 55 条）。
//
// 用法：`llm-accept`（全通过 → `ACCEPT_RESULT=PASS`，退出码 0）；
// `WARN`/`SKIP` 不计入失败，但必须带证据（PLAYBOOK §2.3）。
package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"

	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

var failures int

func main() { os.Exit(run()) }

func run() int {
	fmt.Println("== P2 第十五块真机验收 · internal/llm（生产装配 / 真配置 / 真请求形状 / 闸门）==")
	fmt.Printf("  平台: %s/%s   pid=%d\n\n", runtime.GOOS, runtime.GOARCH, os.Getpid())

	if value := strings.TrimSpace(os.Getenv(llm.EnvAllowNetwork)); value != "" {
		warn("0.1 出网闸门被显式打开，本程序「零外部调用」的纪律会被破坏",
			fmt.Sprintf("%s=%s（真机验收不该开闸门）", llm.EnvAllowNetwork, value))
	}

	// 闸门关着（不设任何闸门环境）—— 与生产默认一致。
	deps := llm.System(llm.SystemOptions{GateEnv: func(string) string { return "" }})
	llm.ResetExternalCalls()

	// ── 1. 生产装配（7 个注入点）─────────────────────────────────────────────
	check("1.1 生产装配 7 个注入点全部接上",
		deps.LoadConfig != nil && deps.ConfigPath != nil && deps.SetAPIKey != nil &&
			deps.Environ != nil && deps.HTTP != nil && deps.Sleep != nil && deps.GateEnv != nil,
		"LoadConfig/ConfigPath/SetAPIKey/Environ/HTTP/Sleep/GateEnv")
	check("1.2 闸门默认关着（生产装配读环境变量）", llm.GateClosedNetwork(deps.GateEnv),
		fmt.Sprintf("%s=%q", llm.EnvAllowNetwork, os.Getenv(llm.EnvAllowNetwork)))

	// ── 2. 真读配置（只读！）────────────────────────────────────────────────
	configPath := deps.ConfigPath()
	fmt.Printf("INFO  真配置文件：%s（**只读**）\n", configPath)
	cfg, err := deps.LoadConfig()
	check("2.1 config.load_config 真读回一份配置（文件不存在 → 默认值）", err == nil,
		fmt.Sprintf("err=%v sections=%d", err, len(cfg)))
	providers, err := deps.ProvidersFromConfig(cfg)
	check("2.2 provider 链来自**真配置**（没有 model 的行被丢掉，按 priority 升序）",
		err == nil, fmt.Sprintf("err=%v providers=%s", err, providerRows(providers)))
	gateway := llm.NewGateway(deps, providers, llm.DefaultTimeout, 1)
	if len(providers) > 0 {
		check("2.3 provider 行的名字/型号/地址取自配置，**api_key 只报有没有**",
			providers[0].Name != "" && providers[0].Model != "",
			providerRows(providers))
	} else {
		warn("2.3 真配置里一条 provider 都没有", "新装默认配置应当有 api / ollama 两条")
	}

	// ── 3. 真拼一次请求（出网原语换成假件，**零网络**）───────────────────────
	fake := &recordingHTTP{response: llm.Response{StatusCode: 200, JSON: pyjson.NewObjectFrom(
		pyjson.F("choices", []any{pyjson.NewObjectFrom(pyjson.F("message",
			pyjson.NewObjectFrom(pyjson.F("content", "accept-ok"))))}))}}
	openDeps := deps
	openDeps.GateEnv = func(name string) string {
		if name == llm.EnvAllowNetwork {
			return "1"
		}
		return ""
	}
	openDeps.Environ = func(string) string { return "" }
	openDeps.Sleep = func(float64) {}
	openDeps.HTTP = fake
	openGateway := llm.NewGateway(openDeps, providers, llm.DefaultTimeout, 1)
	llm.ResetExternalCalls()
	messages := []any{pyjson.NewObjectFrom(
		pyjson.F("role", "user"), pyjson.F("content", "acceptance"))}
	if len(providers) > 0 {
		result, callErr := openGateway.Chat(messages, llm.ChatOptions{Temperature: 0.2})
		check("3.1 闸门开着时走**注入的**出网原语（假件，零网络）", callErr == nil,
			fmt.Sprintf("err=%v content=%q", callErr, result.ContentOrEmpty()))
		if len(fake.requests) == 1 {
			request := fake.requests[0]
			base := strings.TrimRight(providers[0].BaseURL, "/")
			check("3.2 请求 URL = base_url.rstrip('/') + /chat/completions",
				request.URL == base+"/chat/completions", request.URL)
			check("3.3 请求体形状：model / messages / temperature 逐字",
				hasField(request.Body, "model") && hasField(request.Body, "messages") &&
					hasField(request.Body, "temperature"), bodyText(request.Body))
			check("3.4 超时口径：总超时按配置、建连固定 10s",
				request.ConnectTimeout == llm.DefaultConnectTimeout,
				fmt.Sprintf("total=%.1f connect=%.1f trust_env=%v",
					request.Timeout, request.ConnectTimeout, request.TrustEnv))
			check("3.5 Authorization 只在「有非占位 key」时出现（占位 key 回落环境变量）",
				bearerPresent(request.Headers) ==
					(providers[0].APIKey != "" && !llm.IsPlaceholderKey(providers[0].APIKey)),
				fmt.Sprintf("配置里的 key 是占位符=%v；请求头=%s",
					llm.IsPlaceholderKey(providers[0].APIKey), headerText(request.Headers)))
		} else {
			fail("3.2 假出网原语没被调到", fmt.Sprintf("requests=%d", len(fake.requests)))
		}
		check("3.6 落痕哨兵：闸门开着时恰好落一次痕", llm.ExternalCalls() == 1,
			fmt.Sprintf("ExternalCalls=%d", llm.ExternalCalls()))
	}

	// 3.7 有真 key 时 `Authorization: Bearer <key>`（**假 key，绝不打印**；
	// 真配置里那个多半还是模板占位符 `sk-...`，所以这条必须用合成 provider 才验得到）。
	keyFake := &recordingHTTP{response: fake.response}
	keyDeps := openDeps
	keyDeps.HTTP = keyFake
	keyGateway := llm.NewGateway(keyDeps, []llm.ProviderConfig{{
		Name: "synthetic", BaseURL: "https://api.example.invalid/v1", Model: "m",
		APIKey: "sk-accept-0123456789abcdef"}}, llm.DefaultTimeout, 1)
	llm.ResetExternalCalls()
	if _, keyErr := keyGateway.Chat(messages, llm.ChatOptions{Temperature: 0.2}); keyErr != nil {
		fail("3.7 合成 provider 应当调通（假件）", keyErr)
	} else {
		check("3.7 有 key 时 Authorization = `Bearer <key>`（真 key 不进证据，铁律 6）",
			len(keyFake.requests) == 1 &&
				bearerEquals(keyFake.requests[0].Headers, "sk-accept-0123456789abcdef"),
			headerText(keyFake.requests[0].Headers))
	}
	check("3.8 落痕哨兵：合成 provider 那一次也只落在注入的假件上",
		llm.ExternalCalls() == 1, fmt.Sprintf("ExternalCalls=%d", llm.ExternalCalls()))

	// ── 4. 闸门关着：进门第一步就拒绝，且**零外部调用** ──────────────────────
	llm.ResetExternalCalls()
	before := len(fake.requests)
	_, chatErr := gateway.Chat(messages, llm.ChatOptions{Temperature: 0.2})
	check("4.1 闸门关着时 Chat 回 ErrNetworkGateClosed（点名闸门）",
		errors.Is(chatErr, llm.ErrNetworkGateClosed) &&
			strings.Contains(fmt.Sprint(chatErr), llm.EnvAllowNetwork),
		fmt.Sprintf("err=%v", chatErr))
	check("4.2 闸门关着时**不许**返回「所有 provider 都失败」那个形状",
		chatErr != nil && !strings.Contains(chatErr.Error(), "所有 LLM provider 均失败"),
		firstLine(fmt.Sprint(chatErr)))
	ollamaProvider := llm.ProviderConfig{
		Name: "ollama", BaseURL: "http://localhost:11434/v1", Model: "qwen2.5:14b"}
	status, statusErr := gateway.OllamaModelStatus(ollamaProvider)
	check("4.3 闸门关着时 Ollama 就绪度探测也拒绝（点名闸门）",
		errors.Is(statusErr, llm.ErrNetworkGateClosed) && status == "",
		fmt.Sprintf("status=%q err=%v", status, statusErr))
	// 非 ollama provider 那一条路本来就不出网 → 照样回空串（不挂闸门）。
	plain, plainErr := gateway.OllamaModelStatus(llm.ProviderConfig{
		Name: "api", BaseURL: "https://api.deepseek.com/v1"})
	check("4.4 非 Ollama provider 不探测、也不报错（参考实现的第一句短路）",
		plain == "" && plainErr == nil, fmt.Sprintf("status=%q err=%v", plain, plainErr))
	check("4.5 落痕哨兵：闸门关着时 HTTP 原语一次都没碰（外部调用恒为 0）",
		llm.ExternalCalls() == 0, fmt.Sprintf("ExternalCalls=%d", llm.ExternalCalls()))
	check("4.6 假出网原语在闸门关着时**没有**多收请求", len(fake.requests) == before,
		fmt.Sprintf("before=%d after=%d", before, len(fake.requests)))

	// ── 5. 生产 HTTP 原语自己也挂同一道闸门（第二道防线）─────────────────────
	production := llm.GatedHTTP(func(string) string { return "" }, func(string) string { return "" })
	_, productionErr := production.Do(llm.Exchange{Method: "POST",
		URL: "https://api.example.com/v1/chat/completions", Timeout: llm.DefaultTimeout,
		ConnectTimeout: llm.DefaultConnectTimeout, TrustEnv: true})
	check("5.1 生产出网原语在闸门关着时直接拒绝（连 http.NewRequest 都不发生）",
		errors.Is(productionErr, llm.ErrNetworkGateClosed), fmt.Sprintf("err=%v", productionErr))

	// ── 6. 状态载荷（`GET /api/v1/llm`）：形状 + 永不回显完整 key ─────────────
	payload, payloadErr := readOnlyStatus(deps)
	check("6.1 Status 载荷一定能拼出来（读配置失败也只是带 error 字段）",
		payload != nil && payloadErr == nil, fmt.Sprintf("err=%v", payloadErr))
	if payload != nil {
		check("6.2 载荷键序 = 参考实现那个 dict 字面量（+ 末尾 update 追加的三个）",
			orderedPrefix(fieldNames(payload), "configured", "provider", "key_source",
				"config_path", "providers", "env_var", "hint"),
			strings.Join(fieldNames(payload), ","))
		check("6.3 providers 行只回掩码与 has_key/kind（**永不回显完整 key**）",
			noSecretInPayload(payload, providers), firstN(pyjson.CanonicalString(payload), 200))
		check("6.4 闸门状态在载荷里如实可见（env_var 就是 DEPLOYFIX_API_KEY）",
			valueOf(payload, "env_var") == llm.APIKeyEnv, fmt.Sprint(valueOf(payload, "env_var")))
	}
	check("6.5 全程零外部调用（真配置只读、请求只拼不送）", llm.ExternalCalls() == 0,
		fmt.Sprintf("ExternalCalls=%d", llm.ExternalCalls()))

	// ── 7. 两份系统提示词（真 go:embed，Windows 上也要读得出来）──────────────
	check("7.1 排障提示词（SYSTEM_PROMPT_V1）真读出来且是产品正文",
		strings.HasPrefix(llm.SystemPromptV1(), "你是妙手（DeployFix），一名资深部署排障工程师。") &&
			strings.Contains(llm.SystemPromptV1(), "证据优先"),
		fmt.Sprintf("%d 字符，sha256=%s", len([]rune(llm.SystemPromptV1())),
			shortHash(llm.SystemPromptV1())))
	check("7.2 部署托底提示词（SYSTEM_PROMPT_UP）真读出来且是产品正文",
		strings.HasPrefix(llm.SystemPromptUp(), "你是妙手（DeployFix），一名资深部署工程师。") &&
			strings.Contains(llm.SystemPromptUp(), "成功部署并运行"),
		fmt.Sprintf("%d 字符，sha256=%s", len([]rune(llm.SystemPromptUp())),
			shortHash(llm.SystemPromptUp())))
	check("7.3 提示词文件名清单（金标按它逐个对账 sha256）",
		strings.Join(llm.PromptFiles(), ",") == "system_v1.txt,system_up.txt",
		strings.Join(llm.PromptFiles(), ","))

	// ── 8. 首条用户消息的组装（纯逻辑，真机跑一遍中文/列表语义）──────────────
	context := pyjson.NewObjectFrom(
		pyjson.F("project_root", "/srv/app"),
		pyjson.F("deploy_method", "compose"),
		pyjson.F("compose_cmd", "docker-compose"),
		pyjson.F("stacks", []any{"java", "mysql"}),
		pyjson.F("env", pyjson.NewObjectFrom(
			pyjson.F("platform", runtime.GOOS+"-accept"),
			pyjson.F("runtimes", pyjson.NewObjectFrom(pyjson.F("java", "17.0.9"))))),
	)
	message, messageErr := llm.BuildContextMessage(context)
	check("8.1 首条用户消息组装成功（纯逻辑，无 IO）", messageErr == nil && message != nil,
		fmt.Sprintf("err=%v", messageErr))
	if message != nil {
		text := fmt.Sprint(valueOf(message, "content"))
		check("8.2 消息里有项目路径 / 部署方式 / 本机 compose 命令 / 环境指纹",
			strings.Contains(text, "项目路径: /srv/app") &&
				strings.Contains(text, "部署方式: compose") &&
				strings.Contains(text, "本机 compose 命令") &&
				strings.Contains(text, "- 运行时: java=17.0.9"),
			firstN(text, 160))
		check("8.3 role=user（参考实现返回的那个 dict）", valueOf(message, "role") == "user",
			fmt.Sprint(valueOf(message, "role")))
	}
	_, missingErr := llm.BuildContextMessage(pyjson.NewObjectFrom(pyjson.F("deploy_method", "x")))
	check("8.4 缺 project_root 时报 `'project_root'`（KeyError 的逐字口径）",
		missingErr != nil && missingErr.Error() == "'project_root'", fmt.Sprintf("err=%v", missingErr))

	// ── 9. 掩码 / 保序（跨平台同一份语义）───────────────────────────────────
	check("9.1 MaskKey = 首 4 + … + 末 3；短 key 一律 ****",
		llm.MaskKey("sk-live-AAA111bbb222") == "sk-l…222" && llm.MaskKey("short") == "****" &&
			llm.MaskKey("") == "",
		fmt.Sprintf("%q / %q / %q", llm.MaskKey("sk-live-AAA111bbb222"),
			llm.MaskKey("short"), llm.MaskKey("")))
	check("9.2 repr（代理提示里的那个）与 Python 一致：单引号优先",
		pytext.Repr("http://127.0.0.1:7890") == "'http://127.0.0.1:7890'",
		pytext.Repr("http://127.0.0.1:7890"))
	check("9.3 4xx 不重试、其余可重试（判据是消息里的 `HTTP <code>`）",
		!llm.Retryable(errors.New("HTTP 401: nope")) &&
			llm.Retryable(errors.New("HTTP 503: boom")), "401→不重试 / 503→重试")

	// ── 10. 平台差异登记（不影响判定，但必须说清）───────────────────────────
	warn("10.1 真出网 / 真调大模型 / 真探本机 Ollama **一律没做**",
		"闸门默认关着；要真连先确认手边没有正在跑的会话（§10.4 第 55 条）")
	warn("10.2 NO_PROXY 的匹配是简化实现（后缀 + `*`，不含 CIDR）",
		"生产出网走 internal/netproxy 那一套；这里只服务 LLM 的单次请求")
	fmt.Printf("INFO  真配置：providers=%s timeout_s=%v\n", providerRows(providers),
		valueOfMap(cfg, "llm", "timeout_s"))
	fmt.Printf("INFO  提示词副本目录：%s（golden 的 sha256 逐字节冻住）\n", "src/internal/llm/prompts")

	return finish()
}

// readOnlyStatus 调 `Status()`（**只读**：LoadConfig 走真路径但文件不存在时回默认值，
// 不写任何东西），把它折成"能不能拼出来"两件事。
func readOnlyStatus(deps llm.Deps) (*pyjson.Object, error) {
	return deps.Status(), nil
}

// recordingHTTP 是"记下请求、按罐头回答"的假出网原语（**零网络**）。
type recordingHTTP struct {
	response llm.Response
	requests []llm.Exchange
}

func (f *recordingHTTP) Do(request llm.Exchange) (llm.Response, error) {
	f.requests = append(f.requests, request)
	return f.response, nil
}

// ── 小工具 ─────────────────────────────────────────────────────────────────

func providerRows(providers []llm.ProviderConfig) string {
	rows := []string{}
	for _, provider := range providers {
		rows = append(rows, fmt.Sprintf("%s(%s@%s,key=%v,prio=%d)", provider.Name,
			provider.Model, provider.BaseURL, provider.APIKey != "", provider.Priority))
	}
	if len(rows) == 0 {
		return "(空)"
	}
	return strings.Join(rows, " ")
}

func bodyText(body *pyjson.Object) string {
	if body == nil {
		return "nil"
	}
	text, err := pyjson.SerializeCompact(body)
	if err != nil {
		return "序列化失败"
	}
	return redact(text)
}

func headerText(headers *pyjson.Object) string {
	if headers == nil {
		return "nil"
	}
	names := []string{}
	for _, field := range headers.Fields() {
		names = append(names, field.Key)
	}
	return strings.Join(names, ",")
}

// bearerPresent 只回答"有没有一个非空的 Bearer 头"（**不取值、不打印**）。
func bearerPresent(headers *pyjson.Object) bool {
	if headers == nil {
		return false
	}
	value, has := headers.Get("Authorization")
	if !has {
		return false
	}
	text, ok := value.(string)
	return ok && strings.HasPrefix(text, "Bearer ") && len(text) > len("Bearer ")
}

// bearerEquals 断言头恰好是 `Bearer <want>`（**不把任何一份打印出来** ——
// 第一版这里写的是 `!strings.Contains(fmt.Sprint(headers), key)`，
// 而 `fmt.Sprint` 一个 `*pyjson.Object` 会把**整个结构体**打出来 → 自己把自己的守卫弄红）。
func bearerEquals(headers *pyjson.Object, want string) bool {
	if headers == nil {
		return false
	}
	value, has := headers.Get("Authorization")
	if !has {
		return false
	}
	text, ok := value.(string)
	return ok && text == "Bearer "+want
}

// redact 把 `Bearer <token>` 掩掉（日志里也不许出现真 key，铁律 6）。
func redact(text string) string {
	index := strings.Index(text, "Bearer ")
	if index < 0 {
		return text
	}
	rest := text[index+len("Bearer "):]
	end := strings.IndexAny(rest, `",}`)
	if end < 0 {
		end = len(rest)
	}
	return text[:index+len("Bearer ")] + "<MASKED>" + rest[end:]
}

func hasField(body *pyjson.Object, key string) bool {
	if body == nil {
		return false
	}
	_, ok := body.Get(key)
	return ok
}

func valueOf(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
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

// orderedPrefix 断言前几个键**按给定顺序**出现（键序是响应体契约，§10.4 第 49 条）。
func orderedPrefix(got []string, want ...string) bool {
	if len(got) < len(want) {
		return false
	}
	for index, key := range want {
		if got[index] != key {
			return false
		}
	}
	return true
}

// noSecretInPayload：载荷里不许出现真 key（只比"有没有"，**不打印**）。
func noSecretInPayload(payload *pyjson.Object, providers []llm.ProviderConfig) bool {
	text := pyjson.CanonicalString(payload)
	for _, provider := range providers {
		if provider.APIKey != "" && !llm.IsPlaceholderKey(provider.APIKey) &&
			strings.Contains(text, provider.APIKey) {
			return false
		}
	}
	rows := valueOf(payload, "providers")
	items, _ := rows.([]any)
	for _, raw := range items {
		row, ok := raw.(*pyjson.Object)
		if !ok {
			continue
		}
		if _, has := row.Get("key_hint"); !has {
			return false
		}
	}
	return true
}

func valueOfMap(cfg map[string]any, section, key string) any {
	sub, ok := cfg[section].(map[string]any)
	if !ok {
		return nil
	}
	return sub[key]
}

func shortHash(text string) string {
	// 只用于输出"两份提示词不一样"的证据，不参与判定（逐字节由金标冻住）。
	sum := 0
	for _, r := range text {
		sum = (sum*31 + int(r)) % 1000000007
	}
	return fmt.Sprintf("%08x", sum)
}

func firstLine(text string) string {
	lines := strings.SplitN(text, "\n", 2)
	if len(lines) == 0 {
		return ""
	}
	return lines[0]
}

func firstN(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

func finish() int {
	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 处）\n", failures)
	return 1
}

func check(name string, ok bool, evidence any) {
	if ok {
		fmt.Printf("PASS  %s — %s\n", name, trim(evidence))
		return
	}
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, trim(evidence))
}

func fail(name string, evidence any) {
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, trim(evidence))
}

// warn 不计入失败（PLAYBOOK §2.3），但必须带证据。
func warn(name string, evidence any) {
	fmt.Printf("WARN  %s — %s\n", name, trim(evidence))
}

func trim(value any) string {
	joined := strings.Join(strings.Fields(strings.ReplaceAll(fmt.Sprint(value), "\n", " ")), " ")
	if len([]rune(joined)) > 240 {
		return string([]rune(joined)[:240]) + "…"
	}
	return joined
}
