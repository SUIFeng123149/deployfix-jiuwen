// Package winhost 是 **Windows 宿主的平台原语**（行为等价迁移自 src/deployfix/winhost.py）：
// 定位 Windows 工具、跑 Windows 命令、解析它们的输出、进程归属与终止、服务状态、内存与系统信息。
//
// 为什么单独一层（对应 §5 的 P1）：妙手要"**没有 WSL 的 Windows 上也能部署**"，而"看端口归属"
// "杀进程""问服务状态"这些事在 Windows 上**只能**通过 `tasklist`/`netstat -ano`/`sc`/
// `taskkill`/PowerShell CIM 做；这些命令的输出格式与本地化都有坑（中文系统的表头是中文、
// 状态词却仍是英文；`tasklist` 的表格列宽会错位）。解析器因此是**纯函数**，真样本来自
// 本机 Windows 11 中文版实测 —— 它们能被金标逐字对账，也就不会"在 Windows 上悄悄解析出 0 行"。
//
// 两条**真机教训**直接写进实现（v0.22.0 / v0.28.0）：
//
//  1. **WSL interop 下裸名会命中 Linux 程序**：`shutil.which("netstat")` 在 WSL 里返回
//     `/usr/bin/netstat`（输出格式不同、状态词是 `LISTEN` 而非 `LISTENING`）→ 静默 0 行。
//     所以 interop 下**只认 `.exe`**，只有**原生 Windows** 才试裸名（`WindowsExe`/`WhichTool`）。
//  2. **"是不是按 Windows 行事"与"是不是真的在 Windows 上"是两件事**（`IsWindows` vs
//     `NativeWindows`）：验收 Windows 代码路径时会临时把前者打成 true，但工具定位必须看后者。
//
// **可注入**：所有会碰系统的地方都收在 `Deps` 里（找工具 / 跑命令 / 读文件 / 宿主事实），
// 于是"命令形态"（argv）与"解析结果"在任何平台上都能被金标与单测驱动。
package winhost

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
)

// WinTools 是会被问到的 Windows 工具名（interop 下要带 `.exe` 后缀）。
var WinTools = []string{"tasklist", "netstat", "sc", "taskkill", "powershell", "wmic"}

// Deps 是宿主能力注入点（生产用 System()，金标/单测用假实现）。
type Deps struct {
	// Which 找可执行文件（Python 的 `shutil.which`；找不到返回 ""）。
	Which func(name string) string
	// RunText 跑一个命令（**不 check**：非 0 退出码不算错），返回 (退出码, stdout+stderr)。
	RunText func(args []string, timeout time.Duration) (int, string)
	// ReadFile 读文本文件（`/proc/version`、脚本换行修正）。
	ReadFile func(path string) ([]byte, error)
	// WriteFile 写文本文件（换行修正）。
	WriteFile func(path string, data []byte) error
	// Stat 判断文件是否存在（换行修正用）。
	Stat func(path string) (os.FileInfo, error)
	// HostOS 覆盖宿主 OS（"" = 用 runtime.GOOS）；nativeWindows 覆盖 `os.name == "nt"`。
	HostOS        string
	NativeWindows *bool
	// Environ 当前环境（`os.environ`；`DEPLOYFIX_NO_HIDDEN_CONSOLE` 逃生开关看它）。
	Environ func() map[string]string
	// PID 当前进程号（`os.getpid()`；nil → 真值。`show_hidden_gui_window` 默认找"自己的窗口"）。
	PID func() int
	// Frozen 是否"打包版产物"（Python 的 `sys.frozen`）—— 只在 `ConsoleState` 里如实报出去。
	// Go 侧的打包形态还没定，所以默认 false（**不猜**）。
	Frozen bool
	// Gui 控制台/窗口的平台原语（§5 清单第三组；生产 = 真 Win32，见 `console_windows.go`）。
	Gui *GuiPrimitives
	// Posix 覆盖 POSIX 分支的原语（默认走真实系统调用；金标不驱动这些分支）。
	Posix *PosixPrimitives
}

// PosixPrimitives 是 POSIX 侧的原语（`os.kill(pid, 0)`、`/proc/<pid>/cmdline`、信号）。
type PosixPrimitives struct {
	Alive       func(pid int) bool
	Command     func(pid int) string
	Created     func(pid int) (float64, bool)
	Kill        func(pid int, force bool) bool
	MemoryMB    func() (int, bool, int, bool)
	SysconfHz   func() float64
	ProcStatRaw func(pid int) (string, bool)
}

