// Package sandbox 是 `sandbox/{analyzer,policy,snapshot}.py`（416 行）的 Go 实现：
// **命令风险分级 → 审批策略 → 写前快照与回滚**。
//
// 这是**安全敏感**的一层，所以迁移的第一条纪律是**判据逐字照抄**（docs §12.18 / prompt.md §10 DoD
// 的"安全：T3 永不自动放行；危险命令真值表与 Python 版一致"）：
//
//   - **T3 永不自动放行**：`DecideApproval` 的 `tier == 3` 分支先把这个档位的设置**强制**成
//     `danger`，然后"没有快照 → 直接 deny"、"有快照 → 也必须用户显式确认（输入 danger）"。
//     任何"顺手放宽"都会让 `sandbox` 域的金标当场红（反证里专门留了那一处）。
//   - **危险模式命中 → tier 升到 3**（只在 `tier < 3` 时提升）+ `danger = True`。
//   - **`sudo` / `su` 出现在 argv 里 → 直接 deny**（在族记忆与档位判定**之前**）。
//   - **会话级族记忆只对 `tier <= 1` 且非 danger 生效** —— 免得"批准一次 `docker compose up`"
//     顺带放过 `docker rm` / `rm -rf`。
//   - **项目根之外的绝对路径参数 → 至少 T2**（`/dev/*` 那几个设备文件豁免；
//     Windows 的 `/c`、`/IM` 这类开关不算路径）。
//
// # 注入面（`snapshot` 那一半会写盘、会起 `git` 子进程）
//
// `AnalyzerDeps.Platform` 只影响**切词**（`shellenv` 的 POSIX / Windows 词法）；
// `SnapshotDeps{FS, Run, Now}` 是快照那一层的全部外部接触面：`FS` 读写文件、
// `Run` 起 `git rev-parse` / `git status`、`Now` 给 `SnapshotEntry.ts`。
// 生产装配（`System()`）的 `Run` **自己挂** `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`
// （默认关着）；`FS` 会真写会话目录（那是功能本身），`Now` 是真时钟。
//
// 路径代数（`Path(p).is_absolute()` / `.parents` / `.name` / `.as_posix()`）是**宿主语义** ——
// 与 `internal/intake` 的 `hostPathStr` 同一个口径（见 `hostpath.go` 的说明与登记）。
package sandbox

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"deployfix/src/internal/pytext"
	"deployfix/src/internal/shellenv"
)

// ── 常量表（**逐字节照抄**参考实现；常量表也是契约，docs §10.4 第 103/117 条）─────

// RuleSource 是 `RULES` 的一行：风险级 + 正则**源文本**。
type RuleSource struct {
	Tier   int
	Source string
}

