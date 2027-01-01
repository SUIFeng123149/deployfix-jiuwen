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

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	GateEnv func(string) string
	Environ func(string) string
	Sleep   func(float64)
	HTTP    HTTP
}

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

func GatedHTTP(getenv func(string) string, environ func(string) string) HTTP {
	return systemHTTP{gate: getenv, environ: environ}
}

// systemHTTP 是 `httpx.Client(...)` 的真实现（含 `trust_env` 语义与流式行读取）。
type systemHTTP struct {
	gate    func(string) string
	environ func(string) string
}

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
	requestContext, cancelRequest := context.WithCancel(context.Background())
	defer cancelRequest()
	if request.Cancel != nil {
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
