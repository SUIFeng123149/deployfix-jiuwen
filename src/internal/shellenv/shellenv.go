// Package shellenv 是**Shell 语义分流**（行为等价迁移自 src/deployfix/shellenv.py）：
// "同一件事在 POSIX 与 Windows 上分别怎么执行"。
//
// 为什么单独一层：P3 的目标是"没有 WSL 的 Windows 上也能部署"，而"跑一条命令 / 一个脚本"
// 在两个平台上**根本不是同一件事**（shell 串、脚本扩展名、退出码透传、环境变量、串联符全不同）。
//
// 三条真机教训直接写进实现（对应 Python 侧文件的注释）：
//
//  1. **PowerShell 的 `-Command` 默认不透传退出码** → 一律在尾巴上补 `PS_EXIT_TAIL`
//     （否则"脚本失败但 CI/agent 以为成功"= 最危险的假绿）；
//  2. **不能拿 WSL interop 的 `sh` 当 Windows 的 `sh`**（`shutil.which("cmd")` 在 WSL 里会命中
//     `/mnt/c/Windows/system32/cmd.exe`）→ `isWindowsBinary` 把 interop 露出来的 Windows 工具
//     挡在"本平台可用工具"之外；
//  3. **`.ps1` 用 `-File` 会把"最后一条原生命令失败"报成成功** → 一律用
//     `-Command "& '<脚本>'" + PS_EXIT_TAIL` 包装（真机实测对比见 Python 侧文档表）。
//
// 两个平台的差异都靠注入的 `Which`（默认 `exec.LookPath`）做**可测**判定 —— 金标用假 which 表
// 造出"Linux 上装了 pwsh"、"Windows 上只有 cmd"这类确定性场景。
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

// SysExecutable 对应 Python 的 `sys.executable`。
//
// **有意差异**（docs/dev/go-architecture.md §10.4）：Python 用它跑 `.py` 脚本（= 引擎自己的解释器），
// Go 二进制没有"自己的解释器"，所以先看这个注入值，为空则按 `python3`/`python` 从 PATH 找。
var SysExecutable = ""

// ── 常量（这些字符串会被写进要执行的命令里，所以是**契约**）────────────────────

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

// psErrorPatterns 是 PowerShell 的"错误字样"（识别"退出码 0 但其实是失败"的假绿）。
//
// 与 Python `re` 的差别必须显式补上（否则"假绿检测器"会在中文旁边漏报/误报）：
//   - Python 3 的 `\b` 是 **Unicode** 边界（`\w` = `[\p{L}\p{N}_]`），Go 的 `\b` 只有 ASCII
//     → 带 `\b` 的模式改写成"吃掉一个非词字符或行首/行尾"（RE2 没有 lookaround，
//     但这里只问"存不存在匹配"，所以消费边界字符是等价的）；
//   - `\s` 在 Python 的 str 模式里等于 `str.isspace()` 的集合（含 U+00A0 等），Go 的 `\s`
//     只有 `[\t\n\f\r ]` → 显式写出 Python 的那个字符类（`pySpaceClass`）。
var pySpaceClass = `[\t\n\v\f\r \x{001c}-\x{001f}\x{0085}\x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}]`

// pyWordBoundary 把一个"字面量词"包成 Python `\b词\b` 的等价物。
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

// PSErrorPatternSources 是上面这些正则的源码（诊断/单测用）。
//
// **不进口径**：它是 Go 方言的写法（Unicode 边界被展开成字符类），与 Python 的正则源码
// 逐字不同 —— 契约是"哪些输出算 PowerShell 报错"（行为），不是正则文本。
func PSErrorPatternSources() []string {
	out := make([]string, 0, len(psErrorPatterns))
	for _, pattern := range psErrorPatterns {
		out = append(out, pattern.String())
	}
	return out
}

// ── 找出"像 PowerShell 报错"的输出 ────────────────────────────────────────────

// LooksLikePSError 判断输出"看起来像 PowerShell 报错"吗（用于识别假绿）。
//
// **背景（真机实测）**：PowerShell 的**非终止错误**不会让退出码非 0 —— 脚本里一句
// `Get-Item C:\不存在` 失败后进程照样 `exit 0`，所以"退出码 0"不能单独当成功证据。
//
// 注意 `text[:20000]` 是**按字符**截断（docs/dev/go-architecture.md §10.4 第 7 条），不是按字节。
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

// IsWindows 复刻 `_is_windows`：`platform_name or sys.platform` 的 startswith("win") 或 == "nt"。
//
// platformName 为空 = 用当前宿主平台（Go 的 `runtime.GOOS`，对应 Python 的 `sys.platform`）。
func IsWindows(platformName string) bool {
	system := strings.ToLower(platformName)
	if system == "" {
		system = strings.ToLower(hostPlatform())
	}
	return strings.HasPrefix(system, "win") || system == "nt"
}

// IsWindowsBinary 判断"找到的东西"其实是 **Windows 的**可执行文件（`.exe`/`.cmd`/`.bat`）吗。
//
// 为什么要这一步（v0.28.0 实测）：WSL 里 `shutil.which("cmd")` 会命中
// `/mnt/c/Windows/system32/cmd.exe`，于是"在 Linux 上跑 .cmd"被判成可行 —— 然后拿着 Linux 路径
// 喂给 cmd.exe，报"系统找不到指定的路径"。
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

// posixExe 在 POSIX 侧找一个工具（**排除 interop 露出来的 Windows 二进制**）。
func posixExe(name string, which Which) string {
	find := whichOr(which)
	found := find(name)
	if IsWindowsBinary(found) {
		return ""
	}
	return found
}