// RuleSources 复刻 `analyzer.RULES`（**顺序在前者先命中**，越靠后越"危险"）。
var RuleSources = []RuleSource{
	// ── T0 只读 ──────────────────────────────────────────────
	{0, `^(ls|cat|head|tail|wc|grep|find|stat|file|which|jq)\b`},
	{0, `^docker\s+(ps|images|network\s+ls|inspect|system\s+df|version|info|logs)\b`},
	{0, `^docker\s+compose\s+(ps|config|logs|images|version)\b`},
	{0, `^git\s+(status|log|diff|show|branch|rev-parse|stash\s+list)\b`},
	{0, `^(ps|ss|free|uptime|uname|env|pwd|whoami|which|pip\s+show|npm\s+ls)\b`},
	// 云原生只读（原缺失 → kubectl get 每次触发 T2 审批，阻断部署主流程）
	{0, `^kubectl\s+(get|describe|logs|top|events|version|cluster-info|` +
		`api-resources|explain|diff|auth|wait|config\s+(view|current-context))\b`},
	{0, `^helm\s+(list|status|history|get|show|search|env|version|` +
		`template|lint|repo\s+(list|index))\b`},
	{0, `^kind\s+(version|get)\b`},
	{0, `^journalctl\b`},
	// ── T0 只读（v0.53.0 扩容）──────────────────────────────────────────────
	{0, `^(dir|type|where|findstr|tasklist|taskkill\s+/\?|netstat|ipconfig|` +
		`systeminfo|hostname|ver|vol|chcp|fc|comp|more|tree|attrib)\b`},
	{0, `^cmd\s+/c\s+(dir|type|where|findstr|tasklist|netstat|ipconfig|` +
		`systeminfo|ver|vol|chcp|tree)\b`},
	// v0.56.171：`pwsh` 与 `powershell` 同义（前者是 PowerShell 7 的可执行名），
	// 只写 `powershell` 会让 `pwsh -Command Get-Process` 落到「未知命令 ⇒ T2」——
	// 同一条只读命令换个壳就要多问一次，用户只会觉得这工具不讲道理。
	{0, `^(?:powershell|pwsh)(?:\.exe)?\s+(-NoProfile\s+)?(-Command\s+)?` +
		`(Get-|Test-Path|Resolve-Path|Select-String|Measure-Object|` +
		`ConvertFrom-Json|Get-Content|Get-Item|Get-ChildItem)`},
	// POSIX 只读补充
	{0, `^(df|du|id|groups|lsof|last|w|who|printenv|getent|dig|nslookup|` +
		`host|ping|traceroute|openssl\s+(x509|s_client\s+-connect)|` +
		`sha256sum|md5sum|shasum|cmp|diff|sort|uniq|cut|tr|awk|sed\s+-n|` +
		`realpath|readlink|basename|dirname|date|sleep|echo|printf)\b`},
	// 压缩包"只列举"不落盘（解压仍然 T2，见下）
	{0, `^(tar|zipinfo|unzip)\s+-[A-Za-z]*[tlz][A-Za-z]*(\s|$)`},
	{0, `^docker\s+(compose\s+)?(port|top|stats|events|diff|history)\b`},
	{0, `^docker\s+exec\s+\S+\s+(ls|cat|head|tail|grep|env|pwd|which|` +
		`ps|df|du|netstat|ss|date|id|whoami)\b`},
	{0, `^git\s+(remote\s+-v|tag|describe|ls-files|blame|shortlog|reflog|` +
		`worktree\s+list|config\s+--get)\b`},
	{0, `^(npm|pnpm|yarn)\s+(--version|-v|view|info|outdated|list|ls)\b`},
	{0, `^(node|npm|pnpm|yarn|python|python3|java|javac|mvn|gradle|go|rustc|` +
		`cargo|docker-compose|docker|git|kubectl|helm|kind|ffmpeg|curl|wget|` +
		`pwsh|powershell)` +
		`\s+(--version|-version|-V|version|--help|-h)\b`},
	{0, `^systemctl\s+(status|show|list-units|list-unit-files|is-active|is-enabled|cat)\b`},
	// ── T1 项目内写 ──────────────────────────────────────────
	{1, `^npm\s+(install|ci|run|build)\b`},
	{1, `^(pip|pip3)\s+install\b`},
	{1, `^python[0-9.]*\s+-m\s+pip\s+install\b`},
	{1, `^docker\s+compose\s+(build|up|down|pull|run|exec)\b`},
	{1, `^docker\s+(build|run|exec|start)\b`},
	{1, `^git\s+(add|commit|checkout\s+[^-+])`}, // 项目内常规操作
	{1, `^(make|cmake|go\s+build|go\s+test|mvn|gradle|yarn|pnpm)\b`},
	{1, `^curl\s+-[A-Za-z]*I[A-Za-z]*\b|^curl\s+-[A-Za-z]*s[A-Za-z]*\b`}, // 只读 HTTP
	// 云原生写（apply/install 是部署核心动作，与 docker compose up 同级 T1）
	{1, `^kubectl\s+(apply|create|delete|scale|rollout|set|annotate|label|` +
		`expose|port-forward|cp|edit|drain|cordon|uncordon|taint|rollout\s+restart|` +
		`config\s+(set-context|use-context|set-cluster|set-credentials))\b`},
	{1, `^helm\s+(install|upgrade|uninstall|rollback|create|package|push|` +
		`dependency|repo\s+(add|update))\b`},
	{1, `^kind\s+(create|delete|load)\b`},
	// ── T2 系统级/环境外 ──────────────────────────────────────
	{2, `^(apt|apt-get|yum|dnf|brew|snap|pacman)\b`},
	{2, `^(systemctl|service|journalctl\s+-u|ps\s+-u\s|kill|pkill)\b`},
	{2, `^docker\s+(rm|rmi|restart|stop|kill|compose\s+rm)\b`},
	{2, `^curl\b|^wget\b`}, // 一般网络写/下载
	{2, `^git\s+(reset|checkout\s+--|clean|stash\s+pop|revert)\b`},
	{2, `^(chmod|chown|mv|cp|ln|mkdir|touch|tee)\b`},
	// v0.53.0：解压/写出到磁盘 = 写操作（`tar -t` 只列举已在 T0）
	{2, `^(tar|unzip|7z|gunzip|bunzip2|xz)\s`},
	{2, `^(ssh|scp|rsync)\b`},
}

