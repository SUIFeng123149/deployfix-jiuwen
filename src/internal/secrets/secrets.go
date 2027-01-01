package secrets

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/pytext"
)

// Dirname 敏感数据目录的名字（`<APP_DIR>/secrets`）。
const Dirname = "secrets"

type Runner func(argv []string, timeout time.Duration) (int, string, error)

// Env 是平台与命令执行的注入点（生产用 `System()`）。
type Env struct {
	Windows bool
	// Goos 用于 `Save` 的 darwin 分支（macOS 上不打印"已保存"那行）。
	Goos    string
	Run     Runner
	Getenv  func(string) string
	GetUser func() string
	Stderr  io.Writer
}

// System 生产用 Env。
func System() Env {
	return Env{Windows: runtime.GOOS == "windows", Goos: runtime.GOOS}
}

func (e Env) goos() string {
	if e.Goos != "" {
		return e.Goos
	}
	return runtime.GOOS
}

func (e Env) run() Runner {
	if e.Run != nil {
		return e.Run
	}
	return defaultRunner
}

func (e Env) getenv(key string) string {
	if e.Getenv != nil {
		return e.Getenv(key)
	}
	return os.Getenv(key)
}

func (e Env) stderr() io.Writer {
	if e.Stderr != nil {
		return e.Stderr
	}
	return os.Stderr
}

func defaultRunner(argv []string, timeout time.Duration) (int, string, error) {
	if len(argv) == 0 {
		return -1, "", fmt.Errorf("argv 不能为空")
	}
	res, err := proc.RunText(argv, proc.Options{Timeout: timeout})
	if err != nil {
		if res == nil {
			return -1, "", err
		}
		return res.ReturnCode, res.Stdout, nil
	}
	return res.ReturnCode, res.Stdout, nil
}

// ── 目录与命名 ───────────────────────────────────────────────────────────────

func SecretsDir(config map[string]any, appDir string) string {
	if override := nestedString(config, "secrets", "dir"); override != "" {
		return expandUser(override)
	}
	base := appDir
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = ""
		}
		base = filepath.Join(home, ".deployfix")
	}
	return filepath.Join(base, Dirname)
}

func nestedString(config map[string]any, section, key string) string {
	inner, ok := config[section].(map[string]any)
	if !ok {
		return ""
	}
	text, _ := inner[key].(string)
	return text
}

func expandUser(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		home, err := os.UserHomeDir()
		if err == nil {
			rest := strings.TrimPrefix(strings.TrimPrefix(path, "~"), "/")
			rest = strings.TrimPrefix(rest, `\`)
			if rest == "" {
				return home
			}
			return filepath.Join(home, rest)
		}
	}
	return path
}

var slugRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func SlugFor(projectRoot, templateKey string) string {
	name := ""
	if strings.TrimSpace(projectRoot) != "" {
		name = filepath.Base(filepath.Clean(projectRoot))
	}
	safe := strings.Trim(slugRe.ReplaceAllString(name, "-"), "-")
	if safe == "" {
		safe = "project"
	}
	key := strings.Trim(slugRe.ReplaceAllString(templateKey, "-"), "-")
	if key != "" {
		return safe + "-" + key + ".env"
	}
	return safe + ".env"
}

// ── env 文件读写 ─────────────────────────────────────────────────────────────

// ParseEnv 读 `KEY=VALUE`（忽略空行与 `#` 注释；值里的成对引号去掉）。
func ParseEnv(text string) map[string]string {
	out := map[string]string{}
	for _, raw := range pytext.SplitLines(text) {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
			continue
		}
		key, value, _ := strings.Cut(line, "=")
		value = strings.TrimSpace(value)
		if len(value) >= 2 && value[0] == value[len(value)-1] &&
			(value[0] == '"' || value[0] == '\'') {
			value = value[1 : len(value)-1]
		}
		out[strings.TrimSpace(key)] = value
	}
	return out
}

func RenderEnv(values map[string]string) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var builder strings.Builder
	builder.WriteString("# DeployFix 敏感数据（模板参数里的密码类值）\n" +
		"# 这个文件不在项目目录里：请自行备份；丢失后需要重新填写。\n" +
		"# 启动工程时用：docker compose --env-file <这个文件> up -d\n")
	for _, key := range keys {
		builder.WriteString(key + "=" + values[key] + "\n")
	}
	return builder.String()
}

// Store 把"配置 + 数据目录 + 注入点"绑在一起（调用方一处构造）。
type Store struct {
	Env    Env
	Config map[string]any
	AppDir string
}

// Dir 这个 Store 的敏感数据目录。
func (s Store) Dir() string { return SecretsDir(s.Config, s.AppDir) }

// Save 写入/合并敏感值；返回文件路径（权限已收紧）。空值不覆盖已有值。
func (s Store) Save(slug string, values map[string]string, merge bool) (string, error) {
	directory := s.Dir()
	if err := os.MkdirAll(directory, 0o777); err != nil {
		return "", err
	}
	path := filepath.Join(directory, slug)
	current := map[string]string{}
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			fmt.Fprintf(s.Env.stderr(), "[secrets] 旧文件不可读（%v）：按空处理并重写\n", readErr)
		} else {
			current = ParseEnv(string(raw))
		}
	}
	payload := map[string]string{}
	if merge {
		for key, value := range current {
			payload[key] = value
		}
	}
	for key, value := range values {
		if value != "" {
			payload[key] = value
		}
	}
	if err := os.WriteFile(path, []byte(RenderEnv(payload)), 0o600); err != nil {
		return path, err
	}
	mode := s.Env.tighten(path)
	if s.Env.goos() != "darwin" { // 便于诊断但不泄露值
		fmt.Fprintf(s.Env.stderr(), "[secrets] 已保存 %d 项到 %s（%s）\n", len(payload), path, mode)
	}
	return path, nil
}

