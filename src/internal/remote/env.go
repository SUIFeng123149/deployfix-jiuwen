package remote

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/secrets"
)

// Env 是这一层的**注入点**（生产用 `System()`）：找命令、跑命令、askpass 助手、推文件、环境。
//
// 为什么全都注入：金标要在**没有网络、没有 ssh、没有真实远端**的机器上逐字对账 argv 与文案
// （参考实现的测试也是这么做的 —— "本模块的测试全部用假 ssh，不碰网络"）。
type Env struct {
	// Which 找命令（对应 Python 的 `shutil.which`）；nil → `exec.LookPath`。
	Which func(string) string
	// Run 跑一条 ssh 命令：返回 `(退出码, stdout+stderr)`。
	//
	// **error 表示"调用本身失败"**（缺少 ssh 命令 / 超时 / 启不动）——对应 Python 抛异常；
	// 返回 `*Error` 类型时会被 `Probe`/`Bootstrap` **原样上抛**（"本机没有 ssh 命令"这类
	// 问题不该被当成"探测失败"吞掉），其它错误则折成"SSH 调用失败：…"。
	Run func(argv []string, timeout time.Duration, environ map[string]string) (int, string, error)
	// RunText 真起进程那一层（对应 Python 的 `proc.run_text`）：`(退出码, stdout, stderr)`。
	// 只有**默认 runner** 用它；注入了 `Run` 的调用方不经过这里。nil → 走 `internal/proc`。
	RunText func(argv []string, timeout time.Duration, environ map[string]string) (int, string, string, error)
	// RunInput 带 stdin 的一次调用（对应 Python `_push_file` 往 `proc.stdin` 写）。
	// nil → 走 `internal/proc` 的 `Options.Input`（整段进内存）。
	//
	// ⚠ v0.56.181 起**推送分发包不再走它**（改走 `RunInputStream`）；这一档保留给
	// 「本来就是一小段文本」的调用方与既有金标/假件（形状是契约，别删）。
	RunInput func(argv []string, timeout time.Duration, environ map[string]string,
		input string) (int, string, error)
	// RunInputStream 用 **Reader** 喂 stdin（推送分发包走它；D16 最后一条，v0.56.181）。
	//
	// 为什么单独一个口子而不是给 `RunInput` 换个类型：`RunInput` 是金标与既有假件的**形状契约**
	// （签名一改，那一整套假件的语义就变了）。这里加一条新缝，老的零改动。
	// nil → 走 `internal/proc` 的 `Options.InputReader`（内核级流式，内存与包大小无关）。
	RunInputStream func(argv []string, timeout time.Duration, environ map[string]string,
		input io.Reader) (int, string, error)
	// Askpass 打开一次"秘密存活期"（对应 Python 的 `keychain.askpass_env` 上下文管理器）：
	// 返回交给 ssh 进程的环境 + 一个**必须调用**的清理函数（删 0600 临时文件）。
	Askpass func(secret string) (map[string]string, func(), error)
	// Spawn 起一个**双向管道**子进程（协议通道用；对应 Python 的 `_spawn_ssh`）。
	// nil → 走 `internal/proc.Open`（UTF-8 replace 解码 + 丢弃 stderr）。
	Spawn func(argv []string, environ map[string]string) (Stream, error)
	// Push 把本地文件送到远端（默认走 ssh 的 stdin，不依赖 scp/rsync 是否存在）。
	Push func(target Target, local string, remotePath string, env Env) error
	// Say 进度输出（默认丢弃）。
	Say func(string)
	// Environ 当前进程环境（`os.environ`；`SSHEnv(base=nil)` 用它）；nil → `os.Environ`。
	Environ func() map[string]string
	// ProbeTimeout 探测超时（秒；对应 `probe(..., timeout=30)`）；0 → 30。
	ProbeTimeout int
	// BootstrapTimeout 推送/解压/自检的超时（秒；对应 `bootstrap(..., timeout=600)`）；0 → 600。
	BootstrapTimeout int
	// Timeout 兜底超时；0 → 60 秒（参考实现 `_run_ssh` 的默认值）。
	Timeout time.Duration
	// ConnectTimeout 建连超时（秒；**0 = 用契约里的 10**）—— D9，v0.56.181。
	//
	// 为什么放在 Env 上而不是 `Target` 上：`SSHArgv` 的输出是**冻结的金标**
	// （`testdata/golden/remote` 逐字比对整条 argv）。加一个 Target 字段会让那条金标对着
	// 一个"多了一个可变量"的函数继续绿 —— 绿得没有意义。放在 Env 上则是**调用方的拨盘**：
	// 默认 0 ⇒ argv 与今天**逐字节相同**，只有显式要调的人才会看到 `ConnectTimeout=N`。
	ConnectTimeout int
}

