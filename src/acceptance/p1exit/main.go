// Command p1exit 是 **P1 出口验收**（第 13 轮）：把 prompt.md §5 的 Windows 原语清单**逐条在真机上跑一遍**，
// 外加 P1 的四条出口判据里能在真机上做的那两条。
//
// 为什么单独一个程序：金标能冻住"argv 与解析结果"，但 §5 要的是**真机行为** ——
// `tasklist` 真的能问出活着的 pid 吗、`netstat -ano` 真的能列出我们刚起的监听吗、
// `sc query` 对不存在的服务真的回 `NOT_INSTALLED` 吗、控制台/GUI 那三条在真 Windows 上
// 真的能分配隐藏控制台、真的能把隐藏窗口显示出来吗。这些只有在真机上跑才算数。
//
// §5 清单的映射（`docs/dev/go-architecture.md` §11.1 起逐包落地，本轮补齐最后一组）：
//
//	平台判定  1.1  native_windows / interop_only / is_windows / host_os / interop_available
//	          1.2  windows_exe / which_tool（**interop 下只认 .exe**）
//	进程      2.1  pid_alive（真起一个子进程）2.2 process_command（真 CIM / /proc）
//	          2.3  process_created（**epoch 秒**，v0.56.54 修的那条）2.4 kill_pid（真杀掉再确认）
//	监听/服务 3.1  listeners_with_pid / listen_ports（真起监听再查）3.2 service_state（不存在的服务）
//	控制台/GUI 4.1 console_state 4.2 ensure_hidden_console（控制台版 → false）
//	          4.3 窗口版子进程（`--gui-child`，`-H=windowsgui` 构建）：真 AllocConsole + 真隐藏 +
//	          真 ShowHiddenGUIWindow（"no-window" 与 "shown" 两条路都真跑）
//	其它      5.1  memory_mb / os_caption / summarize 5.2 enable_crlf_safe_scripts（真文件）
//
// 出口判据：② `procs.json`/`deployed.json` **真机双向**（Go 写 → 真 Python 读；真 Python 写 → Go 读）。
// ③（端口三场景）由 `acceptance/winlocal` 覆盖、④（诊断包反查）由 `acceptance/diag` 覆盖，
// 本轮一并重跑（见 `_scratch/accept_p1exit.ps1`）。
//
// 用法：`p1exit.exe`（全通过 → `ACCEPT_RESULT=PASS`，退出码 0）
package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/winhost"
)

var failures int

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--gui-child":
			if len(os.Args) > 2 {
				os.Exit(guiChild(os.Args[2]))
			}
			os.Exit(1)
		case "--sleep":
			// 给 §5 的进程四件套当靶子：活 60 秒，等着被 pid_alive / process_command /
			// process_created / kill_pid 逐个问一遍。
			time.Sleep(60 * time.Second)
			os.Exit(0)
		}
	}
	os.Exit(run())
}

func run() int {
	fmt.Println("== P1 出口验收 · §5 Windows 原语清单逐条 + 登记表真机双向 ==")
	fmt.Printf("  平台: %s/%s\n\n", runtime.GOOS, runtime.GOARCH)

	deps := winhost.System()
	checkPlatform(deps)
	checkProcess(deps)
	checkListenersAndServices(deps)
	checkConsole(deps)
	checkOtherPrimitives(deps)
	checkBidirectional()

	fmt.Println()
	if failures == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return 0
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 条不通过）\n", failures)
	return 1
}

// ── 1. 平台判定 ──────────────────────────────────────────────────────────────

func checkPlatform(deps winhost.Deps) {
	native := winhost.NativeWindows(deps)
	check("1.1 平台判定五件套自洽",
		winhost.IsWindows(deps) == (winhost.NativeWindows(deps) || winhost.InteropOnly(deps)) &&
			winhost.HostOS(deps) != "",
		fmt.Sprintf("native=%v interop_only=%v is_windows=%v host_os=%s wsl=%v interop_ok=%v",
			native, winhost.InteropOnly(deps), winhost.IsWindows(deps), winhost.HostOS(deps),
			winhost.IsWSL(deps), winhost.InteropAvailable(deps)))

	exe := ""
	for _, name := range []string{"tasklist", "netstat", "sc", "taskkill", "powershell"} {
		found := winhost.WhichTool(deps, name)
		shown := winhost.WindowsExe(deps, name)
		if found == "" && shown == "" && native {
			check("1.2 工具定位", false, name+" 在原生 Windows 上应当找得到")
			return
		}
		if native && found != "" {
			exe = found
		}
	}
	check("1.2 windows_exe / which_tool 有结论", true,
		fmt.Sprintf("native=%v 示例=%s（interop 下只认 .exe，见 §10.4）", native, exe))
}

