package deployed

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/procs"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/winhost"
)

// 本文件是**状态与启停**这一层的注入点与派生（行为等价迁移自 `src/deployfix/deployed.py`
// 的 `status` / `list_with_status` / `_compose_cmd` / `_run` 部分）。
//
// 三个用户报过的真机问题在这里落地：
//   - **v0.56.43**「本地部署的项目启动/停止按钮完全失效」→ 本地形态真的起/停（见 lifecycle.go）；
//   - **v0.56.46**「点启动只拉起前端，后端跑不起来，结果是未知状态」→ `Status` 的**全部端口**探测；
//   - **v0.56.53**「端口冲突的两个项目启动/停止行为互相干扰」→ 起之前先做端口归属判定。
//
// 与 `deployed.go` 同一套纪律：**平台与命令执行全部经 `Env` 注入**，于是判据能在没有 Windows /
// 没有 Docker 的机器上逐条对账（真机三场景留到 P1 出口验收）。

// Runner 跑一个前台命令（compose 那些）：返回 `(退出码, 输出)`。
//
// 退出码与 Python `_run` 的约定一致：`-1` 找不到命令、`-2` 超时、`-3` 其它 OSError、其余是真实退出码。
type Runner func(argv []string, cwd string, timeout time.Duration) (int, string)

// Spawner 后台起一个本地服务：返回 `(ok, message, pid)`（`ok=false` 时 pid 可为 0）。
type Spawner func(argv []string, cwd string, item *registry.Item) (bool, string, int)

// Opener 用系统文件管理器打开一个**已存在**的目录。
type Opener func(path string) (bool, string)

// Probe 是 compose 探测的执行器（默认走 `internal/proc`）。
type Probe func(argv []string, timeout time.Duration) (int, string, error)

// Child 是后台进程句柄（`internal/proc.Child` 的最小接口，便于注入假实现）。
type Child interface {
	PID() int
	Poll() (int, bool)
}

// Starter 起一个后台进程并把输出重定向到 `out`。
type Starter func(argv []string, opts proc.Options, out io.Writer) (Child, error)

// Commands 读某个部署会话的命令（`session_open_commands` 的事实来源）。
type Commands func(sessionID string) ([]map[string]any, error)

// Env 是这一层的全部注入点（生产用 `SystemEnv`）。
type Env struct {
	Deps

	// Run compose 命令的执行器；nil → `defaultRunner`（`internal/proc`）。
	Run Runner
	// RunWithEnv 是**可选**的"带环境变量"执行器（M2 · A5/A6）。
	//
	// **nil ⇒ 所有调用点走 `Run`，行为逐字节不变**（`deployed` 金标逐条冻着 `Run` 的入参
	// 形状）。生产装配（`SystemEnv`）接上它（`proc.Options.Env` 是唯一能把环境传给子进程的
	// 地方）；`EnvOf` + `ComposeDiscovery` 给它提供"这一次该带什么 environment"。
	RunWithEnv func(argv []string, cwd string, env map[string]string,
		timeout time.Duration) (int, string)
	// EnvOf **可空环境缝**：返回本项目子进程要带的**完整** base 环境
	// （nil ⇒ 一个键都不加 = 今天的行为）。
	//
	// ⚠ 必须是**完整**环境而不是"要加的那几个键"：`proc.Options.Env` 的 nil 语义是
	// "继承父进程"，一旦传表就**不再继承** —— 只给一个键会把 PATH / HOME / DOCKER_HOST
	// 全抹掉，子进程直接起不来。
	EnvOf func() map[string]string
	// ComposeDiscovery / ComposeProfiles 见 composeprofile.go（M2 · A5/A6 的可空缝）。
	ComposeDiscovery ComposeDiscovery
	ComposeProfiles  ComposeProfiles
	// Spawn 后台起服务；nil → `SpawnBackground`（真的起进程）。
	Spawn Spawner
	// Opener 打开目录；nil → 平台文件管理器。
	Opener Opener
	// Probe compose 探测执行器；nil → `defaultProbe`。
	Probe Probe
	// ComposeArgv 直接给"用哪个 compose 命令"（nil → 自己探，见 `ProbeCompose`）。
	ComposeArgv func(entry string) []string
	// ForRoot 某个项目名下的登记进程；nil → `procs.ForRoot`。
	ForRootFn func(root string, aliveOnly bool) []*registry.Item
	// StopProj 停掉某个项目名下的登记进程；nil → `procs.StopProject`。
	StopProj func(root string) procs.StopResult
	// HoldersFn 谁占着这个目录；nil → `procs.Holders`。
	HoldersFn func(root string) []any
	// Record 登记刚起的后台进程；nil → `procs.Record`。
	RecordFn func(pid int, root, cwd string, argv []string, sessionID, sessionDir string,
		port int, label, logPath string) *registry.Item
	// RemoveTree 删目录；nil → 本包的 `RemoveTree`（fs_clean 的等价实现）。
	RemoveTreeFn func(root string) (bool, string)
	// CommandsFn 读会话命令；nil → 读不到（空）。
	CommandsFn Commands
	// SaveFn 写回登记表；nil → `registry.Deployed.Save`（金标要能数出"写了几次盘"）。
	SaveFn func(items []*registry.Item) error
	// Start 后台启动原语；nil → `proc.Start`。
	StartFn Starter
	// AppDir 数据目录（`deploy-logs`/`sessions` 都在它下面）。
	AppDir string
	// ProbeSeconds 起服务后的存活探测窗口（Python `_SPAWN_PROBE_S`）；nil → `SpawnProbeSeconds`。
	// 用指针是为了让"0 秒窗口"（金标要求确定性）与"没设置"区分开。
	ProbeSeconds *float64
	// Stamp/Suffix/Monotonic/Sleep 三个环境事实（金标里固定下来，日志文件名才可复现）。
	Stamp     func() float64
	Suffix    func() string
	Monotonic func() float64
	Sleep     func(seconds float64)
	// PIDAlive 平台存活判据（Python `_pid_alive`）；nil → `platformPIDAlive`。
	PIDAlive func(pid int) bool
	// ProcCommand/ProcAlive/ProcKill 是**用户确认过的**占用进程那套原语（`stop_holders` 用）。
	ProcCommand func(pid int) string
	ProcAlive   func(pid int) bool
	ProcKill    func(pid int, force, tree bool) bool
}

