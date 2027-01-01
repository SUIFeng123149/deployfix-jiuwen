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

func ResetSentinels() {
	externalCalls.Store(0)
	networkCalls.Store(0)
	writeCalls.Store(0)
}

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	GateEnv func(string) string
}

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
	container := containercli.Resolve(compose.System(compose.SystemOptions{GateEnv: getenv}))
	deps.Container = &container
	return deps.Require()
}

// ── 生产原语 ────────────────────────────────────────────────────────────────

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

func systemProber(getenv func(string) string) func(string) (int, string) {
	probe := gatedProbeLLM(getenv)
	return func(baseURL string) (int, string) {
		return probe(strings.TrimRight(baseURL, "/")+"/models", 2.0)
	}
}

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

func (f systemFS) GlobSH(root string) []string {
	out := []string{}
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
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

func systemProbeContainers(getenv func(string) string) func(SimpleRunFunc) *ContainerEnv {
	return func(run SimpleRunFunc) *ContainerEnv {
		deps := containerenv.System()
		deps.Run = func(argv []string, timeoutSeconds int) (int, string) {
			return run(argv, timeoutSeconds)
		}
		return deps.Probe(containerenv.ProbeOptions{Runner: deps.Run, NoCache: true})
	}
}

func systemLaunchDesktop(getenv func(string) string) func(*ContainerEnv, SimpleRunFunc) (bool, string) {
	return func(env *ContainerEnv, run SimpleRunFunc) (bool, string) {
		deps := containerenv.System()
		deps.Run = func(argv []string, timeoutSeconds int) (int, string) {
			return run(argv, timeoutSeconds)
		}
		return deps.LaunchDesktop(env, deps.Run)
	}
}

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