// DangerSources 复刻 `analyzer.DANGER_PATTERNS`：危险的命令模式 → T3 + danger。
var DangerSources = []string{
	`\brm\s+(-[a-zA-Z]*r[a-zA-Z]*f[a-zA-Z]*|-[a-zA-Z]*f[a-zA-Z]*r[a-zA-Z]*)\b`,
	`\brm\s+-[a-zA-Z]*r[a-zA-Z]*\s+/`,
	`^\s*(dd|mkfs|fdisk|parted|shred|wipefs)\b`,
	`^chmod\s+(-[a-zA-Z]*R[a-zA-Z]*\s+)?777\b`,
	`^docker\s+system\s+prune\b`,
	`^git\s+(reset\s+--hard|clean\s+-(f|ff|fd|fdx))\b`,
	// 全盘文件系统扫描（find / 等）：跪在 /mnt、/proc、/sys 上十几分钟且输出爆炸；
	// 定位可执行文件应使用 command -v / which（低效粗暴排查直接拒绝）
	`^\s*find\s+/[\s/]`,
}

// CompoundSource 复刻 `analyzer._COMPOUND`（复合命令分隔符；shell 会先解析它们）。
const CompoundSource = `\s*(&&|\|\||;|\|)\s*`

// WinFlagSource 复刻 `analyzer._WIN_FLAG_RE`（`/c /svc /ano /IM /S …`）。
const WinFlagSource = `^/[A-Za-z][A-Za-z0-9]{0,3}$`

// WindowsCmds 复刻 `analyzer._WINDOWS_CMDS`（**声明序**在 golden 的 constants 段里按排序对账）。
var WindowsCmds = []string{
	"cmd", "cmd.exe", "dir", "type", "where", "where.exe", "findstr", "tasklist", "taskkill",
	"netstat", "ipconfig", "systeminfo", "hostname", "ver", "vol", "chcp", "fc", "comp",
	"attrib", "tree", "xcopy", "robocopy", "icacls", "sc", "reg", "wmic", "powershell",
	"powershell.exe", "pwsh", "nslookup", "net", "schtasks", "openfiles", "query",
}

// PathExempt 复刻 `analyzer._PATH_EXEMPT`：项目树之外的安全路径（丢弃/设备文件）。
var PathExempt = []string{
	"/dev/null", "/dev/zero", "/dev/urandom", "/dev/tty",
	"/dev/stdin", "/dev/stdout", "/dev/stderr",
}

// 编译期表：统一加 `^(?:…)` 前缀 —— 参考实现用的是 `pattern.match(text)`（**从头匹配**），
// 而 Go 的 `MatchString` 是"任意位置匹配"（不加前缀就会让 `^` 缺失的规则变成子串匹配）。
var (
	rules          = compileRules(RuleSources)
	dangerPatterns = compileSearch(DangerSources)
	compoundRe     = regexp.MustCompile(CompoundSource)
	winFlagRe      = regexp.MustCompile(WinFlagSource)
)

func compileRules(sources []RuleSource) []struct {
	tier int
	re   *regexp.Regexp
} {
	out := make([]struct {
		tier int
		re   *regexp.Regexp
	}, 0, len(sources))
	for _, item := range sources {
		out = append(out, struct {
			tier int
			re   *regexp.Regexp
		}{tier: item.Tier, re: regexp.MustCompile("^(?:" + item.Source + ")")})
	}
	return out
}

// compileSearch 原样编译（**不加锚**）：`DANGER_PATTERNS` 在参考实现里走的是
// `pattern.search(text)`（**任意位置**），所以 `rm -rf` 出现在复合命令中段也要命中。
// 表里自带 `^` 的那几条（`dd` / `mkfs` / `find /` …）照样从头匹配。
func compileSearch(sources []string) []*regexp.Regexp {
	out := make([]*regexp.Regexp, 0, len(sources))
	for _, source := range sources {
		out = append(out, regexp.MustCompile("(?:"+source+")"))
	}
	return out
}

