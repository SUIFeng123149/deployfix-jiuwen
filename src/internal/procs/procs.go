// Package procs 是**后台进程登记与归属**（行为等价迁移自 src/deployfix/procs.py）。
//
// 它回答两个真机上反复出问题的问题：
//
//  1. **这个 pid 现在还是不是我当初启动的那个进程？**（pid 会被系统回收！v0.56.42 用户报的
//     「项目文件夹删不掉」就是停服务时误判/漏判）—— 两道锁：**命令行首 token** 与
//     **进程创建时间**（新进程不可能比"登记时刻"晚 120 秒以上却还是我们起的那一个）。
//     `Verdict` 返回 `gone | ours | reused`，只有 `ours` 才允许杀。
//  2. **谁可能占着这个目录？**（`Holders`）—— ①登记在册且还活着的进程；②本机其它命令行里
//     提到该路径的进程（Windows 上顺带带出 `ppid`，因为真机占端口的往往是**子进程**）。
//
// 平台原语（活着吗/命令行/创建时间/杀）全部经 `Deps` 注入 —— 于是这一层的逻辑在 Linux 上
// 也能被金标逐条驱动（真机行为在 P1 出口用真机验收）。
package procs

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/registry"
)

// ReuseToleranceS 创建时间比"登记时刻"晚这么多秒 → 一定是 pid 被复用（新进程）→ 不杀。
const ReuseToleranceS = 120.0

// Deps 是平台原语的薄封装（Python 的 `Deps` 数据类）。
type Deps struct {
	Alive   func(pid int) bool
	Command func(pid int) string
	Created func(pid int) (float64, bool)
	Kill    func(pid int) bool
	// RunCIM 跑"列进程"的 PowerShell 命令（原生 Windows / interop 才有；其它平台返回 (-1,"")）。
	RunCIM func() (int, string)
	// Now 登记时刻（秒）；默认 time.Now。
	Now func() float64
	// Normcase 路径大小写归一（Windows 会小写；POSIX 原样）。默认按宿主决定。
	Normcase func(string) string
}

// FirstToken 命令行首个 token（Windows 上 `C:\Program Files\...` 带引号的坑要处理）。
func FirstToken(cmdline string) string {
	text := strings.TrimSpace(cmdline)
	if text == "" {
		return ""
	}
	if strings.HasPrefix(text, `"`) {
		end := strings.Index(text[1:], `"`)
		if end >= 0 {
			return strings.TrimSpace(text[1 : 1+end])
		}
		return strings.TrimSpace(strings.Trim(text, `"`))
	}
	return strings.Split(text, " ")[0]
}

// Norm 路径归一化比较用（Windows 大小写不敏感 + 反斜杠/正斜杠统一）。
func Norm(deps Deps, path string) string {
	text := strings.TrimSpace(path)
	if text == "" {
		return ""
	}
	if expanded, err := expandUser(text); err == nil {
		text = expanded
	}
	if absolute, err := filepath.Abs(text); err == nil {
		text = absolute
	}
	normcase := deps.Normcase
	if normcase == nil {
		normcase = HostNormcase
	}
	text = normcase(text)
	text = strings.ReplaceAll(text, "\\", "/")
	return strings.TrimRight(text, "/")
}

// HostNormcase 复刻 Python 的 `os.path.normcase`：Windows 上小写 + `/`→`\`，POSIX 原样。
func HostNormcase(path string) string {
	if runtime.GOOS != "windows" {
		return path
	}
	return strings.ToLower(strings.ReplaceAll(path, "/", "\\"))
}

// expandUser 复刻 `os.path.expanduser`（~ / ~user）。
func expandUser(path string) (string, error) {
	if !strings.HasPrefix(path, "~") {
		return path, nil
	}
	rest := ""
	if len(path) > 1 {
		if path[1] != '/' && path[1] != '\\' {
			return path, nil // ~user 形式：交给 Abs 处理（与 Python 的失败回退一致）
		}
		rest = path[2:]
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path, err
	}
	if rest == "" {
		return home, nil
	}
	return filepath.Join(home, rest), nil
}

