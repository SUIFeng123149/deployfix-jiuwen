package secrets

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/shellenv"
)

// 本文件是**凭据真值接线**（行为等价迁移自 src/deployfix/keychain.py）。
//
// 要补的是 v0.19.0 留下的欠账：`remote add --password` 只在登记表里记一行
// `keychain:deployfix/<name>` —— 那是**引用**，没有任何代码能从 OS 凭据库取出真值，
// 于是"密码登录"这条路其实走不通（用户填了密码也不知道去哪了）。
//
// 三条纪律（与参考实现一字不差）：
//
//  1. **明文不落盘**：秘密只进 OS 凭据库，或 0600 的临时文件（函数退出即删）；
//     登记表里永远只有引用；
//  2. **不进进程表**：argv 里永远看不到密码 —— macOS 走 `security -i`（命令从 stdin 读）而不是
//     `-w <password>`，Linux 走 `secret-tool` 的 stdin，Windows 走 `CredWriteW`；
//  3. **askpass 要认题**：ssh 会把**所有**提示都交给同一个助手（包括"主机密钥变了，继续吗？"），
//     所以只有问密码/口令才给秘密，其它一律答 `no`（把密码当 `yes` 送出去是很危险的失败模式）。
//
// **诚实降级**：后端不可用 / 平台不支持时**明说做不到**（`Backend{Available:false}` + 人话原因
// + 下一步），绝不假装存了、绝不把明文写进登记表。

// KeychainService 引用里默认的服务名（`keychain:deployfix/<account>`）。
const KeychainService = "deployfix"

// RefPrefix 凭据引用的前缀（登记表里记的就是它）。
const RefPrefix = "keychain:"

// NonPasswordAnswer 非密码提示的统一答复（把密码当 `yes` 送出去是很危险的失败模式）。
const NonPasswordAnswer = "no"

// passwordHints 认题用语（中英日；与参考实现逐字一致）。
var passwordHints = []string{"assword", "assphrase", "密码", "口令", "パスワード"}

// KeychainError 凭据库操作失败（消息可直接展示给用户）。
type KeychainError struct{ Message string }

func (e *KeychainError) Error() string { return e.Message }

func keychainErrorf(format string, args ...any) *KeychainError {
	return &KeychainError{Message: fmt.Sprintf(format, args...)}
}

// Backend 一个平台后端**能不能用**（`Detail` 是给人看的原因）。
type Backend struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Detail    string `json:"detail"`
}

// ToDict 折成普通对象（键名与参考实现的 `to_dict()` 一致）。
func (b Backend) ToDict() map[string]any {
	return map[string]any{"name": b.Name, "available": b.Available, "detail": b.Detail}
}

// Creds 是 OS 凭据库的 Windows 实现（`advapi32` 的 CredWrite/CredRead/CredDelete）。
// 其它平台由构建标签给出"不可用"的实现；金标里可以注入替身。
type Creds interface {
	// Available 这个构建/平台上能不能用（真 Windows 上是加载 advapi32 的等价判定）。
	Available() bool
	// UnavailableDetail 不可用时给人看的原因。
	UnavailableDetail() string
	Write(service, account, secret string) error
	Read(service, account string) (string, bool)
	Delete(service, account string) bool
}

// KeychainEnv 是这一层的注入点（生产用 SystemKeychain()）。
type KeychainEnv struct {
	// Windows 对应 Python 的 `os.name == "nt"`。
	Windows bool
	// Which 找命令（`shutil.which` 的位置）；nil → 不找（当"没有"）。
	Which func(string) string
	// Run 跑命令；返回 `(退出码, stdout+stderr)`。`input` 写进 stdin（**秘密走这里**）。
	Run func(argv []string, input string) (int, string)
	// Creds Windows 凭据管理器（nil → 平台默认）。
	Creds Creds
	// Frozen 打包版产物（`sys.frozen`）：用产物自己当 askpass 助手。
	Frozen bool
	// Program `sys.executable`（打包版里就是产物自己）。
	Program string
	// Getenv 读环境变量；nil → `os.Getenv`。
	Getenv func(string) string
	// Display askpass env 里的 `DISPLAY`（老 ssh 只在无 DISPLAY 时才用助手）。
	Display string
	// Stdout askpass 模式的输出（ssh 把它当密码读）；nil → `os.Stdout`。
	Stdout io.Writer
}

