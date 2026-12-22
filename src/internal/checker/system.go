package checker

import (
	"io"
	"net/http"
	"os"
	"strconv"
	"sync/atomic"
	"time"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyyaml"
	"deployfix/src/internal/verify"
)

// 生产装配 —— 把 `Deps` 的 16 个注入点接上**真实现**（照 `internal/selfcheck` /
// `internal/verify` / `internal/launch` 那一族：装配集中在一处 + `Require()` 逐项点名 +
// 两个装配守卫单测）。
//
// **闸门挂在生产原语上**（`docs/dev/go-architecture.md` §10.4 第 108 条）：
//
//	HTTPOk（探本机 `http://127.0.0.1:<port><path>`）  → DEPLOYFIX_CHECKER_ALLOW_NETWORK
//	FS 的**写面**（`deployfix-check.yml` / `.github/workflows/…`）→ DEPLOYFIX_CHECKER_ALLOW_WRITE
//	Run / PortReachable / SystemdRunning（**复用 verify 的原语**）
//	                                    → DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS / DEPLOYFIX_VERIFY_ALLOW_NETWORK
//
// 关着时原语自己就拒绝（`Run` 回 `verify.ErrSubprocessGateClosed`、`HTTPOk` 回
// `ErrNetworkGateClosed`、写面回 `ErrWriteGateClosed`），`RunCheck` 再把它们折成
// `[!] … 未执行（闸门未开：<ENV>=1）` 并**跳过判失败** —— 用户看到的是"这一步没做"，
// 不是"试过了、连不上"。
//
// 落痕哨兵 `ExternalCalls()` / `NetworkCalls()` / `WriteCalls()` 关着时恒 0，
// 且都在**真起进程 / 真出网 / 真写盘之前** +1。

var (
	externalCalls atomic.Int64
	networkCalls  atomic.Int64
	writeCalls    atomic.Int64
)

// ExternalCalls 本层经手的子进程原语真的起了几次进程。
func ExternalCalls() int64 { return externalCalls.Load() }

// NetworkCalls 本层自己的出网原语真的发了几次请求（`_http_ok`）。
func NetworkCalls() int64 { return networkCalls.Load() }

// WriteCalls 本层写面真的写了几次盘（清单 / CI 模板）。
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

// System 是**生产用**的 `Deps`（16 个注入点全部接上真实现）。
//
// 三处**复用**而不是重造：`Run` / `PortReachable` / `SystemdRunning` / `VerifyHelm` 来自
// `internal/verify`（闸门也留在那一层），`SafeDump` 来自 `internal/deps` 的 PyYAML 移植，
// `FindCompose` / `PrepareProject` 来自 `internal/intake`。
//
// `intake` 那一份按**装配缺省**构造（`intake.System(intake.SystemOptions{GateEnv: …})`，
// 与 `internal/selfcheck` 的 `systemDetectLocalKind` 同一手法）：调用方若需要带
// `Config` / `Secrets` 的 intake 装配，应当**自己填 `Deps.PrepareProject`**
// （§10.4 第 209 条：正解是"谁装配谁注入"，不是给父层加一个只会在运行时才暴露的默认值钩子）。
func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	verifyDeps := verify.System(verify.SystemOptions{GateEnv: getenv})
	composeDeps := compose.System(compose.SystemOptions{GateEnv: getenv})
	intakeDeps := intake.System(intake.SystemOptions{GateEnv: getenv})
	out := Deps{
		Run:      countedRun(getenv, verifyDeps),
		HTTPOk:   gatedHTTPOk(getenv),
		FS:       systemFS{getenv: getenv},
		SafeLoad: pyyaml.SafeLoad,
		// **不重造第二份 YAML emitter**：`--init` 的产物字节形状是契约，
		// 与 `internal/deps` 的 `deployfix-deps.yml` 用的是同一份 PyYAML 移植。
		SafeDump:       deps.DumpYAML,
		FindCompose:    func(root string) *string { return intakeDeps.FindCompose(root) },
		ResolveCompose: func() []string { return composeDeps.ResolveCompose(nil) },
		WithFile:       verify.WithFile,
		ComposeHealthy: verify.ComposeHealthy,
		PortReachable: func(port int) (bool, error) {
			return verify.PortReachable(verifyDeps, port, "127.0.0.1", 3.0)
		},
		SystemdRunning: func() (bool, error) { return verify.SystemdRunning(verifyDeps) },
		ParsePodStates: verify.ParsePodStates,
		MatchPods:      verify.MatchPods,
		VerifyHelm: func(targets []models.HealthTarget) (bool, []string, error) {
			return verify.VerifyHelm(verifyDeps, targets)
		},
		PrepareProject: func(location string, destDir *string) (*models.ProjectProfile, error) {
			return intakeDeps.PrepareProject(location, destDir)
		},
		GateEnv: getenv,
	}
	return out.Require()
}

// countedRun 是本层的子进程原语：**先查闸门 → 再记落痕 → 再交给 verify 的真原语**。
//
// 次序是判据（§10.4 第 3 / 108 / 187 条）：闸门关着时哨兵恒 0。
func countedRun(getenv func(string) string, verifyDeps verify.Deps) verify.RunFunc {
	return func(argv []string, cwd string, timeoutSeconds int) (*verify.RunResult, error) {
		if verify.GateClosedSubprocess(getenv) {
			return nil, verify.ErrSubprocessGateClosed
		}
		externalCalls.Add(1)
		return verifyDeps.Run(argv, cwd, timeoutSeconds)
	}
}

// gatedHTTPOk 是本层自己的出网原语（`_http_ok`）：**先查闸门 → 再记落痕 → 再真发请求**。
func gatedHTTPOk(getenv func(string) string) HTTPOkFunc {
	return func(port int, path string, expect *int) (int, error) {
		if GateClosedNetwork(getenv) {
			return -1, ErrNetworkGateClosed
		}
		networkCalls.Add(1)
		return httpStatus(port, path), nil
	}
}

// httpStatus 复刻 `_http_ok` 的容错口径：**绕过 shell 代理**（`ProxyHandler({})` ——
// `http_proxy` 指向未运行的代理时本机探测会全部失败，用户 Clash 环境实测事故）、
// 4xx/5xx 也算"可达"（按状态码判）、其它异常一律 `-1`。
func httpStatus(port int, path string) int {
	if path == "" {
		path = "/"
	}
	url := "http://127.0.0.1:" + strconv.Itoa(port) + path
	client := &http.Client{
		Timeout:   time.Duration(TimeoutHTTP * float64(time.Second)),
		Transport: &http.Transport{Proxy: nil},
	}
	response, err := client.Get(url)
	if err != nil {
		return -1
	}
	defer func() { _ = response.Body.Close() }()
	_, _ = io.Copy(io.Discard, response.Body)
	return response.StatusCode
}

// systemFS 是真文件系统（读面**不挂闸门**；写面挂 `EnvAllowWrite`）。
type systemFS struct {
	getenv func(string) string
}

func (f systemFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (f systemFS) ReadText(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (f systemFS) WriteText(path string, text string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.WriteFile(path, []byte(text), 0o644)
}

func (f systemFS) Mkdir(path string, parents bool, existOK bool) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	if !parents {
		return os.Mkdir(path, 0o755)
	}
	if existOK {
		return os.MkdirAll(path, 0o755)
	}
	if _, err := os.Stat(path); err == nil {
		return os.ErrExist
	}
	return os.MkdirAll(path, 0o755)
}
