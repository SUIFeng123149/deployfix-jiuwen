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

// Runner 跑一个前台命令（compose 那些）：返回 `(退出码, 输出)`。
//
// 退出码与 Python `_run` 的约定一致：`-1` 找不到命令、`-2` 超时、`-3` 其它 OSError、其余是真实退出码。
type Runner func(argv []string, cwd string, timeout time.Duration) (int, string)

// Spawner 后台起一个本地服务：返回 `(ok, message, pid)`（`ok=false` 时 pid 可为 0）。
type Spawner func(argv []string, cwd string, item *registry.Item) (bool, string, int)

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

	Run        Runner
	RunWithEnv func(argv []string, cwd string, env map[string]string,
		timeout time.Duration) (int, string)
	EnvOf func() map[string]string
	// ComposeDiscovery / ComposeProfiles 见 composeprofile.go（M2 · A5/A6 的可空缝）。
	ComposeDiscovery ComposeDiscovery
	ComposeProfiles  ComposeProfiles
	Spawn            Spawner
	Opener           Opener
	Probe            Probe
	ComposeArgv      func(entry string) []string
	ForRootFn        func(root string, aliveOnly bool) []*registry.Item
	StopProj         func(root string) procs.StopResult
	HoldersFn        func(root string) []any
	RecordFn         func(pid int, root, cwd string, argv []string, sessionID, sessionDir string,
		port int, label, logPath string) *registry.Item
	RemoveTreeFn     func(root string) (bool, string)
	CommandsFn       Commands
	SaveFn           func(items []*registry.Item) error
	PersistLifecycle bool
	StartFn          Starter
	// AppDir 数据目录（`deploy-logs`/`sessions` 都在它下面）。
	AppDir       string
	ProbeSeconds *float64
	Stamp        func() float64
	Suffix       func() string
	Monotonic    func() float64
	Sleep        func(seconds float64)
	PIDAlive     func(pid int) bool
	ProcCommand  func(pid int) string
	ProcAlive    func(pid int) bool
	ProcKill     func(pid int, force, tree bool) bool
}

// SystemEnv 生产用 Env。
func SystemEnv(home string) Env {
	env := Env{Deps: System(home), AppDir: home, PersistLifecycle: true}
	env.Stamp = func() float64 { return float64(time.Now().UnixNano()) / 1e9 }
	env.Suffix = randomSuffix
	env.Monotonic = func() float64 { return float64(time.Now().UnixNano()) / 1e9 }
	env.Sleep = func(seconds float64) { time.Sleep(time.Duration(seconds * float64(time.Second))) }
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

var ComposeCandidates = [][]string{
	{"docker", "compose"},
	{"docker-compose"},
	{"podman", "compose"},
	{"nerdctl", "compose"},
}

// FallbackCompose 未探测到时回落的默认命令（Python `DEFAULT_COMPOSE`）。
var FallbackCompose = []string{"docker", "compose"}

var LegacyCompose = []string{"docker-compose"}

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
	return e.composeArgvOf(entry, entry != "" && fileExists(entry))
}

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

func (e Env) Status(item *registry.Item, listeners []Listener, parents map[int]int) map[string]any {
	if payload, handled := e.backendStatus(item); handled {
		return payload
	}
	if payload, handled := e.dockerfileFaceStatus(item); handled {
		return payload
	}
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
		if preview, ok := sandboxPreviewURL(item.Str("url")); ok {
			probe := e.URLProbe
			if probe == nil {
				probe = sandboxPreviewReachable
			}
			if probe(preview) {
				return map[string]any{"state": "running",
					"detail": fmt.Sprintf("沙箱预览地址可达：%s", preview)}
			}
			return map[string]any{"state": "unknown",
				"detail": fmt.Sprintf("沙箱预览地址暂不可达：%s（沙箱服务，不能用宿主机 127.0.0.1 判断）", preview)}
		}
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

func (e Env) Remove(id string) bool { return e.removeDeployed(id) }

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

var RemoveBackoff = []float64{0.0, 0.2, 0.5, 1.0, 2.0}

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

func LooksLikeURL(text string) bool {
	lower := strings.ToLower(strings.TrimLeft(text, " \t\n\r\v\f"))
	for _, prefix := range []string{"http://", "https://", "git@", "ssh://", "git://", "file://"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func headChars(text string, limit int) string {
	runes := []rune(text)
	if limit < 0 || len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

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
