package deployed_test

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/deployed"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/procs"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
)

// 状态与启停金标（P1 第五包）。
//
// 这一层把三个用户报过的真机问题钉住：v0.56.43「启动/停止/日志/打开目录按钮完全失效」、
// v0.56.46「点启动只拉起前端」、v0.56.47「点启动报 ✗ 但其实起来了」。
//
// **注入点全部来自金标数据**：compose 探测表、`run`/`spawn` 的执行器与调用记录、文件管理器、
// `procs.stop_project`/`holders`、`fs_clean.remove_tree`、会话命令、以及后台起进程的三个边界
// （假 child + 固定时钟 + 固定 uuid 后缀）。于是"真机才能看到"的那几条路在 Linux 上也能逐条对账；
// 真机三场景（起 A→B 报冲突 / 已跑不重复起 / 手工占用不误报）留到 P1 出口。
func TestGoldenDeployedActions(t *testing.T) {
	cases, expected, err := golden.Load("deployed")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}

	t.Run("compose", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "compose"))
		for _, raw := range golden.Arr(cases, "compose_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			table := golden.Obj(golden.Value(c, "probe"))
			raise := golden.Bool(c, "raise")
			env := deployed.Env{}
			env.Probe = func(argv []string, timeout time.Duration) (int, string, error) {
				if raise {
					return 0, "", errors.New("探测本身出错（模拟）")
				}
				entry, _ := golden.Value(table, strings.Join(argv, " ")).([]any)
				if entry == nil {
					return -1, "", nil
				}
				return intOf(entry[0]), "", nil
			}
			compareJSON(t, id, stringsToAnyStrings(env.ComposeCommand("")),
				golden.Value(want, id))
		}
	})

	t.Run("actions", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "actions"))
		for _, raw := range golden.Arr(cases, "action_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				home := t.TempDir()
				prepared := golden.Obj(deepSubst(c, home))
				installRegistryFrom(t, home, prepared)
				makeCaseDirs(t, prepared, home)
				writeCaseFiles(t, prepared, home)
				// 两个模块级缓存（"谁的端口"与监听表快照）跨用例共享 —— 每个用例开头都清一次。
				deployed.InvalidateTrackedCache()
				deployed.InvalidateListenerCache()
				env, cap := envFor(t, home, prepared)
				rows, _ := registry.Deployed.Load(home)
				item := findItem(rows, golden.Str(golden.Obj(golden.Value(prepared, "args")), "item_id"))
				got := runActionCase(t, prepared, env, cap, item, home)
				compareJSON(t, id, maskHome(got, home), golden.Value(want, id))
			})
		}
	})
}

// ── 单条用例的执行 ───────────────────────────────────────────────────────────

