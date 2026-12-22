package deployed_test

import (
	"os"
	"path/filepath"
	"testing"

	"deployfix/src/internal/deployed"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/procs"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
)

// 已部署项目登记 + 端口归属与冲突金标（P1 第三包）。
//
// 三件用户报过的真机问题在这里钉住：v0.56.52 的"两个项目端口重合要在列表页就看见"、
// v0.56.53 的"起了 test，test2 也显示运行中"（端口归属 mine/others/unknown）、
// v0.56.47 的"模型直接 taskkill 掉另一个已登记项目的服务"（占用者归属三层判据 + 不许静默 kill）。
// 平台与探测（监听表/父链/命令行/端口是否有人应）全部注入 → Linux 上也能逐条对账。
func TestGoldenDeployed(t *testing.T) {
	cases, expected, err := golden.Load("deployed")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}

	t.Run("parse_ss", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "parse_ss"))
		for _, raw := range golden.Arr(cases, "parse_ss_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := listenersToAny(deployed.ParseSSListeners(golden.Str(c, "text")))
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("registry", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "registry"))
		for _, raw := range golden.Arr(cases, "registry_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				home := t.TempDir()
				installRegistry(t, home, c)
				deps := depsFor(home, golden.Obj(golden.Value(c, "facts")))
				args := golden.Obj(golden.Value(c, "args"))
				// 两个模块级缓存（"谁的端口"与监听表快照）在**同一个进程**里跨用例共享 ——
				// 金标要求每个用例独立，所以每条用例开头都清一次（Python 侧 regen 直接注入，
				// 没有缓存这回事）。
				deployed.InvalidateTrackedCache()
				deployed.InvalidateListenerCache()
				var listeners []deployed.Listener
				fn := golden.Str(c, "fn")
				if golden.Bool(args, "with_listeners") || fn == "owners" || fn == "conflict_report" {
					// 与 regen 一一对应：owners/报告用例显式给监听表；attribution/conflicts 看参数
					listeners = listenersFrom(golden.Obj(golden.Value(c, "facts")))
				}
				rows, _ := registry.Deployed.Load(home)
				item := findItem(rows, golden.Str(args, "item_id"))
				compareJSON(t, id, runCase(c, deps, rows, item, listeners, home),
					golden.Value(want, id))
			})
		}
	})

	// P3 第十一块：`register`（**写面**）—— 见 regen.py 那一组的文件头注释。
	// 走**真** `registry.Deployed.Load/Save`（临时 HOME），只注入 `NewRowID` / `Now`。
	t.Run("register", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "register"))
		for _, raw := range golden.Arr(cases, "register_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				home := t.TempDir()
				seedRegisterRegistry(t, home, c)
				compareJSON(t, id, runRegisterCase(t, c, home), golden.Value(want, id))
			})
		}
	})
}

// seedRegisterRegistry 按 case 的 `initial` 预置 `deployed.json`（临时 HOME，**不碰真 home**）：
//   - 缺席 / null → 文件不存在（空表）；
//   - `"broken"`  → 坏 JSON（`load()` 必须降级成空表，不是抛）；
//   - `"bare_list"` → 老格式的**裸列表**（不是 `{"schema":1,…}` 信封）也认；
//   - 列表        → 正常信封（用**生产的** `Save` 写，与 regen 的 `D.save` 同源）。
func seedRegisterRegistry(t *testing.T, home string, c *pyjson.Object) {
	t.Helper()
	initial, present := c.Get("initial")
	if text, ok := initial.(string); ok {
		switch text {
		case "broken":
			writeRawRegistry(t, home, "{ 这不是 JSON")
			return
		case "bare_list":
			rows := []any{}
			for _, raw := range golden.Arr(c, "rows") {
				rows = append(rows, raw)
			}
			encoded, err := pyjson.Serialize(rows)
			if err != nil {
				t.Fatalf("序列化裸列表失败：%v", err)
			}
			writeRawRegistry(t, home, encoded)
			return
		}
	}
	if !present || initial == nil {
		return // t.TempDir() 本来就是空的
	}
	items := []*registry.Item{}
	for _, raw := range golden.Arr(c, "initial") {
		items = append(items, itemFrom(registry.Deployed, golden.Obj(raw)))
	}
	if err := registry.Deployed.Save(home, items, "2000-01-01T00:00:00Z"); err != nil {
		t.Fatalf("预置 deployed.json 失败：%v", err)
	}
}

