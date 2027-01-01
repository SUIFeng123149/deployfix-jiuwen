package remote

import (
	"fmt"
	"strconv"
	"strings"

	"deployfix/src/internal/pytext"
)

const DefaultRemoteRoot = "~/.deployfix/agent"

var sshBaseOpts = []string{
	"-o", "BatchMode=yes",
	"-o", "ConnectTimeout=10",
	"-o", "ServerAliveInterval=15",
	"-o", "StrictHostKeyChecking=accept-new", // 首次连接不卡在交互确认上
}

var sshPasswordOpts = []string{
	"-o", "NumberOfPasswordPrompts=1",
	"-o", "PreferredAuthentications=publickey,keyboard-interactive,password",
}

func BaseOpts() []string { return append([]string(nil), sshBaseOpts...) }

// PasswordOpts 密码认证额外选项的副本。
func PasswordOpts() []string { return append([]string(nil), sshPasswordOpts...) }

type Error struct{ Message string }

func (e *Error) Error() string { return e.Message }

func errorf(format string, args ...any) *Error {
	return &Error{Message: fmt.Sprintf(format, args...)}
}

func WithoutOpt(opts []string, value string) []string {
	out := make([]string, 0, len(opts))
	for index := 0; index < len(opts); {
		if opts[index] == "-o" && index+1 < len(opts) && opts[index+1] == value {
			index += 2
			continue
		}
		out = append(out, opts[index])
		index++
	}
	return out
}

type Target struct {
	Host          string
	User          string
	Port          int
	Identity      string
	ProxyJump     string
	Root          string
	Python        string
	AskpassSecret string
	// AskpassEnv 显式给的助手环境（测试/高级用法）。
	AskpassEnv map[string]string
}

func ParseTarget(spec string) (Target, error) {
	text := strings.TrimSpace(spec)
	if text == "" {
		return Target{}, errorf("目标为空：请给 [user@]host[:port]")
	}
	user, _, hostPort := cutLast(text, "@")
	host, portText, err := splitHostPort(hostPort, spec)
	if err != nil {
		return Target{}, err
	}
	if err := checkTargetWord("host", host, spec); err != nil {
		return Target{}, err
	}
	if err := checkTargetWord("user", user, spec); err != nil {
		return Target{}, err
	}
	port := 0
	if isDigits(portText) {
		parsed, convErr := strconv.Atoi(portText)
		if convErr != nil || parsed > 65535 {
			return Target{}, errorf("端口超出范围：%s（应为 1-65535）", pytext.Repr(spec))
		}
		port = parsed
	}
	target := Target{Host: host, User: user, Port: port,
		Root: DefaultRemoteRoot, Python: "python3"}
	return target, nil
}

func splitHostPort(hostPort, spec string) (string, string, error) {
	if strings.HasPrefix(hostPort, "[") {
		end := strings.Index(hostPort, "]")
		if end < 0 {
			return "", "", errorf("目标格式不对：%s（IPv6 地址请写成 [地址]:端口）", pytext.Repr(spec))
		}
		host := hostPort[1:end]
		rest := hostPort[end+1:]
		if rest == "" {
			return host, "", nil
		}
		if !strings.HasPrefix(rest, ":") {
			return "", "", errorf("目标格式不对：%s（应为 [user@]host[:port]）", pytext.Repr(spec))
		}
		return host, rest[1:], nil
	}
	host, portText, _ := strings.Cut(hostPort, ":")
	if host == "" {
		return "", "", errorf("目标格式不对：%s（应为 [user@]host[:port]）", pytext.Repr(spec))
	}
	if strings.Contains(hostPort, "::") {
		return "", "", errorf("目标格式不对：%s（IPv6 请写成 [地址]:端口）", pytext.Repr(spec))
	}
	return host, portText, nil
}

func checkTargetWord(kind, value, spec string) error {
	if value == "" {
		return nil
	}
	if strings.HasPrefix(value, "-") {
		return errorf("目标格式不对：%s 不能以 `-` 开头（会被 ssh 当成选项）：%s",
			kind, pytext.Repr(spec))
	}
	for _, char := range value {
		if char <= 0x20 || char == 0x7f {
			return errorf("目标格式不对：%s 含空白或控制字符：%s", kind, pytext.Repr(spec))
		}
	}
	return nil
}

// Dest `[user@]host`（协议层用它认目标）。
func (t Target) Dest() string {
	host := t.Host
	// 裸 IPv6（`[::1]` 解析后 Host 里是 `::1`）必须重新加回方括号：`ssh ::1` 会被当成
	// 三截参数，连不上还看不出原因（D11）。
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	if t.User != "" {
		return t.User + "@" + host
	}
	return host
}

// Label `[user@]host[:port]`（展示用，不含凭据）。
func (t Target) Label() string {
	suffix := ""
	if t.Port != 0 {
		suffix = ":" + strconv.Itoa(t.Port)
	}
	return t.Dest() + suffix
}

// UsesPassword 是否走"密码 + askpass 助手"这条路（决定去掉 `BatchMode`、多加两个 `-o`）。
func (t Target) UsesPassword() bool {
	return t.AskpassSecret != "" || len(t.AskpassEnv) > 0
}

func (t Target) ToDict() map[string]any {
	return map[string]any{
		"host": t.Host, "user": t.User, "port": t.Port,
		"identity": t.Identity, "proxy_jump": t.ProxyJump,
		"root": t.Root, "python": t.Python, "uses_password": t.UsesPassword(),
	}
}

func (t Target) SSHArgv(command string) []string {
	return t.sshArgv(command, 0)
}

func (t Target) SSHArgvWithConnectTimeout(command string, seconds int) []string {
	return t.sshArgv(command, seconds)
}

func (t Target) sshArgv(command string, connectTimeoutSeconds int) []string {
	base := sshBaseOpts
	if connectTimeoutSeconds > 0 && connectTimeoutSeconds != defaultConnectTimeoutSeconds {
		base = replaceConnectTimeout(sshBaseOpts, connectTimeoutSeconds)
	}
	if t.UsesPassword() {
		base = append(WithoutOpt(sshBaseOpts, "BatchMode=yes"), sshPasswordOpts...)
	}
	argv := make([]string, 0, len(base)+8)
	argv = append(argv, "ssh")
	argv = append(argv, base...)
	if t.Port != 0 {
		argv = append(argv, "-p", strconv.Itoa(t.Port))
	}
	if t.Identity != "" {
		argv = append(argv, "-i", t.Identity)
	}
	if t.ProxyJump != "" {
		argv = append(argv, "-J", t.ProxyJump)
	}
	argv = append(argv, t.Dest())
	if command != "" {
		argv = append(argv, command)
	}
	return argv
}

func replaceConnectTimeout(opts []string, seconds int) []string {
	out := append([]string(nil), opts...)
	for index := 0; index+1 < len(out); index++ {
		if out[index] != "-o" {
			continue
		}
		if strings.HasPrefix(out[index+1], "ConnectTimeout=") {
			out[index+1] = "ConnectTimeout=" + strconv.Itoa(seconds)
			return out
		}
	}
	return append(out, "-o", "ConnectTimeout="+strconv.Itoa(seconds))
}

func cutLast(text, sep string) (string, string, string) {
	index := strings.LastIndex(text, sep)
	if index < 0 {
		return "", "", text
	}
	return text[:index], sep, text[index+len(sep):]
}

func isDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, char := range text {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}