// windowsExe 在 Windows 侧找一个工具。
//
// **宿主不是 Windows 时只认 Windows 形态的路径**（v0.28.0 实测）：在 Linux 上按
// `platform_name="win32"` 模拟时 `shutil.which("sh")` 会返回 `/usr/bin/sh` —— 那是 Linux 的 sh。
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

// PowershellExe 返回 PowerShell 可执行文件（优先 `pwsh` = PowerShell 7，其次 Windows PowerShell）。
//
// POSIX 上只认 `pwsh`（PowerShell Core 真是跨平台的），**不认** interop 露出来的 `powershell.exe`。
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

// psMarkers 是"这条命令串更像 PowerShell"的标记（**收紧了**：`%` 太泛，`printf '%s'` 也会命中）。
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

// PickShell **按命令内容**挑 shell（Windows 上 PowerShell 与 cmd 的语法不通用）。
//
//   - POSIX → `posix`；
//   - Windows + 含 cmd 专有标记 → `cmd`（PowerShell 5.1 **不支持 `&&`**）；
//   - Windows + 含 PowerShell 标记 → `powershell`；
//   - Windows + 看不出来 → 本机默认 shell（`powershell`，能力更强且退出码尾巴是 PS 的）。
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

// ShellArgv 把一条**命令串**变成可执行的 argv（平台分流 + 退出码透传）。
//
// shell 为空 = 自动挑（见 PickShell）；显式给 `posix`/`powershell`/`cmd` 可覆盖。
// Windows 上找不到所需 shell → 返回空切片（调用方据此明说做不到，**不要**去用 WSL 的）。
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

// ── 脚本 → argv ───────────────────────────────────────────────────────────────

// ScriptPlan 是一个脚本"该怎么跑"的结论（跑不了时 Reason 是给人看的下一步）。
type ScriptPlan struct {
	Path   string
	Argv   []string
	Kind   string // posix | powershell | cmd | python | node | ...
	Tool   string // 用到的解释器/外壳
	Reason string
}

// OK 等价 Python 的 `ScriptPlan.ok`（有 argv 才算能跑）。
func (p ScriptPlan) OK() bool { return len(p.Argv) > 0 }

// ToDict 等价 Python 的 `to_dict()`（键序一致：path/argv/kind/tool/ok/reason）。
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

// powershellRunScript 用 `-Command "& '<脚本>'" + 退出码尾巴` 跑 `.ps1`（**不是** `-File`）。
//
// 真机实测对比（Windows PowerShell 5.1）：`-File` 下"脚本里最后一条原生命令失败"会被报成
// 成功（`cmd /c exit 5` → 0），而 `-File` 只对显式 `exit N` 正确。这正是部署脚本最常见的
// 失败形态（`mvn package` 失败但脚本没写 `exit`）→ 所以用包装形式。
func powershellRunScript(exe string, path string) []string {
	return []string{exe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-Command", PSUtf8Prefix + "& " + psQuote(path) + PSExitTail}
}

// ScriptEncodingHint `.ps1` 的编码提示（**只提示、不改用户文件**）。
//
// 真机实测：Windows PowerShell **5.1** 把没有 BOM 的 `.ps1` 按 ANSI(GBK) 读 —— UTF-8 无 BOM
// 且含中文的脚本会输出乱码（实测 `中文` → `涓?枃`）。PowerShell 7（`pwsh`）默认按 UTF-8 读。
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

// pySuffix 复刻 Python `pathlib.PurePath.suffix`（**别用 filepath.Ext**：两者对点开头的文件不同）。
//
// 3.10 的实现是：
//
//	name = self.name; i = name.rfind('.')
//	return name[i:] if 0 < i < len(name) - 1 else ''
//
// 于是 `.bashrc` → ""（点在开头）、`a.` → ""（点在末尾）、`a.b.c` → ".c"。
// `name` 只按 `/` 切（POSIX 语义），所以 `C:\x\deploy.ps1` 会整串当名字、suffix = ".ps1"。
func pySuffix(path string) string {
	name := lastPathComponent(path)
	index := strings.LastIndex(name, ".")
	if index <= 0 || index >= len(name)-1 {
		return ""
	}
	return name[index:]
}

// shebangKind 无扩展名脚本：看 shebang 里的**解释器名**（`#!/usr/bin/env python3` → `python3`）。
//
// 返回**真实名字**而不是"家族名"（v0.28.0 实测）：第一版把 `python3` 归一成 `python`，于是
// `find("python")` 找不到（本机只有 `python3`）→ 明明能跑的脚本被判成"本机没有"。
func shebangKind(path string) string {
	fh, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer fh.Close()
	// Python 是 `fh.readline(200)`：**最多 200 字节或到换行**，然后按 UTF-8 容错解码 + strip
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

// lastPathComponent 复刻 Python 的 `p.rsplit("/", 1)[-1]`（只按 `/` 切）。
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

// ScriptArgv 项目自带脚本 → 可执行 argv（**按平台选解释器，跑不了就如实说**）。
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
		// Windows 上跑 .sh：需要 Git Bash / WSL —— **明确找**，绝不拿 WSL interop 的 sh 冒充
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

// DefaultScriptNames 按平台排好序的"项目自带脚本"候选名（**平台自己的排在前面**）。
//
// 为什么需要：项目里同时有 `deploy.sh` 与 `deploy.ps1` 时，Windows 上该跑 `.ps1`、
// POSIX 上该跑 `.sh` —— 挨个试会先撞到"跑不了的那个"，然后报一个看不懂的错。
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

// Describe 能力自述（给 doctor/诊断包用）：**本机**能跑命令串的是什么、有没有。
//
// 只报**真正属于本平台**的工具：Linux 上不会把 interop 露出来的 `cmd.exe` 报成"可用"。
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