// SystemEnv 生产用 Env。
func SystemEnv(home string) Env {
	env := Env{Deps: System(home), AppDir: home}
	env.Stamp = func() float64 { return float64(time.Now().UnixNano()) / 1e9 }
	env.Suffix = randomSuffix
	env.Monotonic = func() float64 { return float64(time.Now().UnixNano()) / 1e9 }
	env.Sleep = func(seconds float64) { time.Sleep(time.Duration(seconds * float64(time.Second))) }
	// M2 · A5/A6：启停面接上三条可空缝（金标/单测不设它们 ⇒ 行为逐字节不变）。
	//
	//   - RunWithEnv：带 env 的执行器（`proc.Options.Env` 是唯一能把环境传下去的地方）
	//   - EnvOf：**完整**真实环境（NULL 语义是"继承"，只给一个键会把 PATH 抹掉）
	//   - ComposeDiscovery：compose 工程的只读发现（`compose.SystemDiscover`）
	//
	// `ComposeProfiles` **刻意留 nil**：本卡边界是"不自动选 profile"（默认全不选 = 今天的
	// 行为），产品面的"用户选 profile"不在本卡写入范围。留 nil 而不是填一个恒空函数，
	// 是为了让"这一档还没接"在装配上看得见。
	env.RunWithEnv = func(argv []string, cwd string, values map[string]string,
		timeout time.Duration) (int, string) {
		return runWithEnvDefault(argv, cwd, values, timeout)
	}
	env.EnvOf = environMapOfOS
	env.ComposeDiscovery = func(primary string) compose.Project {
		return compose.SystemDiscover(primary)
	}
	return env
}

// runWithEnvDefault 是 `RunWithEnv` 的生产实现：与 `defaultRunner` 同一套退出码语义
// （-1 找不到 / -2 超时 / -3 其它），唯一差别是 `proc.Options.Env` 多接了一格。
//
// env 为空 ⇒ `proc.Options.Env` 为 nil（"继承父进程"），与 `defaultRunner` **完全同义**。
func runWithEnvDefault(argv []string, cwd string, values map[string]string,
	timeout time.Duration) (int, string) {
	if len(argv) == 0 {
		return -1, "找不到命令："
	}
	res, err := proc.RunText(argv, proc.Options{Dir: cwd, Timeout: timeout,
		Env: envPairsOf(values)})
	if err != nil {
		switch {
		case errorsIsNotFound(err):
			return -1, fmt.Sprintf("找不到命令：%s", argv[0])
		case errorsIsTimeout(err):
			return -2, fmt.Sprintf("命令超时（%ds）", int(timeout/time.Second))
		default:
			return -3, fmt.Sprintf("%s: %v", errorTypeName(err), err)
		}
	}
	if res == nil {
		return -1, fmt.Sprintf("找不到命令：%s", argv[0])
	}
	return res.ReturnCode, strings.TrimSpace(res.Stdout + res.Stderr)
}

// envPairsOf 把 env 表摊成 `KEY=VALUE` 列表（`proc.Options.Env` 的形状）。
//
// **空表 → nil 切片**（= "继承父进程"），不是空切片：空切片在 `exec.Cmd` 那里是
// "一个环境变量都没有"（连 PATH 都没有），那是另一种行为。
func envPairsOf(values map[string]string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	for key, value := range values {
		out = append(out, key+"="+value)
	}
	return out
}

// environMapOfOS 把 `os.Environ()` 摊成表（`EnvOf` 的生产实现）。
func environMapOfOS() map[string]string {
	environ := os.Environ()
	out := make(map[string]string, len(environ))
	for _, entry := range environ {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		out[key] = value
	}
	return out
}