// Now 登记时刻（秒）。
func Now(deps Deps) float64 {
	if deps.Now != nil {
		return deps.Now()
	}
	return hostNow()
}

// Verdict 判断这个 pid 现在还是不是"我们当初启动的那个进程"。
//
// 返回 `(verdict, why)`，verdict ∈ `gone | ours | reused`：
//   - `gone`：进程已经不在了（正常收场）；
//   - `ours`：**两道锁都过**（或至少命令行一致且创建时间不冲突）→ 可以杀；
//   - `reused`：确认是别的进程（pid 被系统回收）→ **绝不杀**，并把它从登记表摘掉。
func Verdict(row *registry.Item, deps Deps) (string, string) {
	pid := row.Int("pid")
	if deps.Alive == nil || !deps.Alive(pid) {
		return "gone", "进程已退出"
	}
	// 锁 1：创建时间。新进程不可能"比登记时刻还晚 120 秒以上"却是我们启动的
	created := row.Float("created")
	registered := row.Float("registered")
	if created != 0 && registered != 0 && deps.Created != nil {
		if nowCreated, ok := deps.Created(pid); ok && nowCreated != 0 &&
			nowCreated > registered+ReuseToleranceS {
			return "reused", "pid 已被系统复用（进程创建时间晚于登记时间）"
		}
	}
	// 锁 2：命令行首 token 一致
	want := FirstToken(row.Str("cmdline"))
	if want == "" {
		argv := row.StrList("argv")
		if len(argv) > 0 {
			want = argv[0]
		}
	}
	if want != "" {
		got := ""
		if deps.Command != nil {
			got = FirstToken(deps.Command(pid))
		}
		if got == "" {
			return "reused", "读不到命令行（保守跳过，不误杀）"
		}
		if !strings.EqualFold(filepath.Base(got), filepath.Base(want)) {
			return "reused", fmt.Sprintf("pid 已被系统复用（现在是 %s）", filepath.Base(got))
		}
	}
	return "ours", ""
}

// ForRoot 某个项目名下的登记进程（`aliveOnly` 时顺带把已退出的清掉）。
func ForRoot(home, root string, deps Deps, aliveOnly bool) []*registry.Item {
	key := Norm(deps, root)
	rows := []*registry.Item{}
	for _, row := range mustLoad(home) {
		if Norm(deps, row.Str("root")) == key {
			rows = append(rows, row)
		}
	}
	if !aliveOnly {
		return rows
	}
	alive := []*registry.Item{}
	dead := []int{}
	for _, row := range rows {
		if deps.Alive != nil && deps.Alive(row.Int("pid")) {
			alive = append(alive, row)
		} else {
			dead = append(dead, row.Int("pid"))
		}
	}
	if len(dead) > 0 {
		Forget(home, dead)
	}
	return alive
}

// StopResult 是 `StopProject` 的如实结果（界面直接把 failed 的原因念给用户听）。
type StopResult struct {
	OK      bool  `json:"ok"`
	Stopped []any `json:"stopped"`
	Exited  []any `json:"exited"`
	Reused  []any `json:"reused"`
	Failed  []any `json:"failed"`
	Count   int   `json:"count"`
}

// StopProject 停掉某个项目名下的全部登记后台进程（**这是"目录删不掉"的正解**）。
func StopProject(home, root string, deps Deps) StopResult {
	rows := ForRoot(home, root, deps, false)
	result := StopResult{Stopped: []any{}, Exited: []any{}, Reused: []any{}, Failed: []any{}}
	keep := []*registry.Item{}
	for _, row := range rows {
		verdict, why := Verdict(row, deps)
		argv := row.StrList("argv")
		label := row.Str("label")
		if label == "" && len(argv) > 0 {
			label = argv[0]
		}
		item := map[string]any{
			"pid": row.Int("pid"), "label": label, "port": row.Int("port"),
			"cwd": row.Str("cwd"), "why": why,
		}
		switch verdict {
		case "gone":
			result.Exited = append(result.Exited, item)
			continue
		case "reused":
			result.Reused = append(result.Reused, item)
			continue
		}
		killed := deps.Kill != nil && deps.Kill(row.Int("pid"))
		if killed {
			result.Stopped = append(result.Stopped, item)
			continue
		}
		if why == "" {
			item["why"] = "终止失败（权限不足或进程受保护）"
		}
		result.Failed = append(result.Failed, item)
		keep = append(keep, row) // 杀不掉 → 留在表里，用户可重试
	}
	others := []*registry.Item{}
	for _, row := range mustLoad(home) {
		if Norm(deps, row.Str("root")) != Norm(deps, root) {
			others = append(others, row)
		}
	}
	mustSave(home, append(others, keep...))
	result.OK = len(result.Failed) == 0
	result.Count = len(rows)
	return result
}

