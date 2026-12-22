package envfingerprint

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/config"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/shellenv"
	"deployfix/src/internal/toolchain"
	"deployfix/src/internal/winhost"
)

// 生产装配 —— 把 `Deps` 的 14 个注入点接上**真实现**
// （`src/deployfix/env/fingerprint.py` 的模块级依赖：`shutil.which` / `subprocess.run` /
// `platform.*` / `os.environ` / `os.cpu_count` / `Path.read_text` / 内建 `open` / `Path.exists` /
// `services.compose.resolve_compose` / `winhost.native_windows|listen_ports|memory_mb` /
// `proc.decode_output`）。
//
// **为什么单独一层**（§10.4 第 33/43 条）：金标与单测里的注入点永远是注入的，于是"生产装配
// 漏一处"在它们眼里完全看不见 —— 兜底会给出「看着像成功」的假指纹（没有 `Which` → 每条命令
// 都"没装"、没有 `NativeWindows` → Windows 上永远走 POSIX 分支、没有 `Decode` → 中文输出乱码）。
// 所以：① 装配集中在这一个函数；② 守卫单测逐项点名；③ `Require()` 缺哪个 panic 哪个。
//
// # 一条安全闸门（用户明令，违反 = 这一轮白干）
//
// `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1` 才真起子进程。默认关着（**2026-09-19 实测**：当时这台机器的
// WSL 是 mirrored 网络模式，真起 `docker` 之类的探测进程把 DSH Desktop 宿主应用直接断网，见 §10.4 第 55 条；
// **2026-09-22 用户已把 WSL 切到 NAT** —— 那条具体机制弱了，但这里闸门是**政策**、默认仍关，见 `DECISIONS` **D51**）。
// **闸门挂在"生产原语"上**（§10.4 第 108 条）：`systemRunner` 自己查闸门，关着时交回
// `ErrSubprocessGateClosed`，`Capture` 折成 nil —— 指纹里"命令探出来的"字段如实为空
// （与参考实现在干净机器上的形状一致），"未探测"这件事由落痕哨兵 `ExternalCalls()` 与
// `GateClosed()` 如实回答。**绝不返回"试过了都失败"那种看起来像失败过的假形状。**
//
// 非子进程的原语（`Which` = 查 PATH、`Platform` = 读 `/proc` 或注册表、`Environ`、
// `ReadText`/`OpenText`/`Exists` = 读 `/proc` 与两个标记文件、`ResolveCompose` 的表、
// `Decode` = 纯函数）**不挂闸门** —— 它们不出网、不起进程、不写盘（§10.4 第 105 条：
// 闸门是"危险原语"的属性，不是"模块名"的属性）。
// `WindowsListenPorts` / `WindowsMemoryMB` 在 Windows 上会真跑 `netstat -ano` / CIM 查询，
// 所以它们的真实现**共用同一道闸门**（走 `systemRunner` 那一层）。

// EnvAllowSubprocess 闸门：真起子进程（与环境指纹的二十几条命令）。
//
// **与环境变量名相同的另外三处（`internal/intake` / `internal/compose` / `internal/reuse`）
// 必须是同一个字符串** —— 装配守卫里有一条相等断言（§10.4 第 119 条）。
const EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"

// SystemOptions 生产装配里"由启动处决定"的部分。
type SystemOptions struct {
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
	// Environ 进程环境（nil → `os.Getenv`）。
	Environ func(string) string
}

// systemRunner 真 runner（`subprocess.run`）：**只能从 internal/proc 起子进程**
// （`exec_guard` 扫全树，`internal/proc` 是唯一入口）。
//
// 返回值与参考实现同形：`capture_output=True` → stdout/stderr **分两个管道**。
var systemRunner = defaultSystemRunner

// externalCalls 落痕哨兵：**生产原语真的碰了外部世界**才 +1（闸门关着时恒 0）。
var externalCalls atomic.Int64

// ExternalCalls 本进程内生产原语被真调用的次数（单测/验收断言闸门关着时恒为 0）。
func ExternalCalls() int64 { return externalCalls.Load() }