func runActionCase(t *testing.T, c *pyjson.Object, env deployed.Env, cap *actionCapture,
	item *registry.Item, home string) any {
	t.Helper()
	args := golden.Obj(golden.Value(c, "args"))
	if args == nil {
		args = pyjson.NewObject()
	}
	inject := golden.Obj(golden.Value(c, "inject"))
	if inject == nil {
		inject = pyjson.NewObject()
	}
	fn := golden.Str(c, "fn")
	out := map[string]any{}
	switch fn {
	case "status":
		var listeners []deployed.Listener
		if golden.Bool(args, "with_listeners") {
			listeners = listenersFrom(golden.Obj(golden.Value(c, "facts")))
		}
		out["result"] = env.Status(item, listeners, nil)
	case "list":
		out["result"] = env.ListWithStatus()
	case "start":
		out["result"] = env.Start(item)
	case "stop":
		out["result"] = env.Stop(item)
	case "down":
		out["result"] = env.Down(item)
	case "purge":
		out["result"] = env.Purge(item, !golden.Has(args, "delete_files") || golden.Bool(args, "delete_files"))
		out["remaining"] = remainingIDs(env)
	case "restart":
		out["result"] = env.Restart(item)
	case "logs":
		out["result"] = env.Logs(item, int(golden.Int(args, "tail")))
	case "open_folder":
		out["result"] = env.OpenFolder(item)
	case "open_path":
		out["result"] = env.OpenPath(golden.Str(args, "path"))
	case "stop_holders":
		out["result"] = env.StopHolders(item, substList(golden.Value(args, "targets"), home))
	case "spawn":
		argv := substStrings(golden.Value(args, "argv"), home)
		cwd := item.Str("start_cwd")
		if cwd == "" {
			cwd = item.Str("root")
		}
		ok, message, pid := env.SpawnBackground(argv, cwd, item)
		out["result"] = []any{ok, message, pid}
		out["recorded"] = cap.records
	case "procs_message":
		out["result"] = deployed.ProcsMessage(golden.Str(args, "prefix"),
			stopResultFrom(golden.Obj(golden.Value(args, "result"))))
	case "session_open":
		out["result"] = deployed.SessionOpenCommands(golden.Str(args, "session_id"), env)
	case "refresh_start":
		out["result"] = env.RefreshStartCommands(item)
		out["stored"] = storedStart(env, item)
		out["save_calls"] = cap.saveCalls
	default:
		t.Fatalf("未知 fn：%s", fn)
	}
	if golden.Has(inject, "run") {
		out["run_calls"] = cap.runCalls
	}
	if golden.Has(inject, "spawn") {
		out["spawn_calls"] = cap.spawnCalls
	}
	return out
}

func storedStart(env deployed.Env, item *registry.Item) map[string]any {
	rows, _ := registry.Deployed.Load(env.Home)
	row := findItem(rows, item.Str("id"))
	if row == nil {
		return map[string]any{"start_cmd": []any{}, "start_cmds": []any{}}
	}
	return map[string]any{
		"start_cmd":  stringsToAnyStrings(row.StrList("start_cmd")),
		"start_cmds": commandsToAny(row.StrLists("start_cmds")),
	}
}

func remainingIDs(env deployed.Env) []any {
	rows, _ := registry.Deployed.Load(env.Home)
	out := []any{}
	for _, row := range rows {
		out = append(out, row.Str("id"))
	}
	return out
}

// ── 注入点的装配 ─────────────────────────────────────────────────────────────

type actionCapture struct {
	runCalls   []any
	spawnCalls []any
	records    []any
	saveCalls  int
}

type fakeChild struct {
	pid    int
	exited bool
	code   int
}

func (c *fakeChild) PID() int          { return c.pid }
func (c *fakeChild) Poll() (int, bool) { return c.code, c.exited }