// Holders 谁可能占着这个目录：①登记在册的进程 ②本机其他命令行里提到该路径的进程。
//
// ②只在原生 Windows / interop 下扫；拿不到就返回空 —— **查不到不等于没有**（调用方话术要留这句）。
func Holders(home, root string, deps Deps, scanForeign bool) []any {
	key := Norm(deps, root)
	out := []any{}
	seen := map[int]bool{}
	for _, row := range ForRoot(home, root, deps, false) {
		if deps.Alive == nil || !deps.Alive(row.Int("pid")) {
			continue
		}
		pid := row.Int("pid")
		seen[pid] = true
		cmdline := row.Str("cmdline")
		if cmdline == "" {
			cmdline = strings.Join(row.StrList("argv"), " ")
		}
		out = append(out, map[string]any{
			"pid": pid, "name": row.Str("label"), "cwd": row.Str("cwd"),
			"port": row.Int("port"), "tracked": true, "cmdline": cmdline,
			"reason": "本次部署启动的后台服务",
		})
	}
	if !scanForeign {
		return out
	}
	for _, proc := range ForeignProcesses(deps) {
		pid := intOf(proc["pid"])
		if seen[pid] {
			continue
		}
		if key != "" && strings.Contains(Norm(deps, strOf(proc["cmdline"])), key) {
			out = append(out, map[string]any{
				"pid": pid, "name": strOf(proc["name"]), "cwd": "", "port": 0,
				"tracked": false, "cmdline": strOf(proc["cmdline"]),
				"reason": "命令行里提到该目录（可能是子进程）",
			})
		}
	}
	return out
}

// ForeignProcesses 本机进程清单（原生 Windows / interop 才有；取不到 → 空）。
//
// 顺带带出 `ppid`（ParentProcessId）—— 真机上"端口占用者"往往是**子进程**
// （`cmd /c run_backend.bat` → `java -jar …`），直接按 pid 在 `procs.json` 里查不到，
// 要能顺着父链找到我们登记过的那个 cmd。
func ForeignProcesses(deps Deps) []map[string]any {
	out := []map[string]any{}
	if deps.RunCIM == nil {
		return out
	}
	code, output := deps.RunCIM()
	if code != 0 || strings.TrimSpace(output) == "" {
		return out
	}
	decoded, err := pyjson.Decode([]byte(strings.TrimSpace(output)))
	if err != nil {
		return out
	}
	items := []any{}
	switch value := decoded.(type) {
	case []any:
		items = value
	case *pyjson.Object:
		items = []any{value}
	}
	for _, raw := range items {
		obj, ok := raw.(*pyjson.Object)
		if !ok {
			continue
		}
		// Python 把"取 pid/ppid"整段包在 `suppress(TypeError, ValueError)` 里 ——
		// 任一转换失败**整行丢掉**（不是当 0 用）。金标用例 `dirty_rows_skipped` 钉住这条。
		pid, pidOK := registry.AsInt(get(obj, "ProcessId"))
		ppid, ppidOK := registry.AsInt(get(obj, "ParentProcessId"))
		if !pidOK || !ppidOK || pid == 0 {
			continue
		}
		out = append(out, map[string]any{
			"pid": pid, "ppid": ppid,
			"name": strOf(get(obj, "Name")), "cmdline": strOf(get(obj, "CommandLine")),
		})
	}
	return out
}

