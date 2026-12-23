package winhost_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/winhost"
)

// Windows 宿主原语金标（P1 第一包）。
//
// 这一层没法在这台机器上"真跑 Windows"，所以金标的做法是：**把宿主事实与命令执行都注入**，
// 于是"命令形态（argv）"与"解析结果"在 Linux 上就是可逐字对账的字节 ——
// `taskkill` 到底带不带 `/T /F`、`netstat` 解析不出会不会重试 TCP-only、
// 中文系统下 `tasklist` 表格能不能只靠 PID 列读出来，全都在这里钉住。
// （真正的 Win32 调用与真机行为在 P1 出口用真机验收，见 docs §5。）
func TestGoldenWinhost(t *testing.T) {
	cases, expected, err := golden.Load("winhost")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	// `_parse_cim_datetime` 把本地时间串折成 epoch：两侧都用 UTC 才确定（regen 也钉了 TZ=UTC）
	time.Local = time.UTC

	factsTable := map[string]*pyjson.Object{}
	for _, raw := range golden.Arr(cases, "host_facts") {
		c := golden.Obj(raw)
		factsTable[golden.Str(c, "id")] = c
	}

	t.Run("host_facts", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "host"))
		for _, raw := range golden.Arr(cases, "host_facts") {
			id := golden.Str(golden.Obj(raw), "id")
			t.Run(id, func(t *testing.T) {
				deps := depsFor(factsTable[id])
				compareJSON(t, id, map[string]any{
					"native_windows":    winhost.NativeWindows(deps),
					"is_wsl":            winhost.IsWSL(deps),
					"interop_only":      winhost.InteropOnly(deps),
					"is_windows":        winhost.IsWindows(deps),
					"host_os":           winhost.HostOS(deps),
					"interop_available": winhost.InteropAvailable(deps),
				}, golden.Value(want, id))
			})
		}
	})

	t.Run("exe_resolution", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "exe"))
		for _, raw := range golden.Arr(cases, "exe_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				deps := depsFor(factsTable[golden.Str(c, "facts")])
				name := golden.Str(c, "name")
				compareJSON(t, id, map[string]any{
					"windows_exe": winhost.WindowsExe(deps, name),
					"which_tool":  winhost.WhichTool(deps, name),
				}, golden.Value(want, id))
			})
		}
	})

	t.Run("parsers", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "parsers"))
		for _, raw := range golden.Arr(cases, "parser_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "fn") + "/" + golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				got := parserResult(golden.Str(c, "fn"), golden.Str(c, "text"))
				compareJSON(t, id, got, golden.Value(want, golden.Str(c, "id")))
			})
		}
	})

	t.Run("commands", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "commands"))
		for _, raw := range golden.Arr(cases, "command_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				deps, calls := depsWithCanned(factsTable[golden.Str(c, "facts")], c)
				result := commandResult(deps, c)
				got := map[string]any{
					"argv":   *calls, // 闭包里 append 的结果：必须解引用，别在 append 前就把切片拷走
					"result": result,
				}
				compareJSON(t, id, got, golden.Value(want, id))
			})
		}
	})

	t.Run("crlf", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "crlf"))
		for _, raw := range golden.Arr(cases, "crlf_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				home := t.TempDir()
				files := golden.Obj(golden.Value(c, "files"))
				paths := []string{}
				for _, f := range files.Fields() {
					path := filepath.Join(home, f.Key)
					writeRaw(t, path, mustString(f.Value))
					paths = append(paths, path)
				}
				messages := []any{}
				fixed := winhost.EnableCRLFSafeScripts(winhost.System(), paths,
					func(message string) { messages = append(messages, message) })
				names := []any{}
				for _, path := range fixed {
					names = append(names, filepath.Base(path))
				}
				contents := map[string]any{}
				for _, f := range files.Fields() {
					raw, err := os.ReadFile(filepath.Join(home, f.Key))
					if err != nil {
						t.Fatalf("读回失败：%v", err)
					}
					contents[f.Key] = string(raw)
				}
				compareJSON(t, id, map[string]any{
					"fixed": names, "messages": messages, "contents": contents,
				}, golden.Value(want, id))
			})
		}
	})

	// 控制台 / GUI 那三条（§5 清单第三组）：真 Win32 调用在 Windows 上由真机验收兜底，
	// 这里钉住"什么时候该动手、什么时候一根汗毛都不许动"。
	t.Run("gui_console", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "gui_console"))
		for _, raw := range golden.Arr(cases, "gui_console_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			deps := guiDeps(c, nil)
			compareJSON(t, id, winhost.ConsoleState(deps), golden.Value(want, id))
		}
	})

	t.Run("gui_ensure", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "gui_ensure"))
		for _, raw := range golden.Arr(cases, "gui_ensure_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			state := &guiState{}
			deps := guiDeps(c, state)
			result := winhost.EnsureHiddenConsole(deps)
			compareJSON(t, id, map[string]any{"result": result,
				"show_calls": state.showCalls}, golden.Value(want, id))
		}
	})

	t.Run("gui_show", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "gui_show"))
		for _, raw := range golden.Arr(cases, "gui_show_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			windows := []winhost.WindowRow{}
			for _, item := range golden.Arr(c, "windows") {
				row := golden.Obj(item)
				windows = append(windows, winhost.WindowRow{
					HWND:    uintptr(golden.Int(row, "hwnd")),
					PID:     int(golden.Int(row, "pid")),
					Class:   golden.Str(row, "cls"),
					Title:   golden.Str(row, "title"),
					Visible: golden.Bool(row, "visible"),
				})
			}
			shown := []any{}
			sleeps := []any{}
			now := 0.0
			opts := winhost.ShowWindowOptions{
				ShowWindow: func(hwnd uintptr) bool {
					shown = append(shown, int(hwnd))
					return golden.Bool(c, "show_ok")
				},
				Sleep: func(seconds float64) {
					sleeps = append(sleeps, roundTo(seconds, 4))
					now += caseFloat(c, "tick", 1.0)
				},
				Clock: func() float64 { return now },
			}
			if golden.Has(c, "inject_enumerate") && !golden.Bool(c, "inject_enumerate") {
				// 不注入枚举 → 参考实现在非原生 Windows 上返回 "unsupported"
			} else {
				opts.EnumerateWindows = func() []winhost.WindowRow { return windows }
			}
			if golden.Has(c, "pid") {
				pid := int(golden.Int(c, "pid"))
				opts.PID = &pid
			}
			if golden.Has(c, "title") {
				opts.Title = golden.Str(c, "title")
			}
			if golden.Has(c, "class_prefix") {
				prefix := golden.Str(c, "class_prefix")
				opts.ClassPrefix = &prefix
			}
			if golden.Has(c, "timeout") {
				timeout := caseFloat(c, "timeout", 20.0)
				opts.Timeout = &timeout
			}
			if golden.Has(c, "interval") {
				interval := caseFloat(c, "interval", 0.4)
				opts.Interval = &interval
			}
			got := map[string]any{"result": winhost.ShowHiddenGUIWindow(guiDeps(c, nil), opts),
				"shown": shown, "sleeps": sleeps}
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})
}