// connectTimeout 给 `ssh` 用的建连超时（秒）；0 折成契约里的 10。
func (e Env) connectTimeout() int {
	if e.ConnectTimeout > 0 {
		return e.ConnectTimeout
	}
	return defaultConnectTimeoutSeconds
}

// defaultConnectTimeoutSeconds 是 `ConnectTimeout=10` 里那个 10（金标冻着）。
const defaultConnectTimeoutSeconds = 10

// System 生产用注入点：真 `ssh` / 真环境 / 真 keychain + askpass 助手 / 真 stdin 推送。
func System() Env {
	return Env{
		Which:   lookPath,
		Say:     func(string) {},
		Environ: environMap,
		Timeout: 60 * time.Second,
	}
}

// lookPath `exec.LookPath` 的"找不到就给空串"形态（对应 Python 的 `shutil.which`，它不抛）。
func lookPath(name string) string {
	found, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	return found
}

func (e Env) which(name string) string {
	if e.Which == nil {
		return lookPath(name)
	}
	return e.Which(name)
}

// run 默认 runner：先看 `which("ssh")`，再真起进程（**ssh 不存在时给"怎么装"的提示**，
// 而不是一个空的"探测失败" —— 因为"没装 ssh"和"远端连不上"要用户做的事完全不同）。
func (e Env) run() func([]string, time.Duration, map[string]string) (int, string, error) {
	if e.Run != nil {
		return e.Run
	}
	return func(argv []string, timeout time.Duration, environ map[string]string) (int, string, error) {
		if e.which("ssh") == "" {
			return -1, "", errorf("本机没有 ssh 命令：Windows 上请启用 OpenSSH 客户端" +
				"（设置 → 应用 → 可选功能），或改用其它传输方式")
		}
		code, stdout, stderr, err := e.runText()(argv, timeout, environ)
		if err != nil {
			return code, stdout + stderr, err
		}
		return code, stdout + stderr, nil
	}
}

// runText 默认的"真起进程"那一层：`internal/proc` 是**唯一**子进程入口（exec_guard 扫全树）。
func (e Env) runText() func([]string, time.Duration, map[string]string) (int, string, string, error) {
	if e.RunText != nil {
		return e.RunText
	}
	return func(argv []string, timeout time.Duration, environ map[string]string) (int, string, string, error) {
		result, err := proc.RunText(argv, proc.Options{Timeout: timeout, Env: envList(environ)})
		if result == nil {
			return -1, "", "", err
		}
		return result.ReturnCode, result.Stdout, result.Stderr, err
	}
}

// runInput 默认的"带 stdin"那一层（推送分发包用）：走 `internal/proc` 的 `Options.Input`。
func (e Env) runInput() func([]string, time.Duration, map[string]string, string) (int, string, error) {
	if e.RunInput != nil {
		return e.RunInput
	}
	return func(argv []string, timeout time.Duration, environ map[string]string,
		input string) (int, string, error) {
		result, err := proc.RunText(argv, proc.Options{
			Timeout: timeout, Env: envList(environ), Input: input})
		if result == nil {
			return -1, "", err
		}
		return result.ReturnCode, result.Stdout + result.Stderr, err
	}
}

// runInputStream 默认的"流式 stdin"那一层（推送分发包用）：走 proc.Options.InputReader。
func (e Env) runInputStream() func([]string, time.Duration, map[string]string, io.Reader) (int, string, error) {
	if e.RunInputStream != nil {
		return e.RunInputStream
	}
	return func(argv []string, timeout time.Duration, environ map[string]string,
		input io.Reader) (int, string, error) {
		result, err := proc.RunText(argv, proc.Options{
			Timeout: timeout, Env: envList(environ), InputReader: input})
		if result == nil {
			return -1, "", err
		}
		return result.ReturnCode, result.Stdout + result.Stderr, err
	}
}

