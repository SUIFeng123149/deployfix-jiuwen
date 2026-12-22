package winservice

import (
	"os"
	"runtime"
	"strings"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/shellenv"
	"deployfix/src/internal/winhost"
)

// 生产装配 —— 把 `Deps` 的 10 个注入点接上**真实现**（照 `internal/intake` /
// `internal/verify` / `internal/install/win` 的模式：装配集中在一处 + `Require()` 逐项点名
// + 两个守卫单测，见 `assembly_test.go`）。
//
// **闸门挂在生产原语上**（§10.4 第 108 条）：
//
//	FS 的写面（MkdirAll / WriteText / Unlink） → DEPLOYFIX_WINSERVICE_ALLOW_WRITE
//	Run（`systemctl --user` / 计划任务查询）     → DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS
//
// 关着时写面如实回"写登录自启项未执行（闸门未开：…）"、子进程如实回
// "命令未执行（闸门未开：…）" —— **不返回**参考实现里"文件写不了 / 命令失败了"
// 那个形状（用户会以为真的试过了）。落痕哨兵 `WriteCalls()` / `ExternalCalls()`
// 只在**真写盘 / 真起进程**时 +1。

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// Environ 读环境（`APPDATA` / `HOME` / `XDG_CONFIG_HOME`；nil → `os.Getenv`）。
	//
	// **刻意与 GateEnv 分开**：`internal/verify` 当年把 `PlanInstall(getenv)` 接在
	// "闸门读取"上（那条缝只读 APPDATA），本层保留同一个接法 ⇒ 两条路都认。
	Environ func(string) string
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
}

// System 是**生产用**的 `Deps`（10 个注入点全部接上真实现）。
func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	environ := opts.Environ
	if environ == nil {
		environ = os.Getenv
	}
	deps := Deps{
		Platform:       sysPlatform,
		Which:          shellenv.LookPath,
		Environ:        environ,
		Getcwd:         systemGetcwd,
		HomeDir:        systemHomeDir,
		FS:             systemFS{getenv: getenv},
		Run:            gatedRun(getenv),
		ServiceState:   systemServiceState(gatedRun(getenv)),
		TokenElevation: systemTokenElevation,
		GateEnv:        getenv,
	}
	return deps.Require()
}

// sysPlatform 复刻 `sys.platform`（Windows 上是 `win32`，POSIX 上就是 GOOS）。
func sysPlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// systemGetcwd 复刻 `os.getcwd()`（拿不到就回 "."，与 Python 的异常路径不同但更保守）。
func systemGetcwd() string {
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	return dir
}

// systemHomeDir 复刻 `Path.home()`。
func systemHomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// systemFS 是生产文件系统原语（**三个写面全部挂写闸门**）。
type systemFS struct {
	getenv func(string) string
}

// IsFile `Path(p).is_file()` —— **只读**，不挂闸门。
func (f systemFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// MkdirAll `Path(p).mkdir(parents=True, exist_ok=True)`（**写面**）。
func (f systemFS) MkdirAll(path string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.MkdirAll(path, 0o755)
}

// WriteText `Path(p).write_text(text, encoding="utf-8", newline=…)`（**写面**）。
//
// `newline` 恒为 `"\n"`（参考实现唯一的调用点就是这么传的 = **不做平台换行翻译**），
// 所以这里**逐字节写原文**；非 `"\n"` 的入径在本层不存在（真出现就是新契约，得先加判据）。
func (f systemFS) WriteText(path string, text string, newline string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.WriteFile(path, []byte(text), 0o644)
}

// Unlink `Path(p).unlink()`（**写面**：卸载时删启动文件夹项 / autostart / 用户单元）。
func (f systemFS) Unlink(path string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.Remove(path)
}

// gatedRun 生产子进程原语：**闸门挂在它身上**（关着时一个进程都不起）。
//
// **子进程只能从 `internal/proc` 起**（源码守卫 `TestNoBareExecOutsideProcPackage`）——
// 容错解码 + 隐藏控制台 + 超时 + 杀子进程只有那一处实现。
//
// 闸门关着时回 `(1, "命令未执行（闸门未开：…）")`：`Runner` 的签名只回 `(code, 文本)`，
// 而那个文本**如实写着"未执行"**（§10.4 第 75 条：未执行要响亮）。
func gatedRun(getenv func(string) string) func([]string, int) (int, string) {
	return func(argv []string, timeoutSeconds int) (int, string) {
		if GateClosedSubprocess(getenv) {
			return 1, ErrSubprocessGateClosed.Error()
		}
		if len(argv) == 0 {
			return 1, "winservice: 空 argv"
		}
		externalCalls.Add(1)
		options := proc.Options{}
		if timeoutSeconds > 0 {
			options.Timeout = time.Duration(timeoutSeconds) * time.Second
		}
		result, err := proc.RunText(argv, options)
		if result == nil {
			return 1, "winservice: 起不了子进程（" + strings.Join(argv, " ") + "）"
		}
		text := result.Stdout + result.Stderr
		if err != nil && result.ReturnCode == 0 {
			return 1, text // 起不来（ENOENT/超时）→ 当"拿不到"
		}
		if text == "" && err != nil {
			// **不静默**（§10.4 第 75 条）：起不来又拿不到任何输出时，至少把 Go 的
			// error 文本交回去 —— 空文本会让调用方以为"命令跑过、只是没说话"。
			text = err.Error()
		}
		return result.ReturnCode, text
	}
}

// systemServiceState 是 `winhost.service_state(name)` 的生产实现。
//
// **不重写一份判定**（D29）：判据仍然是 `winhost.ServiceState`（`sc query` 的输出解析、
// "空输出 + 非 0 退出码 → 拿不到"那一条都在那里）。这里只做一件事：
// **把它的子进程原语换成挂闸门的那一个**（`winhost.System()` 自带的 `RunText`
// 不认本层的闸门 —— 那会让 `status` 在闸门关着时照样起 `sc query`）。
func systemServiceState(run func([]string, int) (int, string)) func(string) ScState {
	host := winhost.System()
	host.RunText = func(args []string, timeout time.Duration) (int, string) {
		seconds := int(timeout / time.Second)
		return run(args, seconds)
	}
	return func(name string) ScState {
		result := winhost.ServiceState(host, name)
		return ScState{Exists: result.Exists, State: result.State, RawState: result.RawState}
	}
}