// guiState 记录假原语被怎么用过（`ensure_hidden_console` 的 `ShowWindow(hwnd, 0)`）。
type guiState struct {
	consoleHwnd   uintptr
	windowVisible bool
	allocOK       bool
	allocHwnd     uintptr
	showCalls     []any
}

// guiDeps 按用例造注入版 Deps（`patched_gui` 的 Go 对应物）。
func guiDeps(c *pyjson.Object, state *guiState) winhost.Deps {
	if state == nil {
		state = &guiState{}
	}
	state.consoleHwnd = uintptr(golden.Int(c, "console_hwnd"))
	state.windowVisible = golden.Bool(c, "window_visible")
	state.allocOK = golden.Bool(c, "alloc_ok")
	state.allocHwnd = uintptr(golden.Int(c, "alloc_hwnd"))
	environ := map[string]string{}
	if spec := golden.Obj(golden.Value(c, "environ")); spec != nil {
		for _, field := range spec.Fields() {
			environ[field.Key] = mustString(field.Value)
		}
	}
	native := true
	if golden.Has(c, "native") {
		native = golden.Bool(c, "native")
	}
	deps := winhost.Deps{
		NativeWindows: &native,
		Environ:       func() map[string]string { return environ },
		Frozen:        golden.Bool(c, "frozen"),
		PID: func() int {
			if golden.Has(c, "getpid") {
				return int(golden.Int(c, "getpid"))
			}
			return os.Getpid()
		},
		Gui: &winhost.GuiPrimitives{
			ConsoleWindow: func() uintptr { return state.consoleHwnd },
			WindowVisible: func(uintptr) bool { return state.windowVisible },
			AllocConsole: func() bool {
				if !state.allocOK {
					return false
				}
				state.consoleHwnd = state.allocHwnd
				return true
			},
			HideConsole: func(hwnd uintptr) {
				state.showCalls = append(state.showCalls, []any{int(hwnd), 0})
			},
			EnumerateWindows:  func() []winhost.WindowRow { return []winhost.WindowRow{} },
			ShowAndForeground: func(uintptr) bool { return false },
		},
	}
	return deps
}