func envFor(t *testing.T, home string, c *pyjson.Object) (deployed.Env, *actionCapture) {
	t.Helper()
	facts := golden.Obj(golden.Value(c, "facts"))
	if facts == nil {
		facts = pyjson.NewObject()
	}
	env := deployed.Env{
		Deps: depsFor(home, facts), AppDir: home,
	}
	cap := &actionCapture{runCalls: []any{}, spawnCalls: []any{}, records: []any{}}
	inject := golden.Obj(golden.Value(c, "inject"))
	if inject == nil {
		inject = pyjson.NewObject()
	}

	if argv := golden.Arr(inject, "compose_argv"); argv != nil {
		list := stringsToAnyStrings(substStrings(argv, home))
		env.ComposeArgv = func(entry string) []string {
			out := make([]string, 0, len(list))
			for _, raw := range list {
				out = append(out, raw.(string))
			}
			return out
		}
	}
	if spec := golden.Obj(golden.Value(inject, "run")); spec != nil {
		code := int(golden.Int(spec, "code"))
		text := golden.Str(spec, "out")
		env.Run = func(argv []string, cwd string, timeout time.Duration) (int, string) {
			cap.runCalls = append(cap.runCalls, map[string]any{
				"argv": stringsToAnyStrings(argv), "cwd": cwd, "timeout": int(timeout / time.Second)})
			return code, text
		}
	}
	if queue := golden.Arr(inject, "spawn"); queue != nil {
		pending := queue
		env.Spawn = func(argv []string, cwd string, item *registry.Item) (bool, string, int) {
			cap.spawnCalls = append(cap.spawnCalls, map[string]any{
				"argv": stringsToAnyStrings(argv), "cwd": cwd})
			if len(pending) == 0 {
				t.Fatalf("spawn 注入用完了（金标用例给的条数少于实际调用次数）")
			}
			entry := golden.Obj(pending[0])
			pending = pending[1:]
			return golden.Bool(entry, "ok"), golden.Str(entry, "message"), int(golden.Int(entry, "pid"))
		}
	}
	if spec := golden.Obj(golden.Value(inject, "opener")); spec != nil {
		ok := golden.Bool(spec, "ok")
		message := substText(golden.Str(spec, "message"), home)
		env.Opener = func(path string) (bool, string) { return ok, message }
	}
	if spec := golden.Obj(golden.Value(inject, "stop_project")); spec != nil {
		result := stopResultFrom(spec)
		env.StopProj = func(root string) procs.StopResult { return result }
	}
	if holders := golden.Arr(inject, "holders"); holders != nil {
		rows := holders
		env.HoldersFn = func(root string) []any { return rows }
	}
	if spec := golden.Obj(golden.Value(inject, "remove_tree")); spec != nil {
		ok := golden.Bool(spec, "ok")
		why := golden.Str(spec, "why")
		env.RemoveTreeFn = func(root string) (bool, string) { return ok, why }
	}
	if spec := golden.Obj(golden.Value(inject, "winhost")); spec != nil {
		alive := map[int]bool{}
		for _, raw := range golden.Arr(spec, "alive") {
			alive[intOf(raw)] = true
		}
		cmdlines := map[int]string{}
		if table := golden.Obj(golden.Value(spec, "cmdline")); table != nil {
			for _, field := range table.Fields() {
				cmdlines[intOf(field.Key)] = mustString(field.Value)
			}
		}
		killable := map[int]bool{}
		for _, raw := range golden.Arr(spec, "kill") {
			killable[intOf(raw)] = true
		}
		removes := golden.Bool(spec, "kill_removes")
		env.ProcAlive = func(pid int) bool { return alive[pid] }
		env.ProcCommand = func(pid int) string { return cmdlines[pid] }
		env.ProcKill = func(pid int, force, tree bool) bool {
			if !killable[pid] {
				return false
			}
			if removes {
				delete(alive, pid)
			}
			return true
		}
	}
	if golden.Bool(inject, "store_error") {
		env.CommandsFn = func(sessionID string) ([]map[string]any, error) {
			return nil, errors.New("读不到会话库（模拟）")
		}
	} else if list := golden.Arr(inject, "commands"); list != nil {
		rows := make([]map[string]any, 0, len(list))
		for _, raw := range list {
			entry := golden.Obj(raw)
			row := map[string]any{}
			for _, field := range entry.Fields() {
				row[field.Key] = field.Value
			}
			rows = append(rows, row)
		}
		env.CommandsFn = func(sessionID string) ([]map[string]any, error) { return rows, nil }
	}
	if golden.Has(inject, "popen_alive") || golden.Has(inject, "popen_exit") ||
		golden.Has(inject, "popen_error") {
		env.ProbeSeconds = floatPtr(0)
		env.Stamp = func() float64 { return 1111111111.0 }
		env.Suffix = func() string { return "deadbe" }
		env.Monotonic = func() float64 { return 1.0 }
		env.Sleep = func(seconds float64) {}
		if golden.Bool(inject, "popen_error") {
			env.StartFn = func(argv []string, opts proc.Options, out io.Writer) (deployed.Child, error) {
				return nil, &deployed.StartFailure{Kind: "FileNotFoundError",
					Msg: "[Errno 2] No such file or directory"}
			}
		} else {
			aliveFlag := golden.Bool(inject, "popen_alive")
			code := int(golden.Int(inject, "popen_exit"))
			if code == 0 {
				code = 3
			}
			env.StartFn = func(argv []string, opts proc.Options, out io.Writer) (deployed.Child, error) {
				return &fakeChild{pid: 111, exited: !aliveFlag, code: code}, nil
			}
			env.PIDAlive = func(pid int) bool { return aliveFlag }
		}
	}
	// 登记表写盘计数（`refresh_start` 要证明"幂等时不写盘"）。
	env.SaveFn = func(items []*registry.Item) error {
		cap.saveCalls++
		return registry.Deployed.Save(home, items, "2026-09-19T00:00:00Z")
	}
	if golden.Has(inject, "popen_alive") || golden.Has(inject, "popen_exit") ||
		golden.Has(inject, "popen_error") {
		env.RecordFn = func(pid int, root, cwd string, argv []string, sessionID, sessionDir string,
			port int, label, logPath string) *registry.Item {
			cap.records = append(cap.records, map[string]any{
				"pid": pid, "root": root, "cwd": cwd, "argv": stringsToAnyStrings(argv),
				"session_dir": sessionDir, "port": port, "label": label,
				"session_id": sessionID, "log_path": logPath})
			return nil
		}
	}
	return env, cap
}