// ── 注入点的默认实现 ─────────────────────────────────────────────────────────

func (e Env) runner() Runner {
	if e.Run != nil {
		return e.Run
	}
	return defaultRunner
}

func (e Env) opener() Opener {
	if e.Opener != nil {
		return e.Opener
	}
	return openWithFileManager
}

func (e Env) forRoot(root string, aliveOnly bool) []*registry.Item {
	if e.ForRootFn != nil {
		return e.ForRootFn(root, aliveOnly)
	}
	return procs.ForRoot(e.Home, root, e.ProcDeps, aliveOnly)
}

func (e Env) stopProject(root string) procs.StopResult {
	if e.StopProj != nil {
		return e.StopProj(root)
	}
	return procs.StopProject(e.Home, root, e.ProcDeps)
}

func (e Env) holders(root string) []any {
	if e.HoldersFn != nil {
		return e.HoldersFn(root)
	}
	return procs.Holders(e.Home, root, e.ProcDeps, true)
}

func (e Env) record(pid int, root, cwd string, argv []string, sessionID, sessionDir string,
	port int, label, logPath string) {
	if e.RecordFn != nil {
		e.RecordFn(pid, root, cwd, argv, sessionID, sessionDir, port, label, logPath)
		return
	}
	procs.Record(e.Home, e.ProcDeps, pid, root, cwd, argv, sessionID, sessionDir, port, label, logPath)
}

func (e Env) removeTree(root string) (bool, string) {
	if e.RemoveTreeFn != nil {
		return e.RemoveTreeFn(root)
	}
	return RemoveTree(root)
}

func (e Env) saveDeployed(rows []*registry.Item) error {
	if e.SaveFn != nil {
		return e.SaveFn(rows)
	}
	return registry.Deployed.Save(e.Home, rows, nowStamp())
}

func (e Env) appDir() string {
	if e.AppDir != "" {
		return e.AppDir
	}
	return e.Home
}

func (e Env) stamp() float64 {
	if e.Stamp != nil {
		return e.Stamp()
	}
	return float64(time.Now().UnixNano()) / 1e9
}

func (e Env) suffix() string {
	if e.Suffix != nil {
		return e.Suffix()
	}
	return randomSuffix()
}

func (e Env) monotonic() float64 {
	if e.Monotonic != nil {
		return e.Monotonic()
	}
	return float64(time.Now().UnixNano()) / 1e9
}

func (e Env) sleep(seconds float64) {
	if e.Sleep != nil {
		e.Sleep(seconds)
		return
	}
	time.Sleep(time.Duration(seconds * float64(time.Second)))
}

func (e Env) pidAlive(pid int) bool {
	if e.PIDAlive != nil {
		return e.PIDAlive(pid)
	}
	return platformPIDAlive(pid)
}

func (e Env) procCommand(pid int) string {
	if e.ProcCommand != nil {
		return e.ProcCommand(pid)
	}
	return ProcessCmdline(pid)
}

func (e Env) procAlive(pid int) bool {
	if e.ProcAlive != nil {
		return e.ProcAlive(pid)
	}
	return winhost.PidAlive(e.win(), pid)
}

func (e Env) procKill(pid int, force, tree bool) bool {
	if e.ProcKill != nil {
		return e.ProcKill(pid, force, tree)
	}
	return winhost.KillPID(e.win(), pid, force, tree)
}

func (e Env) startChild(argv []string, cwd string, out io.Writer) (Child, error) {
	opts := proc.Options{Dir: cwd}
	if e.StartFn != nil {
		return e.StartFn(argv, opts, out)
	}
	return proc.Start(argv, opts, out)
}

// ── compose 命令（`resolve_compose` + `_compose_cmd` 的等价实现）───────────────

// ComposeCandidates 候选（顺序即优先级 —— 与 `services/compose.py` 的 `_candidates()` 一字不差）。
var ComposeCandidates = [][]string{
	{"docker", "compose"},
	{"docker-compose"},
	{"podman", "compose"},
	{"nerdctl", "compose"},
}

// FallbackCompose 未探测到时回落的默认命令（Python `DEFAULT_COMPOSE`）。
var FallbackCompose = []string{"docker", "compose"}

// LegacyCompose `_compose_cmd` 的异常兜底（探测**自己出错**时宁可试一把独立命令）。
var LegacyCompose = []string{"docker-compose"}

