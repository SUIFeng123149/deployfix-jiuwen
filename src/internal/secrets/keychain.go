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

// KeychainService 引用里默认的服务名（`keychain:deployfix/<account>`）。
const KeychainService = "deployfix"

const RefPrefix = "keychain:"

// NonPasswordAnswer 非密码提示的统一答复（把密码当 `yes` 送出去是很危险的失败模式）。
const NonPasswordAnswer = "no"

var passwordHints = []string{"assword", "assphrase", "密码", "口令", "パスワード"}

// KeychainError 凭据库操作失败（消息可直接展示给用户）。
type KeychainError struct{ Message string }

func (e *KeychainError) Error() string { return e.Message }

func keychainErrorf(format string, args ...any) *KeychainError {
	return &KeychainError{Message: fmt.Sprintf(format, args...)}
}

type Backend struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Detail    string `json:"detail"`
}

func (b Backend) ToDict() map[string]any {
	return map[string]any{"name": b.Name, "available": b.Available, "detail": b.Detail}
}

type Creds interface {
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
	Which   func(string) string
	Run     func(argv []string, input string) (int, string)
	Creds   Creds
	// Frozen 打包版产物（`sys.frozen`）：用产物自己当 askpass 助手。
	Frozen bool
	// Program `sys.executable`（打包版里就是产物自己）。
	Program string
	Getenv  func(string) string
	// Display askpass env 里的 `DISPLAY`（老 ssh 只在无 DISPLAY 时才用助手）。
	Display string
	Stdout  io.Writer
}

func SystemKeychain() KeychainEnv {
	return KeychainEnv{Windows: isNativeWindows()}
}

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

func RefFor(name, service string) string {
	if service == "" {
		service = KeychainService
	}
	return RefPrefix + service + "/" + name
}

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

func headChars(text string, limit int) string {
	runes := []rune(text)
	if limit < 0 || len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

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
