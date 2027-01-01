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

type RuleSource struct {
	Tier   int
	Source string
}

var RuleSources = []RuleSource{
	// ── T0 只读 ──────────────────────────────────────────────
	{0, `^(ls|cat|head|tail|wc|grep|find|stat|file|which|jq)\b`},
	{0, `^docker\s+(ps|images|network\s+ls|inspect|system\s+df|version|info|logs)\b`},
	{0, `^docker\s+compose\s+(ps|config|logs|images|version)\b`},
	{0, `^git\s+(status|log|diff|show|branch|rev-parse|stash\s+list)\b`},
	{0, `^(ps|ss|free|uptime|uname|env|pwd|whoami|which|pip\s+show|npm\s+ls)\b`},
	{0, `^kubectl\s+(get|describe|logs|top|events|version|cluster-info|` +
		`api-resources|explain|diff|auth|wait|config\s+(view|current-context))\b`},
	{0, `^helm\s+(list|status|history|get|show|search|env|version|` +
		`template|lint|repo\s+(list|index))\b`},
	{0, `^kind\s+(version|get)\b`},
	{0, `^journalctl\b`},
	{0, `^(dir|type|where|findstr|tasklist|taskkill\s+/\?|netstat|ipconfig|` +
		`systeminfo|hostname|ver|vol|chcp|fc|comp|more|tree|attrib)\b`},
	{0, `^cmd\s+/c\s+(dir|type|where|findstr|tasklist|netstat|ipconfig|` +
		`systeminfo|ver|vol|chcp|tree)\b`},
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
	{2, `^(tar|unzip|7z|gunzip|bunzip2|xz)\s`},
	{2, `^(ssh|scp|rsync)\b`},
}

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

const CompoundSource = `\s*(&&|\|\||;|\|)\s*`

const WinFlagSource = `^/[A-Za-z][A-Za-z0-9]{0,3}$`

var WindowsCmds = []string{
	"cmd", "cmd.exe", "dir", "type", "where", "where.exe", "findstr", "tasklist", "taskkill",
	"netstat", "ipconfig", "systeminfo", "hostname", "ver", "vol", "chcp", "fc", "comp",
	"attrib", "tree", "xcopy", "robocopy", "icacls", "sc", "reg", "wmic", "powershell",
	"powershell.exe", "pwsh", "nslookup", "net", "schtasks", "openfiles", "query",
}

var PathExempt = []string{
	"/dev/null", "/dev/zero", "/dev/urandom", "/dev/tty",
	"/dev/stdin", "/dev/stdout", "/dev/stderr",
}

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

func compileSearch(sources []string) []*regexp.Regexp {
	out := make([]*regexp.Regexp, 0, len(sources))
	for _, source := range sources {
		out = append(out, regexp.MustCompile("(?:"+source+")"))
	}
	return out
}

// ── 分析结果 ────────────────────────────────────────────────────────────────

type AnalysisError struct{ Message string }

func (e *AnalysisError) Error() string { return e.Message }

type CommandAnalysis struct {
	Argv     []string
	Segments [][]string
	Tier     int
	Danger   bool
	Reason   string
	Family   string

	InlineForm string

	Roots []string
}

func (a *CommandAnalysis) Display() string {
	parts := make([]string, 0, len(a.Argv))
	for _, arg := range a.Argv {
		parts = append(parts, pytext.Quote(arg))
	}
	return strings.Join(parts, " ")
}

func (a *CommandAnalysis) ToDict() map[string]any {
	return map[string]any{
		"argv": a.Argv, "segments": a.Segments, "tier": a.Tier, "danger": a.Danger,
		"reason": a.Reason, "family": a.Family, "display": a.Display(),
	}
}

// ── 族 / 分段 / 分级 ────────────────────────────────────────────────────────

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

func Classify(argv []string) (int, string, error) { return classifyRule(canonicalizeDockerCompose(argv)) }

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