// ProbeCompose 按候选顺序探测可用的 compose；都没探到 → 回落 `FallbackCompose`。
//
// 探法两种（`version --short` 不支持就试 `version`）；`nerdctl` 没有 `compose version`
// 子命令，只探 `--help`。探测执行器返回 error = **探测本身出错**（不是"探不到"），
// 由调用方决定怎么办（`_compose_cmd` 的做法是退回 `LegacyCompose`）。
func ProbeCompose(probe Probe) ([]string, error) {
	for _, base := range ComposeCandidates {
		probes := [][]string{
			append(append([]string{}, base...), "version", "--short"),
			append(append([]string{}, base...), "version"),
		}
		if base[0] == "nerdctl" {
			probes = [][]string{append(append([]string{}, base...), "--help")}
		}
		for _, argv := range probes {
			code, _, err := probe(argv, 20*time.Second)
			if err != nil {
				return nil, err
			}
			if code == 0 {
				return append([]string{}, base...), nil
			}
		}
	}
	return append([]string{}, FallbackCompose...), nil
}

// defaultProbe 走 `internal/proc`；**起不来/超时都算"探不到"**（返回 -1，不报错）——
// 与 Python `services/compose.py` 的 `_run` 同口径（异常一律吞成 -1）。
func defaultProbe(argv []string, timeout time.Duration) (int, string, error) {
	if len(argv) == 0 {
		return -1, "", nil
	}
	res, err := proc.RunText(argv, proc.Options{Timeout: timeout})
	if err != nil || res == nil {
		return -1, "", nil
	}
	return res.ReturnCode, res.Stdout + res.Stderr, nil
}

func (e Env) probe() Probe {
	if e.Probe != nil {
		return e.Probe
	}
	return defaultProbe
}

// ComposeCommand 决定"用哪个 compose 命令"（`_compose_cmd` 的等价实现）。
func (e Env) ComposeCommand(entry string) []string {
	if e.ComposeArgv != nil {
		return append([]string{}, e.ComposeArgv(entry)...)
	}
	cmd, err := ProbeCompose(e.probe())
	if err != nil {
		return append([]string{}, LegacyCompose...)
	}
	return cmd
}

func (e Env) composeArgv(entry string) []string {
	// M2 · A5/A6：**唯一**的拼 argv 出口（`-f` 的既有条件原样保留，`--profile` 只在
	// 用户显式选择时追加，多文件清单只经 env 生效、不进 argv）。
	return e.composeArgvOf(entry, entry != "" && fileExists(entry))
}

// defaultRunner 是 `_run` 的等价实现（**退出码语义就是契约**：-1 找不到 / -2 超时 / -3 其它）。
func defaultRunner(argv []string, cwd string, timeout time.Duration) (int, string) {
	if len(argv) == 0 {
		return -1, "找不到命令："
	}
	res, err := proc.RunText(argv, proc.Options{Dir: cwd, Timeout: timeout})
	if err != nil {
		switch {
		case errorsIsNotFound(err):
			return -1, fmt.Sprintf("找不到命令：%s", argv[0])
		case errorsIsTimeout(err):
			return -2, fmt.Sprintf("命令超时（%ds）", int(timeout/time.Second))
		default:
			return -3, fmt.Sprintf("%s: %v", errorTypeName(err), err)
		}
	}
	if res == nil {
		return -1, fmt.Sprintf("找不到命令：%s", argv[0])
	}
	return res.ReturnCode, strings.TrimSpace(res.Stdout + res.Stderr)
}

func errorsIsNotFound(err error) bool {
	return errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) ||
		errors.Is(err, os.ErrNotExist)
}

func errorsIsTimeout(err error) bool {
	return errors.Is(err, proc.ErrTimeout) || errors.Is(err, os.ErrDeadlineExceeded)
}

// errorTypeName 近似 Python 的 `type(exc).__name__`（Go 的 `*fs.PathError` → `PathError`）。
func errorTypeName(err error) string {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return "PathError"
	}
	var execErr *exec.Error
	if errors.As(err, &execErr) {
		return "Error"
	}
	return "OSError"
}

// ── 状态（一律"现算"，不拿缓存当事实）────────────────────────────────────────

// Status 现算状态：`running | partial | stopped | failed | unknown | conflict`，并带上证据。
//
// v0.56.53：本地形态先做**归属判定**（`PortAttribution`）—— 端口上的是本项目的服务才算
// running；是别的项目/别的进程占着 → `conflict`（界面红字 + 只能「启动」，且会被明确拦下）。
//
// v0.56.105（用户报的第 1 条）：**混合形态（中间件容器 + 前后端本地进程）两面都要算**。
// 之前 `form=="compose"` 只看容器 ⇒ mysql/redis 在跑、后端 java 早死了，卡片照样亮绿点；
// 用户以为"服务好好的"，点「打开」看到的是前端的壳（`[vite] http proxy error: /captchaImage`）。
func (e Env) Status(item *registry.Item, listeners []Listener, parents map[int]int) map[string]any {
	// M3 · D1：k8s / helm / systemd 三档走**只读后端**（kubectl / helm / systemctl）。
	// 分流必须在 unsupportedFace **之前**：M0 把它们标成 FaceNone 是"界面上没有 compose 面"，
	// 不是"没有状态可看"——这一轮起它们真的有状态/日志结论了（见 backend.go）。
	if payload, handled := e.backendStatus(item); handled {
		return payload
	}
	// M3 · D3：**dockerfile 独立面** —— 不再折叠成 compose，也不再是「看不到状态」。
	// 判据只有一条：这一档**绝不跑 compose ps**，而是 `docker ps --filter label=<项目标签>`。
	// 标签用既有约定 `com.docker.compose.project`（与 internal/web 注入的是同一个键、同一个
	// 取名函数）—— 详见 dockerfileface.go 的文件头。
	if payload, handled := e.dockerfileFaceStatus(item); handled {
		return payload
	}
	// M0 · P3：dockerfile 等其余几档在界面上没有可管理面 ——
	// 明说不支持、**绝不跑 compose ps**（以前它们被登记成 form=compose，一按状态就
	// 去 compose ps，必然失败，用户看到的是「compose ps 失败」）。
	if message, unsupported := unsupportedFace(item, "看状态"); unsupported {
		return map[string]any{"state": "unknown", "detail": message}
	}
	lay := e.layoutOf(item)
	if lay.containers && (lay.local || item.Str("form") == "local") {
		container := e.statusFace(item, listeners, parents, "containers")
		local := e.statusFace(item, listeners, parents, "local")
		return mergeStatusFaces(container, local)
	}
	return e.statusFace(item, listeners, parents, "")
}