// ── 分析结果 ────────────────────────────────────────────────────────────────

// AnalysisError 复刻 `analyzer.AnalysisError`（无法解析的命令：空串 / 引号不匹配等）。
type AnalysisError struct{ Message string }

func (e *AnalysisError) Error() string { return e.Message }

// CommandAnalysis 复刻 `analyzer.CommandAnalysis`（dataclass 的字段序 = 序列化序）。
type CommandAnalysis struct {
	Argv     []string
	Segments [][]string
	Tier     int
	Danger   bool
	Reason   string
	Family   string // v0.53.0：命令族（命令 + 一级子命令）

	// InlineForm 是**只有 Go 侧有**的事实（v0.56.165，候选 ⑧）：非空表示这是「当场写程序再跑」
	// （如 `node -e`、`python -c`、`pwsh -Command`），policy 层会据此强制问一次。
	//
	// **故意不进 `ToDict()`**：这个 dict 是与 Python 参考实现的数据契约（字段序 = dataclass 字段序），
	// 参考实现没有「内联程序」这个概念；而 `sandbox` / `analyze` 两个金标域冻的就是它。
	// 用户看得到的作用面在 `Decision.Reason` 里，不在这里。
	InlineForm string

	// Roots is the exact project root set used for this analysis. It lets a
	// resolved executable receive the same narrow project-script exemption
	// without re-reading host state during argv rebinding.
	Roots []string
}

// Display 复刻 `CommandAnalysis.display()`：`" ".join(shlex.quote(a) for a in argv)`。
func (a *CommandAnalysis) Display() string {
	parts := make([]string, 0, len(a.Argv))
	for _, arg := range a.Argv {
		parts = append(parts, pytext.Quote(arg))
	}
	return strings.Join(parts, " ")
}

// ToDict 把分析结果折成**保序对象**（键序 = dataclass 字段声明序）。
func (a *CommandAnalysis) ToDict() map[string]any {
	return map[string]any{
		"argv": a.Argv, "segments": a.Segments, "tier": a.Tier, "danger": a.Danger,
		"reason": a.Reason, "family": a.Family, "display": a.Display(),
	}
}

// ── 族 / 分段 / 分级 ────────────────────────────────────────────────────────

// FamilyOf 复刻 `_family_of(argv)`：`argv[0]` + 第一个非选项参数（`docker compose` /
// `docker rm` / `mvn`）。
//
// 为什么要这一级：只按 `argv[0]` 归族会把"批准 docker compose up"变成"批准 docker 全家"
// （含 `docker rm`）；只按整条命令归族则几乎永远命中不了（参数一变就换族）。
func FamilyOf(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	head := strings.ToLower(hostPathName(argv[0]))
	for _, arg := range argv[1:] {
		if !strings.HasPrefix(arg, "-") && !winFlagRe.MatchString(arg) {
			return head + " " + strings.ToLower(arg)
		}
	}
	return head
}

// SplitSegments 复刻 `_split_segments(command)`：按 shell 分隔符切分
// （**不处理引号内分隔符**：交给 shlex 兜底校验）。
func SplitSegments(command string) []string {
	segments := []string{}
	for _, part := range compoundSplit(command) {
		if part == "&&" || part == "||" || part == ";" || part == "|" {
			continue
		}
		if strings.TrimSpace(part) != "" {
			segments = append(segments, strings.TrimSpace(part))
		}
	}
	return segments
}

// compoundSplit 复刻 `re.split(pattern_with_one_group, text)` 的返回值
// （Python 的 `re.split` 会把**捕获组**一起放进结果里，Go 的 `Split` 不会）。
func compoundSplit(command string) []string {
	out := []string{}
	last := 0
	for _, loc := range compoundRe.FindAllStringSubmatchIndex(command, -1) {
		out = append(out, command[last:loc[0]])
		out = append(out, command[loc[2]:loc[3]])
		last = loc[1]
	}
	out = append(out, command[last:])
	return out
}

// Classify 复刻 `_classify(argv)`：按表逐条 `match`，第一条命中者胜；都不中 → T2。
func Classify(argv []string) (int, string, error) { return classifyRule(argv) }

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := ""
	negative := value < 0
	if negative {
		value = -value
	}
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	if negative {
		return "-" + digits
	}
	return digits
}

