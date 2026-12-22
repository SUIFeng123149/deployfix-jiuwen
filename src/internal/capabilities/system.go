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

// 生产装配 —— 把 `BuildDeps` 的 24 个注入点接上**真实现**
// （`src/deployfix/capabilities.py` 的模块级依赖：`_run` / `platform.*` / `shutil.which` /
// `Path.read_text` / `os.geteuid` / `toolchain.resolve` / `_probe_ollama` / `os.path.expanduser` /
// `sqlite3` / `importlib.util.find_spec` / `_container_env_dict` / `collect_env` / `load_config` /
// `_now_iso` / `time.monotonic` / `os.getpid` / `__version__` / `APP_DIR` / `_CAPS_CACHE`+`_STARTED_AT`）。
//
// **为什么单独一层**（§10.4 第 33/43 条，前几轮踩过两次）：金标与单测里的注入点**永远是注入的**，
// 于是"生产装配漏一处"在它们眼里完全看不见 —— 兜底桩会给出"看着像成功"的假结论
// （没有 Runner → 容器形态恒 false、没有 ContainerEnv → 容器环境恒缺失、没有 State → 缓存
// 静默失效），一路到真机才发现。所以：① 装配集中在这一个函数里，启动处只需给版本与数据目录；
// ② 另有守卫单测 `TestProductionDepsHasEveryInjectionPoint` 逐项点名；
// ③ 缺 Version 当场 panic（Go 侧没有 `__version__` 模块级常量，必须由启动处给）。
//
// # 两条**安全闸门**（用户明令，违反 = 这一轮白干）
//
// 这台机器的 WSL 网络模式见 `DECISIONS` D51（2026-09-19 那次事故当时是 mirrored；2026-09-22 用户已切 NAT）：真跑 `docker info`（WSL interop → Windows 的 docker.exe，
// 会把 Docker Desktop 拉起来）、真探本机端口、真出网，**会把 DSH Desktop 宿主应用直接断网**
// （2026-09-19 实测，代价是重启电脑，连踩两次，见 docs §10.4 第 55 条）。所以本层把三件"会
// 碰网络/容器"的探测一律挂**显式闸门**，默认关着：
//
//	DEPLOYFIX_CAPS_ALLOW_CONTAINER=1   真跑容器后端探测命令（runner）+ 真容器环境探测（containerenv.Probe）
//	DEPLOYFIX_CAPS_ALLOW_LOCAL_HTTP=1  真 HTTP 探本机 Ollama（localhost:11434）
//
// 闸门关着时**如实按"未探测"上报**，绝不冒充结论：
//   - `Runner` 返回 rc 127 / 空输出（= `absent`）而**不是** rc 1：后者会被 `BackendState` 读成
//     `down`，候选后端就会谎报"已安装但守护进程不可达"（`DownNote`）—— 那是**假结论**；
//   - `ContainerEnv` 返回 `state = unknown` + `detail` 写明闸门名（`containerenv.Env` 本来就有
//     `unknown` 这个状态："未探明"，是诚实的）；
//   - `ProbeOllama` 返回 false（能力表里 `llm.local_ollama` 只有布尔位，表达不了"未探"；
//     登记在案：闸门关着时它等于"没探到本地 Ollama"，不主张"本机没在跑"）。
//
// 单测**只测闸门关着的那条路**（`SystemOptions.GateEnv` 传"全空"），一次网都不出、一个容器都不探。
//
// # 本轮的已知缺口（**响亮**登记，不是静默降级）
//
//   - `CollectEnv`：`env/fingerprint.py` 从 **P2 第十九块**起是**真实现**
//     （`internal/envfingerprint`）—— 上一轮那条"空指纹"的诚实登记就此消失：
//     `host` 段现在拿到的是**指纹自己探出来的** `system` / `machine` / `kernel` / `env_kind`
//     （而不是每次都现读 `/proc`），`forms` 段的 `kubectl` / `helm` 也共用同一份结论。
//     它挂**同一道子进程闸门**（`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`，默认关着）：关着时
//     命令类字段（`docker_version` / `compose_version` / `runtimes` / `tools` / `ports_in_use`）
//     如实为空 —— 与参考实现在一台什么都没装的机器上同形，**不是**假结论。
//   - `KB.FindSpec`：Go 二进制没有 `importlib`，而向量依赖（chromadb / fastembed）是**Python 包**
//     → 恒 false（默认配置 `[kb].vector` 未开时这一处不可见）。迁移向量检索时一起接。
//   - `Host.Platform.PythonVersion`：参考实现报的是**引擎自己的解释器版本**，Go 二进制没有解释器
//     → 空串（登记在案的有意差异；`host.python` 因此为空）。
//   - `Host.Platform.MacVer`：本轮只装配 Windows / Linux（没有 macOS 机器），darwin 上如实空串。
//
// # `Resolve` 已接上真实现（P2 第十二块）
//
// `internal/toolchain`（`toolchain.py` 的**第一批**：表加载 + 纯派生 + 四级 `resolve`）已经落地，
// 所以这里接的是**真解析器**：`toolchain.Resolve(toolchainDeps, key, root, config)`。
// 上一轮那条"响亮登记"的 `工具链解析尚未迁移（internal/toolchain）` 就此消失 ——
// 用户看到的是真实的 `wrapper / host / user / install / container / none` 结论。
//
// 它自带一条闸门（`DEPLOYFIX_TOOLCHAIN_ALLOW_PROBE=1`，只关"真起子进程探版本"那一条路；
// `which` / 读文件 / 读表不挂闸门），理由与上面两条一样：**这台机器经不起真起探测进程**
// （§10.4 第 55 条）。闸门关着时给的是「本机 mvn （版本未知）」这条**既有**分支，不是假结论。

