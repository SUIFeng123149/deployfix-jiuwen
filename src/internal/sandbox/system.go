package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/shellenv"
)

// 生产装配 —— 把两层的注入点接上**真实现**：
//
//	AnalyzerDeps.Platform  `sys.platform` 口径的宿主平台（决定切词）
//	SnapshotDeps.FS        真文件系统（`mkdir` / `exists` / `is_file` / `read_text` /
//	                       `open("a")` / `copy2` / `unlink`）
//	SnapshotDeps.Run       真子进程（`git -C <root> rev-parse HEAD` / `git status --porcelain`）
//	                       —— **挂 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` 闸门**（默认关着）
//	SnapshotDeps.Now       `datetime.now(timezone.utc).isoformat()`
//
// **为什么单独一层**（docs §10.4 第 33/43 条）：金标与单测里的注入点永远是注入的，
// "生产装配漏一处"在它们眼里完全看不见 —— 缺 `FS` 会静默不备份（回滚变成空操作）、
// 缺 `Run` 会静默没有 git 事实。所以装配集中在一处 + `Require()` 逐项点名 + 守卫单测。
//
// # 闸门只挡子进程（**不挡写盘**）
//
// 写盘（备份/回滚）**是这一层的功能本身**（快照就是"写操作前的备份"），所以不挂闸门；
// 真正危险的是 `git` 子进程（这台机器的 WSL 网络模式见 `DECISIONS` D51（2026-09-19 那次事故当时是 mirrored；2026-09-22 用户已切 NAT），真起探测进程会把
// DSH Desktop 宿主应用断网，见 §10.4 第 55 条）。关着时 `RecordExecPre` 照常写下快照条目，
// 只是 `git_head` / `git_status` 如实为空（= 参考实现在"不是 git 仓库"时的形状，
// 而"未探测"这件事由落痕哨兵 `ExternalCalls()` 与 `GateClosed()` 如实回答）。
//
// **闸门挂在生产原语上**（§10.4 第 108 条），常量名与 `internal/intake` / `internal/compose` /
// `internal/reuse` / `internal/envfingerprint` 逐字节相同（装配守卫里有相等断言）。

// EnvAllowSubprocess 闸门：真起 `git` 子进程。
const EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"

// systemRunner 真 runner（只能从 `internal/proc` 起子进程：`exec_guard` 扫全树）。
var systemRunner = defaultSystemRunner

// externalCalls 落痕哨兵：生产原语真的起了子进程才 +1（闸门关着时恒 0）。
var externalCalls atomic.Int64

// ExternalCalls 生产 runner 起进程的累计次数（单测/验收断言闸门关着时恒为 0）。
func ExternalCalls() int64 { return externalCalls.Load() }

// ResetExternalCalls 归零落痕哨兵（验收程序分段测量用）。
func ResetExternalCalls() { externalCalls.Store(0) }

// GateClosed 如实回答"子进程闸门是不是关着"。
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

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测传"全空"以只跑闸门关着的那条路。
	GateEnv func(string) string
	// Now 时钟（nil → 真时钟的 `isoformat`）。
	Now func() string
}

// AnalyzerSystem 装配分析面的生产注入点。
//
// **自己调 `Require()`**（第八批阶段 A / F 轨补上）：此前这里不调，本包也没有任何测试对
// `AnalyzerSystem()` 的产物调 `Require()`。
//
// 注意 `AnalyzerDeps.Require()` 是**析取**口径（"`Platform` 或 `Split` 至少有一个"）——
// 所以这里只接 `Platform` 是**合法的**，不是漏接：`Split` 为 nil 时 `AnalyzeCommand` 会退回
// `shellenv.SplitCommandLine(text, Platform())`（参考实现 `platform_name=None` 读
// `sys.platform` 的那条路）。也正因为"逐项非 nil"对它是**错的判据**，
// `internal/sandbox/assembly_test.go` 里 `Split` 那一行已按理由移出该表。
// 守这一条的是 `internal/assemblyguard` 的结构面守卫 R1。
func AnalyzerSystem() AnalyzerDeps {
	deps := AnalyzerDeps{Platform: pythonPlatform}
	deps.Require()
	return deps
}