// statusFace 是 `Status` 的正文。`want` 为空 ⇒ 按登记形态自己挑**一个**面（v0.56.104 的老行为，
// 逐字节不变）；"containers" / "local" ⇒ **只算那一个面**（混合形态下两面各算一次再合成）。
func (e Env) statusFace(item *registry.Item, listeners []Listener, parents map[int]int, want string) map[string]any {
	root := item.Str("root")
	form := item.Str("form")
	if (want == "" || want == "containers") && form == "compose" && root != "" && isDir(root) {
		entry := item.Str("entry")
		argv := e.composeArgv(entry)
		argv = append(argv, "ps", "--format", "{{.Service}} {{.State}}")
		code, out := e.runCompose(argv, root, e.composeEnvOf(entry, composeEntryHasFile(entry)),
			60*time.Second)
		if code != 0 {
			detail := "compose ps 失败"
			if out != "" {
				if lines := pytext.SplitLines(out); len(lines) > 0 {
					detail = headChars(lines[0], 160)
				} else {
					detail = ""
				}
			}
			return map[string]any{"state": "unknown", "detail": detail}
		}
		lines := []string{}
		for _, line := range pytext.SplitLines(out) {
			if strings.TrimSpace(line) != "" {
				lines = append(lines, line)
			}
		}
		if len(lines) == 0 {
			return map[string]any{"state": "stopped", "detail": "没有容器（未启动或已清理）"}
		}
		running := 0
		for _, line := range lines {
			if strings.Contains(strings.ToLower(line), "running") {
				running++
			}
		}
		if running > 0 {
			return map[string]any{"state": "running",
				"detail": fmt.Sprintf("%d/%d 个服务在跑", running, len(lines))}
		}
		return map[string]any{"state": "stopped", "detail": fmt.Sprintf("0/%d 在跑", len(lines))}
	}
	if want == "containers" {
		return map[string]any{"state": "unknown",
			"detail": "没有可用的容器面（工程目录或在 compose 文件不在了？）"}
	}
	if want == "local" || (want == "" && form == "local") {
		// v0.56.42：先看登记的后台进程 —— 这比端口探测更"贴身"（也可能是"目录删不掉"的原因）。
		tracked := e.forRoot(root, true)
		note := ""
		if len(tracked) > 0 {
			note = fmt.Sprintf("（%d 个后台进程在跑）", len(tracked))
		}
		ports := registry.KnownPorts(item)
		if len(ports) > 0 {
			att := PortAttribution(item, e.Deps, listeners, parents, nil)
			declared := e.declaredConflicts()
			mine := map[int]bool{}
			for _, port := range att.Mine {
				mine[port] = true
			}
			unknown := map[int]bool{}
			for _, port := range att.Unknown {
				unknown[port] = true
			}
			ambiguous := []int{}
			for _, port := range att.Unknown {
				if len(declared[port]) > 1 {
					ambiguous = append(ambiguous, port)
				}
			}
			alive := []int{}
			for _, port := range ports {
				if mine[port] || unknown[port] {
					alive = append(alive, port)
				}
			}
			if len(att.Others) > 0 {
				first := att.Others[0]
				who := fmt.Sprintf("其它进程（pid=%v）", first["pid"])
				if truthy(first["registered"]) {
					who = fmt.Sprintf("项目「%v」", first["project"])
				}
				port := intOfAny(first["port"])
				detail := fmt.Sprintf("端口 %d 被%s占着 —— **本项目没在跑**"+
					"（两个项目不能同时用同一个端口）", port, who)
				if len(att.Mine) > 0 {
					detail += fmt.Sprintf("；本项目另有端口在跑：%s", joinInts(att.Mine, "/"))
				}
				return map[string]any{"state": "conflict", "detail": detail + note}
			}
			if len(ambiguous) > 0 && len(mine) == 0 {
				port := ambiguous[0]
				names := ownerNames(declared[port])
				return map[string]any{"state": "conflict", "detail": fmt.Sprintf(
					"端口 %d 有响应，但**认不出是不是本项目**在跑；另一个登记项目（%s）也声明了它"+
						" —— 点「看谁占着端口」核对后再决定", port, names) + note}
			}
			if len(alive) > 0 {
				rest := []int{}
				for _, port := range ports {
					if !mine[port] && !unknown[port] {
						rest = append(rest, port)
					}
				}
				more := ""
				if len(rest) > 0 {
					more = fmt.Sprintf("，未响应：%s（只起了一部分？）", joinInts(rest, "/"))
				}
				detail := fmt.Sprintf("127.0.0.1:%d 有响应", alive[0])
				if len(ports) > 1 {
					detail += fmt.Sprintf("（%d/%d 个端口在监听）", len(alive), len(ports))
				}
				return map[string]any{"state": "running", "detail": detail + more + note}
			}
			state := "stopped"
			if len(tracked) > 0 {
				state = "unknown"
			}
			detail := fmt.Sprintf("127.0.0.1:%s 都没响应", joinInts(ports, "/")) + note
			if len(tracked) > 0 {
				detail += "（进程在跑但没监听端口 → 服务可能起了一半）"
			}
			return map[string]any{"state": state, "detail": detail}
		}
		if len(tracked) > 0 {
			return map[string]any{"state": "running",
				"detail": fmt.Sprintf("%d 个后台进程在跑（没记端口，无法探活）", len(tracked))}
		}
		return map[string]any{"state": "unknown",
			"detail": "本地形态且没记端口：请用启动脚本自己确认"}
	}
	return map[string]any{"state": "unknown", "detail": "工程目录不在了？"}
}

