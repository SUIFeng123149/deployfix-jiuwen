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

type Env struct {
	Which    func(string) string
	Run      func(argv []string, timeout time.Duration, environ map[string]string) (int, string, error)
	RunText  func(argv []string, timeout time.Duration, environ map[string]string) (int, string, string, error)
	RunInput func(argv []string, timeout time.Duration, environ map[string]string,
		input string) (int, string, error)
	RunInputStream func(argv []string, timeout time.Duration, environ map[string]string,
		input io.Reader) (int, string, error)
	Askpass func(secret string) (map[string]string, func(), error)
	Spawn   func(argv []string, environ map[string]string) (Stream, error)
	// Push 把本地文件送到远端（默认走 ssh 的 stdin，不依赖 scp/rsync 是否存在）。
	Push func(target Target, local string, remotePath string, env Env) error
	// Say 进度输出（默认丢弃）。
	Say              func(string)
	Environ          func() map[string]string
	ProbeTimeout     int
	BootstrapTimeout int
	Timeout          time.Duration
	ConnectTimeout   int
}

// connectTimeout 给 `ssh` 用的建连超时（秒）；0 折成契约里的 10。
func (e Env) connectTimeout() int {
	if e.ConnectTimeout > 0 {
		return e.ConnectTimeout
	}
	return defaultConnectTimeoutSeconds
}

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

func systemAskpass(secret string) (map[string]string, func(), error) {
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

func PushLocalFile(target Target, local string, remotePath string, env Env) error {
	return env.push()(target, local, remotePath, env)
}

func pushFile(target Target, local string, remotePath string, env Env) error {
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
