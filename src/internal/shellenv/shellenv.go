package shellenv

import (
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"deployfix/src/internal/pytext"
)

// Which 是"找可执行文件"的注入点（对应 Python 侧每个函数的 `which=` 形参）。
// 找不到返回空串（Python 侧是 None）。
type Which func(name string) string

// LookPath 是默认的 Which（Python 的 `shutil.which`）。
func LookPath(name string) string {
	found, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	return found
}

var SysExecutable = ""

// PosixScriptSuffixes / WindowsScriptSuffixes：POSIX 侧脚本扩展名（含"无扩展名 + shebang"的情形）。
var (
	PosixScriptSuffixes   = []string{".sh", ".bash", ".zsh", ".ksh"}
	WindowsScriptSuffixes = []string{".ps1", ".cmd", ".bat"}
)

// InterpreterSuffixes：其它语言脚本（两边都能跑，只要有解释器）。
var InterpreterSuffixes = map[string][]string{
	".py": {"python3", "python"}, ".js": {"node"}, ".rb": {"ruby"}, ".pl": {"perl"},
}

// PSExitTail：把 PowerShell 的退出码透传出去（没有它 = "失败了也报成功"）。
const PSExitTail = "; if ($LASTEXITCODE -ne $null) { exit $LASTEXITCODE } " +
	"elseif ($?) { exit 0 } else { exit 1 }"

// PSUtf8Prefix：让子进程的输出固定成 UTF-8（中文 Windows 上 PS 默认按 OEM 代码页写 stdout）。
const PSUtf8Prefix = "[Console]::OutputEncoding=[Text.Encoding]::UTF8; "

var pySpaceClass = `[\t\n\v\f\r \x{001c}-\x{001f}\x{0085}\x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}]`

func pyWordBoundary(literal string) string {
	const notWord = `[^\p{L}\p{N}_]`
	return `(?:^|` + notWord + `)` + literal + `(?:` + notWord + `|$)`
}

var psErrorPatterns = []*regexp.Regexp{
	regexp.MustCompile(pyWordBoundary(`CategoryInfo`)),
	regexp.MustCompile(pyWordBoundary(`FullyQualifiedErrorId`)),
	regexp.MustCompile(`(?i)Cannot find (path|drive)`),
	regexp.MustCompile(`(?i)is not recognized as the name of a cmdlet`),
	regexp.MustCompile(pyWordBoundary(`CommandNotFoundException`)),
	regexp.MustCompile(pyWordBoundary(`UnauthorizedAccessException`)),
	regexp.MustCompile(pyWordBoundary(`ParameterBindingException`)),
	regexp.MustCompile(`(?m)^` + pySpaceClass + `*\+ `),
}

func PSErrorPatternSources() []string {
	out := make([]string, 0, len(psErrorPatterns))
	for _, pattern := range psErrorPatterns {
		out = append(out, pattern.String())
	}
	return out
}

// ── 找出"像 PowerShell 报错"的输出 ────────────────────────────────────────────

func LooksLikePSError(text string) bool {
	sample := pytext.TruncateRunes(text, 20000)
	for _, pattern := range psErrorPatterns {
		if pattern.MatchString(sample) {
			return true
		}
	}
	return false
}

// hostPlatform 对应 Python 的 `sys.platform`（IsWindows 拿它当"当前宿主"的默认值）。
func hostPlatform() string { return runtime.GOOS }

// ── 平台判定与"找工具" ────────────────────────────────────────────────────────

func IsWindows(platformName string) bool {
	system := strings.ToLower(platformName)
	if system == "" {
		system = strings.ToLower(hostPlatform())
	}
	return strings.HasPrefix(system, "win") || system == "nt"
}

func IsWindowsBinary(path string) bool {
	if path == "" {
		return false
	}
	low := strings.ToLower(strings.ReplaceAll(path, "/", "\\"))
	for _, suffix := range []string{".exe", ".cmd", ".bat", ".com"} {
		if strings.HasSuffix(low, suffix) {
			return true
		}
	}
	return strings.HasPrefix(low, "\\mnt\\c\\")
}

func posixExe(name string, which Which) string {
	find := whichOr(which)
	found := find(name)
	if IsWindowsBinary(found) {
		return ""
	}
	return found
}

func windowsExe(name string, which Which) string {
	find := whichOr(which)
	found := find(name)
	if found == "" {
		found = find(name + ".exe")
	}
	if found == "" {
		return ""
	}
	if !IsWindows("") && !IsWindowsBinary(found) {
		return ""
	}
	return found
}

