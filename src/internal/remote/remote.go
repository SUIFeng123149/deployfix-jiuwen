// Package remote 是「远程目标 + SSH 传输」的行为等价迁移（`src/deployfix/remote.py` 的
// **探测 / 计划 / bootstrap / ssh 命令形态** 那一段）。
//
// 为什么要这一层：公司里最普遍的现实是"有 SSH、没有多余端口"，所以远程部署复用现有 SSH 通道
// （也天然支持跳板机 `ProxyJump`），而不是起一个常驻 agent 端口。
//
// 三段职责（本包覆盖前两段 + 第三段的"命令形态"）：
//
//	probe     ── 一条 SSH 命令拿回远端事实（OS/架构/Python/是否已安装），决定"复用还是推送"
//	bootstrap ── 把引擎分发包推过去、远端解包、自检（远端不需要预装任何东西）
//	通道      ── `ssh host '<root>/engine agent --stdio'` 上跑 v1 协议（**P2**，见 §11.8）
//
// 设计纪律（与参考实现一字不差）：
//   - **BatchMode=yes**：ssh 绝不交互提问（我们的进程没法替用户输密码）→ 认证失败要**快速失败**
//     并给出可行动提示，而不是挂住；有密码时把 `BatchMode` 换成"只问一次"的两个 `-o`；
//   - **所有外部命令走可注入的 `Env`**（生产用 `System()`）：金标因此能在没有网络的机器上
//     逐字对账 **argv** —— 而"密码不进 argv"正是这一层的核心契约（密码只经 `SSH_ASKPASS`
//     助手与 0600 临时文件交付，见 `internal/secrets`）；
//   - **远端目录可指定**（默认 `~/.deployfix/agent`），并且只在自己那个目录里写。
package remote

import (
	"fmt"
	"strconv"
	"strings"

	"deployfix/src/internal/pytext"
)

// DefaultRemoteRoot 远端默认安装目录（与参考实现的 `DEFAULT_REMOTE_ROOT` 一字不差）。
const DefaultRemoteRoot = "~/.deployfix/agent"

// sshBaseOpts 常规 ssh 选项。**顺序与语义都是契约**（金标逐字断言）：
// `BatchMode=yes` 让 ssh 绝不交互提问（我们的进程没法替用户输密码 → 认证失败要快速失败）。
var sshBaseOpts = []string{
	"-o", "BatchMode=yes",
	"-o", "ConnectTimeout=10",
	"-o", "ServerAliveInterval=15",
	"-o", "StrictHostKeyChecking=accept-new", // 首次连接不卡在交互确认上
}

// sshPasswordOpts 有密码（keychain + askpass）时的额外选项：**去掉 `BatchMode`**
// （它会把密码认证一刀切掉），但用 `NumberOfPasswordPrompts=1` 保证"只问一次、失败就退"
// —— 行为仍然是快速失败。
var sshPasswordOpts = []string{
	"-o", "NumberOfPasswordPrompts=1",
	"-o", "PreferredAuthentications=publickey,keyboard-interactive,password",
}

// BaseOpts 常规 ssh 选项的**副本**（包级切片是可变的，不外泄本体）。
func BaseOpts() []string { return append([]string(nil), sshBaseOpts...) }

// PasswordOpts 密码认证额外选项的副本。
func PasswordOpts() []string { return append([]string(nil), sshPasswordOpts...) }

// Error 远程操作失败：消息要能直接展示给用户（含"下一步怎么办"）。
//
// 与参考实现的 `RemoteError` 对应：**它要能穿过 `Probe`/`Bootstrap` 原样上抛** ——
// "本机没有 ssh 命令"这类问题不该被当成"探测失败"吞掉。
type Error struct{ Message string }

func (e *Error) Error() string { return e.Message }

func errorf(format string, args ...any) *Error {
	return &Error{Message: fmt.Sprintf(format, args...)}
}

// WithoutOpt 从 `-o KEY=VALUE` 序列里摘掉某一项（**连同它的 `-o`**）。
//
// v0.27.0 实测踩到：只删 `"BatchMode=yes"` 会留下一个孤零零的 `-o`，下一个参数就成了它的值
// → ssh 直接报选项错误。所以按键值对来摘。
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

// Target 一台目标机（`user@host`，可带端口/密钥/跳板机）。
//
// **默认值不是 Go 零值**（§10.4 的"Go 零值 ≠ Python 默认值"）：参考实现是数据类默认值
// （`root="~/.deployfix/agent"`、`python="python3"`），而 `RemoteTarget(host="x")` 也允许
// **显式给空串**（`python=""` 在金标里就是"字典里是空串"）。所以：**构造一律走 `ParseTarget`**
// （它填好默认值），之后再按需覆盖字段；别用 `Target{Host: "x"}` 字面量。
type Target struct {
	Host      string
	User      string
	Port      int
	Identity  string
	ProxyJump string
	Root      string
	Python    string
	// AskpassSecret 密码**真值**（由 keychain 取来，用完即弃；`ToDict` 里只报"是否用密码"）。
	AskpassSecret string
	// AskpassEnv 显式给的助手环境（测试/高级用法）。
	AskpassEnv map[string]string
}