func writeRawRegistry(t *testing.T, home string, text string) {
	t.Helper()
	path := registry.Deployed.Path(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("建数据目录失败：%v", err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatalf("写 deployed.json 失败：%v", err)
	}
}

// runRegisterCase 逐次调 `deployed.Register`，把 `{ok,row}` / `{ok:false,error,message}`
// 与**最终整张表**一起交回去比 —— 与 regen.py 的 `register_case` 一一对应。
func runRegisterCase(t *testing.T, c *pyjson.Object, home string) *pyjson.Object {
	t.Helper()
	ids := []string{}
	for _, raw := range golden.Arr(c, "ids") {
		ids = append(ids, mustString(raw))
	}
	stamps := []string{}
	for _, raw := range golden.Arr(c, "stamps") {
		stamps = append(stamps, mustString(raw))
	}
	deps := deployed.RegisterSystem(home)
	// `ExpandUser` **保持生产实现**（真实 `os.UserHomeDir`）—— 用例里的 root 全是字面量，
	// 没有 `~`，所以这一条不进契约；反过来假掉它会让"`~` 展开"这条判据没人管。
	deps.NewRowID = func() string {
		if len(ids) == 0 {
			return "d0000000000" // 与 regen 的 `"0" * 32` 兜底同形
		}
		next := ids[0]
		ids = ids[1:]
		return "d" + next
	}
	deps.Now = func() string {
		if len(stamps) == 0 {
			return "2000-01-01T00:00:00Z" // 与 regen 的 `fake_now` 兜底同一句
		}
		next := stamps[0]
		stamps = stamps[1:]
		return next
	}
	calls := []any{}
	for _, raw := range golden.Arr(c, "calls") {
		opts := registerOptionsFrom(golden.Obj(raw))
		row, err := deployed.Register(deps, opts)
		if err != nil {
			// 异常分支只冻类名（掩码成 `<EXC>`）+ **逐字文案**（那句"root 必须是本机目录…"
			// 是用户看得见的），与 regen 的口径一致。
			calls = append(calls, pyjson.NewObjectFrom(
				pyjson.F("ok", false),
				pyjson.F("error", "<EXC>"),
				pyjson.F("message", err.Error())))
			continue
		}
		calls = append(calls, pyjson.NewObjectFrom(
			pyjson.F("ok", true), pyjson.F("row", row.Dump())))
	}
	table := []any{}
	rows, _ := registry.Deployed.Load(home)
	for _, row := range rows {
		table = append(table, row.Dump())
	}
	return pyjson.NewObjectFrom(pyjson.F("calls", calls), pyjson.F("table", table))
}

// registerOptionsFrom 把用例里的 Python 关键字参数映射成 `RegisterOptions`。
//
// **`form` 与 `last_result` 要补 Python 的默认值**（`"compose"` / `"ok"`）—— Go 的零值
// 不是 Python 的默认值（`DeployedFields` 那一课，`internal/registry` 的注释写着）。
func registerOptionsFrom(obj *pyjson.Object) deployed.RegisterOptions {
	opts := deployed.RegisterOptions{Form: "compose", LastResult: "ok"}
	if obj == nil {
		return opts
	}
	opts.Root = stringField(obj, "root")
	opts.Name = stringField(obj, "name")
	if value, ok := obj.Get("form"); ok {
		opts.Form = mustString(value)
	}
	opts.Entry = stringField(obj, "entry")
	opts.Port = intOfField(obj, "port")
	opts.URL = stringField(obj, "url")
	opts.Images = stringsFrom(obj, "images")
	opts.Source = stringField(obj, "source")
	opts.Commit = stringField(obj, "commit")
	opts.SessionID = stringField(obj, "session_id")
	opts.Target = stringField(obj, "target")
	if value, ok := obj.Get("last_result"); ok {
		opts.LastResult = mustString(value)
	}
	opts.LastMessage = stringField(obj, "last_message")
	opts.StartCmd = stringsFrom(obj, "start_cmd")
	opts.StartCwd = stringField(obj, "start_cwd")
	opts.LogHint = stringField(obj, "log_hint")
	opts.StartCmds = stringListsFrom(obj, "start_cmds")
	opts.Ports = intsFrom(obj, "ports")
	if raw := golden.Arr(obj, "env_patches"); raw != nil {
		opts.EnvPatches = append([]any{}, raw...)
	}
	return opts
}

func stringField(obj *pyjson.Object, key string) string {
	value, ok := obj.Get(key)
	if !ok {
		return ""
	}
	text, _ := value.(string)
	return text
}

func intOfField(obj *pyjson.Object, key string) int {
	value, ok := obj.Get(key)
	if !ok {
		return 0
	}
	return intOf(value)
}

func stringsFrom(obj *pyjson.Object, key string) []string {
	out := []string{}
	for _, raw := range golden.Arr(obj, key) {
		out = append(out, mustString(raw))
	}
	return out
}

func intsFrom(obj *pyjson.Object, key string) []int {
	out := []int{}
	for _, raw := range golden.Arr(obj, key) {
		out = append(out, intOf(raw))
	}
	return out
}

func stringListsFrom(obj *pyjson.Object, key string) [][]string {
	out := [][]string{}
	value, ok := obj.Get(key)
	if !ok || value == nil {
		return out
	}
	items, ok := value.([]any)
	if !ok {
		return out
	}
	for _, raw := range items {
		row := []string{}
		if inner, ok := raw.([]any); ok {
			for _, item := range inner {
				row = append(row, mustString(item))
			}
		}
		out = append(out, row)
	}
	return out
}

// runCase 按金标里的 fn 名分派（与 regen 一一对应）。
func runCase(c *pyjson.Object, deps deployed.Deps, rows []*registry.Item, item *registry.Item,
	listeners []deployed.Listener, home string) any {
	args := golden.Obj(golden.Value(c, "args"))
	switch golden.Str(c, "fn") {
	case "declared_conflicts":
		return conflictsToAny(deployed.DeclaredConflicts(rows))
	case "attribution":
		result := deployed.PortAttribution(item, deps, listeners, nil, nil)
		return map[string]any{
			"mine": result.Mine, "others": result.Others, "unknown": result.Unknown,
			"listening": listeningToAny(result.Listening), "parents": parentsToAny(result.Parents),
		}
	case "conflicts":
		return deployed.PortConflicts(item, rows, deps, listeners, nil, nil)
	case "owners":
		return deployed.PortOwners(int(golden.Int(args, "port")), deps, listeners, nil)
	case "conflict_report":
		return deployed.PortConflictReport(int(golden.Int(args, "port")), deps, listeners, nil)
	case "tracked":
		info := deployed.TrackedProcesses(deps, 0, false)
		ports := map[string]any{}
		for root, list := range info.Ports {
			ports[root] = intsToAny(list)
		}
		pids := map[string]any{}
		for pid, root := range info.PIDs {
			pids[itoa(pid)] = root
		}
		return map[string]any{"ports": ports, "pids": pids}
	}
	panic("未知 fn：" + golden.Str(c, "fn"))
}

// depsFor 用金标 facts 造注入版 Deps（监听表/父链/命令行/端口是否有人应）。
func depsFor(home string, facts *pyjson.Object) deployed.Deps {
	alive := map[int]bool{}
	for _, item := range golden.Arr(facts, "alive") {
		alive[intOf(item)] = true
	}
	cmdlines := map[int]string{}
	if table := golden.Obj(golden.Value(facts, "cmdline")); table != nil {
		for _, f := range table.Fields() {
			cmdlines[intOf(f.Key)] = mustString(f.Value)
		}
	}
	parents := map[int]int{}
	if table := golden.Obj(golden.Value(facts, "parents")); table != nil {
		for _, f := range table.Fields() {
			parents[intOf(f.Key)] = intOf(f.Value)
		}
	}
	open := map[int]bool{}
	for _, item := range golden.Arr(facts, "open") {
		open[intOf(item)] = true
	}
	listeners := listenersFrom(facts)
	return deployed.Deps{
		Home: home,
		ProcDeps: procs.Deps{
			Alive:   func(pid int) bool { return alive[pid] },
			Command: func(pid int) string { return cmdlines[pid] },
			Created: func(int) (float64, bool) { return 0, false },
		},
		Listeners: func() []deployed.Listener { return append([]deployed.Listener{}, listeners...) },
		Parents:   parents,
		Cmdline:   func(pid int) string { return cmdlines[pid] },
		PortOpen:  func(port int) bool { return open[port] },
	}
}

func listenersFrom(facts *pyjson.Object) []deployed.Listener {
	out := []deployed.Listener{}
	for _, raw := range golden.Arr(facts, "listeners") {
		row := golden.Obj(raw)
		out = append(out, deployed.Listener{
			Proto: "tcp", Local: golden.Str(row, "local"),
			Port: int(golden.Int(row, "port")), PID: int(golden.Int(row, "pid")),
		})
	}
	return out
}

// installRegistry 在临时 HOME 里造 deployed.json + procs.json（与 regen 的 save 同源）。
func installRegistry(t *testing.T, home string, c *pyjson.Object) {
	t.Helper()
	deployedItems := []*registry.Item{}
	for _, raw := range golden.Arr(c, "deployed") {
		deployedItems = append(deployedItems, itemFrom(registry.Deployed, golden.Obj(raw)))
	}
	if err := registry.Deployed.Save(home, deployedItems, "2026-09-19T00:00:00Z"); err != nil {
		t.Fatalf("写 deployed.json 失败：%v", err)
	}
	procItems := []*registry.Item{}
	for _, raw := range golden.Arr(c, "procs") {
		procItems = append(procItems, itemFrom(registry.Procs, golden.Obj(raw)))
	}
	if err := registry.Procs.Save(home, procItems, "2026-09-19T00:00:00Z"); err != nil {
		t.Fatalf("写 procs.json 失败：%v", err)
	}
}

func itemFrom(kind registry.Kind, obj *pyjson.Object) *registry.Item {
	item := registry.NewItem(kind)
	if obj == nil {
		return item
	}
	for _, f := range obj.Fields() {
		item.Set(f.Key, f.Value)
	}
	return item
}

func findItem(rows []*registry.Item, id string) *registry.Item {
	for _, row := range rows {
		if row.Str("id") == id {
			return row
		}
	}
	return nil
}

func listenersToAny(rows []deployed.Listener) []any {
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{"proto": row.Proto, "local": row.Local,
			"port": row.Port, "pid": row.PID})
	}
	return out
}

