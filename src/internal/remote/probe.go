package remote

import (
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// ProbeResult 远端事实（一次 SSH 往返拿到）。字段名与参考实现的 `RemoteProbe` 一一对应。
type ProbeResult struct {
	Reachable        bool
	OSName           string
	Arch             string
	Python           string
	PythonVersion    string
	Installed        bool
	InstalledVersion string
	Error            string
	Raw              string
}

// ToDict 外部视图（键名与参考实现的 `to_dict()` 一致；`raw` **不进**视图）。
func (p ProbeResult) ToDict() map[string]any {
	return map[string]any{
		"reachable": p.Reachable, "os": p.OSName, "arch": p.Arch,
		"python": p.Python, "python_version": p.PythonVersion,
		"installed": p.Installed, "installed_version": p.InstalledVersion,
		"error": p.Error,
	}
}

// OrderedDict 按**参考实现的声明序**输出（`RemoteProbe.to_dict()` 的字段顺序）。
//
// `last_probe` 会原样写进 `remotes.json`，而那是**两侧互读的字节契约** —— 键序不能随手改。
func (p ProbeResult) OrderedDict() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("reachable", p.Reachable),
		pyjson.F("os", p.OSName),
		pyjson.F("arch", p.Arch),
		pyjson.F("python", p.Python),
		pyjson.F("python_version", p.PythonVersion),
		pyjson.F("installed", p.Installed),
		pyjson.F("installed_version", p.InstalledVersion),
		pyjson.F("error", p.Error),
	)
}

// probeScript 探测脚本：一行一行输出 `KEY=VALUE`，由 `ParseProbe` 解析。
//
// 用 POSIX sh 子集 + 容错（每条探测失败都不中断）：远端可能是极简容器镜像。
// 注意它**以换行开头**（参考实现是 `r"""` 后紧跟换行），且 `{root}` 会被替换成目标的 root。
const probeScript = `
uname -s 2>/dev/null | sed 's/^/OS=/'
uname -m 2>/dev/null | sed 's/^/ARCH=/'
for p in "$PY" python3 python; do
  [ -n "$p" ] || continue
  if command -v "$p" >/dev/null 2>&1; then
    printf 'PYTHON=%s\n' "$(command -v "$p")"
    "$p" -c 'import sys;print("PYVER=%d.%d.%d" % sys.version_info[:3])' 2>/dev/null
    break
  fi
done
if [ -f "{root}/bundle.json" ]; then
  printf 'INSTALLED=1\n'
  sed -n 's/.*"version": *"\([^"]*\)".*/INSTALLED_VERSION=\1/p' "{root}/bundle.json" | head -1
fi
`

// probeCommand 组装探测命令（**这是契约**：金标逐字断言 argv）。
//
// 形态：`PY=<引号化的解释器> sh -c <引号化的脚本>`；解释器为空时写 `""`（而不是留空）。
func probeCommand(target Target) string {
	script := strings.ReplaceAll(probeScript, "{root}", target.Root)
	python := `""`
	if target.Python != "" {
		python = pytext.Quote(target.Python)
	}
	return "PY=" + python + " sh -c " + pytext.Quote(script)
}

// Probe 探测远端（一次往返）：可达性 / 平台 / Python / 既有安装。
//
// 返回的 error 只有一种：runner 抛出的是 `*Error`（如"本机没有 ssh 命令"）——
// 它**原样上抛**；其余异常折成 `Error` 字段里的"SSH 调用失败：…"（与参考实现一致）。
func Probe(target Target, env Env) (ProbeResult, error) {
	code, out, err := callSSH(env, target, probeCommand(target), env.probeTimeout())
	if err != nil {
		if remoteErr, ok := isRemoteError(err); ok {
			return ProbeResult{}, remoteErr
		}
		return ProbeResult{Error: "SSH 调用失败：" + err.Error()}, nil
	}
	result := ParseProbe(out)
	result.Raw = out
	if !result.Reachable {
		if code != 0 {
			result.Error = ExplainSSHFailure(code, out, target)
		} else {
			result.Error = "远端没有返回可解析的探测输出：" +
				pytext.TruncateRunes(strings.TrimSpace(out), 200)
		}
	}
	return result, nil
}

// probeTimeoutSeconds 探测的默认超时（参考实现 `probe(..., timeout=30)`）。
const probeTimeoutSeconds = 30

// ParseProbe 解析探测输出（纯函数，便于单测）。
//
// `Reachable` 由**是否解析到事实**决定（而不是"命令退出了"）：探测脚本每条命令都容错，
// 所以"socket 通了但宿主什么都没有"也可能 rc=0 —— 只有拿到 `OS=`/`ARCH=`/`PYTHON=`/`INSTALLED=`
// 才说明我们真的与远端说上话了。
func ParseProbe(output string) ProbeResult {
	result := ProbeResult{}
	for _, line := range pytext.SplitLines(output) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "OS":
			result.OSName = strings.ToLower(strings.TrimSpace(value))
		case "ARCH":
			result.Arch = strings.TrimSpace(value)
		case "PYTHON":
			result.Python = strings.TrimSpace(value)
		case "PYVER":
			result.PythonVersion = strings.TrimSpace(value)
		case "INSTALLED":
			result.Installed = strings.TrimSpace(value) == "1"
		case "INSTALLED_VERSION":
			result.InstalledVersion = strings.TrimSpace(value)
			result.Installed = true
		}
	}
	result.Reachable = result.OSName != "" || result.Arch != "" ||
		result.Python != "" || result.Installed
	return result
}