// ResetExternalCalls 归零落痕哨兵（验收程序分段测量用）。
func ResetExternalCalls() { externalCalls.Store(0) }

// GateClosed 如实回答"子进程闸门是不是关着"（验收/诊断用它说明结论来源）。
func GateClosed(getenv func(string) string) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	switch strings.ToLower(strings.TrimSpace(getenv(EnvAllowSubprocess))) {
	case "1", "true", "yes", "on":
		return false
	}
	return true
}

// System 是**生产用**的 `Deps`（对应上面那段注释列的 14 个注入点）。
func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	environ := opts.Environ
	if environ == nil {
		environ = os.Getenv
	}
	facts := systemPlatform()
	deps := Deps{
		Which:    shellenv.LookPath,
		Run:      gatedRunner(getenv),
		Platform: func() PlatformFacts { return facts },
		Environ:  environ,
		CPUCount: func() (int, bool) { return runtime.NumCPU(), true },
		ReadText: systemReadText,
		OpenText: systemReadText,
		Exists:   systemExists,
		ResolveCompose: func() []string {
			// 复刻 `services.compose.resolve_compose()`：那一层自己有 TTL 缓存与自己的子进程闸门
			// （**同一个环境变量名**），所以这里只把 `GateEnv` 透传过去。
			return compose.System(compose.SystemOptions{GateEnv: getenv}).ResolveCompose(nil)
		},
		NativeWindows:      func() bool { return runtime.GOOS == "windows" },
		WindowsListenPorts: func() []int { return winhost.ListenPorts(winhostDeps(getenv), 0) },
		WindowsMemoryMB:    func() (int, bool, int, bool) { return winhost.MemoryMB(winhostDeps(getenv)) },
		Decode:             proc.DecodeOutput,
		GateEnv:            getenv,
	}
	deps.Require()
	return deps
}

// gatedRunner 生产 runner：**闸门挂在原语上**（关着时一个进程都不起，交回点名闸门的 error）。
func gatedRunner(getenv func(string) string) RunFunc {
	return func(argv []string, timeoutSeconds int) ([]byte, []byte, error) {
		if GateClosed(getenv) {
			return nil, nil, ErrSubprocessGateClosed
		}
		return systemRunner(argv, timeoutSeconds)
	}
}

// defaultSystemRunner 复刻 `subprocess.run([...], capture_output=True, timeout=…, check=False)`。
//
// `internal/proc.RunText` 把 stdout 与 stderr **分开**收（与 `capture_output=True` 同形），
// 超时杀进程后回 `proc.ErrTimeout` —— 参考实现那边是 `subprocess.TimeoutExpired`，
// 两者在 `Capture` 眼里都是"这次调用没成"→ nil。
func defaultSystemRunner(argv []string, timeoutSeconds int) ([]byte, []byte, error) {
	externalCalls.Add(1)
	options := proc.Options{}
	if timeoutSeconds > 0 {
		options.Timeout = time.Duration(timeoutSeconds) * time.Second
	}
	result, err := proc.RunText(argv, options)
	if err != nil {
		return nil, nil, err
	}
	if result == nil {
		return nil, nil, nil
	}
	return []byte(result.Stdout), []byte(result.Stderr), nil
}

// systemReadText 对应 `Path(p).read_text(encoding="utf-8", errors="ignore")` 与内建
// `open(p, encoding="utf-8")`：读不到就是 error（参考实现的 `except OSError` 分支）。
func systemReadText(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	// `errors="ignore"`：非法 UTF-8 **丢掉**而不是替换成 U+FFFD。
	return strings.ToValidUTF8(string(raw), ""), nil
}

