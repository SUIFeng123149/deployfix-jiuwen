package selfcheck

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/containercli"
	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pyyaml"
	"deployfix/src/internal/shellenv"
	"deployfix/src/internal/toolchain"
)

// 生产装配 —— 把 `Deps` 的 20 个注入点接上**真实现**（照 `internal/intake` /
// `internal/sandbox` / `internal/tools` / `internal/verify` 的模式：装配集中在一处 +
// `Require()` 逐项点名 + 两个守卫单测）。
//
// **闸门挂在生产原语上**（§10.4 第 108 条）：
//
//	Proc（docker info / pull / tag / image inspect / compose 探测 / powershell 拉起 Docker Desktop）
//	                                    → DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS
//	ProbeLLM（本地 Ollama 的 /v1/models） → DEPLOYFIX_SELFCHECK_ALLOW_NETWORK
//	FS 的**写面**（compose 改写 / .bak / meta / CRLF）→ DEPLOYFIX_SELFCHECK_ALLOW_WRITE
//
// 关着时原语自己也不许被绕过（第二道保险）：Proc 回 `ErrSubprocessGateClosed`、
// 写面回 `ErrWriteGateClosed`、`ProbeLLM` 回 `(0, "")`。
// 业务层的"进门第一步"另有一道（`RunSelfCheck` 里的 `GateClosedX` 判定），
// 保证用户看到的是"这一步没做"而不是"试过了、修不好"。
//
// 落痕哨兵 `ExternalCalls()` / `NetworkCalls()` / `WriteCalls()` 关着时恒 0。

var (
	externalCalls atomic.Int64
	networkCalls  atomic.Int64
	writeCalls    atomic.Int64
)

// ExternalCalls 生产子进程原语真的起了几次进程。
func ExternalCalls() int64 { return externalCalls.Load() }

// NetworkCalls 生产出网原语真的发了几次请求。
func NetworkCalls() int64 { return networkCalls.Load() }

// WriteCalls 生产写盘原语真的写了几次文件（compose 改写 / .bak / meta / CRLF）。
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

// System 是**生产用**的 `Deps`（20 个注入点全部接上真实现）。
func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	deps := Deps{
		Proc:                 gatedProc(getenv),
		Which:                shellenv.LookPath,
		Sleep:                func(seconds float64) { time.Sleep(time.Duration(seconds * float64(time.Second))) },
		Now:                  func() float64 { return float64(time.Now().UnixNano()) / 1e9 },
		ProbeLLM:             gatedProbeLLM(getenv),
		Prober:               systemProber(getenv),
		FS:                   systemFS{getenv: getenv},
		Environ:              environMap,
		Platform:             func() string { return containerenv.System().Platform() },
		ProbeContainers:      systemProbeContainers(getenv),
		LaunchDesktop:        systemLaunchDesktop(getenv),
		ProbeCompose:         systemProbeCompose(getenv),
		ComposeReason:        compose.CachedReason,
		LoadYAML:             pyyaml.SafeLoad,
		DetectLocalKind:      systemDetectLocalKind(),
		GetSpec:              systemGetSpec(),
		SupportedVersions:    toolchain.SupportedVersions,
		JavaPlan:             systemJavaPlan(getenv),
		ResolveTool:          systemResolveTool(getenv),
		PrepareContainerShim: systemPrepareContainerShim(getenv),
		InstallTool:          systemInstallTool(getenv),
		GateEnv:              getenv,
	}
	// P4′（M1）：容器后端结论（podman / nerdctl 机器上拉镜像才走得通）。
	//
	// 与 `verify.System` 同一口径：只读 `compose.System(...)` 的探测结论（带 TTL 缓存），
	// 装配期不起子进程 —— 装配不碰外部原语这条纪律由 `assembly_test.go` 的落痕哨兵盯着。
	container := containercli.Resolve(compose.System(compose.SystemOptions{GateEnv: getenv}))
	deps.Container = &container
	return deps.Require()
}

// ── 生产原语 ────────────────────────────────────────────────────────────────

