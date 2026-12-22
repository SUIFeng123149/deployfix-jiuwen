package deps

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/verify"
)

// 生产装配 —— 把 `Deps` 的 7 个注入点接上**真实现**（照 `internal/intake` / `internal/sandbox` /
// `internal/tools` / `internal/verify` / `internal/selfcheck` 的模式：装配集中在一处 +
// `Require()` 逐项点名 + 两个守卫单测）。
//
// **闸门挂在生产原语上**（§10.4 第 108 条）：
//
//	Run                                    → DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS
//	PortReachable（经 `internal/verify`）   → DEPLOYFIX_VERIFY_ALLOW_NETWORK
//	FS 的**写面**（MkdirAll / WriteText）   → DEPLOYFIX_DEPS_ALLOW_WRITE
//
// 关着时原语自己也不许被绕过（第二道保险）：`Run` 回 `ErrSubprocessGateClosed`、
// 写面回 `ErrWriteGateClosed`、`PortReachable` 回 false。业务层的"进门第一步"另有一道
// （`EnsureDeps` / `DownDeps` 里的 `GateClosedX` 判定），保证用户看到的是"这一步没做"
// 而不是"依赖栈起不来"。
//
// 落痕哨兵 `ExternalCalls()` / `NetworkCalls()` / `WriteCalls()` 关着时恒 0。

var (
	externalCalls atomic.Int64
	networkCalls  atomic.Int64
	writeCalls    atomic.Int64
)

// ExternalCalls 生产子进程原语真的起了几次进程（`docker compose up -d` / `down`）。
func ExternalCalls() int64 { return externalCalls.Load() }

// NetworkCalls 生产端口探测原语真的探了几次（`_wait_port` 的每一轮）。
func NetworkCalls() int64 { return networkCalls.Load() }

// WriteCalls 生产写盘原语真的写了几次（`deployfix-deps.yml` + 一次 `mkdir -p`）。
func WriteCalls() int64 { return writeCalls.Load() }

// ResetSentinels 把三个落痕哨兵清零（单测 / 验收分段测量用；生产代码不调）。
func ResetSentinels() {
	externalCalls.Store(0)
	networkCalls.Store(0)
	writeCalls.Store(0)
}

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
}

// System 是**生产用**的 `Deps`（7 个注入点全部接上真实现）。
func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	composeDeps := compose.System(compose.SystemOptions{GateEnv: getenv})
	verifyDeps := verify.System(verify.SystemOptions{GateEnv: getenv})
	return Deps{
		FS:  systemFS{getenv: getenv},
		Run: gatedRun(getenv),
		ResolveCompose: func() []string {
			return composeDeps.ResolveCompose(nil)
		},
		PortReachable: gatedPortReachable(getenv, verifyDeps),
		Sleep:         func(seconds float64) { time.Sleep(time.Duration(seconds * float64(time.Second))) },
		Monotonic:     func() float64 { return float64(time.Now().UnixNano()) / 1e9 },
		GateEnv:       getenv,
	}.Require()
}

// ── 生产原语 ────────────────────────────────────────────────────────────────

// gatedRun 生产子进程原语：**闸门挂在它身上**（关着时一个进程都不起）。
//
// **子进程只能从 `internal/proc` 起**（源码守卫 `TestNoBareExecOutsideProcPackage`）——
// 容错解码 + 隐藏控制台 + 超时 + 杀子进程只有那一处实现。
func gatedRun(getenv func(string) string) RunFunc {
	return func(argv []string, timeoutSeconds int) (*RunResult, error) {
		if GateClosedSubprocess(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		if len(argv) == 0 {
			return nil, errors.New("deps: 空 argv")
		}
		externalCalls.Add(1)
		options := proc.Options{}
		if timeoutSeconds > 0 {
			options.Timeout = time.Duration(timeoutSeconds) * time.Second
		}
		result, err := proc.RunText(argv, options)
		if err != nil {
			return nil, err
		}
		return &RunResult{Code: result.ReturnCode, Stdout: result.Stdout, Stderr: result.Stderr}, nil
	}
}

// gatedPortReachable 生产端口探测原语（**闸门挂在它身上**）。
//
// 判据本身**复用** `internal/verify.PortReachable`（IPv4 优先、失败补试 `::1` ——
// 不少 Node/Python 服务只监听 `::1`）：本层**不重写**一个探测，否则"就绪"的口径会与
// 验证引擎分叉。`internal/verify` 自己那道 `DEPLOYFIX_VERIFY_ALLOW_NETWORK` 是第二道保险。
func gatedPortReachable(getenv func(string) string, verifyDeps verify.Deps) func(int, float64) bool {
	return func(port int, timeoutSeconds float64) bool {
		if GateClosedNetwork(getenv) {
			return false
		}
		networkCalls.Add(1)
		reachable, err := verify.PortReachable(verifyDeps, port, "127.0.0.1", timeoutSeconds)
		if err != nil {
			return false // 闸门/异常一律折成"没探到"（与 `_port_reachable` 返回 bool 同形）
		}
		return reachable
	}
}

// systemFS 生产文件系统原语（读面照 `Path.*`；**写面挂写闸门**）。
type systemFS struct {
	getenv func(string) string
}

// Rglob 对应 `Path(root).rglob(pattern)`：**递归**枚举，返回完整路径。
//
// **登记在案**：参考实现（`pathlib`）给的是 `os.scandir` 的顺序（**文件系统相关**），
// Go 的 `filepath.WalkDir` 给的是**字典序**。参考实现按拿到的顺序 `append`，
// 所以"同一目录下有几个 application*.yml"时两侧的产物顺序可能不同；
// 两侧都只承诺"枚举到什么就按什么顺序处理"（金标里假件按声明序返回，那一条是契约）。
func (f systemFS) Rglob(root string, pattern string) []string {
	out := []string{}
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil // 读不了的子树跳过（参考实现那条也是"读不了就 continue"）
		}
		if entry.IsDir() {
			return nil
		}
		matched, matchErr := filepath.Match(pattern, entry.Name())
		if matchErr == nil && matched {
			out = append(out, path)
		}
		return nil
	})
	return out
}

func (f systemFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func (f systemFS) IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func (f systemFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// ReadText 对应 `read_text(encoding="utf-8", errors="ignore")`（`ToValidUTF8(s, "")` = 整段丢）。
func (f systemFS) ReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(data), ""), nil
}

func (f systemFS) WriteText(path string, text string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.WriteFile(path, []byte(text), 0o644)
}

func (f systemFS) MkdirAll(path string) error {
	if path == "" {
		return nil
	}
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.MkdirAll(path, 0o755)
}