func stopResultFrom(obj *pyjson.Object) procs.StopResult {
	if obj == nil {
		return procs.StopResult{Stopped: []any{}, Exited: []any{}, Reused: []any{}, Failed: []any{}}
	}
	result := procs.StopResult{
		OK:      golden.Bool(obj, "ok"),
		Count:   int(golden.Int(obj, "count")),
		Stopped: arrOrEmpty(obj, "stopped"),
		Exited:  arrOrEmpty(obj, "exited"),
		Reused:  arrOrEmpty(obj, "reused"),
		Failed:  arrOrEmpty(obj, "failed"),
	}
	return result
}

func arrOrEmpty(obj *pyjson.Object, key string) []any {
	if items := golden.Arr(obj, key); items != nil {
		return items
	}
	return []any{}
}

// ── 用例目录与文件 ───────────────────────────────────────────────────────────

func installRegistryFrom(t *testing.T, home string, c *pyjson.Object) {
	t.Helper()
	deployedItems := []*registry.Item{}
	for _, raw := range golden.Arr(c, "deployed") {
		deployedItems = append(deployedItems, itemFromAny(registry.Deployed, raw))
	}
	if err := registry.Deployed.Save(home, deployedItems, "2026-09-19T00:00:00Z"); err != nil {
		t.Fatalf("写 deployed.json 失败：%v", err)
	}
	procItems := []*registry.Item{}
	for _, raw := range golden.Arr(c, "procs") {
		procItems = append(procItems, itemFromAny(registry.Procs, raw))
	}
	if err := registry.Procs.Save(home, procItems, "2026-09-19T00:00:00Z"); err != nil {
		t.Fatalf("写 procs.json 失败：%v", err)
	}
}

func itemFromAny(kind registry.Kind, raw any) *registry.Item {
	obj := golden.Obj(raw)
	item := registry.NewItem(kind)
	if obj == nil {
		return item
	}
	for _, field := range obj.Fields() {
		item.Set(field.Key, field.Value)
	}
	return item
}