// System 返回生产用的 Deps（真找工具、真起进程、真读文件）。
func System() Deps {
	return Deps{
		Which: func(name string) string {
			found, err := lookPath(name)
			if err != nil {
				return ""
			}
			return found
		},
		RunText: func(args []string, timeout time.Duration) (int, string) {
			opts := proc.Options{}
			if timeout > 0 {
				opts.Timeout = timeout
			}
			res, err := proc.RunText(args, opts)
			if res == nil {
				return -1, ""
			}
			if err != nil && res.ReturnCode == 0 {
				return -1, res.Stdout + res.Stderr // 起不来（ENOENT/超时）→ 当"拿不到"
			}
			return res.ReturnCode, res.Stdout + res.Stderr
		},
		ReadFile:  os.ReadFile,
		WriteFile: func(path string, data []byte) error { return os.WriteFile(path, data, 0o644) },
		Stat:      os.Stat,
		// 控制台/GUI 原语、环境、自身 pid 都是**生产装配点**：显式接上（§10.4 第 43 条：
		// "忘了接注入点"会让兜底桩静默生效，真机才发现）。
		Gui:     guiPtr(),
		Environ: environMap,
		PID:     os.Getpid,
	}
}

// lookPath 是 `exec.LookPath` 的薄封装（单独放出来便于 sysproc 之类的平台文件复用）。
func lookPath(name string) (string, error) { return exec.LookPath(name) }

// ── 宿主事实 ─────────────────────────────────────────────────────────────────

// NativeWindows 是否**真的跑在 Windows 上**（Python 的 `os.name == "nt"`）。
//
// 与 `IsWindows` 的区别很重要（v0.22.0 实测）：只有原生 Windows 才用裸名找工具，
// interop 一律要 `.exe` —— 否则会命中 Linux 的同名程序。
func NativeWindows(d Deps) bool {
	if d.NativeWindows != nil {
		return *d.NativeWindows
	}
	return runtime.GOOS == "windows"
}

// hostOS 宿主 OS：`windows` / `linux` / `darwin`（Python 的 `sys.platform` 口径）。
func hostOS(d Deps) string {
	if d.HostOS != "" {
		return d.HostOS
	}
	if NativeWindows(d) {
		return "windows"
	}
	switch runtime.GOOS {
	case "darwin":
		return "darwin"
	default:
		return "linux"
	}
}

// HostOS 导出宿主 OS（用于分支与能力上报）。
func HostOS(d Deps) string { return hostOS(d) }

// IsWSL 是否跑在 WSL 里（读 `/proc/version` 找 microsoft/wsl）。
func IsWSL(d Deps) bool {
	raw, err := d.ReadFile("/proc/version")
	if err != nil {
		return false
	}
	text := strings.ToLower(string(raw))
	return strings.Contains(text, "microsoft") || strings.Contains(text, "wsl")
}

// InteropOnly 不是原生 Windows，但能驱动 Windows 程序（WSL interop）。
func InteropOnly(d Deps) bool {
	if NativeWindows(d) {
		return false
	}
	return IsWSL(d) && d.Which("tasklist.exe") != ""
}

// IsWindows **是否按 Windows 平台行事**（原生 Windows，或 interop 下要驱动 Windows 时）。
func IsWindows(d Deps) bool { return NativeWindows(d) || InteropOnly(d) }

// InteropAvailable 在 WSL 里能否调用 Windows 程序。
func InteropAvailable(d Deps) bool { return IsWindows(d) }

// WindowsExe 定位一个 Windows 工具。
//
//   - **原生 Windows**：裸名（`tasklist`）与 `.exe` 都试；
//   - **WSL interop**：**只认 `.exe`** —— 裸名会命中同名 Linux 程序（`netstat`/`taskkill`
//     都有 Linux 版），那会把解析结果带沟里（v0.22.0 实测）；
//   - 不在 `WinTools` 名单里 → `""`（不猜）。
func WindowsExe(d Deps, name string) string {
	if !slices.Contains(WinTools, name) {
		return ""
	}
	if NativeWindows(d) {
		if found := d.Which(name); found != "" {
			return found
		}
		return d.Which(name + ".exe")
	}
	return d.Which(name + ".exe")
}

