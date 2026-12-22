package llm

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"deployfix/src/internal/config"
	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/pyjson"
)

// 生产装配 —— 把 `Deps` 的 7 个注入点接上**真实现**。
//
// **为什么单独一层**（§10.4 第 33/43 条）：金标与单测里的注入点**永远是注入的**，于是
// "生产装配漏一处"在它们眼里完全看不见 —— 兜底桩会给出"看着像成功"的假结论
// （缺 `LoadConfig` → provider 链恒为空 = 每次调用都失败、缺 `HTTP` → 静默不可用）。
// 所以：① 装配集中在这一个函数里；② 另有守卫单测逐项点名；③ `Require()` 缺哪个 panic 哪个。
//
// # 一条安全闸门（用户明令，违反 = 这一轮白干）
//
// 这台机器的 WSL 网络模式见 `DECISIONS` D51（2026-09-19 那次事故当时是 mirrored；2026-09-22 用户已切 NAT）：真出网（真调大模型 / 真流式 / 真探本机 Ollama）
// 把 DSH Desktop 宿主应用打断过网（§10.4 第 55 条，代价是重启电脑）。所以：
//
//   - `Chat` / `OllamaModelStatus` **进门第一步**就查 `DEPLOYFIX_LLM_ALLOW_NETWORK`；
//   - 真 HTTP 原语（`GatedHTTP`）**自己也挂同一道闸门** —— 闸门关着时连
//     `http.NewRequest` 都不会发生（那是"第二道防线"，不是"唯一的防线"）。
//
// 只读配置 / 只读环境变量（`Status`）**不挂闸门**：只读机器是允许的，参考实现本来也这么做。

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
	// Environ 环境变量读取（nil → `os.Getenv`）；验收程序用它注入假 environ。
	Environ func(string) string
	// Sleep 退避时钟（nil → `time.Sleep`）；验收程序用它避免真等待。
	Sleep func(float64)
	// HTTP 覆盖出网原语（nil → `GatedHTTP(GateEnv, Environ)` 的真实现）。
	HTTP HTTP
}

// System 是**生产用**的 `Deps`（对应上面列的那些注入点）。
func System(opts SystemOptions) Deps {
	getenv := envOrOS(opts.GateEnv)
	environ := opts.Environ
	if environ == nil {
		environ = os.Getenv
	}
	sleep := opts.Sleep
	if sleep == nil {
		sleep = func(seconds float64) {
			time.Sleep(time.Duration(seconds * float64(time.Second)))
		}
	}
	client := opts.HTTP
	if client == nil {
		client = GatedHTTP(getenv, environ)
	}
	return Deps{
		// 路径**调用时**解析（`config.APP_DIR`/`CONFIG_FILE` 那种导入期常量会漏掉
		// `DEPLOYFIX_HOME` 的变化，§10.4 第 18 条）。
		LoadConfig: func() (map[string]any, error) {
			return config.LoadConfig(config.ConfigPathOf(nil))
		},
		ConfigPath: func() string { return config.ConfigPathOf(nil) },
		SetAPIKey: func(apiKey, path, provider string) (string, error) {
			return config.SetLLMAPIKey(apiKey, path, provider)
		},
		Environ: environ,
		HTTP:    client,
		Sleep:   sleep,
		GateEnv: getenv,
	}.Require()
}

// ── 真出网原语（**只在闸门开着时才可能被调到**）────────────────────────────────

// GatedHTTP 生产出网原语：闸门关着时**一次连接都不发**。
func GatedHTTP(getenv func(string) string, environ func(string) string) HTTP {
	return systemHTTP{gate: getenv, environ: environ}
}

// systemHTTP 是 `httpx.Client(...)` 的真实现（含 `trust_env` 语义与流式行读取）。
type systemHTTP struct {
	gate    func(string) string
	environ func(string) string
}

