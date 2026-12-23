// Package secrets 是**敏感数据仓**（行为等价迁移自 src/deployfix/secrets_store.py）。
//
// 它回答三件事（v0.49.0 用户原话：「针对密码之类的需要保存长期记忆的数据需要提醒用户自行保存
// 或者放到一个专门存储这类敏感数据的目录地址中去」）：
//
//  1. **专门目录**：`<APP_DIR>/secrets/<slug>.env`（POSIX 0600；Windows 用 icacls 只留本人 +
//     SYSTEM + Administrators）。模板生成的工程里只写 `${ENV_NAME}` 引用 —— 明文**绝不进项目目录**
//     （项目目录可能进 git、被打包、被 Agent 整目录读取）；
//  2. **长期记忆**：同项目/同模板下次部署能读回来预填（`Load`）；
//  3. **脱敏**：`MaskText`/`MaskPatterns` 供事件/日志/会话/知识库统一调用。
//
// 三条真机事故钉在这里（都在金标里有专门的用例）：
//   - **v0.49.1**：Windows 上先 `/inheritance:r` 再授权，把**用户自己**也锁在外面（自己的脚本
//     都读不回文件）→ 现在不删继承、只补本人完全控制 + **读回验证**，失败就回退；
//   - **v0.56.46**：`USERNAME` 为空时 `icacls … ":F"` 会**静默成功**并把完全控制授给伪主体
//     `BUILTIN\BUILTIN`（S-1-5-32）→ OpenSSH 认定"这把私钥别人也能读"而拒用（用户报的
//     「原来用私钥能连的机器突然连不上」）→ 现在主体优先用 **SID**，拿不到就**什么都不做**；
//   - 判定"松不松"是**看主体**而不是看权限字母（OpenSSH 只接受本人 + SYSTEM + Administrators）。
//
// 平台判定与命令执行全部经 `Env` 注入（生产用 `System()`），所以 Windows 的 ACL 分支在 Linux 上
// 也能被金标逐条驱动；**POSIX 分支跑真 chmod/stat**（那本来就是真机行为）。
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

// Runner 跑一条命令（whoami / icacls）；返回 `(退出码, stdout, err)`，
// `err != nil` 对应 Python 那边的 `OSError`（工具起不来 → 调用方按"拿不到"降级）。
// 默认走 `internal/proc`（**子进程的唯一入口**）。
type Runner func(argv []string, timeout time.Duration) (int, string, error)