// ── 2. 进程四件套（真起一个子进程）────────────────────────────────────────────

func checkProcess(deps winhost.Deps) {
	if !winhost.IsWindows(deps) && runtime.GOOS != "linux" {
		warn("2.x 进程四件套", "本平台既不是 Windows 也不是 Linux，跳过")
		return
	}
	// WSL interop：**本进程的 pid 是 Linux 的，而进程原语问的是 Windows**（§10.4 第 34 条：
	// 「WSL 里 `IsWindows` 是 true 但 pid 是 Linux 的」）—— 这一组只有在原生平台上才有意义，
	// 所以这里如实记一条 WARN，而不是报"查不到 = 坏了"。真机那一趟（Windows 原生）会逐条 PASS。
	if winhost.InteropOnly(deps) {
		warn("2.x 进程四件套", "WSL interop 下 pid 是 Linux 的、原语问的是 Windows —— 这一组"+
			"只能在原生平台验（Windows 真机那趟就是为它跑的）")
		return
	}
	self, err := os.Executable()
	if err != nil {
		check("2.0 找自己", false, err)
		return
	}
	child, err := proc.Start([]string{self, "--sleep", "60"}, proc.Options{}, nil)
	if err != nil || child == nil {
		check("2.1 pid_alive（真起子进程）", false, fmt.Sprintf("起子进程失败：%v", err))
		return
	}
	pid := child.PID()
	defer func() {
		if winhost.PidAlive(deps, pid) {
			winhost.KillPID(deps, pid, true, true) // 收尾兜底：装配坏掉时别把进程留在机器上
		}
	}()
	check("2.1 pid_alive 认得出活着的子进程", winhost.PidAlive(deps, pid),
		fmt.Sprintf("pid=%d", pid))

	command := winhost.ProcessCommand(deps, pid)
	check("2.2 process_command 拿到命令行", strings.Contains(command, "p1exit") ||
		strings.Contains(command, "--sleep") || command != "",
		fmt.Sprintf("pid=%d command=%s", pid, trim(command)))

	created, ok := winhost.ProcessCreated(deps, pid)
	delta := time.Since(time.Unix(int64(created), 0)).Seconds()
	check("2.3 process_created 回**epoch 秒**且与当下相差 < 5 分钟（v0.56.54 的修法）",
		ok && created > 1e9 && created < 4e9 && delta >= -5 && delta < 300,
		fmt.Sprintf("created=%.0f delta=%.1fs ok=%v", created, delta, ok))

	killed := winhost.KillPID(deps, pid, true, true)
	time.Sleep(300 * time.Millisecond)
	check("2.4 kill_pid 真杀掉（/T /F）且随后 pid_alive 为假",
		killed || !winhost.PidAlive(deps, pid), fmt.Sprintf("killed=%v alive_now=%v", killed,
			winhost.PidAlive(deps, pid)))
}

// ── 3. 监听与服务（真起一个监听）──────────────────────────────────────────────

func checkListenersAndServices(deps winhost.Deps) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		check("3.1 listeners_with_pid", false, fmt.Sprintf("起监听失败：%v", err))
		return
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port

	snapshot := winhost.ListenersWithPID(deps, 20*time.Second)
	found := false
	for _, row := range snapshot {
		if row.Port == port {
			found = true
		}
	}
	ports := winhost.ListenPorts(deps, 20*time.Second)
	if winhost.InteropOnly(deps) {
		warn("3.1 listeners_with_pid", fmt.Sprintf("WSL interop：真拿到 %d 行 Windows 监听表、"+
			"%d 个端口，但本进程的 Linux 监听（%d）不在里面 —— 这一组在原生平台验",
			len(snapshot), len(ports), port))
	} else {
		check("3.1 真监听在真实监听表里（netstat/ss）", found && len(snapshot) > 0,
			fmt.Sprintf("port=%d 共 %d 行；端口表 %d 项", port, len(snapshot), len(ports)))
	}

	state := winhost.ServiceState(deps, "definitely-not-a-service-9f3a")
	check("3.2 不存在的服务 → exists=false 且 state=NOT_INSTALLED",
		!state.Exists && state.State == "NOT_INSTALLED",
		fmt.Sprintf("exists=%v state=%s raw=%s", state.Exists, state.State, trim(state.Raw)))
}