type AnalyzerDeps struct {
	Platform func() string
	Split    func(text string) ([]string, error)
}

// Require 逐个点名缺的注入点。
func (d AnalyzerDeps) Require() {
	if d.Platform == nil && d.Split == nil {
		panic("sandbox: AnalyzerDeps 至少要有 Platform 或 Split（缺了就没法按平台切词）")
	}
}

func AnalyzeCommand(deps AnalyzerDeps, command any, projectRoot *string) (*CommandAnalysis, error) {
	if projectRoot == nil {
		return analyzeCommandRoots(deps, command, nil)
	}
	return analyzeCommandRoots(deps, command, []string{*projectRoot})
}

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
					continue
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

	if tier > 0 && !danger && isProjectDeployScriptArgv(raw, roots) {
		tier, reason = 0, "项目内 deploy.sh 脚本执行"
	}
	inlineForm := ""
	for _, segment := range segments {
		form, code := inlineProgramOf(segment)
		if form == "" {
			continue
		}
		inlineForm = form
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
			return rule.tier, "规则命中 T" + itoa(rule.tier) + ": " +
				pytext.TruncateRunes(RuleSources[index].Source, 44), nil
		}
	}
	probeText := rebaseExecutableToken(text)
	for _, extra := range readOnlyProbeRules {
		if extra.re.MatchString(probeText) {
			return 0, "规则命中 T0: " + pytext.TruncateRunes(extra.source, 44), nil
		}
	}
	return 2, "未知命令，默认按写入级 T2 处理", nil
}

func rebaseExecutableToken(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return text
	}
	index := strings.IndexByte(trimmed, ' ')
	if index < 0 {
		return text
	}
	head := strings.Trim(trimmed[:index], `"'`)
	if !strings.ContainsAny(head, `/\`) {
		return text
	}
	if cut := strings.LastIndexAny(head, `/\`); cut >= 0 && cut+1 < len(head) {
		head = head[cut+1:]
	}
	return head + trimmed[index:]
}

var readOnlyProbeRules = []struct {
	source string
	re     *regexp.Regexp
}{
	// 版本 / 帮助：python3.13 -V、python -m pip -V、pip -V、uv --version、flask --version
	{`^(?:python[0-9.]*|pip[0-9.]*|uv|poetry|flask|django-admin|npm|pnpm|yarn|node|npx|deno|bun|go|rustc|cargo|java|javac|mvn|gradle|dotnet|php|ruby|gem|composer|docker|docker-compose|kubectl|helm|kind|terraform|ansible|git|gh|make|cmake|ninja|gcc|g\+\+|clang|node-gyp|pyenv|conda|mamba|nvm|sdk)\s+(?:--version|-version|-V|version|--help|-h)\b`,
		regexp.MustCompile(`^(?:python[0-9.]*|pip[0-9.]*|uv|poetry|flask|django-admin|npm|pnpm|yarn|node|npx|deno|bun|go|rustc|cargo|java|javac|mvn|gradle|dotnet|php|ruby|gem|composer|docker|docker-compose|kubectl|helm|kind|terraform|ansible|git|gh|make|cmake|ninja|gcc|g\+\+|clang|node-gyp|pyenv|conda|mamba|nvm|sdk)\s+(?:--version|-version|-V|version|--help|-h)\b`)},
	// 模块方式：python -m pip -V / python -m pip check / python -m flask --version
	{`^python[0-9.]*\s+-m\s+(?:pip|flask|django|uvicorn|gunicorn|http\.server|venv|virtualenv|site|sysconfig|platform)\s+(?:-V|--version|version|check|list|freeze|show|--help|-h|--app\s+\S+\s+--version)\b`,
		regexp.MustCompile(`^python[0-9.]*\s+-m\s+(?:pip|flask|django|uvicorn|gunicorn|http\.server|venv|virtualenv|site|sysconfig|platform)\s+(?:-V|--version|version|check|list|freeze|show|--help|-h|--app\s+\S+\s+--version)\b`)},
}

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
