package secrets

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// 本文件是**交付路径：askpass 助手**（行为等价迁移自 keychain.py 的 askpass 部分）。
//
// 要解决的问题：拿到密码之后怎么交给 `ssh`？**不能进 argv**（会出现在 `ps` 里），所以走
// `SSH_ASKPASS` + `SSH_ASKPASS_REQUIRE=force`（OpenSSH ≥ 8.4），秘密只放 0600 的临时文件，
// 用完即删。
//
// **最危险的失败模式**：ssh 会把**所有**提示都交给同一个助手 —— 包括
// "The authenticity of host 'x' can't be established. Continue connecting (yes/no)?"。
// 助手必须**认题**：只有问密码/口令才给秘密，其它一律答 `no`（把密码当 `yes` 送出去
// 等于自动放行主机密钥变更）。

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

// shellHelper 是 POSIX 上的 askpass 助手脚本（`%s` 占位 = 秘密文件路径；
// `%%s` 是 shell 自己 printf 的格式符）。与参考实现的 `_SHELL_HELPER` **一字不差**
// （认题逻辑与 `AskpassAnswer` 同源；秘密从 0600 文件读，**不进 argv/环境变量**）。
//
// 路径**不加引号**：参考实现就是直接插值，这里保持逐字节一致 —— 助手脚本是契约的一部分
// （金标比对它的全文），"顺手加个引号"会让两侧生成物不同，而这属于要单独论证的行为改动。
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

// Askpass 准备 askpass 环境（调用方负责 `CleanupAskpass`，或用 `WithAskpass`）。
//
// 助手的选择（与参考实现同一套判断，顺序也一样）：
//
//   - 显式给的 `program` 优先；
//   - **打包版客户端**（`Frozen`）：用**产物自己**当助手 —— Windows 上 `SSH_ASKPASS`
//     必须是真 exe（`.cmd` 不会被 `CreateProcess` 执行）；
//   - **POSIX 源码运行**：生成 0600 的秘密文件 + 0700 的 `sh` 助手；
//   - **Windows 源码运行**：做不到（没有 exe 可用）→ 返回 `KeychainError`，让调用方明说
//     "用密钥/ssh-agent，或用打包版客户端"。
//
// 安全要点：秘密只落在 0600 临时文件里，环境变量里传的是**路径**（即使被看到也拿不到密码）；
// `SSH_ASKPASS_REQUIRE=force` 让 ssh 在没有 tty 时也走助手（OpenSSH ≥ 8.4）。
func (e KeychainEnv) Askpass(secret, directory, program string) (Askpass, error) {
	if secret == "" {
		return Askpass{}, keychainErrorf("秘密为空：拒绝生成 askpass 助手")
	}
	created := []string{}
	// 目录是不是**这一次建的**：只有自己建的才能在失败时删（调用方给的目录不归我们处置，
	// 那是它的工作目录 —— 删掉会连别人的文件一起带走）。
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
		// D16（v0.56.180）：这一档原来**直接返回**，临时目录（以及可能已写进去的东西）留在盘上。
		// 秘密文件写失败 ≠ 什么都没发生：目录本身已经建了，必须收掉。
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

// CleanupAskpass 删掉临时助手与秘密文件（**必须**在 ssh 跑完后调用；失败也不抛）。
func CleanupAskpass(paths []string) {
	for _, path := range paths {
		_ = os.Remove(path)
	}
	for _, path := range paths {
		_ = os.Remove(filepath.Dir(path))
	}
}

// WithAskpass `WithAskpass(secret, ...) { ... }` —— 用完自动删临时文件。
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

// AskpassMain askpass 模式入口：从环境变量指的 0600 文件读秘密，按提示作答后**立刻退出**。
//
// **只打印答案**（ssh 会把它当密码，多一个字符都是错的）。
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

// askpassMarker 只在**实现了** `SSH_ASKPASS_REQUIRE` 的二进制里出现。
const askpassMarker = "SSH_ASKPASS_REQUIRE"

// AskpassSupported 这个 ssh **支不支持 `SSH_ASKPASS_REQUIRE`**（≥ 8.4 才有）？
//
// 为什么要扫二进制而不是问版本（v0.27.0 真机实测）：**Windows OpenSSH 的 `ssh -V`
// 不往管道写**（本机 OpenSSH 9.5.4.1 实测：重定向到文件后长度 0 字节，退出码还是 255）
// → 拿版本号这条路在 Windows 上根本走不通。而这个字符串只在实现了它的二进制里出现，
// 所以直接扫它：跨平台一致、不依赖版本号解析、也不怕本地化。
//
// 返回 `(值, 知道吗)`；读不到文件 → `(false, false)`（**不知道**，不是"不支持"）。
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

// FormatFileVersion 把 Windows 的 `dwFileVersionMS/LS` 拼成 `a.b.c.d`。
//
// **实测踩到的坑**：`VS_FIXEDFILEINFO` 的前两个 DWORD 是 `dwSignature`（0xFEEF04BD）与
// `dwStrucVersion`，版本在**第 3、4 个**字段。第一版按"头四个 DWORD"取，于是打出了
// `4277077181.65536.589829.262145`（签名与结构版本被当成了版本号）。
func FormatFileVersion(ms, ls uint32) string {
	return fmt.Sprintf("%d.%d.%d.%d", (ms>>16)&0xFFFF, ms&0xFFFF, (ls>>16)&0xFFFF, ls&0xFFFF)
}