// EnvAllowContainer 闸门：真跑容器后端探测命令与真容器环境探测（容器 / WSL 相关）。
const EnvAllowContainer = "DEPLOYFIX_CAPS_ALLOW_CONTAINER"

// EnvAllowLocalHTTP 闸门：真 HTTP 探本机 Ollama（只探 localhost，绝不走代理）。
const EnvAllowLocalHTTP = "DEPLOYFIX_CAPS_ALLOW_LOCAL_HTTP"

// SystemOptions 生产装配里"由启动处决定"的部分。
//
// `Version` / `Home` 对应参考实现的 `__version__` / `APP_DIR`：两个都会原样进能力表
// （`engine.version` / `engine.home`），所以必须由启动处给 —— Go 侧**没有** `__version__`
// 那样的模块级常量（钉死一个会让每次 bump 都漏一处）。
type SystemOptions struct {
	// Version 引擎版本（`deployfix.__version__`）；**必填**，空则 panic。
	Version string
	// Home 引擎数据目录（`config.APP_DIR`）；空 → 现算 `config.AppDirOf(nil)`。
	Home string
	// State 进程内缓存 + 首次调用时间（`_CAPS_CACHE` / `_STARTED_AT`）；nil → 进程级那一份。
	State *BuildState
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
	// Environ 进程环境（nil → `os.Environ()`）：`Host.Environ` 与 `LoadConfig` 的
	// `DEPLOYFIX_HOME` 都用它。
	Environ func() map[string]string
}

// ── 生产装配的"探测原语"接缝 ─────────────────────────────────────────────────
//
// 默认就是**真实现**；单测替换它们只为证明一件事：**闸门关着时一次都不探**
// （真起子进程 / 真发 HTTP / 真跑容器探测都只是"跑一次"就能看出来的事，不替换就没法在单测里
// 把"没跑"与"跑了但失败"分开）。与 regen 侧"换模块级名字"的做法同源（§10.4 第 71 条）。

// runProbeCommand 真 runner（`_run`：真子进程 + 首行解码）。**只能从 internal/proc 起子进程**
// （exec_guard 扫全树，`internal/proc` 是唯一入口）。
var runProbeCommand = defaultRunProbeCommand

// probeOllamaHTTP 真 HTTP 探测（`_probe_ollama`：httpx.get，timeout 1s，trust_env=False）。
var probeOllamaHTTP = defaultProbeOllamaHTTP

// containerEnvProbe 真容器环境探测（`container_env.probe()`）。
var containerEnvProbe = func() *containerenv.Env {
	return containerenv.System().Probe(containerenv.ProbeOptions{})
}

// systemState 是**引擎进程内**那一份能力表状态（参考实现的两个模块级全局）。
var systemState = NewBuildState()

// ── 装配 ─────────────────────────────────────────────────────────────────────