// ── 注入面 ──────────────────────────────────────────────────────────────────

// AnalyzerDeps 分析面唯一的注入点：**按平台切词**（`shellenv.split_command_line` 的口径）。
//
// 参考实现调的是 `split_command_line(command)`（`platform_name=None` → 读 `sys.platform`），
// 所以这一层要有一个"当前平台"的接缝（Windows 上 POSIX 规则会把 `C:\a\b` 的反斜杠吃掉，
// v0.56.47 的真机事故）。
type AnalyzerDeps struct {
	// Platform 返回 `sys.platform` 口径的字符串（`linux` / `win32` / `darwin`）。
	Platform func() string
	// Split 是切词原语（nil → `shellenv.SplitCommandLine(text, Platform())`）。
	Split func(text string) ([]string, error)
}

// Require 逐个点名缺的注入点。
func (d AnalyzerDeps) Require() {
	if d.Platform == nil && d.Split == nil {
		panic("sandbox: AnalyzerDeps 至少要有 Platform 或 Split（缺了就没法按平台切词）")
	}
}

// AnalyzeCommand 复刻 `analyze_command(command, project_root=None)`：命令 → 风险分级。
//
// `command` 可以是字符串（走切词）或已解析的 argv（`[]string`）。
// 判据逐字照抄，尤其这三处：
//   - **基级别 = 各段最高级**（复合命令逐段解析）；
//   - **项目根之外的绝对路径参数 → 至少 T2**（设备文件豁免、Windows 开关豁免）；
//   - **危险模式命中 → T3**（只在 `tier < 3` 时提升），并置 `danger = True`。
//
// v0.56.60：本函数是**单根**入口（`project_root is None` ⇒ 不做"根外绝对路径"判定），
// 逐字保持原语义；多根（前后端两仓，第 2 条）走 `AnalyzeCommandRoots`。
func AnalyzeCommand(deps AnalyzerDeps, command any, projectRoot *string) (*CommandAnalysis, error) {
	if projectRoot == nil {
		return analyzeCommandRoots(deps, command, nil)
	}
	return analyzeCommandRoots(deps, command, []string{*projectRoot})
}

// AnalyzeCommandRoots 是**多根**入口（v0.56.60）：`roots` 里**任意一个**根都算"根内"。
//
// 语义与单根版**逐字一致**，只有一处放宽：原来问"`project_root` 在不在 `arg` 的父路径里"，
// 现在问"`roots` 里有没有哪一个在"。
//   - `roots` 为空 ⇒ 与 `AnalyzeCommand(deps, command, nil)` **同义**（跳过这条判定）；
//   - `roots == []string{""}` ⇒ 与 `project_root = &""` **同义**（拿空串去比，逐字照抄）。
func AnalyzeCommandRoots(deps AnalyzerDeps, command any, roots []string) (*CommandAnalysis, error) {
	return analyzeCommandRoots(deps, command, roots)
}

// pathDialect follows AnalyzerDeps.Platform rather than the host OS so explicit
// cross-platform analysis (golden replay and tests) keeps Windows drive paths
// case-insensitive and POSIX synthesis on the target platform.
func (d AnalyzerDeps) pathDialect() bool {
	if d.Platform == nil {
		return runtime.GOOS == "windows"
	}
	platform := strings.ToLower(d.Platform())
	return platform == "windows" || platform == "win32"
}

type commandPath struct {
	windows bool
}