func (s Store) Load(slug string) map[string]string {
	path := filepath.Join(s.Dir(), slug)
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return map[string]string{}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(s.Env.stderr(), "[secrets] 读不到 %s（%v）：请重新填写一次敏感参数\n", path, err)
		return map[string]string{}
	}
	return ParseEnv(string(raw))
}

func (s Store) IsPath(path string) bool {
	target := filepath.Clean(expandUser(path))
	directory := filepath.Clean(s.Dir())
	if target == directory {
		return true
	}
	relative, err := filepath.Rel(directory, target)
	if err != nil {
		return false
	}
	return relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// ── 私钥权限（POSIX 0600 / Windows ACL）──────────────────────────────────────

func PrivateKeyIsLoose(path string, env Env) (bool, bool) {
	target := expandUser(path)
	info, err := os.Stat(target)
	if err != nil || !info.Mode().IsRegular() {
		return false, false
	}
	if env.Windows {
		name, sid := windowsWhoami(env)
		principal := name
		if sid != "" {
			principal = "*" + sid
		}
		return windowsACLLoose(target, principal, name, env)
	}
	return info.Mode().Perm()&0o077 != 0, true
}

func EnsurePrivateKey(path string, env Env) map[string]any {
	target := expandUser(path)
	info, err := os.Stat(target)
	if err != nil || !info.Mode().IsRegular() {
		return map[string]any{"ok": false, "changed": false, "mode": "",
			"message": fmt.Sprintf("私钥文件不存在：%s", target)}
	}
	if loose, known := PrivateKeyIsLoose(target, env); known && !loose {
		return map[string]any{"ok": true, "changed": false, "mode": "",
			"message": fmt.Sprintf("私钥权限已合规（%s）", filepath.Base(target))}
	}
	mode := env.tighten(target)
	still, known := PrivateKeyIsLoose(target, env)
	if !known {
		return map[string]any{"ok": false, "changed": true, "mode": mode,
			"message": fmt.Sprintf("已尝试收紧 %s 的权限（%s），但**无法核验**结果"+
				"（拿不到 icacls/stat 的证据）：请手工执行 "+
				"icacls \"%s\" /inheritance:r /grant:r \"%%USERNAME%%:F\" "+
				"/grant:r \"SYSTEM:F\" /grant:r \"Administrators:F\"", target, mode, target)}
	}
	if still {
		return map[string]any{"ok": false, "changed": false, "mode": mode,
			"message": fmt.Sprintf("没能收紧 %s 的权限（%s）——请手工执行："+
				"icacls \"%s\" /inheritance:r /grant:r \"%%USERNAME%%:F\" "+
				"/grant:r \"SYSTEM:F\" /grant:r \"Administrators:F\"", target, mode, target)}
	}
	return map[string]any{"ok": true, "changed": true, "mode": mode,
		"message": fmt.Sprintf("已收紧私钥权限（%s）：%s", filepath.Base(target), mode)}
}

func HardenFile(path string, env Env) (string, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	if env.Windows {
		mode := env.tighten(path)
		if loose, known := PrivateKeyIsLoose(path, env); known && !loose {
			return mode, true
		}
		return mode, false
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return "chmod:不可用", false
	}
	after, err := os.Stat(path)
	if err != nil {
		return "chmod:0600", false
	}
	return "chmod:0600", after.Mode().Perm()&0o077 == 0
}

// tighten 把权限收到"只有当前用户"：POSIX chmod 600；Windows 收到本人/SYSTEM/管理员。
func (e Env) tighten(path string) string {
	if e.Windows {
		name, sid := windowsWhoami(e)
		principal := name
		if sid != "" {
			principal = "*" + sid
		}
		if principal == "" {
			return "icacls:拿不到当前用户（不做改动：绝不用空主体授权）"
		}
		mode := fixWindowsACL(path, principal, e)
		if loose, known := windowsACLLoose(path, principal, name, e); known && loose {
			return mode + "｜仍有其它主体可访问（私钥可能被 ssh 拒用）"
		}
		return mode
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return "chmod:不可用（权限同用户目录）"
	}
	return "chmod:0600"
}

// ── Windows ACL 细节 ─────────────────────────────────────────────────────────

func windowsWhoami(env Env) (string, string) {
	systemRoot := env.getenv("SYSTEMROOT")
	if systemRoot == "" {
		systemRoot = `C:\Windows`
	}
	candidates := [][]string{
		{"whoami", "/user", "/fo", "csv", "/nh"},
		{filepath.Join(systemRoot, "System32", "whoami.exe"), "/user", "/fo", "csv", "/nh"},
	}
	for _, argv := range candidates {
		code, stdout, err := env.run()(argv, 20*time.Second)
		if err != nil {
			continue
		}
		_ = code
		text := strings.TrimSpace(stdout)
		sid := ""
		if match := sidRe.FindString(text); match != "" {
			sid = match
		}
		name := ""
		head := strings.Trim(strings.TrimSpace(strings.Split(text, ",")[0]), `"`)
		if head != "" && strings.Contains(head, `\`) {
			name = head
		}
		if sid != "" || name != "" {
			return name, sid
		}
	}
	domain := env.getenv("USERDOMAIN")
	user := env.getenv("USERNAME")
	name := user
	if domain != "" && user != "" {
		name = domain + `\` + user
	}
	if name == "" {
		name = env.getUser()
	}
	return name, ""
}

var sidRe = regexp.MustCompile(`S-1-5-21(?:-\d+)+`)

func (e Env) getUser() string {
	if e.GetUser != nil {
		return e.GetUser()
	}
	return currentUserName()
}

func runIcaclsList(path string, env Env) (string, bool) {
	_, stdout, err := env.run()([]string{"icacls", path}, 20*time.Second)
	if err != nil {
		return "", false
	}
	return stdout, true
}

func windowsACLLoose(path, principal, name string, env Env) (bool, bool) {
	text, ok := runIcaclsList(path, env)
	if !ok {
		return false, false
	}
	meToken := strings.ToLower(strings.TrimPrefix(principal, "*"))
	meShort := meToken
	if name != "" {
		meShort = strings.ToLower(lastPathPart(name))
	}
	for _, raw := range pytext.SplitLines(text) {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || hasAnyPrefix(line, "Successfully", "processed", "已处理", "已成功处理", "成功") {
			continue
		}
		if !strings.Contains(line, ":") {
			continue
		}
		if path != "" && strings.HasPrefix(line, path) {
			line = strings.TrimSpace(line[len(path):])
			if line == "" {
				continue
			}
		}
		who := strings.TrimSpace(strings.SplitN(line, ":", 2)[0])
		if who == "" || strings.HasPrefix(who, "C:") || strings.HasPrefix(who, `\\`) {
			continue
		}
		low := strings.ToLower(who)
		short := lastPathPart(low)
		if short == "system" || short == "administrators" || short == "管理员" || short == "系统" {
			continue
		}
		if meToken != "" && (low == meToken || short == meToken) {
			continue
		}
		if meShort != "" && (short == meShort || strings.HasSuffix(low, `\`+meShort)) {
			continue
		}
		return true, true
	}
	return false, true
}

func lastPathPart(text string) string {
	index := strings.LastIndex(text, `\`)
	if index < 0 {
		return text
	}
	return text[index+1:]
}

func hasAnyPrefix(text string, prefixes ...string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}

func fixWindowsACL(path, principal string, env Env) string {
	run := func(args ...string) {
		_, _, _ = env.run()(append([]string{"icacls", path}, args...), 20*time.Second)
	}
	run("/reset")
	run("/remove:g", "*S-1-5-32")
	run("/inheritance:r", "/grant:r", principal+":F",
		"/grant:r", "*S-1-5-18:F", "/grant:r", "*S-1-5-32-544:F")
	if _, err := os.ReadFile(path); err != nil { // 读回验证：本人必须还能读
		run("/inheritance:e", "/grant", principal+":F")
		return "icacls:收紧失败已回退（继承保留）"
	}
	return "icacls:仅本人/SYSTEM/管理员"
}

// ── 脱敏（密钥永不落盘 / 永不外泄）───────────────────────────────────────────

// secretPatterns 通用敏感特征（不依赖"我们已知的值"）：写进知识库/日志前统一过一遍。
var secretPatterns = []struct {
	pattern *regexp.Regexp
	repl    string
}{
	// sk-xxxx / ghp_xxxx / xoxb-xxxx 这类带前缀的密钥
	{regexp.MustCompile(`\b(sk|ghp|gho|github_pat|xox[baprs])[-_][A-Za-z0-9_-]{12,}`), `${1}-••••`},
	{regexp.MustCompile(`(?i)(?:(?P<pre>[^A-Za-z0-9])|^)(api[_-]?key|apikey|secret[_-]?key|secret|access[_-]?key|token|password|passwd|pwd|auth)(\s*[=:]\s*)(["']?)([^\s"',;]{3,})`),
		"${pre}${2}${3}${4}••••"},
	// docker/compose 的 -e KEY=value、--env KEY=value
	{regexp.MustCompile(`(?i)(-e\s+|--env\s+)([A-Z0-9_]*(?:PASSWORD|SECRET|TOKEN|KEY)[A-Z0-9_]*)=([^\s]+)`),
		"${1}${2}=••••"},
	// URL 里的口令 scheme://user:pass@host
	{regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.\-]*://[^\s:/@]+:)([^\s:/@]{2,})(@)`), "${1}••••${3}"},
	// Authorization: Bearer xxx
	{regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._\-]{12,}`), "${1}••••"},
}

func MaskPatterns(text string) string {
	out := text
	for _, rule := range secretPatterns {
		out = rule.pattern.ReplaceAllString(out, rule.repl)
	}
	return out
}

func MaskText(text string, secrets []string) string {
	values := make([]string, 0, len(secrets))
	for _, value := range secrets {
		if value != "" {
			values = append(values, value)
		}
	}
	sort.SliceStable(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	out := text
	for _, value := range values {
		if len([]rune(value)) < 2 {
			out = strings.ReplaceAll(out, value, "••••")
			continue
		}
		tail := ""
		if len([]rune(value)) > 6 {
			runes := []rune(value)
			tail = string(runes[len(runes)-4:])
		}
		out = strings.ReplaceAll(out, value, "••••"+tail)
	}
	return out
}

// MaskTextMap 是 `MaskText` 的便捷版（调用方手上通常是 `{键: 值}`）。
func MaskTextMap(text string, secrets map[string]string) string {
	values := make([]string, 0, len(secrets))
	for _, value := range secrets {
		values = append(values, value)
	}
	return MaskText(text, values)
}