// mergeStatusFaces 把「容器面」与「本地面」的状态并成一个。
//
// 新增 `partial`：**一个面在跑、另一个面没在跑**。这是混合形态最常见的现场 ——
// mysql/redis 起来了，后端没起来。`partial` 在界面上是**黄灯（block）不是绿灯**：
// 报"在跑"会让用户去点「打开」，而他打开的是一个后端全死的壳。
func mergeStatusFaces(container, local map[string]any) map[string]any {
	cState := strOf(container["state"])
	lState := strOf(local["state"])
	detail := "容器面：" + strOf(container["detail"]) + "；本地面：" + strOf(local["detail"])
	both := func(want string) bool { return cState == want && lState == want }
	switch {
	case cState == "conflict" || lState == "conflict":
		return map[string]any{"state": "conflict", "detail": detail}
	case both("running"):
		return map[string]any{"state": "running", "detail": detail}
	case both("stopped"):
		return map[string]any{"state": "stopped", "detail": detail}
	case cState == "running" || lState == "running":
		return map[string]any{"state": "partial", "detail": detail}
	}
	return map[string]any{"state": "unknown", "detail": detail}
}

func (e Env) declaredConflicts() map[int][]map[string]any {
	rows, _ := registry.Deployed.Load(e.Home)
	return DeclaredConflicts(rows)
}

// ListWithStatus 给 UI 的列表：登记信息 + **现算状态** + **端口冲突**。
//
// v0.56.47：`start_cmd/start_cmds` 一律返回**归一化后**的命令（界面不必再实现一套去重）。
// v0.56.52：`conflicts` 只做**登记重叠**（纯比较、零子进程）；"现在被谁占着"留给详情抽屉。
func (e Env) ListWithStatus() []any {
	rows, _ := registry.Deployed.Load(e.Home)
	InvalidateTrackedCache() // 一次请求里 N 行共用同一份"谁的端口"映射
	out := []any{}
	for _, row := range rows {
		item := row.Dump()
		cmds := registry.StartCommands(row)
		if len(cmds) > 0 {
			list := make([]any, 0, len(cmds))
			for _, cmd := range cmds {
				list = append(list, pyjson.AsList(cmd))
			}
			item.Set("start_cmds", list)
			item.Set("start_cmd", pyjson.AsList(cmds[0]))
		}
		item.Set("status", e.Status(row, nil, nil))
		item.Set("conflicts", PortConflicts(row, rows, e.Deps, nil, nil, nil))
		out = append(out, item)
	}
	return out
}