func (p commandPath) str(path string) string {
	if !p.windows {
		if path == "" {
			return "."
		}
		rooted := strings.HasPrefix(path, "/")
		parts := []string{}
		for _, part := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' }) {
			if part == "." || part == "" {
				continue
			}
			parts = append(parts, part)
		}
		out := strings.Join(parts, "/")
		if rooted {
			return "/" + out
		}
		if out == "" {
			return "."
		}
		return out
	}
	if path == "" {
		return "."
	}
	volume, rest := windowsVolume(path)
	rooted := strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, `\`)
	parts := []string{}
	for _, part := range strings.FieldsFunc(rest, func(r rune) bool {
		return r == '/' || r == '\\'
	}) {
		if part == "." || part == "" {
			continue
		}
		parts = append(parts, part)
	}
	out := volume
	if rooted {
		out += `\`
	}
	out += strings.Join(parts, `\`)
	if out == "" {
		return "."
	}
	return out
}

func windowsVolume(path string) (string, string) {
	if len(path) >= 2 && ((path[0] >= 'A' && path[0] <= 'Z') || (path[0] >= 'a' && path[0] <= 'z')) && path[1] == ':' {
		return path[:2], path[2:]
	}
	if strings.HasPrefix(path, `\\`) {
		rest := path[2:]
		serverEnd := strings.IndexAny(rest, `/\`)
		if serverEnd >= 0 {
			afterServer := rest[serverEnd+1:]
			shareEnd := strings.IndexAny(afterServer, `/\`)
			if shareEnd >= 0 {
				end := 2 + serverEnd + 1 + shareEnd
				return path[:end], path[end:]
			}
		}
	}
	return "", path
}

func (p commandPath) equal(left, right string) bool {
	left, right = p.str(left), p.str(right)
	if p.windows {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func (p commandPath) isAbs(path string) bool {
	if p.windows {
		volume, rest := windowsVolume(path)
		if volume != "" {
			return strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, `\`)
		}
		return strings.HasPrefix(path, `\\`)
	}
	return strings.HasPrefix(path, "/")
}

func (p commandPath) name(path string) string {
	normalized := p.str(path)
	if normalized == "." {
		return ""
	}
	base := normalized
	if index := strings.LastIndexAny(base, `\/`); index >= 0 {
		base = base[index+1:]
	}
	if base == "." {
		return ""
	}
	return base
}

func (p commandPath) asPosix(path string) string {
	return strings.ReplaceAll(p.str(path), `\`, "/")
}

func (p commandPath) parents(path string) []string {
	normalized := p.str(path)
	if normalized == "." {
		return nil
	}
	separator := "/"
	if p.windows {
		separator = `\`
	}
	root := separator
	if p.windows {
		volume, rest := windowsVolume(normalized)
		if volume != "" {
			root = volume + `\`
			rest = strings.TrimPrefix(rest, `\`)
			if rest == "" {
				return []string{root}
			}
			parts := strings.Split(rest, `\`)
			out := []string{}
			for len(parts) > 0 {
				parts = parts[:len(parts)-1]
				if len(parts) == 0 {
					out = append(out, root)
					break
				}
				out = append(out, volume+`\`+strings.Join(parts, `\`))
			}
			return out
		}
	}
	out := []string{}
	current := normalized
	for {
		index := strings.LastIndex(current, separator)
		if index < 0 {
			break
		}
		if index == 0 {
			current = separator
		} else {
			current = current[:index]
		}
		if len(out) > 0 && p.equal(out[len(out)-1], current) {
			break
		}
		out = append(out, current)
		if current == root {
			break
		}
	}
	return out
}

func (p commandPath) parentsContain(path string, root string) bool {
	want := p.str(root)
	for _, parent := range p.parents(path) {
		if p.equal(parent, want) {
			return true
		}
	}
	return false
}

func (p commandPath) parentsContainAny(path string, roots []string) bool {
	for _, root := range roots {
		if p.parentsContain(path, root) {
			return true
		}
	}
	return false
}

func analyzeCommandRoots(deps AnalyzerDeps, command any, roots []string) (*CommandAnalysis, error) {
	split := deps.Split
	if split == nil {
		platform := "linux"
		if deps.Platform != nil {
			platform = deps.Platform()
		}
		split = func(text string) ([]string, error) {
			return shellenv.SplitCommandLine(text, platform)
		}
	}
	var raw []string
	var segments [][]string
	switch item := command.(type) {
	case []string:
		raw = item
		segments = [][]string{item}
	case string:
		parsed, err := split(item)
		if err != nil {
			return nil, &AnalysisError{Message: "命令解析失败: " + err.Error()}
		}
		raw = rebindRelativeProjectScript(parsed, roots)
		for _, segment := range SplitSegments(item) {
			if strings.TrimSpace(segment) == "" {
				continue
			}
			tokens, splitErr := split(segment)
			if splitErr != nil {
				return nil, &AnalysisError{Message: "命令解析失败: " + splitErr.Error()}
			}
			segments = append(segments,
				rebindRelativeProjectScript(tokens, roots))
		}
	default:
		return nil, &AnalysisError{Message: "空命令"}
	}
	if len(raw) == 0 {
		return nil, &AnalysisError{Message: "空命令"}
	}
	family := FamilyOf(raw)
	if len(segments) == 0 {
		segments = [][]string{raw} // 防御：字符串命令无段时退回整体
	}

	// 基级别 = 各段最高级
	tier := 0
	reason := "T0"
	for _, segment := range segments {
		value, segmentReason, err := classifyGitDirectory(segment)
		if err != nil {
			return nil, err
		}
		if value > tier {
			tier, reason = value, segmentReason
		}
	}

	// 项目根之外的绝对路径 → 至少 T2（丢弃/设备文件豁免）
	if len(roots) > 0 {
		pathOps := commandPath{windows: deps.pathDialect()}
		for _, segment := range segments {
			win := len(segment) > 0 && slices.Contains(WindowsCmds,
				strings.ToLower(pathOps.name(segment[0])))
			gitDirectories := gitDirectoryArgs(segment)
			for index, arg := range segment {
				if index > 0 && segment[index-1] == "-C" && len(gitDirectories) > 0 {
					if pathOps.equal(arg, roots[0]) {
						continue
					}
				}
				if isGitPathOptionValue(segment, index) {
					continue
				}
				if win && winFlagRe.MatchString(arg) {
					continue // Windows 开关，不是路径（v0.53.0）
				}
				gitDirectory := pathOps.parentsContain(arg, roots[0]) ||
					slices.ContainsFunc(gitDirectories,
						func(directory string) bool {
							return (pathOps.parentsContain(directory, roots[0]) ||
								pathOps.equal(directory, roots[0])) &&
								pathOps.equal(directory, arg)
						})
				insideRoot := pathOps.parentsContain(arg, roots[0])
				if !insideRoot && len(roots) > 1 {
					// A second root is a sibling of the primary root; unlike the
					// historical parents-only rule for the primary root, extra roots
					// accept paths inside their own subtree.
					for _, root := range roots[1:] {
						if pathOps.parentsContain(arg, root) {
							insideRoot = true
							break
						}
					}
				}
				if pathOps.isAbs(arg) && !gitDirectory &&
					!slices.Contains(PathExempt, pathOps.asPosix(arg)) &&
					!insideRoot {
					if tier < 2 {
						tier, reason = 2, "命令引用了项目根之外的绝对路径"
					}
					break
				}
			}
		}
	}

	// 危险模式
	joined := make([]string, 0, len(segments))
	for _, segment := range segments {
		joined = append(joined, strings.Join(segment, " "))
	}
	text := strings.Join(joined, " ")
	danger := false
	for _, pattern := range dangerPatterns {
		if pattern.MatchString(text) {
			danger = true
			break
		}
	}
	if danger && tier < 3 {
		tier, reason = 3, "危险模式命中，按 T3 处理"
	}

	// A direct project deployment script is a write action, not an unknown
	// system command. Keep the origin argv so the MCP policy can apply its
	// narrower project-bound approval check.
	if tier > 0 && !danger && isProjectDeployScriptArgv(raw, roots) {
		tier, reason = 0, "项目内 deploy.sh 脚本执行"
	}
	// 内联程序（v0.56.165，候选 ⑧）：只打标、不在这里改档 —— 改档在 policy 层做。
	inlineForm := ""
	for _, segment := range segments {
		form, code := inlineProgramOf(segment)
		if form == "" {
			continue
		}
		inlineForm = form
		// 内联代码里不止一条语句 ⇒ 连既有 T0 只读例外也不许当只读：
		// `powershell -Command "Get-Process; Remove-Item -Recurse …"` 现在会被 T0 规则当只读放行。
		if hasStatementSeparator(code) && tier < 2 {
			tier, reason = 2, "内联程序里不止一条语句，按 T2 处理"
		}
		break
	}

	if tier < 0 {
		tier = 0
	}
	if tier > 3 {
		tier = 3
	}
	return &CommandAnalysis{Argv: raw, Segments: segments, Tier: tier, Danger: danger,
		Reason: reason, Family: family, InlineForm: inlineForm,
		Roots: append([]string{}, roots...)}, nil
}

// Windows argv and string forms can retain quotes around a project script.
// Normalize only that exact deploy.sh token before the narrow script rule.
func rebindRelativeProjectScript(argv []string, roots []string) []string {
	if len(argv) != 2 || !strings.EqualFold(hostPathName(argv[0]), "sh") {
		return argv
	}
	script := strings.Trim(argv[1], `"'`)
	if script != "deploy.sh" {
		return argv
	}
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		if info, err := os.Lstat(filepath.Join(root, script)); err == nil &&
			info.Mode().IsRegular() {
			copied := append([]string{}, argv...)
			copied[1] = script
			return copied
		}
	}
	return argv
}