// ParentMap `{pid: ppid}`（拿不到 → 空表）。
func ParentMap(processes []map[string]any, deps Deps) map[string]any {
	if processes == nil {
		processes = ForeignProcesses(deps)
	}
	out := map[string]any{}
	for _, row := range processes {
		pid := intOf(row["pid"])
		if pid == 0 {
			continue
		}
		out[strconv.Itoa(pid)] = intOf(row["ppid"])
	}
	return out
}

// ParentMapInt 是 `ParentMap` 的强类型版（Go 侧判据用它；Python 侧返回的就是 int 键的 dict）。
func ParentMapInt(deps Deps) map[int]int {
	out := map[int]int{}
	for key, value := range ParentMap(nil, deps) {
		pid, err := strconv.Atoi(key)
		if err != nil {
			continue
		}
		parent := 0
		if number, ok := registry.AsInt(value); ok {
			parent = number
		}
		out[pid] = parent
	}
	return out
}

// Record 登记一个刚启动的后台进程（失败返回 nil，**绝不抛**）。
func Record(home string, deps Deps, pid int, root, cwd string, argv []string,
	sessionID, sessionDir string, port int, label, logPath string) *registry.Item {
	if pid <= 0 {
		return nil
	}
	cmdline := ""
	if deps.Command != nil {
		cmdline = deps.Command(pid)
	}
	if cmdline == "" {
		parts := make([]string, 0, len(argv))
		for _, item := range argv {
			parts = append(parts, item)
		}
		cmdline = strings.Join(parts, " ")
	}
	if cwd == "" {
		cwd = root
	}
	if label == "" {
		if len(argv) > 0 {
			label = filepath.Base(argv[0])
		} else {
			label = filepath.Base("?")
		}
	}
	created := 0.0
	if deps.Created != nil {
		if value, ok := deps.Created(pid); ok {
			created = value
		}
	}
	row := registry.NewItem(registry.Procs)
	row.Set("pid", pid)
	row.Set("root", root)
	row.Set("cwd", cwd)
	row.Set("argv", pyjson.AsList(argv))
	row.Set("cmdline", pytext.TruncateRunes(cmdline, 2000))
	row.Set("created", created)
	row.Set("registered", Now(deps))
	row.Set("session_id", sessionID)
	row.Set("session_dir", sessionDir)
	row.Set("port", port)
	row.Set("log_path", logPath)
	row.Set("label", label)

	rows := []*registry.Item{}
	for _, existing := range mustLoad(home) {
		if existing.Int("pid") != pid {
			rows = append(rows, existing)
		}
	}
	mustSave(home, append(rows, row))
	return row
}

// Forget 把 pid 从登记表摘掉（已退出/已停止/确认不是我们的），返回摘掉几条。
func Forget(home string, pids []int) int {
	drop := map[int]bool{}
	for _, pid := range pids {
		drop[pid] = true
	}
	if len(drop) == 0 {
		return 0
	}
	rows := mustLoad(home)
	keep := []*registry.Item{}
	for _, row := range rows {
		if !drop[row.Int("pid")] {
			keep = append(keep, row)
		}
	}
	if len(keep) != len(rows) {
		mustSave(home, keep)
	}
	return len(rows) - len(keep)
}

// ── 内部小工具（容错：登记表坏了也不能让业务崩）──────────────────────────────

func mustLoad(home string) []*registry.Item {
	rows, err := registry.Procs.Load(home)
	if err != nil {
		return []*registry.Item{}
	}
	return rows
}

func mustSave(home string, rows []*registry.Item) {
	_ = registry.Procs.Save(home, rows, isoTimestamp())
}

func get(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

func intOf(value any) int {
	number, ok := registry.AsInt(value)
	if !ok {
		return 0
	}
	return number
}

func strOf(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprintf("%v", value)
}

// hostNow 登记时刻（秒，浮点）。
func hostNow() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// isoTimestamp 复刻 Python 的 `time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())`（登记表顶层）。
func isoTimestamp() string { return time.Now().UTC().Format("2006-01-02T15:04:05Z") }