// Detail 一条登记的详情（`GET /api/v1/deployed/{item_id}` 的载荷）。
//
// 与 `ListWithStatus` 的分工：列表只做**登记重叠**（`conflicts`，纯比较、零子进程），
// 详情多给一条 `status`（现算）—— 两者都走同一份 `registry.Deployed.Load`。
// 找不到 → `(nil, false)`（HTTP 层翻成 404「没有这个项目：…」）。
//
// `id` 与 `name` **都认**（参考实现的 `dp.get` 就是这么比的）。
func (e Env) Detail(itemID string) (map[string]any, bool) {
	rows, err := registry.Deployed.Load(e.Home)
	if err != nil {
		return nil, false
	}
	key := strings.TrimSpace(itemID)
	var row *registry.Item
	for _, candidate := range rows {
		if candidate.Str("id") == key || candidate.Str("name") == key {
			row = candidate
			break
		}
	}
	if row == nil {
		return nil, false
	}
	return map[string]any{
		"item":      row.Dump(),
		"status":    e.Status(row, nil, nil),
		"conflicts": PortConflicts(row, rows, e.Deps, nil, nil, nil),
	}, true
}

// ── P3 第十三块：写/动作面（`DELETE {id}` 与 `POST {id}/{action}` 的判据层）────────

// Get 按 `id` 或 `name` 找一条登记（`deployed.get(item_id)` 的对位）。
//
// 找不到 → `(nil, false)`（HTTP 层翻成 404「没有这个项目：…」）。
// 与 `Detail` 共用同一套匹配口径（`id` 与 `name` **都认**），只是不现算状态/冲突 ——
// 动作面要的是**行本身**（后续 `Start` / `Stop` / `Purge` 都拿它当入参）。
func (e Env) Get(itemID string) (*registry.Item, bool) {
	rows, err := registry.Deployed.Load(e.Home)
	if err != nil {
		return nil, false
	}
	key := strings.TrimSpace(itemID)
	for _, candidate := range rows {
		if candidate.Str("id") == key || candidate.Str("name") == key {
			return candidate, true
		}
	}
	return nil, false
}

// Remove 摘掉一条登记（`deployed.remove(item_id)`）：**只动登记表，不碰容器/文件**。
//
// 找不到 → `false`（参考实现也是回 `{"ok": False}`，不报错）。
func (e Env) Remove(id string) bool { return e.removeDeployed(id) }

// Action 是 `POST /api/v1/deployed/{item_id}/{action}` 的**判据层**：复刻参考实现路由里
// 那八条 `if action == …` 的**次序**（`start` / `stop` / `down` / `restart` / `logs` /
// `status` / `blockers` / `open`）。
//
// 返回 `(payload, true)` = 认识这个动作；`(nil, false)` = **不认识**（HTTP 层翻成 400
// 「不认识的动作：…」）。注意参考实现的**次序**是：先在路由里查项目（不在 → 404），
// 再逐条认动作 —— 所以"项目不存在 + 动作是拼错的"回的是 **404**（有实测，见
// `_scratch/round_p3_13/refprobe.out`）。
//
// `logs` 的 `tail` 是参考实现的默认值 **80**（`deployed.logs(row, tail=80)`）——
// 路由没给这个参数，别"顺手"改成别的数。
func (e Env) Action(item *registry.Item, action string) (map[string]any, bool) {
	switch action {
	case "start":
		return e.Start(item), true
	case "stop":
		return e.Stop(item), true
	case "down":
		return e.Down(item), true
	case "restart":
		return e.Restart(item), true
	case "logs":
		return e.Logs(item, 80), true
	case "status":
		return e.Status(item, nil, nil), true
	case "blockers":
		// `{"ok": True, "root": row.root, "holders": pr.holders(row.root)}`
		return map[string]any{"ok": true, "root": item.Str("root"),
			"holders": e.holders(item.Str("root"))}, true
	case "open":
		return e.OpenFolder(item), true
	}
	return nil, false
}

// ── 删目录（`fs_clean` 的等价实现）───────────────────────────────────────────

// RemoveBackoff 退避重试：第一次立刻试，然后 0.2 / 0.5 / 1 / 2 秒（覆盖"瞬时占用"）。
var RemoveBackoff = []float64{0.0, 0.2, 0.5, 1.0, 2.0}

// RemoveTree 带退避重试地删掉一个目录，返回 `(是否删掉, 失败原因)`。
//
// 路径不存在 = 已经删掉了（幂等）；每次失败按退避睡一下再试；全部失败 → 把最后一次的错误带上。
// 与 Python `fs_clean.remove_tree` 的**有意差异**：错误类型名是 Go 的（`PathError` 而不是
// `PermissionError`），文案差异见文档 §10.4。
func RemoveTree(root string) (bool, string) {
	if _, err := os.Stat(root); err != nil {
		return true, ""
	}
	last := ""
	for _, delay := range RemoveBackoff {
		if delay > 0 {
			time.Sleep(time.Duration(delay * float64(time.Second)))
		}
		if err := os.RemoveAll(root); err != nil {
			last = fmt.Sprintf("%s: %v", errorTypeName(err), err)
		}
		if _, err := os.Stat(root); err != nil {
			return true, ""
		}
	}
	if last == "" {
		last = "删除失败（原因未知）"
	}
	return false, last
}