func isProjectDeployScriptArgv(argv []string, roots []string) bool {
	if len(argv) != 2 || len(roots) == 0 ||
		!strings.EqualFold(argv[1], "deploy.sh") {
		return false
	}
	base := strings.ToLower(hostPathName(argv[0]))
	if base != "sh" && base != "sh.exe" {
		return false
	}
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		script := filepath.Join(root, "deploy.sh")
		info, err := os.Lstat(script)
		if err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// RebindResolvedArgv classifies the executable command that CreateProcess will
// actually receive. The original argv remains responsible for parsing,
// segmentation, project-path checks, and danger rules. This second pass only
// raises the tier/reason when host resolution changes the executable family.
func RebindResolvedArgv(analysis *CommandAnalysis, resolved []string) *CommandAnalysis {
	if analysis == nil || len(resolved) == 0 {
		return analysis
	}
	if difference, _, err := classifyGitDirectory(resolved); err == nil &&
		analysis.Tier == 0 && difference > 0 {
		return analysis
	}
	bounded := *analysis
	bounded.Argv = append([]string{}, resolved...)
	bounded.Segments = [][]string{append([]string{}, resolved...)}
	bounded.Family = FamilyOf(resolved)
	tier, reason, err := classifyGitDirectory(resolved)
	if err != nil {
		return analysis
	}
	resolvedScript := isProjectDeployScriptArgv(resolved, analysis.Roots)
	if isProjectDeployScriptArgv(analysis.Argv, analysis.Roots) && resolvedScript {
		tier, reason = 0, "项目内 deploy.sh 脚本执行"
	}
	if tier > bounded.Tier {
		bounded.Tier = tier
		bounded.Reason = reason
	}
	return &bounded
}

// classifyRule 与 `_classify` 同形，但把命中的**那条规则源文本**取出来拼 reason。
func classifyRule(argv []string) (int, string, error) {
	if len(argv) == 0 {
		return 0, "", &AnalysisError{Message: "空命令"}
	}
	parts := make([]string, 0, len(argv))
	for _, arg := range argv {
		if strings.Contains(arg, " ") {
			parts = append(parts, pytext.Quote(arg))
			continue
		}
		parts = append(parts, arg)
	}
	text := strings.Join(parts, " ")
	for index, rule := range rules {
		if rule.re.MatchString(text) {
			// `pattern.pattern[:44]`（**按字符**截断）
			return rule.tier, "规则命中 T" + itoa(rule.tier) + ": " +
				pytext.TruncateRunes(RuleSources[index].Source, 44), nil
		}
	}
	return 2, "未知命令，默认按写入级 T2 处理", nil
}

// Constants 把常量表交给金标对账（`constants` 那一段）。
func Constants() map[string]any {
	rules := make([]any, 0, len(RuleSources))
	for _, item := range RuleSources {
		rules = append(rules, []any{item.Tier, item.Source})
	}
	danger := make([]any, 0, len(DangerSources))
	for _, item := range DangerSources {
		danger = append(danger, item)
	}
	return map[string]any{
		"rules":           rules,
		"danger_patterns": danger,
		"compound":        CompoundSource,
		"win_flag":        WinFlagSource,
		"windows_cmds":    sortedStrings(WindowsCmds),
		"path_exempt":     sortedStrings(PathExempt),
		"policy": map[string]any{
			"AUTO": Auto, "CONFIRM_ONCE": ConfirmOnce,
			"CONFIRM_ALWAYS": ConfirmAlways, "DANGER": Danger,
		},
		"tier_keys": map[string]any{"0": "tier0", "1": "tier1", "2": "tier2", "3": "tier3"},
	}
}

func sortedStrings(items []string) []any {
	copied := append([]string{}, items...)
	for i := 1; i < len(copied); i++ {
		for j := i; j > 0 && copied[j-1] > copied[j]; j-- {
			copied[j-1], copied[j] = copied[j], copied[j-1]
		}
	}
	out := make([]any, 0, len(copied))
	for _, item := range copied {
		out = append(out, item)
	}
	return out
}