// System 是**生产用**的 `BuildDeps`（对应上面那段注释列的 24 个注入点）。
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
	// 工具链那一层（P2 第十二块）：**真实现**，注入面照它的 `Deps` 装配。
	// `toolchain.System` 自己做 `Require()`（缺哪个 panic 哪个），所以这里不需要再兜底；
	// 它的探版本闸门与能力表的两条闸门共用同一个"读闸门环境"入口（`opts.GateEnv`）。
	toolchains := toolchain.System(toolchain.SystemOptions{
		GateEnv: getenv,
		Specs:   toolchain.SystemSpecsState(),
	})
	return BuildDeps{
		Runner: gatedRunner(getenv),
		Host:   host,
		Resolve: func(key string, root *string, config map[string]any) (any, error) {
			// 能力表这一路只做"无项目根"的解析（参考实现传的就是 `None`），
			// 也不注入 host / docker / runtime —— 一律现探（`which` 是真读，探版本挂闸门）。
			plan, err := toolchain.Resolve(toolchains, key, root, config, toolchain.ResolveOptions{})
			// **别把 typed nil 装箱**：`ResolveRow` 判的是 `plan == nil`，而
			// `(*toolchain.Plan)(nil)` 装进 `any` 之后**不等于 nil**（§10.4 第 69 条的又一面）
			// —— 那样"认不出的 key"这条分支会静默走对象分支，用户看到的是
			// 「kind=none / detail 空」而不是参考实现的「<key> 未纳入工具链表」。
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
		// `env=None` 那条路：**真指纹**（P2 第十九块）。它自己挂同一道子进程闸门
		// （`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`，默认关着）—— 关着时命令类字段如实为空，
		// `host` 段的 `system` / `machine` / `kernel` / `is_wsl` 走的是平台事实（不挂闸门）。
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

// FormatISOUTC 复刻 `_now_iso()`：`datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")`
// （**秒**精度 + 字面 `Z`）。
func FormatISOUTC(now time.Time) string {
	return now.UTC().Format("2006-01-02T15:04:05Z")
}

// monoSecONDS 是 `time.monotonic()` 的等价物：单调时钟的秒数（原点任意，只用于做差）。
func monoSeconds() float64 {
	return float64(time.Since(monotonicOrigin).Nanoseconds()) / 1e9
}

// monotonicOrigin 是进程级单调时钟原点（参考实现的 `time.monotonic()` 在 CPython 里也确实
// 有一个进程级的原点）。
var monotonicOrigin = time.Now()

// GateClosedContainer 如实回答"容器探测闸门是不是关着"（真机验收 / 诊断用它说明结论来源）。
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
			// 未探测 → `absent`（见文件头：绝不用 rc 1，那会让候选后端谎报"守护进程不可达"）。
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

// UnprobedContainerEnv 闸门关着时那份**如实的"未探测"**容器环境摘要：
// 形状与 `containerenv.Env.ToDict()` 一字不差（键序也一致），只是 `state = unknown`
// （`containerenv.Unknown` = "未探明"）并在 `headline` / `detail` 里点名闸门。
//
// `headline` 特意**不用**参考实现给 `unknown` 的那句「探测过程出错」—— 这里什么都没出错，
// 只是**没探**。真机验收第一版就是照着那句话说"未探明（探测过程出错）"，读起来像"探过且炸了"，
// 与事实相反（§10.4 第 72 条）。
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

// defaultRunProbeCommand 复刻 `capabilities._run`：
//
//	FileNotFoundError → (127, "command not found")
//	TimeoutExpired    → (124, "timeout > <n>s")
//	OSError           → (1, str(exc))
//	否则              → (returncode, decode_output(stdout or stderr).strip() 的首行)
//
// 全程**不冒泡**：一次探测炸掉不该把 `/api/v1/capabilities` 打成 500。
// 子进程从 `internal/proc` 起（容错解码 + 隐藏控制台 + 超时三件事的唯一入口）。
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
		if errors.Is(err, os.ErrNotExist) { // 起不来（ENOENT）—— Python 的 FileNotFoundError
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

// firstLine 复刻 `lines = decode_output(raw).strip().splitlines(); lines[0] if lines else ""`。
// `strip()` 先把首行前面的空白吃掉，所以"第一个非空行"与它同义。
func firstLine(raw string) string {
	for _, line := range pytext.SplitLines(strings.TrimSpace(raw)) {
		return strings.TrimSpace(line)
	}
	return ""
}

// ── 真 HTTP 探测 ─────────────────────────────────────────────────────────────

// defaultProbeOllamaHTTP 复刻 `_probe_ollama`：`GET <base_url.rstrip("/")>/models`，
// `timeout=1`，**`trust_env=False`**（httpx 的语义：不看 `HTTP_PROXY` 那一套环境变量 ——
// 本机回环探测走代理必然误判）。任何失败（连不上 / 超时）→ false。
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

// ReadText 对应 `Path(p).read_text(encoding="utf-8", errors="ignore")`：
// 读不到就是 error（参考实现的 `except OSError` 分支），非法 UTF-8 **丢掉**而不是替换成 U+FFFD。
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

// systemSQLite 是 `sqlite3.connect(...)` 的注入点实现：**只读**打开（`?mode=ro`），
// 与参考实现的纪律一致（能力上报绝不建库建表）。驱动是 `modernc.org/sqlite`（纯 Go，与
// `internal/store` 同一份），所以 WSL / Windows 原生都能用。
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
		return 0, false, nil // `fetchone()` 返回 None → 参考实现给 0
	}
	if err != nil {
		return 0, false, err
	}
	return value, true, nil
}

func (c *sqliteCounter) Close() { _ = c.db.Close() }

// ── 未迁移的一处（响亮登记，见文件头） ───────────────────────────────────────

// notMigratedFindSpec 是 `importlib.util.find_spec` 的占位实现。
//
// 为什么不能"顺手实现"：向量依赖（chromadb / fastembed）是**Python 包**，装在那个 Python
// 解释器的 site-packages 里；Go 二进制没有 importlib，也没有"哪个解释器"这个事实。
// 恒 false = "没探到"，与"依赖没装"在默认配置下等价（`[kb].vector` 未开时能力表不展示差别）。
func notMigratedFindSpec(string) bool { return false }

// ── 宿主原语 ─────────────────────────────────────────────────────────────────

// envMap 是 `os.environ` 的等价物（Python 的映射语义）。
func envMap() map[string]string {
	out := map[string]string{}
	for _, item := range os.Environ() {
		if name, value, found := strings.Cut(item, "="); found {
			out[name] = value
		}
	}
	return out
}

// productionPlatform 对应 `platform.*` 六个函数的真实现。
//
// `System` / `Machine` 两个真实现放在 `internal/toolchain`（那一层也要用，见它的 `System()`）——
// 原来这里有一份**同样逻辑**的私有实现，两份会各自漂移，所以合并到那一处。
func productionPlatform() PlatformDeps {
	return PlatformDeps{
		System:  toolchain.PythonSystem,
		Machine: toolchain.PythonMachine,
		Release: platformRelease,
		// 参考实现报的是**引擎自己的解释器版本**（`platform.python_version()`）；Go 二进制
		// 没有解释器 → 空串（登记在案的有意差异，见文件头）。
		PythonVersion: func() string { return "" },
		// 本轮只装配 Windows / Linux（没有 macOS 机器）→ darwin 上如实空串。
		MacVer:   func() string { return "" },
		Win32Ver: platformWin32Ver,
	}
}

// pythonPlatform 对应 Python 侧 `sys.platform`（`container_env` 的 `platform` 字段口径：
// `"win32"` / `"linux"` / `"darwin"`）。
func pythonPlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// systemEUID 见 system_euid_unix.go / system_euid_windows.go
// （Windows 没有 `geteuid` → nil，那是**有意义的状态**：`_elevation` 直接 denied）。

// platformRelease / platformWin32Ver 见 system_platform_*.go。

// ── 保序对象 → 普通 map（给"按 map 取值"的老接口用） ─────────────────────────

// ObjectAsMap 把保序对象折成 `map[string]any`（**只做顶层**；嵌套值原样带过去）。
//
// 存在的理由：`connections.Deps.LocalCapabilities` 那一类接口的签名是 `map[string]any`
// （参考实现吃的是 `dict`），而 `Build` 交出来的是保序对象 —— 键序在那一层不是契约
// （`MergedCapabilities.ByRemote` 本来就是 dict），所以在这里显式折一次，别让调用方各写一份。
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