// Env 是平台与命令执行的注入点（生产用 `System()`）。
type Env struct {
	// Windows 对应 Python 的 `os.name == "nt"`（**不是** interop 感知的 `is_windows()`：
	// 私钥文件的权限按"进程真实所在平台"判定）。
	Windows bool
	// Goos 用于 `Save` 的 darwin 分支（macOS 上不打印"已保存"那行）。
	Goos string
	// Run 跑命令；nil → `internal/proc`。
	Run Runner
	// Getenv 读环境变量；nil → `os.Getenv`。
	Getenv func(string) string
	// GetUser 当前用户名（Python `getpass.getuser()` 的位置）；nil → `os/user`。
	GetUser func() string
	// Stderr 诊断输出的去处（Python 的 `print(..., file=sys.stderr)`）；nil → `os.Stderr`。
	Stderr io.Writer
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

// defaultRunner 走 `internal/proc`：**非 0 退出不算错**（与 Python `subprocess.run` 一致），
// 只有"起不来/超时"才是 err。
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

// SecretsDir 敏感数据目录：`[secrets].dir` 覆盖优先，否则 `<appDir>/secrets`
// （`appDir` 为空时落到 `~/.deployfix`）。
//
// `appDir` 由调用方**在调用时**解析传进来（对应 Python 的 `config.APP_DIR`）——
// 别在包级变量里缓存它（§10.4 第 18 条的「导入期常量」坑）。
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

// SlugFor 文件名 slug：项目目录名 + 模板 key（同项目多模板各自一份）。
//
// 与 Python 的 `Path(root).name` 同一口径：先 `Clean` 再取 basename（`/a/.` → `a`），
// 空/根目录 → `project`。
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

// RenderEnv 渲染敏感数据文件（头部三行固定 + 键**排序**后的 `k=v`）。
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
			// 旧文件读不了（历史 ACL 事故）→ 当作没有，别把"填密码"这条路堵死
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

// Load 读回已存的敏感值；**读不了就当没有**（真机教训：ACL 事故会让脚手架整个崩掉）。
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

// IsPath 判断路径是否在敏感目录里（Agent/工具读文件时据此拒绝回传明文）。
//
// 按**路径分量**比（不是字符串前缀）：`<dir>2` 不算在 `<dir>` 里。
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

// PrivateKeyIsLoose 私钥文件的权限是不是"松"的（OpenSSH 会因此拒用）。
// 第二个返回值是"知不知道"（Python 的 `None`）；**不知道 ≠ 合规**。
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

// EnsurePrivateKey 确保私钥文件满足 OpenSSH 的权限要求 —— **需要才动手**。
//
// 这是"私钥连不上"的**修复入口**（导入私钥时、以及连不通且报的是权限问题时调用）。
// 修完仍然"松"才算失败（不假装成功）。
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
	// **没有证据就不许说成功**（D4，v0.56.177）：`known=false` 表示「拿不到 icacls 输出 /
	// 文件不在」，它与「权限合规」是两件事。老代码在这里丢掉了 known ⇒ icacls 不可用时
	// 报 `ok:true, changed:true`（正是项目铁律里「没查不许报成通过」的反例）。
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

// HardenFile 把一份含"环境情报"的文件收成只有本人可读，并**核验**（SSH 审计 D10，v0.56.180）。
//
// 与 `EnsurePrivateKey` 共用同一套原语（POSIX chmod / Windows icacls + 读回核对），区别只有两处：
// 它**不假设文件是私钥**（措辞中性），并且**返回证据**而不是一段人话 ——
// 调用方拿 `ok=false` 时不许把"写完了"当成"权限收好了"。
//
// 为什么需要它：Windows 上 Go 的 `Chmod` 只切只读位，"0600" 在那一边**不成立**；
// 而注册表（`remotes.json`）里是主机名/用户名/私钥路径，属于同一类"环境情报"。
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

// windowsWhoami 当前用户 `(名字, SID)`（**都拿不到就是空串**）。
//
// `whoami /user /fo csv /nh` 的输出是 `"MYPC\22768","S-1-5-21-…-1001"` —— 名字用于**读回核对**
// ACL（icacls 列出来的正文是名字），SID 用于**授权**（不受重名/域名/本地化影响）。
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

// runIcaclsList `icacls <file>` 的原始输出（拿不到 → ok=false，**不等于**"权限没问题"）。
func runIcaclsList(path string, env Env) (string, bool) {
	_, stdout, err := env.run()([]string{"icacls", path}, 20*time.Second)
	if err != nil {
		return "", false
	}
	return stdout, true
}

// windowsACLLoose Windows：这份 ACL 是不是"别人也能访问"（OpenSSH 会因此拒用私钥）。
//
// 判定是**看主体**而不是看权限字母：OpenSSH 的 Windows 实现只接受"本人 + SYSTEM +
// Administrators"这三种访问者，多一个（例如历史事故留下的 `BUILTIN\BUILTIN`）它就直接拒用。
// 拿不到 icacls 输出 → `known=false`（不知道 ≠ 合规）。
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
		// **v0.56.55 的第二处真机缺口**：icacls 的**第一行**是「<文件路径> <主体>:(权限)」，
		// 而盘符路径里本来就有冒号 —— 直接 `SplitN(line, ":", 2)[0]` 只能切出 `C`，
		// 于是把"文件路径"当成了外来主体 → **任何 Windows 路径上的私钥都被判成「松」**
		// （后果：EnsurePrivateKey 永远以为要收紧、收紧完又永远报失败）。
		// 修法：先按"我们本来就知道的那个路径"去掉前缀，再切主体。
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

// fixWindowsACL 把 ACL 收成「本人 + SYSTEM + 管理员」，读写回验证；失败**回退**
// （绝不留"谁都读不了"）。
func fixWindowsACL(path, principal string, env Env) string {
	run := func(args ...string) {
		_, _, _ = env.run()(append([]string{"icacls", path}, args...), 20*time.Second)
	}
	// ⓪ **先 `/reset`**：把 ACL 丢回"继承自父目录"的状态。
	//
	// 为什么需要它（v0.56.55，真机验收抓到的**共用**缺口）：`/inheritance:r` 只摘**继承来**的 ACE，
	// **显式授予**的外来 ACE（有人手工 `/grant Everyone:R`、或历史工具留下的）原地不动 ——
	// 于是自动修复"修完仍然松"，而且打印给用户的那条手工命令**照着做也修不好**。
	// 真机实测：`/reset` + `/inheritance:r` + 三个主体授权 → 恰好只剩 Administrators/SYSTEM/本人。
	run("/reset")
	// ① 再摘掉"名字解析不出来"的伪主体（历史事故留下的 `BUILTIN\BUILTIN`，S-1-5-32）——
	// `/reset` 成功时它已经没了，这一步是"`/reset` 失败也别留它"的兜底。
	run("/remove:g", "*S-1-5-32")
	// ② 重建：只留本人 + SYSTEM + Administrators 三个主体（OpenSSH 认可的组合）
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
	// key = value / key: value（键名里带敏感词就只留键名）
	// 键名允许带前缀（`MINIO_SECRET_KEY` / `MYSQL_ROOT_PASSWORD`）：`\b` 在 `_` 之后不算边界，
	// 所以用"前面不是字母数字"来判断（真机实测漏过 MINIO_SECRET_KEY=qwerty123456）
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

// MaskPatterns 按**通用特征**打码（无需事先知道具体值），用于知识库/日志等长期留存位置。
func MaskPatterns(text string) string {
	out := text
	for _, rule := range secretPatterns {
		out = rule.pattern.ReplaceAllString(out, rule.repl)
	}
	return out
}

// MaskText 把明文替换成 `••••后4位`（值太短则全遮）。
//
// 用于事件、日志、会话 payload、知识库：任何"可能被回放/上报"的地方都先过这里。
// 值**按长度倒序**替换（长值先，免得短值先把长值的一段吃掉）。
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