func (e Env) askpass() func(string) (map[string]string, func(), error) {
	if e.Askpass == nil {
		return systemAskpass
	}
	return e.Askpass
}

// spawn 默认的"起双向管道"那一层：`internal/proc` 是**唯一**子进程入口。
func (e Env) spawn() func([]string, map[string]string) (Stream, error) {
	if e.Spawn != nil {
		return e.Spawn
	}
	return func(argv []string, environ map[string]string) (Stream, error) {
		return proc.Open(argv, proc.Options{Env: envList(environ)})
	}
}

func (e Env) push() func(Target, string, string, Env) error {
	if e.Push == nil {
		return pushFile
	}
	return e.Push
}

func (e Env) say() func(string) {
	if e.Say == nil {
		return func(string) {}
	}
	return e.Say
}

func (e Env) environ() map[string]string {
	if e.Environ == nil {
		return environMap()
	}
	return e.Environ()
}

// timeoutFor 取这一次调用的超时：调用方显式给的秒数优先，其次 Env.Timeout，最后 60 秒
// （Python 侧 `_call_ssh`/`_run_ssh` 的默认值）。
func (e Env) timeoutFor(seconds int) time.Duration {
	if seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if e.Timeout > 0 {
		return e.Timeout
	}
	return 60 * time.Second
}

// probeTimeout 探测超时（对应 `probe(..., timeout=30)`：**没有** Env.Timeout 那一层兜底）。
func (e Env) probeTimeout() time.Duration {
	if e.ProbeTimeout > 0 {
		return time.Duration(e.ProbeTimeout) * time.Second
	}
	return probeTimeoutSeconds * time.Second
}

// bootstrapTimeout 推送/解压/自检的超时（对应 `bootstrap(..., timeout=600)`）。
func (e Env) bootstrapTimeout() time.Duration {
	if e.BootstrapTimeout > 0 {
		return time.Duration(e.BootstrapTimeout) * time.Second
	}
	return bootstrapTimeoutSeconds * time.Second
}

// RunSSHOnce 默认 runner 的单次调用（**可注入形态**）。
//
// 金标用它钉住两条：`which("ssh")` 为空 → `*Error`（要原样上抛）；
// 真起进程时 stdout 与 stderr **合并**（`(stdout or "") + (stderr or "")`）。
func RunSSHOnce(argv []string, timeout time.Duration, environ map[string]string, env Env) (int, string, error) {
	return env.run()(argv, timeout, environ)
}

// environMap 把 `os.Environ()` 折成 map（Python 的 `dict(os.environ)`）。
func environMap() map[string]string {
	out := map[string]string{}
	for _, item := range os.Environ() {
		if name, value, found := strings.Cut(item, "="); found {
			out[name] = value
		}
	}
	return out
}

// envList 把环境表折成 `KEY=VALUE` 切片（`nil` = 继承当前环境 —— **别传空切片**）。
func envList(environ map[string]string) []string {
	if environ == nil {
		return nil
	}
	out := make([]string, 0, len(environ))
	for name, value := range environ {
		out = append(out, name+"="+value)
	}
	return out
}

// systemAskpass 默认 askpass：走 `internal/secrets` 的助手（0600 临时文件 + 生成的 sh 助手，
// 秘密的存活期 = 这一次 ssh 调用）。
//
// 取不到助手时返回的是 keychain 的错误而**不是** `*Error`（它不是"远端问题"）：`Probe` 会把它
// 折成"SSH 调用失败：…"，与参考实现里 `KeychainError` 的待遇一致。
func systemAskpass(secret string) (map[string]string, func(), error) {
	// `RuntimeKeychain()` 而不是 `SystemKeychain()`：Windows 上必须拿到 `Frozen` / `Program`，
	// 否则密码登录在 Windows 上 100% 走不通（D2，v0.56.177）。
	prepared, err := secrets.RuntimeKeychain().Askpass(secret, "", "")
	if err != nil {
		return nil, nil, err
	}
	helper := map[string]string{}
	for name, value := range prepared.Env {
		helper[name] = value
	}
	cleanup := func() { secrets.CleanupAskpass(prepared.Temporary) }
	return helper, cleanup, nil
}