// WhichTool 找一个可执行文件（**Windows 工具名优先找 `.exe`**，见 WindowsExe 的教训）。
func WhichTool(d Deps, name string) string {
	if slices.Contains(WinTools, name) {
		if found := WindowsExe(d, name); found != "" {
			return found
		}
	}
	if found := d.Which(name); found != "" {
		return found
	}
	if !strings.HasSuffix(name, ".exe") {
		return d.Which(name + ".exe")
	}
	return ""
}

// RunWindows 跑一个 Windows 命令，返回 `(退出码, 容错解码后的输出)`。
//
// 命令不存在/超时 → `(-1, "")`（调用方按"拿不到"降级，不当成失败）。
func RunWindows(d Deps, args []string, timeout time.Duration) (int, string) {
	if len(args) == 0 {
		return -1, ""
	}
	exe := args[0]
	resolved := ""
	if slices.Contains(WinTools, exe) {
		resolved = WindowsExe(d, exe)
	} else {
		resolved = d.Which(exe)
	}
	if resolved == "" {
		return -1, ""
	}
	return d.RunText(append([]string{resolved}, args[1:]...), timeout)
}

// ── 解析器（纯函数；真样本来自本机 Windows 11 中文版实测）──────────────────────

// TasklistRow 是 `tasklist` 的一行。
type TasklistRow struct {
	Name    string `json:"name"`
	PID     int    `json:"pid"`
	Session string `json:"session,omitempty"`
	Mem     string `json:"mem,omitempty"`
}

// ParseTasklistCSV 解析 `tasklist /FO CSV /NH`：`"名","PID","会话","会话#","内存"`。
//
// 真样本：`"System","4","Services","0","148 K"`（中文系统下**字段顺序不变**，只是标题行本地化，
// 所以这里不依赖标题、也不依赖表头文字）。
func ParseTasklistCSV(text string) []TasklistRow {
	rows := []TasklistRow{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, `"`) {
			continue
		}
		parts := strings.Split(line, `","`)
		for i, part := range parts {
			parts[i] = strings.Trim(part, `"`)
			parts[i] = strings.TrimSpace(parts[i])
		}
		if len(parts) < 5 || !isDigits(parts[1]) {
			continue
		}
		pid, _ := strconv.Atoi(parts[1])
		rows = append(rows, TasklistRow{Name: parts[0], PID: pid, Session: parts[2], Mem: parts[4]})
	}
	return rows
}

// ParseTasklistTable 解析默认表格输出（`tasklist /FI "PID eq N"`）—— **中文列宽会错位，故只认 PID 列**。
//
// 真样本（无匹配时）是中文提示：`信息: 没有运行的任务匹配指定标准。` → 返回空。
func ParseTasklistTable(text string) []TasklistRow {
	rows := []TasklistRow{}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || !isDigits(fields[1]) {
			continue
		}
		if strings.HasSuffix(fields[0], ":") { // 中文提示行（信息:）
			continue
		}
		pid, _ := strconv.Atoi(fields[1])
		rows = append(rows, TasklistRow{Name: fields[0], PID: pid})
	}
	return rows
}

// NetstatRow 是 `netstat -ano` 的一条 LISTENING 记录。
type NetstatRow struct {
	Proto string `json:"proto"`
	Local string `json:"local"`
	Port  int    `json:"port"`
	PID   int    `json:"pid"`
}

// ParseNetstatAno 解析 `netstat -ano`：只取 `LISTENING` 行。
//
// 真样本：`TCP    0.0.0.0:135    0.0.0.0:0    LISTENING    2064`
// （中文系统的**表头**是中文，但状态词仍是英文 `LISTENING`；IPv6 行是 `[::]:135`）。
func ParseNetstatAno(text string) []NetstatRow {
	rows := []NetstatRow{}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || !slices.Contains(fields, "LISTENING") {
			continue
		}
		proto, local := fields[0], fields[1]
		pidText := fields[len(fields)-1]
		if !strings.Contains(local, ":") || !isDigits(pidText) {
			continue
		}
		tail := strings.TrimSuffix(local[strings.LastIndex(local, ":")+1:], "]")
		if !isDigits(tail) {
			continue
		}
		port, _ := strconv.Atoi(tail)
		pid, _ := strconv.Atoi(pidText)
		rows = append(rows, NetstatRow{Proto: strings.ToUpper(proto), Local: local, Port: port, PID: pid})
	}
	return rows
}