// ParseTarget 解析 `[user@]host[:port]`（也接受纯 host 与 `[v6]:port`），并填好数据类默认值。
//
// # 三条校验（v0.56.177；SSH 审计 D1 / D11）
//
//   - **拒绝 `-` 开头、含空白或控制字符的 host/user**：ssh 的 argv 里目标排在最后，而 OpenSSH
//     的 getopt 会把任何 `-` 开头的参数当成**选项** —— `remote add -- '-oProxyCommand=calc.exe'`
//     于是能把 host 变成「在本机执行一条命令」（ssh 选项注入）。目标来自 CLI / Web API 的用户
//     输入 ⇒ 这是一条本机 RCE 原语，必须在**解析处**斩断，不能指望调用方先转义。
//   - **IPv6 要带方括号**：`[::1]:22` / `[2001:db8::1]`。裸 IPv6 以前会被按第一个冒号切成
//     host=`2001`（连到一台不相干的主机），现在响亮报错并给出正确写法；`::1` 那种 host 为空的
//     旧口径**保持不变**（金标 `ipv6_bare_is_rejected` 冻着它）。
//   - **端口范围 1-65535**：`host:0` / `host:abc` 仍按「没给端口」处理（金标 `port_zero_text` /
//     `port_not_numeric` 的口径），但 `host:70000` 这种**明确的越界值**不再静默降级成 22。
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

// splitHostPort 把 hostPort 拆成 (host, portText)。
//
// 两条路：带方括号的 IPv6 走第一条（`[v6]` / `[v6]:port`），其余照旧按**第一个**冒号切 ——
// 那个旧口径是金标钉住的（`two_colons` 期望 `example.com:22:33` 仍解析成 host=example.com、无端口），
// 所以只有两种形态改变结果：方括号形态，以及「看起来就是裸 IPv6」的形态。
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
		// 旧口径（金标 `ipv6_bare_is_rejected`）：`::1` 这类 host 为空的写法照旧报通用格式错误。
		return "", "", errorf("目标格式不对：%s（应为 [user@]host[:port]）", pytext.Repr(spec))
	}
	if strings.Contains(hostPort, "::") {
		// 裸 IPv6（`2001:db8::1`）：按第一个冒号切只会得到 host=`2001` —— 连到一台不相干的
		// 主机。只认 `::` 这一种形态：`example.com:22:33` 那种多段冒号是金标 `two_colons` 的
		// 口径（照旧当 host + 非数字端口），不能一起拒掉。
		return "", "", errorf("目标格式不对：%s（IPv6 请写成 [地址]:端口）", pytext.Repr(spec))
	}
	return host, portText, nil
}

// checkTargetWord 拒绝会变成 ssh **选项**、或弄坏 argv 的目标片段（D1 的核心）。
//
// 拒绝面刻意收窄到「一定会出事」的三类：`-` 开头、空白、控制字符。别顺手扩成
// 「只允许字母数字」—— 那会让 `_` / `%` / 国际化域名这些合法 host 跟着红。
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

// ToDict 目标的外部视图：**只报"是否用密码"，绝不报秘密**。
func (t Target) ToDict() map[string]any {
	return map[string]any{
		"host": t.Host, "user": t.User, "port": t.Port,
		"identity": t.Identity, "proxy_jump": t.ProxyJump,
		"root": t.Root, "python": t.Python, "uses_password": t.UsesPassword(),
	}
}

// SSHArgv 构造 ssh 命令（**这是契约**：金标逐字断言参数顺序与语义）。
//
// 有密码时：`BatchMode=yes` 换成密码认证的两个 `-o`（否则 ssh 根本不会尝试密码），
// 密码本身**不进 argv** —— 只通过 `SSHEnv` 里的助手路径交付。
func (t Target) SSHArgv(command string) []string {
	return t.sshArgv(command, 0)
}

// SSHArgvWithConnectTimeout 同 `SSHArgv`，但把 `ConnectTimeout` 换成给定秒数（D9，v0.56.181）。
//
// `seconds <= 0`（或正好等于契约里的 10）时**逐字节等同 `SSHArgv`** —— 金标与既有调用点
// 的 argv 一个字节都不变；只有调用方显式要改时才会多出一对不同值的 `-o`。
func (t Target) SSHArgvWithConnectTimeout(command string, seconds int) []string {
	return t.sshArgv(command, seconds)
}

// sshArgv 真正拼 argv 的那一层（**顺序是契约**）：选项 → 端口 → 私钥 → 跳板 → 目标 → 命令。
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

// replaceConnectTimeout 把 `-o ConnectTimeout=<旧值>` 换成给定秒数（**原地替换**，位置不变）。
//
// 为什么要"原地"而不是 append 一对新的：ssh 的 `-o` 是**后写覆盖前写**，append 也能生效，
// 但 argv 里会同时出现两个 `ConnectTimeout` —— 读日志的人分不清哪个生效，金标也对不上
// "一个选项只出现一次"的既有形状。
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

// cutLast 等价 Python 的 `str.rpartition(sep)` 的 `(before, after)` 两段。
func cutLast(text, sep string) (string, string, string) {
	index := strings.LastIndex(text, sep)
	if index < 0 {
		return "", "", text
	}
	return text[:index], sep, text[index+len(sep):]
}

// isDigits 等价 Python 的 `str.isdigit()` 对**纯 ASCII 数字**的判断。
//
// 注意 `isdigit()` 还认上标数字（`"²".isdigit()` 为真）—— 但 `int("²")` 会抛异常，
// 而参考实现写的是 `int(port_text) if port_text.isdigit() else 0`：真给上标数字会**崩**。
// 这里按 ASCII 数字判定（金标用例 `port_not_numeric` 钉住常规路径）。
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