func whichOr(which Which) Which {
	if which != nil {
		return which
	}
	return LookPath
}

// ── shell 分流 ────────────────────────────────────────────────────────────────

// ShellKind 这台机器上"跑命令串"该用哪种 shell：`posix` / `powershell` / `cmd`。
func ShellKind(platformName string, which Which) string {
	if IsWindows(platformName) {
		find := whichOr(which)
		if find("pwsh") != "" || find("powershell") != "" {
			return "powershell"
		}
		return "cmd"
	}
	return "posix"
}

func PowershellExe(which Which, platformName string) string {
	find := whichOr(which)
	candidates := []string{find("pwsh")}
	if IsWindows(platformName) {
		candidates = append(candidates, find("powershell"))
	}
	for _, found := range candidates {
		if found == "" {
			continue
		}
		if !IsWindows(platformName) && IsWindowsBinary(found) {
			continue
		}
		return found
	}
	return ""
}

var psMarkers = []string{"$env:", "Get-", "Set-", "New-", "Remove-", "Test-Path", "Write-Host",
	"Select-Object", "ForEach-Object", "ConvertTo-", "-ErrorAction",
	"Invoke-", "$PSVersionTable", "Test-NetConnection"}

// cmdMarkerPatterns 是 cmd 专有标记（`%VAR%`/`&&`/`if exist`/`>nul`…）。
var cmdMarkerPatterns = []*regexp.Regexp{
	regexp.MustCompile(`%[A-Za-z_][A-Za-z0-9_]*%`),
	regexp.MustCompile(`&&|\|\|`),
	regexp.MustCompile(`(?i)\bif\s+(not\s+)?exist\b`),
	regexp.MustCompile(`(?i)\bfor\s+/f\b`),
	regexp.MustCompile(`(?i)>\s*nul\b`),
	regexp.MustCompile(`(?i)\bfindstr\b`),
	regexp.MustCompile(`(?i)\btasklist\b`),
	regexp.MustCompile(`(?i)\bexit\s+/b\b`),
}

func PickShell(command string, platformName string, which Which) string {
	if !IsWindows(platformName) {
		return "posix"
	}
	text := command
	hasCmd := false
	for _, pattern := range cmdMarkerPatterns {
		if pattern.MatchString(text) {
			hasCmd = true
			break
		}
	}
	hasPS := false
	lower := strings.ToLower(text)
	for _, marker := range psMarkers {
		if strings.Contains(lower, strings.ToLower(marker)) {
			hasPS = true
			break
		}
	}
	if hasCmd && !hasPS {
		return "cmd"
	}
	if hasPS {
		return "powershell"
	}
	return ShellKind(platformName, which)
}

func ShellArgv(command string, platformName string, shell string, which Which) []string {
	windows := IsWindows(platformName)
	kind := shell
	if kind == "" {
		kind = PickShell(command, platformName, which)
	}
	switch kind {
	case "posix":
		var exe string
		if windows {
			exe = windowsExe("sh", which)
		} else {
			exe = posixExe("sh", which)
		}
		if exe == "" && !windows {
			exe = posixExe("bash", which)
		}
		if exe == "" {
			return []string{}
		}
		return []string{exe, "-c", command}
	case "powershell":
		exe := PowershellExe(which, platformName)
		if exe == "" {
			return []string{}
		}
		return []string{exe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
			"-Command", PSUtf8Prefix + command + PSExitTail}
	case "cmd":
		if !windows {
			return []string{} // POSIX 上没有 cmd.exe（interop 露出来的不算）
		}
		exe := windowsExe("cmd", which)
		if exe == "" {
			exe = `C:\Windows\System32\cmd.exe`
		}
		return []string{exe, "/d", "/c", command}
	}
	return []string{}
}

// ScriptPlan 是一个脚本"该怎么跑"的结论（跑不了时 Reason 是给人看的下一步）。
type ScriptPlan struct {
	Path   string
	Argv   []string
	Kind   string // posix | powershell | cmd | python | node | ...
	Tool   string // 用到的解释器/外壳
	Reason string
}

func (p ScriptPlan) OK() bool { return len(p.Argv) > 0 }

func (p ScriptPlan) ToDict() map[string]any {
	argv := make([]any, len(p.Argv))
	for i, item := range p.Argv {
		argv[i] = item
	}
	return map[string]any{
		"path": p.Path, "argv": argv, "kind": p.Kind,
		"tool": p.Tool, "ok": p.OK(), "reason": p.Reason,
	}
}