func conflictsToAny(index map[int][]map[string]any) map[string]any {
	out := map[string]any{}
	for port, owners := range index {
		list := make([]any, 0, len(owners))
		for _, owner := range owners {
			list = append(list, owner)
		}
		out[itoa(port)] = list
	}
	return out
}

func listeningToAny(index map[int][]int) map[string]any {
	out := map[string]any{}
	for port, pids := range index {
		out[itoa(port)] = intsToAny(pids)
	}
	return out
}

func parentsToAny(index map[int]int) map[string]any {
	out := map[string]any{}
	for pid, parent := range index {
		out[itoa(pid)] = parent
	}
	return out
}

func intsToAny(items []int) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func compareJSON(t *testing.T, label string, got any, want any) {
	t.Helper()
	gotText := pyjson.CanonicalString(got)
	wantText := pyjson.CanonicalString(want)
	if gotText != wantText {
		t.Errorf("%s 与参考实现不一致\n  参考: %s\n  Go  : %s", label, wantText, gotText)
	}
}

func intOf(value any) int {
	number, ok := registry.AsInt(value)
	if !ok {
		return 0
	}
	return number
}

func itoa(value int) string {
	return strconvItoa(value)
}

func strconvItoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	digits := []byte{}
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}

func mustString(value any) string {
	text, _ := value.(string)
	return text
}