// ScResult 是 `sc query <name>` 的结论。
type ScResult struct {
	Exists   bool   `json:"exists"`
	State    string `json:"state"`
	RawState string `json:"raw_state"`
	Raw      string `json:"raw"`
}

// ParseScQuery 解析 `sc query <name>`：`{state, raw_state, exists}`。
//
// 真样本：`STATE : 1  STOPPED`；未安装时输出 `[SC] EnumQueryServicesStatus:OpenService 失败 1060:`
// （中文）+ `指定的服务未安装。`。注意 SCM 状态值是**英文常量**（STOPPED/RUNNING/START_PENDING…）。
func ParseScQuery(text string) ScResult {
	result := ScResult{Raw: strings.TrimSpace(text)}
	for _, line := range strings.Split(text, "\n") {
		stripped := strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToUpper(stripped), "STATE") {
			_, value, _ := strings.Cut(stripped, ":")
			parts := strings.Fields(value)
			if len(parts) >= 2 {
				result.Exists = true
				result.RawState = parts[0]
				result.State = strings.ToUpper(parts[1])
			}
			break
		}
	}
	if !result.Exists && strings.Contains(text, "1060") {
		result.State = "NOT_INSTALLED"
	}
	return result
}

// ParseCimJSON 解析 PowerShell `ConvertTo-Json -Compress` 的单对象输出（内存/系统信息）。
//
// 不是对象 / 不是 JSON → **空对象**（Python 侧就是 `return {}`，不是 None —— 调用方按空取值降级）。
func ParseCimJSON(text string) *pyjson.Object {
	raw := strings.TrimSpace(text)
	if !strings.HasPrefix(raw, "{") {
		return pyjson.NewObject()
	}
	obj, err := pyjson.DecodeObject([]byte(raw))
	if err != nil {
		return pyjson.NewObject()
	}
	return obj
}

// ParseCimDatetime 把 CIM 的 `CreationDate` 字符串折成 epoch 秒（认不出 → ok=false）。
//
// 真样本（中文 Windows 11，`Get-CimInstance` 直接输出**本地时间**）：
// ParseCimDatetime 把 CIM 的 `CreationDate`（或它的等价取值）折成 epoch 秒。
//
// 三种形式（**认不出 → ok=false**，调用方保守降级、不误杀）：
//   - **epoch 秒**（v0.56.54 起的正路）：`1789785993`（命令里 `.ToUnixTimeSeconds()`）——
//     只认落在 2001–2096 之间的纯整数，免得把 14 位 DMTF 串误当成 epoch；
//   - **DMTF**：`20260915221119.000000+480`；
//   - **本地化显示串**（历史样本）：`2026/9/15 22:11:19`、`2026-09-15 22:11:19`、`9/15/2026 22:11:19`
//     —— 按本地时区折算（真机实测中文 Windows 的 PowerShell 默认格式化会给 `2026年9月19日 10:36:09`，
//     那种形式**不认**；所以 v0.56.54 起命令自己回文化无关的值，见 ProcessCreated）。
func ParseCimDatetime(text string) (float64, bool) {
	raw := strings.TrimSpace(text)
	if raw == "" {
		return 0, false
	}
	// 形式 0：epoch 秒（文化无关；范围守卫见上）
	if isDigits(raw) {
		if value, err := strconv.Atoi(raw); err == nil && value >= 1_000_000_000 &&
			value <= 4_000_000_000 {
			return float64(value), true
		}
	}
	// 形式 1：DMTF 20260915221119.000000+480
	if len(raw) >= 14 && isDigits(raw[:14]) {
		if stamp, err := time.Parse("20060102150405", raw[:14]); err == nil {
			offsetMinutes := 0
			tail := raw[14:]
			if strings.ContainsAny(tail, "+-") {
				sign := 1
				if strings.Contains(tail, "-") && !strings.Contains(tail, "+") {
					sign = -1
				}
				digits := ""
				for _, char := range tail {
					if char >= '0' && char <= '9' {
						digits += string(char)
					}
				}
				if len(digits) > 3 {
					digits = digits[len(digits)-3:]
				}
				if digits == "" {
					digits = "0"
				}
				value, _ := strconv.Atoi(digits)
				offsetMinutes = sign * value
			}
			zone := time.FixedZone("", offsetMinutes*60)
			return float64(time.Date(stamp.Year(), stamp.Month(), stamp.Day(), stamp.Hour(),
				stamp.Minute(), stamp.Second(), 0, zone).Unix()), true
		}
	}
	// 形式 2：本地化显示串
	layouts := []string{"2006/1/2 15:04:05", "2006-01-02 15:04:05", "1/2/2006 15:04:05"}
	for _, layout := range layouts {
		if stamp, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
			return float64(stamp.Unix()), true
		}
	}
	return 0, false
}