// systemExists 对应 `Path(p).exists()`（任何 stat 失败 → false）。
func systemExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// systemPlatform 对应 `platform.system()/machine()/platform()/release()`。
//
// `System` / `Machine` 复用 `internal/toolchain` 的两份（"Python 口径的宿主平台"只有一处，
// 免得两份各自漂移 —— 与 `internal/capabilities` 的 `Host.Platform` 同一个理由）。
func systemPlatform() PlatformFacts {
	system := toolchain.PythonSystem()
	machine := toolchain.PythonMachine()
	release := systemRelease()
	return PlatformFacts{
		System:  system,
		Machine: machine,
		// **有意差异（登记在册）**：CPython 的 `platform.platform()` 会带
		// `-with-glibc2.35` 这类 C 库尾巴（它去读 libc 的版本），Go 侧没有这个事实。
		// 该字段**没有任何已迁消费者**（能力表读的是上面三个），所以这里给
		// `<System>-<Release>-<Machine>` 这个诚实前缀，而不是编一个 glibc 版本。
		Platform: strings.Join([]string{system, release, machine}, "-"),
		Release:  release,
	}
}

// systemRelease 对应 `platform.release()`：Linux 读 `/proc/sys/kernel/osrelease`；
// 其它平台如实空串（Windows 上 CPython 给的是 "10"/"11" 那种主版本号，Go 侧没有这个事实，
// 能力表在 Windows 上用的是 `Host.Platform.Win32Ver` 那条真读注册表的路）。
func systemRelease() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	if text, err := systemReadText(OSReleasePath); err == nil {
		return strings.TrimSpace(text)
	}
	return ""
}

// winhostDeps 把 `internal/winhost` 的注入点接上真实现。
//
// **`RunText` 共用同一道子进程闸门**（Windows 上的 `netstat -ano` / CIM 查询也是真起进程）；
// `Which` 走 `shellenv.LookPath`；其余是平台事实。
func winhostDeps(getenv func(string) string) winhost.Deps {
	return gateWinhostRunText(getenv, winhost.System())
}

// gateWinhostRunText 是上面那份装配的**可注入版本**（`base` 由调用方给）——存在的唯一理由是
// 让"闸门 + 委派"这两步能被**真跑一次**地判（`system_winhost_test.go`）：真机那次崩的是
// 生产装配，而"非 nil"级守卫对它是瞎的（第 208 条）。
//
// # 为什么闸门之后必须委派给 `base.RunText`（原语），不许回头调 `winhost.RunWindows`
//
// `RunWindows` 解析完 exe 之后**回调 `deps.RunText`**（`winhost.go:225`），而这里正是那个
// `RunText` 的实现 ⇒ 调用 `RunWindows` 就是**两边互调**：栈涨到 1 GB 上限后
// `fatal error: stack overflow`（**整个进程死**，不是返回错误）。
//
// 后果特别重：Windows 上只要有人问环境指纹（`WindowsListenPorts` / `WindowsMemoryMB`，
// 本文件 :114/:115）就会走到这里，而 `/api/v1/capabilities` 一加载界面就问
// （`internal/capabilities/system.go:71,148`）⇒ 客户端壳与引擎**双双崩**，用户看到的就是
// "双击没反应"（2026-09-23 真机，证据 `_scratch/round_batch16/win_crash/`）。
//
// 为什么闸门全绿也没抓到：Linux 上 `NativeWindows()` 为假、这两条闭包根本不走
// （第 208/221 条：判据住在另一个执行面）；装配守卫只断言这两个闭包**非 nil**。
// 参考实现那边 `winhost.run_text` 就是"闸门 + 真跑一次子进程"——解析那一层由调用方
// （`winhost.ListenPorts` / `MemoryMB` …）自己走，不许在这个 wrapper 里重来第二遍。
func gateWinhostRunText(getenv func(string) string, deps winhost.Deps) winhost.Deps {
	runText := deps.RunText
	deps.RunText = func(args []string, timeout time.Duration) (int, string) {
		if GateClosed(getenv) {
			return 127, "" // 未探测 → "命令不在"，与参考实现在干净机器上同形
		}
		return runText(args, timeout)
	}
	return deps
}

// ExpandUser 供上层（Agent 上下文/诊断）复用 `config.ExpandUser` 的口径。
func ExpandUser(path string) string { return config.ExpandUser(path) }

// FormatCPU 把 cpu_count 折成参考实现那份文本（诊断用，不进契约）。
func FormatCPU(count *int) string {
	if count == nil {
		return "None"
	}
	return strconv.Itoa(*count)
}