// caseFloat 读一个浮点字段（JSON 里是 0.4 这类字面量）。
func caseFloat(c *pyjson.Object, key string, fallback float64) float64 {
	value, _ := c.Get(key)
	switch item := value.(type) {
	case float64:
		return item
	case int64:
		return float64(item)
	case json.Number:
		number, err := item.Float64()
		if err == nil {
			return number
		}
	}
	return fallback
}

// roundTo 保留 n 位小数（金标里的 sleeps 就是这么记的）。
func roundTo(value float64, digits int) float64 {
	factor := 1.0
	for index := 0; index < digits; index++ {
		factor *= 10
	}
	return float64(int(value*factor+0.5)) / factor
}

// depsFor 用金标里的事实造一份注入版 Deps（`_is_wsl` 用 ReadFile 假装 /proc/version）。
func depsFor(facts *pyjson.Object) winhost.Deps {
	deps := winhost.Deps{}
	if facts != nil {
		native := golden.Bool(facts, "native")
		deps.NativeWindows = &native
		isWSL := golden.Bool(facts, "is_wsl")
		version := "Linux version 6.18\n"
		if isWSL {
			version = "Linux version 6.18.33.2-microsoft-standard-WSL2\n"
		}
		deps.ReadFile = func(string) ([]byte, error) { return []byte(version), nil }
		table := map[string]string{}
		if which := golden.Obj(golden.Value(facts, "which")); which != nil {
			for _, f := range which.Fields() {
				table[f.Key] = mustString(f.Value)
			}
		}
		deps.Which = func(name string) string { return table[name] }
		return deps
	}
	deps.Which = func(string) string { return "" }
	deps.ReadFile = func(string) ([]byte, error) { return nil, os.ErrNotExist }
	return deps
}

// depsWithCanned 再加一个"按 argv 命中罐头输出"的 runner，并记录调用过的 argv
// （返回指针：调用发生在闭包里，值拷贝会拿到空切片）。
func depsWithCanned(facts *pyjson.Object, c *pyjson.Object) (winhost.Deps, *[]any) {
	deps := depsFor(facts)
	calls := []any{}
	canned := map[string][2]any{}
	for _, raw := range golden.Arr(c, "canned") {
		item := golden.Obj(raw)
		canned[strings0(golden.StrList(item, "argv"))] =
			[2]any{int(golden.Int(item, "code")), golden.Str(item, "output")}
	}
	deps.RunText = func(args []string, _ time.Duration) (int, string) {
		// Python 侧的假 `run_windows` 记录/命中都是**未解析**的 args（逻辑工具名），
		// 而 Go 这层注入在 RunWindows 解析之后 —— 这里把首元素折回工具名，两边才可比。
		// 注意表里可能是 `NETSTAT.EXE`（大写），所以去扩展名后要小写。
		base := filepath.Base(args[0])
		base = strings.TrimSuffix(base, filepath.Ext(base))
		logical := append([]string{strings.ToLower(base)}, args[1:]...)
		record := make([]any, len(logical))
		for i, item := range logical {
			record[i] = item
		}
		calls = append(calls, record)
		if entry, ok := canned[strings0(logical)]; ok {
			return entry[0].(int), entry[1].(string)
		}
		return -1, ""
	}
	return deps, &calls
}