// ── 能力 API（取不到一律降级）────────────────────────────────────────────────

// CimCreatedPS 是"取进程创建时间"的 PowerShell 命令模板（`%d` = pid）。
//
// **文化无关**：直接回 epoch 秒，不是给人看的本地化日期串 —— 与 `winhost.py` 的
// `_CIM_CREATED_PS` 逐字相同（金标 `commands` 组把它当 argv 契约钉住）。
const CimCreatedPS = "([DateTimeOffset](Get-CimInstance Win32_Process -Filter 'ProcessId=%d')" +
	".CreationDate).ToUnixTimeSeconds()"

// PidAlive 进程是否还活着（Windows：tasklist 过滤；POSIX：`kill(pid, 0)`）。
func PidAlive(d Deps, pid int) bool {
	if pid <= 0 {
		return false
	}
	if !IsWindows(d) {
		if d.Posix != nil && d.Posix.Alive != nil {
			return d.Posix.Alive(pid)
		}
		return posixAlive(pid)
	}
	code, output := RunWindows(d, []string{"tasklist", "/FI", fmt.Sprintf("PID eq %d", pid), "/NH"},
		10*time.Second)
	if code != 0 && output == "" {
		return false
	}
	for _, row := range ParseTasklistTable(output) {
		if row.PID == pid {
			return true
		}
	}
	return false
}

// ProcessCommand 进程命令行（用于"pid 复用防护"：确认还是当初那个进程）。
//
// Windows：`Get-CimInstance Win32_Process`（CIM 输出为 UTF-8 JSON，含完整命令行）。
// 取不到 → `""`（调用方**保守跳过**，不误杀）。
func ProcessCommand(d Deps, pid int) string {
	if pid <= 0 {
		return ""
	}
	if !IsWindows(d) {
		if d.Posix != nil && d.Posix.Command != nil {
			return d.Posix.Command(pid)
		}
		return posixCommand(pid)
	}
	code, output := RunWindows(d, []string{"powershell", "-NoProfile", "-NonInteractive", "-Command",
		fmt.Sprintf("(Get-CimInstance Win32_Process -Filter 'ProcessId=%d').CommandLine", pid)},
		20*time.Second)
	lines := nonEmptyLines(strings.TrimSpace(output))
	if code == 0 && len(lines) > 0 {
		return strings.TrimSpace(lines[0])
	}
	return ""
}

// ProcessCreated 进程**创建时间**（epoch 秒；取不到 → ok=false，调用方保守降级）。
//
// 为什么要有它（v0.56.42，用户报的「项目文件夹删不掉」）：停后台服务必须防 **pid 复用**误杀 ——
// 用户可能隔天再来点「停止服务」，而 pid 早已被回收给了别的进程。
//
// **v0.56.54（真机验收抓到的缺口）**：以前这条命令直接输出 `CreationDate`，而 PowerShell 的
// 默认格式化是**本地化**的 —— 中文 Windows 上拿到 `2026年9月19日 10:36:09`，而解析器只认
// `2026/9/15 22:11:19` 与 DMTF → 返回"取不到"，**这把锁从来没生效过**（只剩命令行首 token 那把）。
// 现在命令自己保证文化无关：`([DateTimeOffset]…).ToUnixTimeSeconds()` 直接给 epoch 秒。
// 命令文本与 `winhost.py` 的 `_CIM_CREATED_PS` **逐字相同**（金标 `commands` 组钉住 argv）。
func ProcessCreated(d Deps, pid int) (float64, bool) {
	if pid <= 0 {
		return 0, false
	}
	if !IsWindows(d) {
		if d.Posix != nil && d.Posix.Created != nil {
			return d.Posix.Created(pid)
		}
		return posixCreated(pid)
	}
	code, output := RunWindows(d, []string{"powershell", "-NoProfile", "-NonInteractive", "-Command",
		fmt.Sprintf(CimCreatedPS, pid)},
		20*time.Second)
	lines := nonEmptyLines(strings.TrimSpace(output))
	if code != 0 || len(lines) == 0 {
		return 0, false
	}
	return ParseCimDatetime(lines[0])
}