// SystemKeychain 生产用 KeychainEnv（**最小那一份**：只判平台）。
//
// ⚠ 需要「能真的干活」的生产装配请用 `RuntimeKeychain()` —— 这一份的 `Which` 是 nil、
// `Frozen`/`Program` 也从不赋值（历史形状，金标与既有测试按它冻结）。
func SystemKeychain() KeychainEnv {
	return KeychainEnv{Windows: isNativeWindows()}
}

// RuntimeKeychain 生产用 KeychainEnv 的**完整装配**（v0.56.177；SSH 审计 D2）。
//
// 与 `SystemKeychain()` 差三项，每一项都对应一个**用户可感的缺陷**：
//
//   - `Which` 接上 `shellenv.LookPath`：`SystemKeychain()` 交回的是 nil ⇒ `Backend()` 里
//     「这台机器有没有 `secret-tool` / `security`」永远问不出来，Linux 上一律误报
//     「libsecret 不可用」（`run_remote_doctor.go` 头注早就如实登记过这条缺口）；
//   - `Getenv` 接上 `os.Getenv`（同上）；
//   - **Windows 上把「产物自身即 askpass 助手」接上**（`Frozen` + `Program` = `os.Executable()`）：
//     Windows 的 ssh 只接受真 `.exe` 当 `SSH_ASKPASS`，脚本助手跑不了。老代码这两格在整棵
//     生产树里**从没被赋值** ⇒ 密码登录在 Windows 上 100% 不可用，而错误文案还在指引用户
//     「用打包版客户端」—— 用户跑的**就是**打包版。
//
// 非 Windows 保持原策略（生成的 sh 助手 + 0600 秘密文件）：那是 POSIX 上唯一经过真机验收的形态
// （`acceptance/remote` ③.3 钉着「秘密只落在 0600 临时文件里」）。
func RuntimeKeychain() KeychainEnv {
	env := KeychainEnv{Windows: isNativeWindows(), Which: shellenv.LookPath, Getenv: os.Getenv}
	if env.Windows {
		if program, err := os.Executable(); err == nil && program != "" {
			env.Frozen = true
			env.Program = program
		}
	}
	return env
}

func (e KeychainEnv) which(name string) string {
	if e.Which == nil {
		return ""
	}
	return e.Which(name)
}

func (e KeychainEnv) creds() Creds {
	if e.Creds != nil {
		return e.Creds
	}
	return platformCreds()
}

func (e KeychainEnv) runner() func(argv []string, input string) (int, string) {
	if e.Run != nil {
		return e.Run
	}
	return func(argv []string, input string) (int, string) {
		res, err := proc.RunText(argv, proc.Options{Timeout: 20 * time.Second, Input: input})
		if err != nil && res == nil {
			return -1, err.Error()
		}
		if res == nil {
			return -1, ""
		}
		return res.ReturnCode, res.Stdout + res.Stderr
	}
}

func (e KeychainEnv) stdout() io.Writer {
	if e.Stdout != nil {
		return e.Stdout
	}
	return os.Stdout
}

// ── 后端探测 ─────────────────────────────────────────────────────────────────

// Backend 当前机器的凭据后端（**不抛异常**，取不到就如实说不可用）。
func (e KeychainEnv) Backend(platformName string) Backend {
	system := strings.ToLower(platformName)
	if strings.HasPrefix(system, "win") {
		if !e.Windows {
			return Backend{"windows-credential-manager", false,
				"跨平台模拟：真后端只在原生 Windows 上可用"}
		}
		creds := e.creds()
		if !creds.Available() {
			return Backend{"windows-credential-manager", false, creds.UnavailableDetail()}
		}
		return Backend{"windows-credential-manager", true, "凭据管理器（用户级 Generic 凭据）"}
	}
	if strings.HasPrefix(system, "darwin") {
		if e.which("security") != "" {
			return Backend{"macos-security", true, "`security add-generic-password`"}
		}
		return Backend{"macos-security", false, "找不到 `security` 命令（异常环境？）"}
	}
	if e.which("secret-tool") != "" {
		return Backend{"libsecret", true, "`secret-tool`（GNOME Keyring / libsecret）"}
	}
	return Backend{"libsecret", false,
		"没有 `secret-tool`（装 `libsecret-tools` + 一个 keyring 守护进程；" +
			"服务器/无桌面环境通常没有 keyring）→ 改用密钥或 ssh-agent"}
}

