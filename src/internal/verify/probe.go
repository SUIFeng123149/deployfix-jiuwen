package verify

import (
	"errors"
	"slices"
	"strconv"
	"strings"
)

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
			break
		}
	}
	return "失败: " + strings.Join(errors, " | "), nil
}

type ProtocolBanner struct {
	// Responded 对端回了字节（非空）。
	Responded bool
	// Banner 回话前缀（转义成可打印文本，最多 48 字节）。
	Banner string
}

func ProbeProtocol(deps Deps, port int, timeoutSeconds float64) (ProtocolBanner, error) {
	if deps.DialRaw == nil {
		return ProtocolBanner{}, ErrNetworkGateClosed
	}
	return deps.DialRaw(port, timeoutSeconds)
}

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

func FreeHostPort(deps Deps) (int, error) {
	return deps.FreePort()
}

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
