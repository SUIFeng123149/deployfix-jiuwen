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

type Deps struct {
	// Which 找可执行文件（Python 的 `shutil.which`；找不到返回 ""）。
	Which   func(name string) string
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
	PID     func() int
	Frozen  bool
	Gui     *GuiPrimitives
	Posix   *PosixPrimitives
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
				return -1, res.Stdout + res.Stderr
			}
			return res.ReturnCode, res.Stdout + res.Stderr
		},
		ReadFile:  os.ReadFile,
		WriteFile: func(path string, data []byte) error { return os.WriteFile(path, data, 0o644) },
		Stat:      os.Stat,
		Gui:       guiPtr(),
		Environ:   environMap,
		PID:       os.Getpid,
	}
}

// lookPath 是 `exec.LookPath` 的薄封装（单独放出来便于 sysproc 之类的平台文件复用）。
func lookPath(name string) (string, error) { return exec.LookPath(name) }

// ── 宿主事实 ─────────────────────────────────────────────────────────────────

func NativeWindows(d Deps) bool {
	if d.NativeWindows != nil {
		return *d.NativeWindows
	}
	return runtime.GOOS == "windows"
}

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

func IsWindows(d Deps) bool { return NativeWindows(d) || InteropOnly(d) }

// InteropAvailable 在 WSL 里能否调用 Windows 程序。
func InteropAvailable(d Deps) bool { return IsWindows(d) }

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

// TasklistRow 是 `tasklist` 的一行。
type TasklistRow struct {
	Name    string `json:"name"`
	PID     int    `json:"pid"`
	Session string `json:"session,omitempty"`
	Mem     string `json:"mem,omitempty"`
}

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