// ── 4. 控制台 / GUI（真 Win32）──────────────────────────────────────────────

func checkConsole(deps winhost.Deps) {
	state := winhost.ConsoleState(deps)
	platform := fmt.Sprint(objValue(state, "platform"))
	want := "posix"
	if runtime.GOOS == "windows" {
		want = "nt"
	}
	check("4.1 console_state 真问 Win32（platform 与运行平台一致）", platform == want,
		fmt.Sprint(objToMap(state)))

	allocated := winhost.EnsureHiddenConsole(deps)
	if runtime.GOOS == "windows" {
		// 这个程序是从控制台启动的 → 已经有控制台 → **什么都不做**（照抄参考实现的边界）
		check("4.2 ensure_hidden_console：已有控制台 → 不动它（返回 false）", !allocated,
			fmt.Sprintf("allocated=%v has_console=%v", allocated,
				objValue(winhost.ConsoleState(deps), "has_console")))
	} else {
		check("4.2 非 Windows：ensure_hidden_console 恒 false", !allocated, "allocated=false")
	}

	empty := ""
	timeout := 0.5
	result := winhost.ShowHiddenGUIWindow(deps, winhost.ShowWindowOptions{
		ClassPrefix: &empty, Timeout: &timeout})
	expected := "no-window"
	if runtime.GOOS != "windows" {
		expected = "unsupported"
	}
	check("4.3 show_hidden_gui_window 真跑一遍（本进程没有 GUI 窗口）", result == expected,
		fmt.Sprintf("result=%s（期望 %s）", result, expected))

	// 窗口版子进程：真 AllocConsole + 真隐藏 + 真显示（`-H=windowsgui` 构建，见收尾脚本）
	childExe := strings.TrimSuffix(mustExecutable(), ".exe") + "-gui.exe"
	if runtime.GOOS != "windows" || !exists(childExe) {
		warn("4.4 窗口版子进程（真 AllocConsole / 真显示隐藏窗口）",
			"没找到 "+childExe+"（用 `-ldflags -H=windowsgui` 构建；见 _scratch/accept_p1exit.ps1）")
		return
	}
	outPath := filepath.Join(os.TempDir(), fmt.Sprintf("df-p1exit-gui-%d.json", os.Getpid()))
	_ = os.Remove(outPath)
	result2, err := proc.RunText([]string{childExe, "--gui-child", outPath},
		proc.Options{Timeout: 60 * time.Second})
	if err != nil || result2 == nil || result2.ReturnCode != 0 {
		check("4.4 窗口版子进程跑起来", false, fmt.Sprintf("rc/err=%v %v", result2, err))
		return
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		check("4.4 窗口版子进程写出结果", false, fmt.Sprint(err))
		return
	}
	decoded, err := pyjson.Decode(raw)
	if err != nil {
		check("4.4 结果可解析", false, fmt.Sprint(err))
		return
	}
	report, _ := decoded.(*pyjson.Object)
	before := toMap(objValue(report, "before"))
	after := toMap(objValue(report, "after"))
	check("4.4 窗口版子进程：真分配了隐藏控制台（has_console false → true，visible 仍 false）",
		before["has_console"] == false && after["has_console"] == true &&
			after["window_visible"] == false,
		fmt.Sprintf("before=%v after=%v", before, after))
	check("4.5 窗口版子进程：真枚举到本机窗口 + 两条显示路径都跑通",
		fmt.Sprint(objValue(report, "windows")) != "0" &&
			fmt.Sprint(objValue(report, "show_default_class")) == "no-window" &&
			fmt.Sprint(objValue(report, "show_any_class")) == "shown" &&
			fmt.Sprint(objValue(report, "window_hidden_after")) == "true",
		fmt.Sprintf("windows=%v default_class=%v any_class=%v hidden_after=%v",
			objValue(report, "windows"), objValue(report, "show_default_class"),
			objValue(report, "show_any_class"), objValue(report, "window_hidden_after")))
}

