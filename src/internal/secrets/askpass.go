package secrets

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// AskpassAnswer 助手该回答什么。
//
// 提示为空时按密码处理（拿不到题面时，"给密码"比"回 no"更可能对，且都不会误放行）。
func AskpassAnswer(prompt, secret string) string {
	if prompt == "" {
		return secret
	}
	for _, hint := range passwordHints {
		if strings.Contains(prompt, hint) {
			return secret
		}
	}
	return NonPasswordAnswer
}

var shellHelper = `#!/bin/sh
# DeployFix askpass 助手（自动生成，用完即删）：秘密从 0600 文件读，**不进 argv/环境变量**。
prompt="$1"
secret=$(cat %s)
case "$prompt" in
  "") printf '%%s\n' "$secret" ;;
  *assword*|*assphrase*|*密码*|*口令*) printf '%%s\n' "$secret" ;;
  *) printf '%%s\n' 'no' ;;
esac
`

// Askpass 一个可用的 askpass 方案：`Env` 交给 ssh 进程，`Program` 是助手本身。
type Askpass struct {
	Program   string            `json:"program"`
	Env       map[string]string `json:"env"`
	Detail    string            `json:"detail"`
	Temporary []string          `json:"temporary"`
}

func (e KeychainEnv) Askpass(secret, directory, program string) (Askpass, error) {
	if secret == "" {
		return Askpass{}, keychainErrorf("秘密为空：拒绝生成 askpass 助手")
	}
	created := []string{}
	ownDirectory := false
	cleanupOnFail := func() {
		for _, path := range created {
			_ = os.Remove(path)
		}
		if ownDirectory && directory != "" {
			_ = os.Remove(directory)
		}
	}
	if directory == "" {
		tmp, err := os.MkdirTemp("", "deployfix-askpass-")
		if err != nil {
			return Askpass{}, keychainErrorf("建临时目录失败：%v", err)
		}
		directory = tmp
		ownDirectory = true
	} else if err := os.MkdirAll(directory, 0o700); err != nil {
		return Askpass{}, keychainErrorf("建临时目录失败：%v", err)
	}
	secretFile := filepath.Join(directory, "secret")
	if err := os.WriteFile(secretFile, []byte(secret), 0o600); err != nil {
		cleanupOnFail()
		return Askpass{}, keychainErrorf("写秘密文件失败：%v", err)
	}
	_ = os.Chmod(secretFile, 0o600)
	created = append(created, secretFile)

	display := e.Display
	if display == "" {
		display = ":0"
	}
	env := map[string]string{
		"SSH_ASKPASS_REQUIRE":    "force",
		"DEPLOYFIX_ASKPASS_FILE": secretFile,
		"DISPLAY":                display, // 老 ssh 只在无 DISPLAY 时才用助手
	}
	if program != "" {
		env["SSH_ASKPASS"] = program
		return Askpass{Program: program, Env: env, Detail: "显式指定的助手", Temporary: created}, nil
	}
	if e.Frozen {
		env["SSH_ASKPASS"] = e.Program
		return Askpass{Program: e.Program, Env: env,
			Detail: "打包版产物自身当助手（askpass 模式）", Temporary: created}, nil
	}
	if e.Windows {
		cleanupOnFail()
		return Askpass{}, keychainErrorf(
			"Windows 上用密码登录需要打包版客户端（只有 `.exe` 能当 ssh 的 askpass 助手）；" +
				"当前是源码运行 → 请改用密钥（--identity）或 ssh-agent，" +
				"或把密码目标交给打包版 `DeployFix.exe`")
	}
	helper := filepath.Join(directory, "askpass.sh")
	content := fmt.Sprintf(shellHelper, secretFile)
	if err := os.WriteFile(helper, []byte(content), 0o700); err != nil {
		cleanupOnFail()
		return Askpass{}, keychainErrorf("写助手脚本失败：%v", err)
	}
	_ = os.Chmod(helper, 0o700)
	created = append(created, helper)
	env["SSH_ASKPASS"] = helper
	return Askpass{Program: helper, Env: env,
		Detail: "生成的 sh 助手（秘密在 0600 文件里）", Temporary: created}, nil
}

func CleanupAskpass(paths []string) {
	for _, path := range paths {
		_ = os.Remove(path)
	}
	for _, path := range paths {
		_ = os.Remove(filepath.Dir(path))
	}
}

func (e KeychainEnv) WithAskpass(ctx context.Context, secret, directory, program string,
	use func(env map[string]string) error) error {
	prepared, err := e.Askpass(secret, directory, program)
	if err != nil {
		return err
	}
	defer CleanupAskpass(prepared.Temporary)
	return use(prepared.Env)
}

// ── askpass 模式（被 ssh 拉起时走这条：`DeployFix.exe "<prompt>"`）─────────────

// AskpassMode 当前进程是不是被 ssh 当 askpass 助手拉起来的？
func (e KeychainEnv) AskpassMode() bool {
	return e.getenv("DEPLOYFIX_ASKPASS_FILE") != ""
}

func (e KeychainEnv) getenv(key string) string {
	if e.Getenv != nil {
		return e.Getenv(key)
	}
	return os.Getenv(key)
}

func (e KeychainEnv) AskpassMain(argv []string) int {
	prompt := ""
	if len(argv) > 0 {
		prompt = argv[0]
	}
	path := e.getenv("DEPLOYFIX_ASKPASS_FILE")
	if path == "" {
		return 1
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 1
	}
	secret := string(raw)
	if secret == "" {
		return 1
	}
	fmt.Fprintln(e.stdout(), AskpassAnswer(prompt, secret))
	return 0
}

// ── self-check / doctor：这个 ssh 支不支持 `SSH_ASKPASS_REQUIRE` ──────────────

const askpassMarker = "SSH_ASKPASS_REQUIRE"

func AskpassSupported(sshPath string, maxBytes int) (bool, bool) {
	if sshPath == "" {
		return false, false
	}
	if maxBytes <= 0 {
		maxBytes = 8 << 20
	}
	handle, err := os.Open(sshPath)
	if err != nil {
		return false, false
	}
	defer handle.Close()
	buffer := make([]byte, maxBytes)
	read, err := handle.Read(buffer)
	if err != nil && read <= 0 {
		return false, false
	}
	return strings.Contains(string(buffer[:read]), askpassMarker), true
}

func FormatFileVersion(ms, ls uint32) string {
	return fmt.Sprintf("%d.%d.%d.%d", (ms>>16)&0xFFFF, ms&0xFFFF, (ls>>16)&0xFFFF, ls&0xFFFF)
}