// LockHint 把"谁占着这个目录"说成人话（没查到就如实说没查到，不编）—— `fs_clean.lock_hint` 等价。
func LockHint(path string, holders []any) string {
	if len(holders) == 0 {
		return "没查到明显的占用者：可能是杀软/索引器正在扫描、某个容器还挂着这个目录，" +
			"或资源管理器窗口停在里面。等几秒重试；仍不行就注销/重启后再删。"
	}
	lines := []string{}
	for index, raw := range holders {
		if index >= 8 {
			break
		}
		name := strOf(fieldOf(raw, "name"))
		if name == "" {
			name = "?"
		}
		pid := fieldOf(raw, "pid")
		if pid == nil {
			pid = "?"
		}
		why := strOf(fieldOf(raw, "reason"))
		port := ""
		if intOfAny(fieldOf(raw, "port")) != 0 {
			port = fmt.Sprintf(" 端口 %d", intOfAny(fieldOf(raw, "port")))
		}
		tag := ""
		if truthy(fieldOf(raw, "tracked")) {
			tag = "（本次部署启动的）"
		}
		lines = append(lines, fmt.Sprintf("  · %s (pid=%v)%s%s —— %s", name, pid, port, tag, why))
	}
	tail := ""
	if len(holders) > 8 {
		tail = fmt.Sprintf("\n  …还有 %d 个", len(holders)-8)
	}
	return "以下进程还占着这个目录（Windows 不允许删除任何进程的当前目录）：\n" +
		strings.Join(lines, "\n") + tail +
		"\n处理办法：在界面点「停止服务」，任务管理器里结束同名进程，" +
		"或对容器化项目先执行 compose down；完成后重试即可（无需重启）。"
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func expandUser(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(path, "~"), "/"))
		}
	}
	return path
}

// LooksLikeURL 是不是"仓库/网址"（而不是本机目录）——登记表里只许放目录。
func LooksLikeURL(text string) bool {
	lower := strings.ToLower(strings.TrimLeft(text, " \t\n\r\v\f"))
	for _, prefix := range []string{"http://", "https://", "git@", "ssh://", "git://", "file://"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// headChars 按**字符**取前 n 个（Python `s[:n]`）。
func headChars(text string, limit int) string {
	runes := []rune(text)
	if limit < 0 || len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// tailChars 按**字符**取后 n 个（Python `s[-n:]`）。
func tailChars(text string, limit int) string {
	runes := []rune(text)
	if limit <= 0 {
		return ""
	}
	if len(runes) <= limit {
		return text
	}
	return string(runes[len(runes)-limit:])
}

// decodeUTF8Replace 等价 Python `read_text(encoding="utf-8", errors="replace")`。
func decodeUTF8Replace(raw []byte) string {
	var builder strings.Builder
	for len(raw) > 0 {
		r, size := utf8.DecodeRune(raw)
		if r == utf8.RuneError && size <= 1 {
			builder.WriteRune(utf8.RuneError)
			raw = raw[1:]
			continue
		}
		builder.WriteRune(r)
		raw = raw[size:]
	}
	return builder.String()
}

func joinInts(items []int, sep string) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, fmt.Sprintf("%d", item))
	}
	return strings.Join(parts, sep)
}

func ownerNames(owners []map[string]any) string {
	names := make([]string, 0, len(owners))
	for _, owner := range owners {
		names = append(names, strOf(owner["name"]))
	}
	return strings.Join(names, "、")
}

func intOfAny(value any) int {
	if number, ok := registry.AsInt(value); ok {
		return number
	}
	return 0
}

// stopResultJSON 把 `procs.StopResult` 摊成与参考实现同形的普通对象（键名即 json tag，
// 列表一定是数组而不是 null —— 界面上"0 个"与"没有这一项"不是一回事）。
func stopResultJSON(result procs.StopResult) map[string]any {
	return map[string]any{
		"ok": result.OK, "stopped": emptyIfNil(result.Stopped), "exited": emptyIfNil(result.Exited),
		"reused": emptyIfNil(result.Reused), "failed": emptyIfNil(result.Failed),
		"count": result.Count,
	}
}

func emptyIfNil(items []any) []any {
	if items == nil {
		return []any{}
	}
	return items
}

// fieldOf 从"行对象"里取一个字段（`map[string]any` 与保序 `*pyjson.Object` 都认 ——
// 金标把注入的 procs 结果原样当对象传进来，生产侧是 map）。
func fieldOf(raw any, key string) any {
	switch x := raw.(type) {
	case map[string]any:
		return x[key]
	case *pyjson.Object:
		value, _ := x.Get(key)
		return value
	}
	return nil
}

// sortStringsDesc 按修改时间倒序（`_bg_log_path` 的 glob 兜底要用）。
func sortByModTimeDesc(paths []string) []string {
	type entry struct {
		path string
		at   time.Time
	}
	rows := make([]entry, 0, len(paths))
	for _, path := range paths {
		at := time.Time{}
		if info, err := os.Stat(path); err == nil {
			at = info.ModTime()
		}
		rows = append(rows, entry{path: path, at: at})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].at.After(rows[j].at) })
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.path)
	}
	return out
}