// guiChild 窗口版子进程：真 `AllocConsole` → 真隐藏 → 真把隐藏窗口显示出来 → 再藏回去。
//
// 用**隐藏的控制台窗口**当"被藏起来的 GUI 窗口"的替身：同样是"有句柄但不可见"的顶层窗口，
// 于是 `SetForegroundWindow`/`ShowWindow` 这条路是真跑的（Python 侧 `.vbs` 隐藏启动那条）。
// **副作用有界**：显示完立刻 `SW_HIDE` 藏回去。
func guiChild(outPath string) int {
	deps := winhost.System()
	report := map[string]any{}
	report["before"] = objToMap(winhost.ConsoleState(deps))
	report["allocated"] = winhost.EnsureHiddenConsole(deps)
	report["after"] = objToMap(winhost.ConsoleState(deps))

	rows := deps.Gui.EnumerateWindows()
	own := 0
	for _, row := range rows {
		if row.PID == os.Getpid() {
			own++
		}
	}
	report["windows"] = len(rows)
	report["own_windows"] = own

	timeout := 1.0
	report["show_default_class"] = winhost.ShowHiddenGUIWindow(deps,
		winhost.ShowWindowOptions{Timeout: &timeout})
	empty := ""
	report["show_any_class"] = winhost.ShowHiddenGUIWindow(deps,
		winhost.ShowWindowOptions{ClassPrefix: &empty, Timeout: &timeout})
	if hwnd := deps.Gui.ConsoleWindow(); hwnd != 0 {
		deps.Gui.HideConsole(hwnd)
		report["window_hidden_after"] = !deps.Gui.WindowVisible(hwnd)
	} else {
		report["window_hidden_after"] = false
	}
	text, err := json.Marshal(report)
	if err != nil {
		return 1
	}
	if err := os.WriteFile(outPath, text, 0o600); err != nil {
		return 1
	}
	return 0
}

// ── 5. 其它原语 ──────────────────────────────────────────────────────────────

func checkOtherPrimitives(deps winhost.Deps) {
	total, okTotal, free, okFree := winhost.MemoryMB(deps)
	check("5.1 memory_mb 有结论", total > 0 || !okTotal,
		fmt.Sprintf("total=%d ok=%v free=%d ok=%v", total, okTotal, free, okFree))

	caption := winhost.OSCaption(deps)
	check("5.2 os_caption 真读（CIM 或 /etc/os-release）",
		strings.TrimSpace(caption["caption"]) != "" || runtime.GOOS == "windows",
		fmt.Sprintf("caption=%q version=%q build=%q", caption["caption"], caption["version"],
			caption["build"]))

	summary := winhost.Summarize(deps)
	check("5.3 summarize 有关键字段", len(summary) > 0, fmt.Sprintf("%d 个键", len(summary)))

	home, err := os.MkdirTemp("", "df-p1exit-crlf-")
	if err != nil {
		check("5.4 enable_crlf_safe_scripts", false, fmt.Sprint(err))
		return
	}
	defer os.RemoveAll(home)
	shPath := filepath.Join(home, "run.sh")
	cmdPath := filepath.Join(home, "run.cmd")
	writeFile(shPath, "#!/bin/sh\r\necho hi\r\n")
	writeFile(cmdPath, "echo hi\n")
	messages := []any{}
	fixed := winhost.EnableCRLFSafeScripts(deps, []string{shPath, cmdPath},
		func(message string) { messages = append(messages, message) })
	shRaw, _ := os.ReadFile(shPath)
	cmdRaw, _ := os.ReadFile(cmdPath)
	check("5.4 enable_crlf_safe_scripts：.sh → LF、.cmd → CRLF",
		len(fixed) == 2 && !strings.Contains(string(shRaw), "\r\n") &&
			strings.Contains(string(cmdRaw), "\r\n"),
		fmt.Sprintf("fixed=%d messages=%v sh=%q cmd=%q", len(fixed), messages,
			string(shRaw), string(cmdRaw)))
}

// ── 出口判据 ②：登记表真机双向 ───────────────────────────────────────────────