// parserResult 按 cases.json 里的 fn 名分派（与 regen 用同一批函数）。
func parserResult(fn, text string) any {
	switch fn {
	case "parse_tasklist_csv":
		return tasklistCSVToAny(winhost.ParseTasklistCSV(text))
	case "parse_tasklist_table":
		return tasklistTableToAny(winhost.ParseTasklistTable(text))
	case "parse_netstat_ano":
		return netstatToAny(winhost.ParseNetstatAno(text))
	case "parse_sc_query":
		return scToAny(winhost.ParseScQuery(text))
	case "parse_cim_json":
		return winhost.ParseCimJSON(text)
	case "_parse_cim_datetime":
		value, ok := winhost.ParseCimDatetime(text)
		if !ok {
			return nil
		}
		return value
	}
	panic("未知解析器：" + fn)
}

// 下面几个转换器按 Python 侧 dict 的键**原样**输出（含空串，别用 omitempty 省掉键）。
func tasklistCSVToAny(rows []winhost.TasklistRow) []any {
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("name", row.Name), pyjson.F("pid", row.PID),
			pyjson.F("session", row.Session), pyjson.F("mem", row.Mem)))
	}
	return out
}

func tasklistTableToAny(rows []winhost.TasklistRow) []any {
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("name", row.Name), pyjson.F("pid", row.PID)))
	}
	return out
}

func netstatToAny(rows []winhost.NetstatRow) []any {
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("proto", row.Proto), pyjson.F("local", row.Local),
			pyjson.F("port", row.Port), pyjson.F("pid", row.PID)))
	}
	return out
}

func scToAny(result winhost.ScResult) any {
	return pyjson.NewObjectFrom(
		pyjson.F("exists", result.Exists), pyjson.F("state", result.State),
		pyjson.F("raw_state", result.RawState), pyjson.F("raw", result.Raw))
}

// commandResult 按 cases.json 里的 fn 名分派（参数形状与 regen 一一对应）。
func commandResult(deps winhost.Deps, c *pyjson.Object) any {
	fn := golden.Str(c, "fn")
	args := golden.Obj(golden.Value(c, "args"))
	pid := int(golden.Int(args, "pid"))
	force := golden.Bool(args, "force")
	tree := golden.Bool(args, "tree")
	timeout := time.Duration(golden.Int(args, "timeout")) * time.Second
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	switch fn {
	case "pid_alive":
		return winhost.PidAlive(deps, pid)
	case "process_command":
		return winhost.ProcessCommand(deps, pid)
	case "process_created":
		value, ok := winhost.ProcessCreated(deps, pid)
		if !ok {
			return nil
		}
		return value
	case "kill_pid":
		return winhost.KillPID(deps, pid, force, tree)
	case "listeners_with_pid":
		return netstatToAny(winhost.ListenersWithPID(deps, timeout))
	case "listen_ports":
		ports := winhost.ListenPorts(deps, timeout)
		out := make([]any, len(ports))
		for i, port := range ports {
			out[i] = port
		}
		return out
	case "service_state":
		return scToAny(winhost.ServiceState(deps, golden.Str(args, "name")))
	case "memory_mb":
		total, totalOK, free, freeOK := winhost.MemoryMB(deps)
		return []any{nilable(total, totalOK), nilable(free, freeOK)}
	case "_int_or_none":
		out := []any{}
		for _, item := range golden.Arr(args, "values") {
			value, ok := winhost.IntOrNone(item)
			if !ok {
				out = append(out, nil)
				continue
			}
			out = append(out, value)
		}
		return out
	case "summarize":
		return winhost.Summarize(deps)
	}
	panic("未知命令用例：" + fn)
}

func nilable(value int, ok bool) any {
	if !ok {
		return nil
	}
	return value
}

// structsToAny 已由上面几个显式转换器取代（键必须与 Python 的 dict 一一对应）。
func strings0(items []string) string {
	out := ""
	for i, item := range items {
		if i > 0 {
			out += "\x00"
		}
		out += item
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

func writeRaw(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
}

func mustString(value any) string {
	text, _ := value.(string)
	return text
}