// KillPID 终止进程（Windows：`taskkill /T /F`；POSIX：先 SIGTERM，force 时再 SIGKILL）。
func KillPID(d Deps, pid int, force bool, tree bool) bool {
	if pid <= 0 {
		return false
	}
	if !IsWindows(d) {
		if d.Posix != nil && d.Posix.Kill != nil {
			return d.Posix.Kill(pid, force)
		}
		return posixKill(pid, force)
	}
	argv := []string{"taskkill", "/PID", strconv.Itoa(pid)}
	if tree {
		argv = append(argv, "/T")
	}
	if force {
		argv = append(argv, "/F")
	}
	code, _ := RunWindows(d, argv, 20*time.Second)
	if code == 0 {
		return true
	}
	return !PidAlive(d, pid) // 已经不在 = 目标达成
}

// ListenersWithPID 监听端口 + 进程号（**Windows 专用**：`ss` 看不到归属进程，`netstat -ano` 能）。
//
// 实测（interop）：输出 ~100KB、耗时 ~0.1s；偶发拿到无法解析的输出（interop 抖动）——
// 所以解析不出行时**再试一次 TCP-only**，仍不行就返回空（调用方按"看不到"降级，绝不猜）。
func ListenersWithPID(d Deps, timeout time.Duration) []NetstatRow {
	if !IsWindows(d) {
		return []NetstatRow{}
	}
	for _, args := range [][]string{{"netstat", "-ano"}, {"netstat", "-ano", "-p", "TCP"}} {
		_, output := RunWindows(d, args, timeout)
		if rows := ParseNetstatAno(output); len(rows) > 0 {
			return rows
		}
	}
	return []NetstatRow{}
}

// ListenPorts 本机监听端口（去重升序）。
func ListenPorts(d Deps, timeout time.Duration) []int {
	seen := map[int]bool{}
	out := []int{}
	for _, row := range ListenersWithPID(d, timeout) {
		if !seen[row.Port] {
			seen[row.Port] = true
			out = append(out, row.Port)
		}
	}
	sortInts(out)
	return out
}

// ServiceState Windows 服务状态（SCM）：取不到 → `exists=false`。
func ServiceState(d Deps, name string) ScResult {
	empty := ScResult{}
	if name == "" || !IsWindows(d) {
		return empty
	}
	code, output := RunWindows(d, []string{"sc", "query", name}, 20*time.Second)
	parsed := ParseScQuery(output)
	if !parsed.Exists && code != 0 && output == "" {
		return empty
	}
	return parsed
}

// MemoryMB `(总内存 MB, 可用内存 MB)`：Windows 走 CIM，POSIX 走 `/proc/meminfo`。
// 取不到 → (0, false) 语义由调用方看 bool。
func MemoryMB(d Deps) (int, bool, int, bool) {
	if !IsWindows(d) {
		if d.Posix != nil && d.Posix.MemoryMB != nil {
			return d.Posix.MemoryMB()
		}
		return posixMemoryMB()
	}
	code, output := RunWindows(d, []string{"powershell", "-NoProfile", "-NonInteractive", "-Command",
		"Get-CimInstance Win32_OperatingSystem | Select-Object TotalVisibleMemorySize," +
			"FreePhysicalMemory | ConvertTo-Json -Compress"}, 25*time.Second)
	if code != 0 {
		return 0, false, 0, false
	}
	data := ParseCimJSON(output)
	totalKB, totalOK := IntOrNone(getValue(data, "TotalVisibleMemorySize"))
	freeKB, freeOK := IntOrNone(getValue(data, "FreePhysicalMemory"))
	total := 0
	if totalOK && totalKB != 0 {
		total = totalKB / 1024
	}
	free := 0
	if freeOK && freeKB != 0 {
		free = freeKB / 1024
	}
	return total, total != 0, free, free != 0
}

