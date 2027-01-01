package capabilities

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"deployfix/src/internal/config"
	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/shellenv"
	"deployfix/src/internal/toolchain"
	_ "modernc.org/sqlite" // KB 的只读计数连接（纯 Go 驱动，与 internal/store 同一份）
)

// EnvAllowContainer 闸门：真跑容器后端探测命令与真容器环境探测（容器 / WSL 相关）。
const EnvAllowContainer = "DEPLOYFIX_CAPS_ALLOW_CONTAINER"

// EnvAllowLocalHTTP 闸门：真 HTTP 探本机 Ollama（只探 localhost，绝不走代理）。
const EnvAllowLocalHTTP = "DEPLOYFIX_CAPS_ALLOW_LOCAL_HTTP"

type SystemOptions struct {
	Version string
	Home    string
	State   *BuildState
	GateEnv func(string) string
	Environ func() map[string]string
}

var runProbeCommand = defaultRunProbeCommand

// probeOllamaHTTP 真 HTTP 探测（`_probe_ollama`：httpx.get，timeout 1s，trust_env=False）。
var probeOllamaHTTP = defaultProbeOllamaHTTP

// containerEnvProbe 真容器环境探测（`container_env.probe()`）。
var containerEnvProbe = func() *containerenv.Env {
	return containerenv.System().Probe(containerenv.ProbeOptions{})
}

var systemState = NewBuildState()

// ── 装配 ─────────────────────────────────────────────────────────────────────

func System(opts SystemOptions) BuildDeps {
	if opts.Version == "" {
		panic("capabilities: System 需要 Version（Go 侧没有 __version__ 模块级常量，" +
			"引擎版本必须由启动处给；钉一个常量会让每次 bump 都漏一处）")
	}
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	environ := opts.Environ
	if environ == nil {
		environ = envMap
	}
	home := opts.Home
	if home == "" {
		home = config.AppDirOf(nil)
	}
	state := opts.State
	if state == nil {
		state = systemState
	}
	env := environ()
	fs := systemFS{}
	host := HostDeps{
		Which:    shellenv.LookPath,
		FS:       fs,
		Platform: productionPlatform(),
		Environ:  env,
		EUID:     systemEUID(),
	}
	toolchains := toolchain.System(toolchain.SystemOptions{
		GateEnv: getenv,
		Specs:   toolchain.SystemSpecsState(),
	})
	return BuildDeps{
		Runner: gatedRunner(getenv),
		Host:   host,
		Resolve: func(key string, root *string, config map[string]any) (any, error) {
			plan, err := toolchain.Resolve(toolchains, key, root, config, toolchain.ResolveOptions{})
			if err != nil || plan == nil {
				return nil, err
			}
			return plan, nil
		},
		LLM: LLMDeps{ProbeOllama: gatedProbeOllama(getenv)},
		KB: KBDeps{
			ExpandUser: config.ExpandUser,
			FS:         fs,
			SQLite:     systemSQLite{},
			FindSpec:   notMigratedFindSpec,
		},
		ContainerEnv: gatedContainerEnv(getenv),
		CollectEnv: func() any {
			return envfingerprint.CollectEnv(envfingerprint.System(envfingerprint.SystemOptions{
				GateEnv: getenv,
				Environ: func(name string) string { return env[name] },
			})).ToDict()
		},
		LoadConfig: func() (any, error) { return config.LoadConfig(config.ConfigPathOf(nil)) },
		NowISO:     func() string { return FormatISOUTC(time.Now()) },
		Monotonic:  monoSeconds,
		PID:        os.Getpid,
		Version:    opts.Version,
		Home:       home,
		State:      state,
	}
}

func FormatISOUTC(now time.Time) string {
	return now.UTC().Format("2006-01-02T15:04:05Z")
}

func monoSeconds() float64 {
	return float64(time.Since(monotonicOrigin).Nanoseconds()) / 1e9
}

var monotonicOrigin = time.Now()

func GateClosedContainer(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowContainer)
}

// GateClosedLocalHTTP 如实回答"本机 Ollama HTTP 探测闸门是不是关着"。
func GateClosedLocalHTTP(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowLocalHTTP)
}

// gatedRunner 生产 runner（`_run`），带容器探测闸门。
func gatedRunner(getenv func(string) string) Runner {
	return func(argv []string, timeout int) (int, string, error) {
		if !gateenv.On(getenv, EnvAllowContainer) {
			return 127, "", nil
		}
		return runProbeCommand(argv, timeout)
	}
}

// gatedProbeOllama 生产 `_probe_ollama`，带本机 HTTP 闸门。
func gatedProbeOllama(getenv func(string) string) ProbeOllama {
	return func(baseURL string, timeoutSeconds float64) bool {
		if !gateenv.On(getenv, EnvAllowLocalHTTP) {
			return false // 未探测（能力表只有布尔位，见文件头）
		}
		return probeOllamaHTTP(baseURL, timeoutSeconds)
	}
}