// PushLocalFile 把本地文件推到远端（**生产入口**：`Bootstrap` 与测试都走它）。
//
// 单独导出是因为"推送走的是流式那条缝"必须能**从包外**断言（D16 最后一条）：
// 从外部看，"改成了流式"与"改了但没走那条路"一模一样，只有注入 `RunInputStream`/`RunInput`
// 才分得清。
func PushLocalFile(target Target, local string, remotePath string, env Env) error {
	return env.push()(target, local, remotePath, env)
}

// pushFile 默认推送：把本地文件通过 ssh 的 stdin 送到远端（不依赖 scp/rsync 是否可用）。
//
// **流式**（SSH 审计 D16 最后一条，v0.56.181）：以前这里 `os.ReadFile` 把整包读成字符串再喂给
// stdin —— 15–25MB 的分发包要多占一份内存（还多一次 encode/decode）。现在直接把**文件句柄**
// 接给子进程（`proc.Options.InputReader`），内核在两边之间搬字节，进程内存与包大小无关。
// 大包也不再因为 `string` 的 2GB 上限（以及中间那次 Base64/UTF-8 往返）出岔子。
func pushFile(target Target, local string, remotePath string, env Env) error {
	// remoteWord（不是 pytext.Quote）：单引号会挡住 `~`，装到 `~/~/.deployfix/...`（v0.56.150）。
	argv := target.SSHArgvWithConnectTimeout("cat > "+remoteWord(remotePath), env.connectTimeout())
	helper, closeScope, err := target.AskpassScope(env)
	if err != nil {
		return err
	}
	defer closeScope()
	file, err := os.Open(local)
	if err != nil {
		return errorf("读取本地分发包失败（%s）：%v", local, err)
	}
	defer func() { _ = file.Close() }()
	full := target.SSHEnv(helper, nil, env)
	code, out, err := env.runInputStream()(argv, env.timeoutFor(600), full, file)
	if err != nil {
		return err
	}
	if code != 0 {
		return errorf("推送失败（退出码 %d）：%s", code,
			pytext.TruncateRunes(strings.TrimSpace(out), 200))
	}
	return nil
}

// SSHEnv ssh 进程的环境：`extra` 由 `AskpassScope` 提供，`base` 为 nil 时用当前进程环境。
//
// **没有助手时返回 nil = 继承当前环境**（别传空 map，那会清掉 PATH/HOME）。
func (t Target) SSHEnv(extra, base map[string]string, env Env) map[string]string {
	merged := map[string]string{}
	for name, value := range t.AskpassEnv {
		merged[name] = value
	}
	for name, value := range extra {
		merged[name] = value
	}
	if len(merged) == 0 {
		return nil
	}
	source := base
	if source == nil {
		source = env.environ()
	}
	out := make(map[string]string, len(source)+len(merged))
	for name, value := range source {
		out[name] = value
	}
	for name, value := range merged {
		out[name] = value
	}
	return out
}

// AskpassScope 本次 ssh 调用要用的助手环境（**秘密的存活期就这一次调用**）。
//
// 有真值 → 建 0600 临时文件 + 助手，`close` 一到就删（探测/开通道各自一次，所以秘密在磁盘上
// 的时间只有"认证那几秒"，而不是整个会话）。
func (t Target) AskpassScope(env Env) (map[string]string, func(), error) {
	if len(t.AskpassEnv) > 0 {
		helper := make(map[string]string, len(t.AskpassEnv))
		for name, value := range t.AskpassEnv {
			helper[name] = value
		}
		return helper, func() {}, nil
	}
	if t.AskpassSecret != "" {
		return env.askpass()(t.AskpassSecret)
	}
	return nil, func() {}, nil
}

// callSSH 统一入口：把 askpass 助手环境交给 runner（秘密的存活期 = 这一次调用）。
func callSSH(env Env, target Target, command string, timeout time.Duration) (int, string, error) {
	argv := target.SSHArgvWithConnectTimeout(command, env.connectTimeout())
	helper, closeScope, err := target.AskpassScope(env)
	if err != nil {
		return -1, "", err
	}
	defer closeScope()
	full := target.SSHEnv(helper, nil, env)
	return env.run()(argv, timeout, full)
}

// isRemoteError 判断这个错误是不是"远端层"的错误（要原样上抛的那种）。
func isRemoteError(err error) (*Error, bool) {
	var target *Error
	if errors.As(err, &target) {
		return target, true
	}
	return nil, false
}