// Available 本机凭据库能不能用。
func (e KeychainEnv) Available(platformName string) bool {
	return e.Backend(platformName).Available
}

// CurrentPlatform 当前平台名（对应 Python 的 `sys.platform`：win32/darwin/linux…）。
func CurrentPlatform() string { return goosToPlatform() }

// ── 引用 <-> 账户 ────────────────────────────────────────────────────────────

// RefFor 登记表里记的引用（`keychain:deployfix/<name>`）。
func RefFor(name, service string) string {
	if service == "" {
		service = KeychainService
	}
	return RefPrefix + service + "/" + name
}

// ParseRef `keychain:<service>/<account>` → `(service, account)`；不是引用 → ok=false。
func ParseRef(ref string) (string, string, bool) {
	text := strings.TrimSpace(ref)
	if !strings.HasPrefix(text, RefPrefix) {
		return "", "", false
	}
	rest := text[len(RefPrefix):]
	service, account, _ := strings.Cut(rest, "/")
	if service == "" || account == "" {
		return "", "", false
	}
	return service, account, true
}

// ── 三个后端（命令类的都走注入的 runner）────────────────────────────────────

func winTarget(service, account string) string { return service + "/" + account }

// SetSecret 把秘密写进 OS 凭据库；返回**用到的后端**（不可用时返回 KeychainError）。
func (e KeychainEnv) SetSecret(account, secret, service, platformName string) (Backend, error) {
	key := strings.TrimSpace(account)
	if key == "" {
		return Backend{}, keychainErrorf("账户名为空")
	}
	if secret == "" {
		return Backend{}, keychainErrorf("秘密为空：拒绝写入空凭据（那会变成「看起来存了、其实取不到」）")
	}
	info := e.Backend(platformName)
	if !info.Available {
		return Backend{}, keychainErrorf("本机没有可用的凭据库：%s", info.Detail)
	}
	switch info.Name {
	case "windows-credential-manager":
		if err := e.creds().Write(service, key, secret); err != nil {
			return Backend{}, keychainErrorf("%s", err.Error())
		}
	case "macos-security":
		// `security -i`：命令从 stdin 读 → **密码不进 argv**（不然会出现在 ps 里）
		cmd := fmt.Sprintf("add-generic-password -U -s \"%s\" -a \"%s\" -w \"%s\"\n",
			service, key, macosQuote(secret))
		if code, out := e.runner()([]string{"security", "-i"}, cmd); code != 0 {
			return Backend{}, keychainErrorf("security 写入失败（退出码 %d）：%s",
				code, headChars(strings.TrimSpace(out), 200))
		}
	default:
		argv := []string{"secret-tool", "store", "--label",
			fmt.Sprintf("DeployFix %s/%s", service, key), "service", service, "account", key}
		if code, out := e.runner()(argv, secret); code != 0 {
			return Backend{}, keychainErrorf("secret-tool 写入失败（退出码 %d）：%s",
				code, headChars(strings.TrimSpace(out), 200))
		}
	}
	return info, nil
}