// gatedProc 生产子进程原语：**闸门挂在它身上**（关着时一个进程都不起）。
//
// **子进程只能从 `internal/proc` 起**（源码守卫 `TestNoBareExecOutsideProcPackage`）——
// 容错解码 + 隐藏控制台 + 超时 + 杀子进程只有那一处实现。
//
// 一处**登记在案的差异**：参考实现 `stream=True` 时继承终端 stdio（docker pull 的进度
// 用户看得见），Go 侧统一走 `proc.RunText`（一次性拿合并输出）—— 好处是上面那四件事
// 只有一处实现。返回值上**登记了第二处差异**（v0.56.138）：`stream=True` 时参考实现
// 回 "见上方输出" 是真话（终端上确实有输出），Go 侧终端上什么都没有 ⇒ `Run` 改回
// 捕获到的 stderr 末行（docker 的真因就在那儿），stderr 空才退回 "见上方输出"。
func gatedProc(getenv func(string) string) ProcFunc {
	return func(argv []string, timeoutSeconds int, env map[string]string,
		stream bool) (*ProcResult, error) {
		if GateClosedSubprocess(getenv) {
			return nil, &ProcError{Kind: "gate", Text: ErrSubprocessGateClosed.Error()}
		}
		if len(argv) == 0 {
			return nil, &ProcError{Kind: "oserror", Text: "selfcheck: 空 argv"}
		}
		externalCalls.Add(1)
		options := proc.Options{}
		if timeoutSeconds > 0 {
			options.Timeout = time.Duration(timeoutSeconds) * time.Second
		}
		if env != nil {
			options.Env = proc.EnvironWith(env)
		}
		result, err := proc.RunText(argv, options)
		if err != nil {
			if errors.Is(err, proc.ErrTimeout) {
				return nil, &ProcError{Kind: "timeout", Text: err.Error()}
			}
			if errors.Is(err, fs.ErrNotExist) ||
				strings.Contains(err.Error(), "executable file not found") {
				return nil, &ProcError{Kind: "notfound", Text: err.Error()}
			}
			return nil, &ProcError{Kind: "oserror", Text: err.Error()}
		}
		return &ProcResult{Code: result.ReturnCode, Stdout: []byte(result.Stdout),
			Stderr: []byte(result.Stderr)}, nil
	}
}

// systemProber 是 `_check_llm` 用的那个探测接缝（= `_probe_ollama(base_url)` 的默认超时 2.0s）。
//
// 它与 `ProbeLLM`（裸的 HTTP 原语）分开：参考实现里 `prober` 是一个**函数参数**
// （`run_selfcheck(prober=...)`），而 `_probe_ollama` 内部才去 `import httpx` ——
// 两条缝的"读机器粒度"不同，合成一条会让"探了哪个地址"与"发了哪个请求"混在一起。
func systemProber(getenv func(string) string) func(string) (int, string) {
	probe := gatedProbeLLM(getenv)
	return func(baseURL string) (int, string) {
		return probe(strings.TrimRight(baseURL, "/")+"/models", 2.0)
	}
}

// gatedProbeLLM 生产出网原语（**闸门挂在它身上**）。
//
// 照 `_probe_ollama` 的三条：**忽略宿主代理**（`httpx.get(trust_env=False)`）、
// 任何异常一律折成 `(0, "")`（"探测失败即视为不可用"）、超时由调用方给（默认 2s）。
func gatedProbeLLM(getenv func(string) string) func(string, float64) (int, string) {
	return func(url string, timeoutSeconds float64) (int, string) {
		if GateClosedNetwork(getenv) {
			return 0, ""
		}
		networkCalls.Add(1)
		client := &http.Client{
			Transport: &http.Transport{Proxy: nil},
			Timeout:   time.Duration(timeoutSeconds * float64(time.Second)),
		}
		response, err := client.Get(url)
		if err != nil {
			return 0, ""
		}
		defer func() { _ = response.Body.Close() }()
		body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		if err != nil {
			return 0, ""
		}
		return response.StatusCode, string(body)
	}
}

// systemFS 生产文件系统原语（读面照 `Path.*`；**写面挂写闸门**）。
type systemFS struct {
	getenv func(string) string
}

func (f systemFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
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

func (f systemFS) ReadBytes(path string) ([]byte, error) { return os.ReadFile(path) }

func (f systemFS) WriteText(path string, text string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.WriteFile(path, []byte(text), 0o644)
}

func (f systemFS) WriteBytes(path string, data []byte) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.WriteFile(path, data, 0o644)
}

// GlobSH 对应 `Path(root).rglob("*.sh")`：**只负责枚举到哪些文件**（顺序不是契约 ——
// 参考实现的 `sorted()` 由 `CheckFiles` 复刻，§10.4 第 53 条）。
//
// **登记在案**：`sorted()` 在 Windows 上按**大小写折叠**比较（`PurePath._str_normcase`），
// `CheckFiles` 用逐字节排序；本层的样例路径全是小写，两侧一致。
func (f systemFS) GlobSH(root string) []string {
	out := []string{}
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil // 读不了的子树跳过（参考实现那条也是"读不了就 continue"）
		}
		if entry.IsDir() {
			return nil
		}
		if strings.HasSuffix(entry.Name(), ".sh") {
			out = append(out, path)
		}
		return nil
	})
	return out
}