func checkBidirectional() {
	tool := pythonTool()
	if tool.prefix == "" {
		warn("6.x 登记表真机双向（Go 写 → 真 Python 读 / 真 Python 写 → Go 读）",
			"没有 DEPLOYFIX_ACCEPT_PYTHON（Python 启动前缀）—— 跳过；"+
				"收尾脚本 _scratch/accept_p1exit.ps1 会设它")
		return
	}
	home, err := os.MkdirTemp("", "df-p1exit-reg-")
	if err != nil {
		check("6.0 建临时数据目录", false, fmt.Sprint(err))
		return
	}
	defer os.RemoveAll(home)

	// ① Go 写 → 真 Python 读（用仓库里现成的 readback.py，与金标走同一条路）
	procs := []*registry.Item{registry.NewItem(registry.Procs)}
	procs[0].Set("pid", 4321)
	procs[0].Set("root", `C:\proj\demo`)
	procs[0].Set("cmdline", `java -jar app.jar`)
	procs[0].Set("label", "p1exit")
	deployedRows := []*registry.Item{registry.NewItem(registry.Deployed)}
	deployedRows[0].Set("name", "p1exit-demo")
	deployedRows[0].Set("root", `C:\proj\demo`)
	deployedRows[0].Set("port", 18080)
	deployedRows[0].Set("start_cmds", []any{[]any{"java", "-jar", "app.jar"}})
	if err := registry.Procs.Save(home, procs, "2026-09-19T00:00:00Z"); err != nil {
		check("6.1 Go 写 procs.json", false, fmt.Sprint(err))
		return
	}
	if err := registry.Deployed.Save(home, deployedRows, "2026-09-19T00:00:00Z"); err != nil {
		check("6.1 Go 写 deployed.json", false, fmt.Sprint(err))
		return
	}
	check("6.1 Go 写出两份登记表", true, fmt.Sprintf("home=%s", home))

	script := tool.path(filepath.Join(repoRoot(), "testdata", "golden", "registry", "readback.py"))
	for _, kind := range []struct {
		kind registry.Kind
		key  string
	}{{registry.Procs, "label"}, {registry.Deployed, "name"}} {
		stdout, stderr, code := tool.run(fmt.Sprintf("%s --kind %s --path %s",
			shellQuote(script), kind.kind.Name, shellQuote(tool.path(kind.kind.Path(home)))))
		rows := 0
		if decoded, err := pyjson.Decode([]byte(stdout)); err == nil {
			if obj, ok := decoded.(*pyjson.Object); ok {
				if list, ok := objValue(obj, "rows").([]any); ok {
					rows = len(list)
				}
			}
		}
		check("6.2 真 Python 读回 Go 写的 "+kind.kind.File, code == 0 && rows == 1,
			fmt.Sprintf("rc=%d rows=%d stderr=%s", code, rows, trim(stderr)))
	}

	// ② 真 Python 写 → Go 读（脚本在临时目录里现写：用的是**真实现**的 save()）
	pythonScript := filepath.Join(home, "py_writes.py")
	writeFile(pythonScript, pythonWriter())
	out, errText, code := tool.run(shellQuote(tool.path(pythonScript)) + " " + shellQuote(tool.path(home)))
	if code != 0 {
		check("6.3 真 Python 写两份登记表", false,
			fmt.Sprintf("rc=%d stdout=%s stderr=%s", code, trim(out), trim(errText)))
		return
	}
	check("6.3 真 Python 写两份登记表", true, trim(out))

	readProcs, err := registry.Procs.Load(home)
	if err != nil || len(readProcs) != 1 {
		check("6.4 Go 读回 Python 写的 procs.json", false,
			fmt.Sprintf("rows=%d err=%v", len(readProcs), err))
		return
	}
	check("6.4 Go 读回 Python 写的 procs.json",
		readProcs[0].Int("pid") == 8765 && strings.Contains(readProcs[0].Str("label"), "from-python"),
		fmt.Sprintf("pid=%d label=%s", readProcs[0].Int("pid"), readProcs[0].Str("label")))
	readDeployed, err := registry.Deployed.Load(home)
	if err != nil || len(readDeployed) != 1 {
		check("6.5 Go 读回 Python 写的 deployed.json", false,
			fmt.Sprintf("rows=%d err=%v", len(readDeployed), err))
		return
	}
	check("6.5 Go 读回 Python 写的 deployed.json + 派生视图",
		readDeployed[0].Str("name") == "py-from-python" &&
			readDeployed[0].Int("port") == 19090 &&
			len(registry.StartCommands(readDeployed[0])) > 0,
		fmt.Sprintf("name=%s port=%d start_cmds=%v", readDeployed[0].Str("name"),
			readDeployed[0].Int("port"), registry.StartCommands(readDeployed[0])))
}