// GetSecret 从 OS 凭据库取秘密（没有 / 后端不可用 → `("", false)`，**不抛**）。
func (e KeychainEnv) GetSecret(account, service, platformName string) (string, bool) {
	key := strings.TrimSpace(account)
	if key == "" {
		return "", false
	}
	info := e.Backend(platformName)
	if !info.Available {
		return "", false
	}
	switch info.Name {
	case "windows-credential-manager":
		return e.creds().Read(service, key)
	case "macos-security":
		code, out := e.runner()([]string{"security", "find-generic-password",
			"-s", service, "-a", key, "-w"}, "")
		trimmed := strings.TrimSpace(out)
		if code == 0 && trimmed != "" {
			return trimmed, true
		}
		return "", false
	default:
		code, out := e.runner()([]string{"secret-tool", "lookup",
			"service", service, "account", key}, "")
		trimmed := strings.TrimSpace(out)
		if code == 0 && trimmed != "" {
			return trimmed, true
		}
		return "", false
	}
}

// DeleteSecret 从 OS 凭据库删掉（删掉了/本来就没有 → true；后端不可用 → false）。
func (e KeychainEnv) DeleteSecret(account, service, platformName string) bool {
	key := strings.TrimSpace(account)
	if key == "" {
		return false
	}
	info := e.Backend(platformName)
	if !info.Available {
		return false
	}
	switch info.Name {
	case "windows-credential-manager":
		creds := e.creds()
		if creds.Delete(service, key) {
			return true
		}
		_, found := creds.Read(service, key)
		return !found
	case "macos-security":
		code, _ := e.runner()([]string{"security", "delete-generic-password",
			"-s", service, "-a", key}, "")
		return code == 0
	default:
		code, _ := e.runner()([]string{"secret-tool", "clear",
			"service", service, "account", key}, "")
		return code == 0
	}
}

// GetRef 按登记表里的引用取真值（`keychain:deployfix/prod` → 密码）。
func (e KeychainEnv) GetRef(ref, platformName string) (string, bool) {
	service, account, ok := ParseRef(ref)
	if !ok {
		return "", false
	}
	return e.GetSecret(account, service, platformName)
}

// PurgeRef 按引用删掉真值。
func (e KeychainEnv) PurgeRef(ref, platformName string) bool {
	service, account, ok := ParseRef(ref)
	if !ok {
		return false
	}
	return e.DeleteSecret(account, service, platformName)
}

func macosQuote(text string) string {
	text = strings.ReplaceAll(text, `\`, `\\`)
	return strings.ReplaceAll(text, `"`, `\"`)
}

// ── self-check / doctor 用的能力自述（**不含任何秘密**）──────────────────────

// Summarize 能力自述（给 doctor / 诊断包用）。
//
// `askpass_available` 是**布尔**：调用方**不要**去字符串里找"可用" —— "不可用" 里也含 "可用"
// （v0.27.0 真机实测：doctor 因此把不可用的助手显示成 ✓）。
func (e KeychainEnv) Summarize(platformName string) map[string]any {
	info := e.Backend(platformName)
	helper := ""
	helperOK := false
	switch {
	case e.Frozen:
		helper, helperOK = "可用（打包版产物自身）", true
	case e.Windows:
		helper, helperOK = "不可用（Windows 源码运行：没有 exe 可当助手）", false
	default:
		helper, helperOK = "可用（生成的 sh 助手）", true
	}
	return map[string]any{"backend": info.ToDict(), "askpass_helper": helper,
		"askpass_available": helperOK, "frozen": e.Frozen, "service": KeychainService}
}

// headChars 按**字符**取前 n 个（Python 的 `[:n]`）。
func headChars(text string, limit int) string {
	runes := []rune(text)
	if limit < 0 || len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// SSHVersion ssh 版本字符串（取不到 → `""`；**不抛**）。
//
// POSIX 上 `ssh -V` 输出到 stderr；Windows 上它只写控制台（管道拿到 0 字节），
// 这时退回**文件版本**（`9.5.4.1` 这种），拿不到就返回空串。
func (e KeychainEnv) SSHVersion(sshPath string) string {
	if sshPath == "" {
		return ""
	}
	_, out := e.runner()([]string{sshPath, "-V"}, "")
	lines := pytext.SplitLines(strings.TrimSpace(out))
	if len(lines) > 0 && strings.TrimSpace(lines[0]) != "" {
		return strings.TrimSpace(lines[0])
	}
	if e.Windows {
		if found := windowsFileVersion(sshPath); found != "" {
			return found + "（文件版本）"
		}
	}
	return ""
}
