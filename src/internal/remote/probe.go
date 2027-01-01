package remote

import (
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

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

func (p ProbeResult) ToDict() map[string]any {
	return map[string]any{
		"reachable": p.Reachable, "os": p.OSName, "arch": p.Arch,
		"python": p.Python, "python_version": p.PythonVersion,
		"installed": p.Installed, "installed_version": p.InstalledVersion,
		"error": p.Error,
	}
}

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

func probeCommand(target Target) string {
	script := strings.ReplaceAll(probeScript, "{root}", target.Root)
	python := `""`
	if target.Python != "" {
		python = pytext.Quote(target.Python)
	}
	return "PY=" + python + " sh -c " + pytext.Quote(script)
}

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

const probeTimeoutSeconds = 30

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
	if strings.Contains(text, "remote host identification has changed") ||
		strings.Contains(text, "host key verification failed") {
		return "主机密钥变了：确认这台机器可信后执行 ssh-keygen -R " + target.Host + " 再试"
	}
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
	lines := pytext.SplitLines(strings.TrimSpace(output))
	tail := ""
	if len(lines) > 0 {
		tail = "[" + pytext.Repr(lines[len(lines)-1]) + "]"
	}
	return "SSH 失败（退出码 " + strconv.Itoa(code) + "）：" + tail
}