// gatedContainerEnv 生产 `_container_env_dict`，带容器探测闸门。
func gatedContainerEnv(getenv func(string) string) func() any {
	return func() any {
		if !gateenv.On(getenv, EnvAllowContainer) {
			return UnprobedContainerEnv()
		}
		return containerEnvProbe().ToDict()
	}
}

func UnprobedContainerEnv() *pyjson.Object {
	env := &containerenv.Env{
		Platform: pythonPlatform(),
		State:    containerenv.Unknown,
		Headline: "容器环境未探测（闸门未开）",
		Detail: "容器环境未探测（闸门未开：" + EnvAllowContainer + "=1 —— " +
			"真跑 docker/WSL 探测会把本机的网络打断，见 docs/go-architecture.md §10.4 第 55 条）",
	}
	env.Steps, env.Actions = containerenv.StepsFor(env.State, env)
	return env.ToDict()
}

// ── 真 runner ────────────────────────────────────────────────────────────────

func defaultRunProbeCommand(argv []string, timeout int) (int, string, error) {
	options := proc.Options{}
	if timeout > 0 {
		options.Timeout = time.Duration(timeout) * time.Second
	}
	result, err := proc.RunText(argv, options)
	if err != nil {
		if errors.Is(err, proc.ErrTimeout) {
			return 124, fmt.Sprintf("timeout > %ds", timeout), nil
		}
		if errors.Is(err, os.ErrNotExist) {
			return 127, "command not found", nil
		}
		return 1, err.Error(), nil
	}
	if result == nil {
		return 1, "", nil
	}
	raw := result.Stdout
	if raw == "" {
		raw = result.Stderr
	}
	return result.ReturnCode, firstLine(raw), nil
}

func firstLine(raw string) string {
	for _, line := range pytext.SplitLines(strings.TrimSpace(raw)) {
		return strings.TrimSpace(line)
	}
	return ""
}

// ── 真 HTTP 探测 ─────────────────────────────────────────────────────────────

func defaultProbeOllamaHTTP(baseURL string, timeoutSeconds float64) bool {
	if timeoutSeconds <= 0 {
		timeoutSeconds = OllamaTimeoutS
	}
	client := &http.Client{
		Timeout: time.Duration(timeoutSeconds * float64(time.Second)),
		// `trust_env=False`：环境里的代理配置一律不看（回环地址本来也不该走代理）。
		Transport: &http.Transport{Proxy: nil},
	}
	response, err := client.Get(strings.TrimRight(baseURL, "/") + "/models")
	if err != nil {
		return false
	}
	defer func() { _ = response.Body.Close() }()
	_, _ = io.Copy(io.Discard, response.Body)
	return response.StatusCode == http.StatusOK
}

// ── 真文件系统 ───────────────────────────────────────────────────────────────

// systemFS 是"读这台机器"的真实现，同时满足 `HostFS`（读 / 目录）与 `KBFS`（文件 / 目录）。
type systemFS struct{}

func (systemFS) ReadText(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(raw), ""), nil
}

// IsFile 对应 `Path(p).is_file()`。
func (systemFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// IsDir 对应 `Path(p).is_dir()`。
func (systemFS) IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// ── 真 SQLite（只读计数） ────────────────────────────────────────────────────

type systemSQLite struct{}

func (systemSQLite) Open(dsn string) (KBCounter, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	return &sqliteCounter{db: db}, nil
}

// sqliteCounter 一次只读计数连接（`conn.execute(sql).fetchone()` / `conn.close()`）。
type sqliteCounter struct{ db *sql.DB }

func (c *sqliteCounter) Count(query string) (int64, bool, error) {
	var value int64
	err := c.db.QueryRow(query).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return value, true, nil
}

func (c *sqliteCounter) Close() { _ = c.db.Close() }

func notMigratedFindSpec(string) bool { return false }

// ── 宿主原语 ─────────────────────────────────────────────────────────────────

func envMap() map[string]string {
	out := map[string]string{}
	for _, item := range os.Environ() {
		if name, value, found := strings.Cut(item, "="); found {
			out[name] = value
		}
	}
	return out
}

func productionPlatform() PlatformDeps {
	return PlatformDeps{
		System:        toolchain.PythonSystem,
		Machine:       toolchain.PythonMachine,
		Release:       platformRelease,
		PythonVersion: func() string { return "" },
		MacVer:        func() string { return "" },
		Win32Ver:      platformWin32Ver,
	}
}

func pythonPlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// platformRelease / platformWin32Ver 见 system_platform_*.go。

func ObjectAsMap(value any) map[string]any {
	switch item := value.(type) {
	case *pyjson.Object:
		if item == nil {
			return map[string]any{}
		}
		out := make(map[string]any, item.Len())
		for _, field := range item.Fields() {
			out[field.Key] = field.Value
		}
		return out
	case map[string]any:
		return item
	}
	return map[string]any{}
}