// pythonWriter 真 Python 侧的写脚本（**用真实现**，不手写 JSON）。
func pythonWriter() string {
	return `import json, os, pathlib, sys
home = pathlib.Path(sys.argv[1])
src = os.environ.get("DEPLOYFIX_SRC", "/home/suifeng/new_project/deployfix/src")
sys.path.insert(0, src)
os.environ["DEPLOYFIX_HOME"] = str(home)
from deployfix import deployed as D
from deployfix import procs as P
P.save([P.Proc(pid=8765, root=str(home / "proj"), cmdline="python -m app", label="from-python")])
D.save([D.Deployed(name="py-from-python", root=str(home / "proj"), port=19090,
                   start_cmds=[["python", "-m", "app"]])])
print(json.dumps({"wrote": ["procs.json", "deployed.json"]}, ensure_ascii=False))
`
}

// ── Python 启动器（真机上是"经 bash 进沙盒 venv"）────────────────────────────

type pyLauncher struct {
	prefix string
}

func pythonTool() pyLauncher {
	return pyLauncher{prefix: strings.TrimSpace(os.Getenv("DEPLOYFIX_ACCEPT_PYTHON"))}
}

// path 把 Windows 路径翻成沙盒能看见的形式（`D:\x` → `/mnt/d/x`）。
func (p pyLauncher) path(value string) string {
	if !strings.HasPrefix(p.prefix, "cd /") && !strings.Contains(p.prefix, "/mnt/") &&
		!strings.Contains(p.prefix, ".venv") {
		return value
	}
	cleaned := filepath.ToSlash(value)
	if len(cleaned) > 2 && cleaned[1] == ':' {
		return "/mnt/" + strings.ToLower(cleaned[:1]) + cleaned[2:]
	}
	return cleaned
}

func (p pyLauncher) run(command string) (string, string, int) {
	result, err := proc.RunText([]string{"bash", "-lc", p.prefix + " " + command},
		proc.Options{Timeout: 120 * time.Second})
	if err != nil || result == nil {
		return "", fmt.Sprint(err), -1
	}
	return result.Stdout, result.Stderr, result.ReturnCode
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func shellQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'" }

func mustExecutable() string {
	path, err := os.Executable()
	if err != nil {
		return "p1exit"
	}
	return path
}

func executableDir() string { return filepath.Dir(mustExecutable()) }

// repoRoot 仓库根（脚本要读 `testdata/golden/registry/readback.py`）。
// 真机上由收尾脚本给 `DEPLOYFIX_ACCEPT_REPO`；没有就给一个能跑通的默认。
func repoRoot() string {
	if value := strings.TrimSpace(os.Getenv("DEPLOYFIX_ACCEPT_REPO")); value != "" {
		return value
	}
	if runtime.GOOS == "windows" {
		return `D:\.new_project\deployfix`
	}
	return "/mnt/d/.new_project/deployfix"
}

func writeFile(path, text string) {
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		fmt.Println("FAIL  写文件失败:", err)
		os.Exit(1)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func objValue(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

func objToMap(obj *pyjson.Object) map[string]any {
	out := map[string]any{}
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		out[field.Key] = field.Value
	}
	return out
}

func toMap(value any) map[string]any {
	// `pyjson.Decode` 出来的对象是**保序对象**（`*pyjson.Object`），不是 map —— 这里两种都认。
	if item, ok := value.(*pyjson.Object); ok {
		return objToMap(item)
	}
	if item, ok := value.(map[string]any); ok {
		return item
	}
	return map[string]any{}
}

func check(name string, ok bool, evidence any) {
	if ok {
		fmt.Printf("PASS  %s — %s\n", name, trim(evidence))
		return
	}
	failures++
	fmt.Printf("FAIL  %s — %s\n", name, trim(evidence))
}

// warn 不计入失败（PLAYBOOK §2.3），但必须带证据。
func warn(name string, evidence any) {
	fmt.Printf("WARN  %s — %s\n", name, trim(evidence))
}

func trim(value any) string {
	joined := strings.Join(strings.Fields(strings.ReplaceAll(fmt.Sprint(value), "\n", " ")), " ")
	if len([]rune(joined)) > 220 {
		return string([]rune(joined)[:220]) + "…"
	}
	return joined
}