// Do 发一次请求。
//
// 与 httpx 的对应关系：
//   - `timeout=httpx.Timeout(total, connect=10.0)` → 客户端 `Timeout` 用总超时、
//     `Transport` 的 `DialContext` 用建连超时（Go 的 `http.Client.Timeout` 覆盖整次请求）；
//   - `trust_env` → `Transport.Proxy`：`false` 时是 `nil`（不看环境代理），
//     `true` 时按环境变量发现代理（本包自己实现，见 `envProxyFunc`）；
//   - `transport=`（注入的 MockTransport）→ Go 侧整层替换 `HTTP`，没有对位的接缝。
func (h systemHTTP) Do(request Exchange) (Response, error) {
	if !gateenv.On(h.gate, EnvAllowNetwork) {
		return Response{}, ErrNetworkGateClosed
	}
	var body io.Reader
	if request.Body != nil {
		text, err := pyjson.SerializeCompact(request.Body)
		if err != nil {
			return Response{}, err
		}
		body = strings.NewReader(text)
	}
	// v0.56.109（架构审查 P0-①）：「停止」要能掐掉在途的那次出网。
	//
	// 参考实现是 Python 的阻塞 `httpx.post`，点停止后主循环也停在那里 —— 但用户看到的
	// 是"界面卡住 240 秒"。Go 侧用一个 context 让 `client.Do` 立刻返回，再由
	// `Gateway.chatChain` 把它折成 `ErrCancelled`（**不是**一般的失败：不该记一次 LLM
	// 故障再退避重试）。
	requestContext, cancelRequest := context.WithCancel(context.Background())
	defer cancelRequest()
	if request.Cancel != nil {
		// 取消通道由 web 层 close（"从此以后都取消"）⇒ 直接 select 即可，不必轮询。
		stopWatching := make(chan struct{})
		defer close(stopWatching)
		go func() {
			select {
			case <-request.Cancel:
				cancelRequest()
			case <-stopWatching:
			}
		}()
	}
	httpRequest, err := http.NewRequestWithContext(requestContext, request.Method, request.URL, body)
	if err != nil {
		return Response{}, err
	}
	if request.Headers != nil {
		for _, field := range request.Headers.Fields() {
			httpRequest.Header.Set(field.Key, pyStr(field.Value))
		}
	}
	transport := &http.Transport{}
	if request.TrustEnv {
		transport.Proxy = envProxyFunc(h.environ)
	}
	client := &http.Client{
		Timeout:   durationOf(request.Timeout),
		Transport: transport,
	}
	response, err := client.Do(httpRequest)
	if err != nil {
		return Response{}, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode >= 400 {
		// 参考实现：非流式用 `resp.text`、流式用 `resp.read().decode("utf-8", "replace")`
		// —— 两者都是"整段正文按 UTF-8 容错解码"。
		data, readErr := io.ReadAll(response.Body)
		if readErr != nil {
			return Response{}, readErr
		}
		return Response{StatusCode: response.StatusCode, Text: decodeUTF8Replace(data)}, nil
	}
	if request.Stream {
		lines := []string{}
		scanner := bufio.NewScanner(response.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
		for scanner.Scan() {
			lines = append(lines, scanner.Text())
		}
		// 读到一半断了：已读到的行照常交出去（`LinesError` 让调用方先吐字再报错）。
		return Response{StatusCode: response.StatusCode, Lines: lines,
			LinesError: scanner.Err()}, nil
	}
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return Response{}, err
	}
	decoded, decodeErr := pyjson.Decode(data)
	if decodeErr != nil {
		// 参考实现这里会抛 `json.JSONDecodeError`（被 `_chat_chain` 记成一条 provider 失败）。
		// 登记在案的差异：Go 侧给出点名"响应不是合法 JSON"的 error（措辞不同、判据一致）。
		return Response{}, errors.New("响应不是合法 JSON：" + truncateForError(decodeErr.Error()))
	}
	return Response{StatusCode: response.StatusCode, Text: decodeUTF8Replace(data), JSON: decoded}, nil
}

// durationOf 把秒折成 Duration。
func durationOf(seconds float64) time.Duration {
	if seconds <= 0 {
		seconds = DefaultTimeout
	}
	return time.Duration(seconds * float64(time.Second))
}

// decodeUTF8Replace 等价 `bytes.decode("utf-8", "replace")`。
func decodeUTF8Replace(data []byte) string {
	return strings.ToValidUTF8(string(data), "\uFFFD")
}

func truncateForError(text string) string {
	if len(text) > 120 {
		return text[:120]
	}
	return text
}

// ── 环境代理发现（`trust_env=True` 那一半）─────────────────────────────────────

// envProxyFunc 复刻 httpx `trust_env=True` 时的代理发现（CPython 的 `getproxies()`）。
//
// **登记在案的差异**：`NO_PROXY` 的匹配是简化实现（`*` 全绕、逗号分隔的
// 域名后缀 / 主机名，含可选端口；**不含 CIDR 与通配符域名**）。真机上跑的是
// `internal/netproxy` 那一套（它有自己的、更完整的探测），这里只服务"发一次 HTTP"。
func envProxyFunc(environ func(string) string) func(*http.Request) (*url.URL, error) {
	return func(request *http.Request) (*url.URL, error) {
		if bypassProxy(environ, request.URL.Hostname()) {
			return nil, nil
		}
		for _, name := range proxyCandidates(request.URL.Scheme) {
			if value := environ(name); value != "" {
				parsed, err := url.Parse(value)
				if err != nil {
					return nil, err
				}
				return parsed, nil
			}
		}
		return nil, nil
	}
}

// proxyCandidates 是环境代理的读取顺序（小写在前，与 CPython 的口径一致）。
func proxyCandidates(scheme string) []string {
	if scheme == "https" {
		return []string{"https_proxy", "HTTPS_PROXY", "all_proxy", "ALL_PROXY"}
	}
	return []string{"http_proxy", "HTTP_PROXY", "all_proxy", "ALL_PROXY"}
}

// bypassProxy 读 `NO_PROXY` / `no_proxy`。
func bypassProxy(environ func(string) string, host string) bool {
	raw := environ("no_proxy")
	if raw == "" {
		raw = environ("NO_PROXY")
	}
	if raw == "" {
		return false
	}
	host = strings.ToLower(host)
	for _, entry := range strings.Split(raw, ",") {
		item := strings.ToLower(strings.TrimSpace(entry))
		if item == "" {
			continue
		}
		if item == "*" {
			return true
		}
		item = strings.TrimPrefix(item, ".")
		if index := strings.LastIndex(item, ":"); index > 0 {
			item = item[:index]
		}
		if host == item || strings.HasSuffix(host, "."+item) {
			return true
		}
	}
	return false
}