// systemProbeContainers 复用 `internal/containerenv` 的探测：**把它的 `Run` 也换成注入的 runner**
// （这样 `docker info` 与 `wsl -l -q` 两处子进程都走同一道闸门）。
func systemProbeContainers(getenv func(string) string) func(SimpleRunFunc) *ContainerEnv {
	return func(run SimpleRunFunc) *ContainerEnv {
		deps := containerenv.System()
		deps.Run = func(argv []string, timeoutSeconds int) (int, string) {
			return run(argv, timeoutSeconds)
		}
		return deps.Probe(containerenv.ProbeOptions{Runner: deps.Run, NoCache: true})
	}
}

// systemLaunchDesktop 复用 `internal/containerenv.LaunchDesktop`（**只用探测到的真 exe**；
// 那句 `powershell.exe -NoProfile -Command Start-Process '<exe>'` 走注入的 runner = 闸门后面）。
func systemLaunchDesktop(getenv func(string) string) func(*ContainerEnv, SimpleRunFunc) (bool, string) {
	return func(env *ContainerEnv, run SimpleRunFunc) (bool, string) {
		deps := containerenv.System()
		deps.Run = func(argv []string, timeoutSeconds int) (int, string) {
			return run(argv, timeoutSeconds)
		}
		return deps.LaunchDesktop(env, deps.Run)
	}
}

// systemProbeCompose 复用 `internal/compose` 的探测（**8 秒超时写死在 runner 里**，
// 与参考实现的 `lambda argv, timeout=8: run([...], 8)` 逐字对齐）。
func systemProbeCompose(getenv func(string) string) func(SimpleRunFunc) (ComposeProbe, error) {
	return func(run SimpleRunFunc) (ComposeProbe, error) {
		deps := compose.System(compose.SystemOptions{GateEnv: getenv})
		adapter := func(argv []string, _ time.Duration) (int, string, error) {
			code, out := run(argv, 8)
			return code, out, nil
		}
		return deps.ProbeCompose(compose.ProbeOptions{Runner: adapter})
	}
}

// systemDetectLocalKind 复用 `internal/intake` 的 `local` 子类判定（只读调用方指的目录）。
func systemDetectLocalKind() func(string) string {
	deps := intake.System(intake.SystemOptions{})
	return func(root string) string { return deps.DetectLocalKind(root) }
}

// systemGetSpec 复用 `internal/toolchain` 的**进程级工具链表缓存**（= 参考实现那个 `_SPECS`：
// 第一次读表、之后吃缓存，"读了几次表"本身就是契约）。
func systemGetSpec() func(string) (*ToolSpec, error) {
	state := toolchain.SystemSpecsState()
	return func(key string) (*ToolSpec, error) { return state.Get(key) }
}

func systemJavaPlan(getenv func(string) string) func(string, map[string]any) (*pyjson.Object, error) {
	return func(root string, config map[string]any) (*pyjson.Object, error) {
		deps := toolchain.System(toolchain.SystemOptions{GateEnv: getenv})
		pointer := root
		return toolchain.JavaPlan(deps, &pointer, config, toolchain.PlanOptions{})
	}
}

func systemResolveTool(getenv func(string) string) func(string, string,
	map[string]any) (*ToolPlan, error) {
	return func(key string, root string, config map[string]any) (*ToolPlan, error) {
		deps := toolchain.System(toolchain.SystemOptions{GateEnv: getenv})
		pointer := root
		return toolchain.Resolve(deps, key, &pointer, config, toolchain.ResolveOptions{})
	}
}

func systemPrepareContainerShim(getenv func(string) string) func(*ToolSpec, map[string]any) error {
	return func(spec *ToolSpec, config map[string]any) error {
		deps := toolchain.System(toolchain.SystemOptions{GateEnv: getenv})
		_, err := toolchain.PrepareContainerShim(deps, spec, config, "")
		return err
	}
}

func systemInstallTool(getenv func(string) string) func(*ToolSpec, map[string]any, string,
	func(string)) (string, error) {
	return func(spec *ToolSpec, config map[string]any, version string,
		progress func(string)) (string, error) {
		deps := toolchain.System(toolchain.SystemOptions{GateEnv: getenv})
		return toolchain.Install(deps, spec, config, toolchain.InstallOptions{
			Progress: progress, Version: version, GateEnv: getenv})
	}
}

// environMap `os.environ`（`{k: v}`）。
func environMap() map[string]string {
	out := map[string]string{}
	for _, item := range os.Environ() {
		if index := strings.Index(item, "="); index >= 0 {
			out[item[:index]] = item[index+1:]
		}
	}
	return out
}
