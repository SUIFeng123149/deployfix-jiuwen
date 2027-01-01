package deployed

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// sandboxPreviewURL 识别 AIO 沙箱的预览地址（形如 http://5000-app.localhost:8080/）。
// 这类服务监听在沙箱网络里，宿主机 127.0.0.1:<port> 本来就不应该开放。
func sandboxPreviewURL(raw string) (string, bool) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", false
	}
	parsed, err := url.Parse(text)
	if err != nil || parsed.Host == "" {
		return "", false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", false
	}
	host := strings.ToLower(parsed.Hostname())
	if !strings.HasSuffix(host, ".localhost") {
		return "", false
	}
	label, _, found := strings.Cut(host, ".")
	if !found {
		return "", false
	}
	portText, ok := strings.CutSuffix(label, "-app")
	if !ok {
		return "", false
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port <= 0 || port > 65535 {
		return "", false
	}
	return text, true
}

// sandboxPreviewReachable 对沙箱预览地址做一次 HTTP 探测。只要拿到 HTTP
// 响应就算可达；4xx/5xx 也是服务存在并返回了响应，不等同于进程停止。
func sandboxPreviewReachable(raw string) bool {
	client := &http.Client{
		Timeout: 1500 * time.Millisecond,
		Transport: &http.Transport{
			Proxy:       nil,
			DialContext: localhostLoopbackDialer(),
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, raw, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode > 0
}

func localhostLoopbackDialer() func(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 1200 * time.Millisecond}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err == nil && strings.HasSuffix(strings.ToLower(host), ".localhost") {
			addr = net.JoinHostPort("127.0.0.1", port)
		}
		return dialer.DialContext(ctx, network, addr)
	}
}