// Display 给人看的一行（Windows 路径含空格，所以只做展示，不当命令执行）。
func (p ScriptPlan) Display() string {
	parts := make([]string, 0, len(p.Argv))
	for _, part := range p.Argv {
		if strings.Contains(part, " ") {
			parts = append(parts, `"`+part+`"`)
		} else {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, " ")
}

// psQuote PowerShell 单引号字符串里的路径（`'` 要写成 `”`）。
func psQuote(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "''") + "'"
}

func powershellRunScript(exe string, path string) []string {
	return []string{exe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-Command", PSUtf8Prefix + "& " + psQuote(path) + PSExitTail}
}

func ScriptEncodingHint(path string, plan ScriptPlan) string {
	if strings.ToLower(pySuffix(path)) != ".ps1" ||
		strings.Contains(strings.ToLower(lastPathComponent(plan.Tool)), "pwsh") {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if strings.HasPrefix(string(raw), "\xef\xbb\xbf") {
		return ""
	}
	ascii := true
	for _, b := range raw {
		if b >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return ""
	}
	return lastPathComponent(path) + " 含非 ASCII 字符但没有 UTF-8 BOM：Windows PowerShell 5.1 会按 ANSI 读" +
		"→ 中文会变乱码（存成 UTF-8 with BOM，或改用 PowerShell 7 的 pwsh）"
}

func pySuffix(path string) string {
	name := lastPathComponent(path)
	index := strings.LastIndex(name, ".")
	if index <= 0 || index >= len(name)-1 {
		return ""
	}
	return name[index:]
}

func shebangKind(path string) string {
	fh, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer fh.Close()
	buf := make([]byte, 200)
	n, _ := fh.Read(buf)
	first := strings.TrimSpace(string(buf[:n]))
	if index := strings.IndexAny(first, "\r\n"); index >= 0 {
		first = strings.TrimSpace(first[:index])
	}
	if !strings.HasPrefix(first, "#!") {
		return ""
	}
	var parts []string
	for _, part := range strings.Fields(strings.TrimSpace(first[2:])) {
		if !strings.HasPrefix(part, "-") {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	// `#!/usr/bin/env python3` 的真正解释器在 env 后面
	name := parts[0]
	if base := lastPathComponent(parts[0]); base == "env" && len(parts) > 1 {
		name = parts[1]
	}
	return strings.ToLower(lastPathComponent(name))
}

func lastPathComponent(path string) string {
	if index := strings.LastIndex(path, "/"); index >= 0 {
		return path[index+1:]
	}
	return path
}

// interpreterFamilies 是家族兜底：shebang 写了 `python`（或 `python3`）时，本机装的是哪个就用哪个。
var interpreterFamilies = map[string][]string{
	"python": {"python3", "python"}, "python3": {"python3", "python"},
	"python2": {"python2"}, "sh": {"sh", "bash"}, "bash": {"bash", "sh"},
	"zsh": {"zsh", "bash"}, "pwsh": {"pwsh", "powershell"},
	"powershell": {"pwsh", "powershell"},
}

// interpreterCandidates 解释器名的候选顺序（先试原名，再试同家族，去重保序）。
func interpreterCandidates(name string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, candidate := range append([]string{name}, interpreterFamilies[strings.ToLower(name)]...) {
		if candidate == "" || seen[candidate] {
			continue
		}
		seen[candidate] = true
		out = append(out, candidate)
	}
	return out
}

func ScriptArgv(path string, platformName string, which Which) ScriptPlan {
	plan := ScriptPlan{Path: path, Argv: []string{}}
	suffix := strings.ToLower(pySuffix(path))
	windows := IsWindows(platformName)

	if slices.Contains(WindowsScriptSuffixes, suffix) {
		if suffix == ".ps1" {
			exe := PowershellExe(which, platformName)
			if exe != "" {
				plan.Argv = powershellRunScript(exe, path)
				plan.Kind, plan.Tool = "powershell", exe
				return plan
			}
			plan.Reason = "找不到 PowerShell（Windows 自带 powershell.exe，" +
				"或装 PowerShell 7 的 pwsh）→ 无法执行 .ps1"
			return plan
		}
		if !windows {
			plan.Reason = "`.cmd`/`.bat` 是 Windows 专用（cmd.exe 的批处理）——" +
				"POSIX 上跑不了；请改用 `.sh`，或用 Git Bash/WSL 显式跑等效命令"
			return plan
		}
		exe := windowsExe("cmd", which)
		if exe == "" {
			exe = `C:\Windows\System32\cmd.exe`
		}
		plan.Argv = []string{exe, "/d", "/c", path}
		plan.Kind, plan.Tool = "cmd", exe
		return plan
	}

	shebang := shebangKind(path)
	if slices.Contains(PosixScriptSuffixes, suffix) ||
		(suffix == "" && slices.Contains([]string{"sh", "bash", "zsh"}, shebang)) {
		var sh string
		if windows {
			sh = windowsExe("sh", which)
		} else {
			sh = posixExe("sh", which)
		}
		if sh == "" && !windows {
			sh = posixExe("bash", which)
		}
		if sh != "" {
			plan.Argv = []string{sh, path}
			plan.Kind, plan.Tool = "posix", sh
			return plan
		}
		if windows {
			bash := windowsExe("bash", which)
			if bash != "" && !strings.Contains(strings.ToLower(bash), "system32") {
				plan.Argv = []string{bash, path}
				plan.Kind, plan.Tool = "posix", bash
				return plan
			}
			plan.Reason = "Windows 上跑 `.sh` 需要 Git Bash 或 WSL（并显式用 `bash`）——" +
				"本项目不会拿 WSL interop 的 `sh` 冒充 Windows shell；" +
				"请改用 `.ps1`/`.cmd`，或先装 Git Bash"
			return plan
		}
		plan.Reason = "找不到 sh/bash → 无法执行 shell 脚本"
		return plan
	}

	if names, ok := InterpreterSuffixes[suffix]; ok {
		for _, name := range names {
			var exe string
			switch {
			case strings.HasPrefix(name, "python") && suffix == ".py":
				exe = pythonExe(which)
			case windows:
				exe = windowsExe(name, which)
			default:
				exe = posixExe(name, which)
			}
			if exe != "" {
				plan.Argv = []string{exe, path}
				plan.Kind, plan.Tool = strings.TrimPrefix(suffix, "."), exe
				return plan
			}
		}
		plan.Reason = "找不到 " + names[0] + " → 无法执行 " + suffix + " 脚本"
		return plan
	}

	if shebang != "" {
		for _, name := range interpreterCandidates(shebang) {
			var exe string
			if windows {
				exe = windowsExe(name, which)
			} else {
				exe = posixExe(name, which)
			}
			if exe != "" {
				plan.Argv = []string{exe, path}
				plan.Kind, plan.Tool = shebang, exe
				return plan
			}
		}
		plan.Reason = "shebang 要 " + shebang + "，但本机没有 → 装它，或改脚本"
		return plan
	}

	plan.Reason = "认不出这个脚本该用什么跑：" + lastPathComponent(path) +
		"（没有扩展名也没有 shebang）→ 请显式指定解释器"
	return plan
}

// pythonExe 对应 Python 侧 `.py` 分支里的 `sys.executable`（见 SysExecutable 的说明）。
func pythonExe(which Which) string {
	if SysExecutable != "" {
		return SysExecutable
	}
	find := whichOr(which)
	for _, name := range []string{"python3", "python"} {
		if found := find(name); found != "" {
			if IsWindows("") && !IsWindowsBinary(found) {
				continue
			}
			return found
		}
	}
	return ""
}

func DefaultScriptNames(platformName string) []string {
	posix := []string{"install.sh", "deploy.sh", "start.sh", "run.sh", "bootstrap.sh", "setup.sh",
		"entrypoint.sh", "run-server.sh", "start-server.sh", "install", "deploy"}
	windows := []string{"deploy.ps1", "start.ps1", "install.ps1", "serve.ps1",
		"deploy.bat", "start.bat", "install.bat", "run.bat", "serve.bat"}
	if IsWindows(platformName) {
		return append(append([]string{}, windows...), posix...)
	}
	return append(append([]string{}, posix...), windows...)
}

func Describe(which Which, platformName string) map[string]any {
	find := whichOr(which)
	windows := IsWindows(platformName)
	sh, bash, cmd := "", "", ""
	if !windows {
		sh = posixExe("sh", find)
		bash = posixExe("bash", find)
	} else {
		cmd = windowsExe("cmd", find)
	}
	names := DefaultScriptNames(platformName)
	return map[string]any{
		"kind":         ShellKind(platformName, which),
		"on_windows":   windows,
		"sh":           sh,
		"bash":         bash,
		"powershell":   PowershellExe(which, platformName),
		"cmd":          cmd,
		"script_names": names[:4],
	}
}