// makeCaseDirs 把用例里"应该存在"的目录建出来（与 regen 的 `make_dirs` 同一套规则）。
func makeCaseDirs(t *testing.T, c *pyjson.Object, home string) {
	t.Helper()
	missing := map[string]bool{}
	for _, raw := range golden.Arr(c, "missing_dirs") {
		if text, ok := raw.(string); ok {
			missing[text] = true
		}
	}
	wanted := []string{}
	for _, raw := range golden.Arr(c, "deployed") {
		row := golden.Obj(raw)
		if row == nil {
			continue
		}
		for _, key := range []string{"root", "start_cwd"} {
			if value := golden.Str(row, key); strings.HasPrefix(value, home) {
				wanted = append(wanted, value)
			}
		}
	}
	if args := golden.Obj(golden.Value(c, "args")); args != nil {
		if path := golden.Str(args, "path"); strings.HasPrefix(path, home) {
			wanted = append(wanted, path)
		}
	}
	for _, path := range wanted {
		if missing[path] {
			continue
		}
		if err := os.MkdirAll(path, 0o777); err != nil {
			t.Fatalf("建目录失败：%v", err)
		}
	}
}

func writeCaseFiles(t *testing.T, c *pyjson.Object, home string) {
	t.Helper()
	files := golden.Obj(golden.Value(c, "files"))
	if files == nil {
		return
	}
	for _, field := range files.Fields() {
		body, _ := field.Value.(string)
		if err := os.MkdirAll(filepathDir(field.Key), 0o777); err != nil {
			t.Fatalf("建父目录失败 %s：%v", field.Key, err)
		}
		if err := os.WriteFile(field.Key, []byte(body), 0o644); err != nil {
			t.Fatalf("写文件失败 %s：%v", field.Key, err)
		}
	}
}

func filepathDir(path string) string {
	index := strings.LastIndexAny(path, "/\\")
	if index < 0 {
		return "."
	}
	return path[:index]
}

// ── 占位符 / 掩码 ────────────────────────────────────────────────────────────

// deepSubst 把 case 里的 `<HOME>` 换成真实临时目录（**返回新对象，不改金标原件**）。
func deepSubst(value any, home string) any {
	switch x := value.(type) {
	case string:
		return strings.ReplaceAll(x, "<HOME>", home)
	case []any:
		out := make([]any, 0, len(x))
		for _, item := range x {
			out = append(out, deepSubst(item, home))
		}
		return out
	case *pyjson.Object:
		out := pyjson.NewObject()
		for _, field := range x.Fields() {
			// 键也要替换：`files` 的键就是路径本身（`<HOME>/web/docker-compose.yml`）
			out.Set(strings.ReplaceAll(field.Key, "<HOME>", home), deepSubst(field.Value, home))
		}
		return out
	}
	return value
}

func substText(text, home string) string {
	return strings.ReplaceAll(text, "<HOME>", home)
}

func substList(value any, home string) []any {
	items, _ := deepSubst(value, home).([]any)
	if items == nil {
		return []any{}
	}
	return items
}

func substStrings(value any, home string) []string {
	items, _ := deepSubst(value, home).([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

// maskHome 把结果里的临时目录换回 `<TMP>`（与 regen 的 `mask` 同一套）。
func maskHome(value any, home string) any {
	switch x := value.(type) {
	case string:
		return strings.ReplaceAll(x, home, "<TMP>")
	case []any:
		out := make([]any, 0, len(x))
		for _, item := range x {
			out = append(out, maskHome(item, home))
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for key, item := range x {
			out[key] = maskHome(item, home)
		}
		return out
	case []map[string]any:
		out := make([]any, 0, len(x))
		for _, item := range x {
			out = append(out, maskHome(item, home))
		}
		return out
	case []int:
		return x
	case []string:
		out := make([]any, 0, len(x))
		for _, item := range x {
			out = append(out, strings.ReplaceAll(item, home, "<TMP>"))
		}
		return out
	case *pyjson.Object:
		out := pyjson.NewObject()
		for _, field := range x.Fields() {
			out.Set(field.Key, maskHome(field.Value, home))
		}
		return out
	}
	return value
}

func stringsToAnyStrings(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func floatPtr(value float64) *float64 { return &value }

func commandsToAny(cmds [][]string) []any {
	out := make([]any, 0, len(cmds))
	for _, cmd := range cmds {
		out = append(out, stringsToAnyStrings(cmd))
	}
	return out
}
