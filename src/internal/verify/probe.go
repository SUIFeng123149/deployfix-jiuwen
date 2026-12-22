package verify

import (
	"errors"
	"slices"
	"strconv"
	"strings"
)

// 端口 / HTTP / 时钟三类探测原语（参考实现 `_port_reachable` / `_http_status` / `_wait_window`）。
//
// **它们全都挂在闸门上**：`Connect` / `HTTP` / `FreePort` 挂 `DEPLOYFIX_VERIFY_ALLOW_NETWORK`
// （本机"真 TCP 探测本地端口"是断网事故源，§10.4 第 55 条）。

// PortReachable 复刻 `_port_reachable`：
// 默认 IPv4 优先、失败补试 IPv6 `::1` —— 不少 Node/Python 服务只监听 `::1`
// （`bind localhost` 的 IPv6 语义），只探 `127.0.0.1` 会误报 CLOSED。
func PortReachable(deps Deps, port int, host string, timeoutSeconds float64) (bool, error) {
	hosts := []string{host}
	if host == "127.0.0.1" || host == "localhost" || host == "" {
		hosts = []string{"127.0.0.1", "::1"}
	}
	for _, candidate := range hosts {
		err := deps.Connect(candidate, port, timeoutSeconds)
		if err == nil {
			return true, nil
		}
		if isGateClosed(err) {
			return false, err
		}
	}
	return false, nil
}

// HTTPStatus 复刻 `_http_status`：返回 `HTTP <码>` 或 `失败: <scheme>:<异常类名>[ | ...]`。
//
// **三处照参考实现**：
//  1. **必须绕过 shell 代理**（`ProxyHandler({})`）—— `http_proxy` 指向未运行的代理时，
//     本机探测会全部失败（用户 Clash 环境实测事故）；
//  2. opener **在循环之外只建一次**（建几次也是契约）；
//  3. 只有 `_HTTP_RETRY_HTTPS` 那几类异常才回退试 https（连接级失败与协议无关）。
func HTTPStatus(deps Deps, port int, path string, timeoutSeconds float64) (string, error) {
	doer := deps.HTTP()
	errors := []string{}
	for _, scheme := range []string{"http", "https"} {
		url := scheme + "://127.0.0.1:" + strconv.Itoa(port) + path
		status, err := doer.Open(url, timeoutSeconds)
		if err == nil {
			return "HTTP " + strconv.Itoa(status), nil
		}
		if isGateClosed(err) {
			return "", err
		}
		name := pyErrName(err)
		errors = append(errors, scheme+":"+name)
		if scheme == "http" && !slices.Contains(HTTPRetryHTTPS, name) {
			break // 连接级失败（拒绝/超时）→ https 无意义
		}
	}
	return "失败: " + strings.Join(errors, " | "), nil
}

// WaitWindow 复刻 `_wait_window(cfg)`（缺省 30s）。
func WaitWindow(cfg map[string]any) int {
	section := TableOf(cfg, "verify")
	if section == nil {
		return 30
	}
	value, ok := section["wait_window_s"]
	if !ok || value == nil {
		return 30
	}
	return pyInt(value, 30)
}

// pyInt 复刻 `int(x)`（拿不到就回缺省）。
func pyInt(value any, fallback int) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil {
			return fallback
		}
		return parsed
	default:
		if number, ok := value.(interface{ Int64() (int64, error) }); ok {
			if parsed, err := number.Int64(); err == nil {
				return int(parsed)
			}
		}
		return fallback
	}
}

// FreeHostPort 复刻 `_free_host_port`：申请一个空闲的宿主端口（bind 0 → 取号后释放）。
// **闸门挂在生产的 `FreePort` 上**（它确实要 bind 一个端口）。
func FreeHostPort(deps Deps) (int, error) {
	return deps.FreePort()
}

// Is 让 `errors.Is(err, ErrNetworkGateClosed)` 按**闸门名**判等（`GateClosedError` 是值类型）。
func (e GateClosedError) Is(target error) bool {
	switch other := target.(type) {
	case GateClosedError:
		return other.Env == e.Env
	case *GateClosedError:
		return other != nil && other.Env == e.Env
	}
	return false
}

// isGateClosed 认出"闸门关着"这一类错误。
func isGateClosed(err error) bool {
	return errors.Is(err, ErrNetworkGateClosed) || errors.Is(err, ErrSubprocessGateClosed)
}