// SnapshotSystem 装配快照面的生产注入点。
func SnapshotSystem(opts SystemOptions) SnapshotDeps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	now := opts.Now
	if now == nil {
		now = func() string { return FormatISOUTC(time.Now()) }
	}
	deps := SnapshotDeps{FS: systemFS{}, Run: gatedRunner(getenv), Now: now}
	deps.Require()
	return deps
}

// gatedRunner 生产 runner：**闸门挂在原语上**（关着时一个进程都不起）。
func gatedRunner(getenv func(string) string) RunFunc {
	return func(argv []string, timeoutSeconds int) (*RunResult, error) {
		if GateClosed(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		return systemRunner(argv, timeoutSeconds)
	}
}

// ErrSubprocessGateClosed 生产 runner 在闸门关着时交回的 error
// （`RecordExecPre` 把它折成"两条 git 事实都空"，见文件头）。
var ErrSubprocessGateClosed = gateClosedError{}

type gateClosedError struct{}

func (gateClosedError) Error() string {
	return "子进程未启动（闸门未开：" + EnvAllowSubprocess + "=1 —— `git rev-parse`/`git status` " +
		"要起子进程，见 docs/go-architecture.md §10.4 第 55 条）"
}

// defaultSystemRunner 复刻 `subprocess.run([...], capture_output=True, text=True,
// errors="replace", timeout=15, check=False)`。
func defaultSystemRunner(argv []string, timeoutSeconds int) (*RunResult, error) {
	externalCalls.Add(1)
	options := proc.Options{}
	if timeoutSeconds > 0 {
		options.Timeout = time.Duration(timeoutSeconds) * time.Second
	}
	result, err := proc.RunText(argv, options)
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, nil
	}
	return &RunResult{Code: result.ReturnCode, Stdout: result.Stdout, Stderr: result.Stderr}, nil
}

// pythonPlatform 对应 `sys.platform`（`"win32"` / `"linux"` / `"darwin"`）。
func pythonPlatform() string {
	if isWindowsHost() {
		return "win32"
	}
	return hostGOOS()
}

// systemFS 是"读写这台机器"的真实现（快照层的全部文件原语）。
type systemFS struct{}

// Mkdir 对应 `Path(p).mkdir(mode=0o777, parents=..., exist_ok=...)`。
func (systemFS) Mkdir(path string, parents bool, existOK bool) error {
	if parents {
		if existOK {
			return os.MkdirAll(path, 0o777)
		}
		return os.MkdirAll(path, 0o777)
	}
	if existOK {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
	}
	return os.Mkdir(path, 0o777)
}

// Exists 对应 `Path(p).exists()`。
func (systemFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// IsFile 对应 `Path(p).is_file()`。
func (systemFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// ReadText 对应 `Path(p).read_text(encoding="utf-8")`（读不到就是 error）。
func (systemFS) ReadText(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(raw), ""), nil
}

// AppendText 对应 `path.open("a", encoding="utf-8")` + `write(text)`。
func (systemFS) AppendText(path string, text string) error {
	handle, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = handle.Close() }()
	_, err = handle.WriteString(text)
	return err
}

// Copy2 对应 `shutil.copy2(src, dst)`（Go 侧无 mtime 保真，登记在案）。
func (systemFS) Copy2(src string, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o777); err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}

// Unlink 对应 `Path(p).unlink()`。
func (systemFS) Unlink(path string) error { return os.Remove(path) }

// ShellenvSplit 是分析面默认用的切词原语（导出给验收程序对比）。
func ShellenvSplit(platform string) func(string) ([]string, error) {
	return func(text string) ([]string, error) { return shellenv.SplitCommandLine(text, platform) }
}