// OSCaption 系统标题/版本/编译号（Windows 走 CIM；取不到 → 空串）。
func OSCaption(d Deps) map[string]string {
	out := map[string]string{"caption": "", "version": "", "build": ""}
	if !IsWindows(d) {
		return out
	}
	code, output := RunWindows(d, []string{"powershell", "-NoProfile", "-NonInteractive", "-Command",
		"Get-CimInstance Win32_OperatingSystem | Select-Object Caption,Version,BuildNumber |" +
			" ConvertTo-Json -Compress"}, 25*time.Second)
	if code != 0 {
		return out
	}
	data := ParseCimJSON(output)
	for key, field := range map[string]string{"caption": "Caption", "version": "Version",
		"build": "BuildNumber"} {
		out[key] = strings.TrimSpace(pyStr(getValue(data, field)))
	}
	return out
}

// IntOrNone 复刻 Python 的 `int(str(value))`：**先转成字符串再解析**，所以
// `int(str(3.0))` → `int("3.0")` → ValueError → ok=false（别顺手加浮点兜底，那是另一套语义）。
func IntOrNone(value any) (int, bool) {
	if value == nil {
		return 0, false
	}
	number, err := strconv.Atoi(strings.TrimSpace(pyStr(value)))
	if err != nil {
		return 0, false
	}
	return number, true
}

// Summarize 能力自述（给 capabilities/诊断包用；取不到的字段为 0/""，**不编造**）。
func Summarize(d Deps) map[string]any {
	total, totalOK, free, freeOK := MemoryMB(d)
	caption := OSCaption(d)
	tools := map[string]any{}
	for _, name := range WinTools {
		tools[name] = WindowsExe(d, name)
	}
	memory := map[string]any{"total": nil, "free": nil}
	if totalOK {
		memory["total"] = total
	}
	if freeOK {
		memory["free"] = free
	}
	return map[string]any{
		"os":             hostOS(d),
		"native_windows": NativeWindows(d),
		"wsl_interop":    InteropAvailable(d),
		"tools":          tools,
		"memory_mb":      memory,
		"system":         caption,
	}
}

// EnableCRLFSafeScripts 把生成的脚本按平台修好换行（Windows 上 `.cmd`/`.bat`/`.ps1` 走 CRLF，
// 其余走 LF）。为什么需要：Windows 上 `.cmd`/`.bat` 遇到 LF 会**逐行报错**（cmd.exe 按 CRLF 断行）。
// 返回被修过的文件路径（顺序 = 输入顺序）。
func EnableCRLFSafeScripts(d Deps, paths []string, say func(string)) []string {
	if say == nil {
		say = func(string) {}
	}
	fixed := []string{}
	for _, path := range paths {
		info, err := d.Stat(path)
		if err != nil || info.IsDir() {
			continue
		}
		data, err := d.ReadFile(path)
		if err != nil {
			continue
		}
		wantCRLF := false
		switch strings.ToLower(filepath.Ext(path)) {
		case ".cmd", ".bat", ".ps1":
			wantCRLF = true
		}
		var normalised []byte
		if wantCRLF {
			normalised = []byte(strings.ReplaceAll(
				strings.ReplaceAll(string(data), "\r\n", "\n"), "\n", "\r\n"))
		} else {
			normalised = []byte(strings.ReplaceAll(string(data), "\r\n", "\n"))
		}
		if string(normalised) != string(data) {
			if err := d.WriteFile(path, normalised); err != nil {
				continue
			}
			fixed = append(fixed, path)
		}
	}
	if len(fixed) > 0 {
		names := make([]string, 0, len(fixed))
		for _, path := range fixed {
			names = append(names, filepath.Base(path))
		}
		say("已按平台修正换行：" + strings.Join(names, "、"))
	}
	return fixed
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func isDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, char := range text {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func nonEmptyLines(text string) []string {
	out := []string{}
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

// pyStr 复刻 Python 的 `str(value)`（`_int_or_none`/`os_caption` 用它把值转文本）。
func pyStr(value any) string {
	switch x := value.(type) {
	case nil:
		return "None"
	case string:
		return x
	case bool:
		if x {
			return "True"
		}
		return "False"
	case json.Number:
		return x.String()
	case float64:
		return pyjson.FormatFloat(x) // Python 的 str(3.0) 是 "3.0"（`_int_or_none` 依赖这一点）
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	}
	return fmt.Sprintf("%v", value)
}

func getValue(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

func sortInts(items []int) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j] < items[j-1]; j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}