// ExplainSSHFailure 把 ssh 的退出码/输出翻译成"下一步做什么"。
func ExplainSSHFailure(code int, output string, target Target) string {
	text := strings.ToLower(output)
	// 主机密钥变更（D5）：ssh 说得非常清楚（`REMOTE HOST IDENTIFICATION HAS CHANGED` /
	// `Host key verification failed`），但老代码没有这条分支 ⇒ 落进下面的兜底，用户看到的是
	// **Python 列表 repr**（`['@@@@@@@@…']`），既不可读也不告诉人下一步。这条必须排在
	// `permission denied` 之前：密钥变更的输出里**同时**含认证失败的味道，先认就会误诊。
	if strings.Contains(text, "remote host identification has changed") ||
		strings.Contains(text, "host key verification failed") {
		return "主机密钥变了：确认这台机器可信后执行 ssh-keygen -R " + target.Host + " 再试"
	}
	// v0.56.46（用户报的「原来用私钥能连的机器突然连不上」）：这是**最容易被误诊**的一类 ——
	// ssh 其实说得很清楚（"UNPROTECTED PRIVATE KEY FILE"/"bad permissions"），老代码却把它
	// 归到"认证失败，请确认已配置免密登录"，用户越查越远。这里点明：**私钥被拒用**。
	if strings.Contains(text, "unprotected private key") || strings.Contains(text, "bad permissions") ||
		strings.Contains(text, "permissions are too open") {
		who := target.Identity
		if who == "" {
			who = "（登记里的私钥路径）"
		}
		return "私钥被 ssh 拒绝使用（" + who + "）：这个文件的权限「别人也能读」，" +
			"ssh 宁可不认证。修法：Windows 上执行 " +
			`icacls "` + who + `" /inheritance:r /grant:r "%USERNAME%:F" ` +
			`/grant:r "SYSTEM:F" /grant:r "Administrators:F"；` +
			"Linux/macOS 上执行 chmod 600 \"" + who + "\""
	}
	// D12（v0.56.180）：`NumberOfPasswordPrompts=1` 过不了多轮认证 —— 2FA 的第二问是验证码，
	// askpass 助手只会答 `no`。这不是「配置不对」，是**这条路走不通**；与其让用户反复重填密码，
	// 不如直说「要用密钥或 ssh-agent」。必须排在下面那条 permission denied 之前：
	// 2FA 的失败文本里同样含 `Permission denied`。
	if strings.Contains(text, "keyboard-interactive") &&
		(strings.Contains(text, "permission denied") || strings.Contains(text, "authentications that can continue")) {
		return "目标要二次验证（2FA / 验证码）：本程序只答得了密码那一问，过不了第二问 —— " +
			"请给这台机器配密钥（--identity）或 ssh-agent 再连"
	}
	if strings.Contains(text, "permission denied") || strings.Contains(text, "publickey") {
		return "SSH 认证失败（" + target.Label() + "）：请确认已配置免密登录" +
			"（如 ssh-copy-id " + target.Dest() + "），或用 --identity 指定私钥"
	}
	if strings.Contains(text, "could not resolve hostname") || strings.Contains(text, "name or service not known") {
		return "主机名解析失败（" + target.Host + "）：检查拼写与 DNS/VPN"
	}
	if strings.Contains(text, "connection refused") {
		return "连接被拒（" + target.Label() + "）：确认目标机 sshd 在跑、端口是否正确"
	}
	if strings.Contains(text, "timed out") || strings.Contains(text, "timeout") {
		return "连接超时（" + target.Label() + "）：可能被防火墙拦或需要跳板机（--proxy-jump）"
	}
	if strings.Contains(text, "no route to host") || strings.Contains(text, "network is unreachable") {
		return "网络不可达（" + target.Label() + "）：确认在同一个网络/VPN 内"
	}
	// 兜底：参考实现写的是 `(output or '').strip().splitlines()[-1:] or ''` —— `[-1:]` 是**切片**，
	// 于是这里渲染出的是 **Python 列表的 repr**（`['最后一行']`）。这不是笔误，是既有行为，
	// 逐字对齐（`pytext.Repr` 连引号选择都要一样）。
	lines := pytext.SplitLines(strings.TrimSpace(output))
	tail := ""
	if len(lines) > 0 {
		tail = "[" + pytext.Repr(lines[len(lines)-1]) + "]"
	}
	return "SSH 失败（退出码 " + strconv.Itoa(code) + "）：" + tail
}
