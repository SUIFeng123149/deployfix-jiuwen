// Package gc 是**会话资源回收**（行为等价迁移自 src/deployfix/gc.py）：
// 目录/DB GC + 跨会话残留后台进程清单 + **防 pid 复用误杀**的终止。
//
// 为什么它值得单独一层、而且必须谨慎：这一层要**删目录**与**杀进程**，做错就是用户数据/别人进程的损失。
// 三条纪律写进实现：
//
//  1. **只回收终态会话**（`RECYCLABLE_STATES`）—— 运行中的会话绝不回收（`BLOCKED` 也是终态：
//     部署前自检阻断没有 worker，忘了它这类会话会永远堆在盘上）；
//  2. **"进程存在"不等于"还是当初那个进程"**（v0.8.16 的教训）：给定了会话目录时，只有
//     进程首个 argv 能对应上 `logs/bg-<argv0 斜杠转横线>-*.log` 才终止，否则**保守跳过**；
//  3. **兜底登记册是日志文件名**（v0.8.17）：`bg_pids.json` 缺失（kill -9 没走 finally）时，
//     从 `bg-<name>-<pid>-<ts>.log` 反推 pid；
//  4. **删目录有年龄闸门**（v0.56.101）："库里没有这一行"**不等于**"这个目录是垃圾" ——
//     只有整棵目录树都 14 天没被动过，才认作孤儿（`OrphanMinAgeDays`，见 `PruneOrphanDirs`）。
package gc

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/sessionstate"
	"deployfix/src/internal/store"
	"deployfix/src/internal/winhost"
)

// Recyclable 判断某个库内状态是否可安全回收（= 这台引擎里已经没有 worker 在跑它）。
//
// v0.56.126（架构审查 R4）：判据挪进 `internal/sessionstate` —— 以前这里是手写的一张 6 项表，
// 与 agent（1 项）/ connections（5 项）各写一份，"哪些算终态"没有单一事实来源。漏一个的后果
// 是**那类会话永远不被回收**：v0.42.0 就漏过 `BLOCKED`（部署前被自检挡住的会话没有 worker，
// 于是永远堆在盘上）。
//
// 未知值一律 false：宁可少回收一条，也不许把还在跑的会话当终态回收。
func Recyclable(state string) bool { return sessionstate.Terminal(state) }

// WriteBGPIDs 落盘后台 pid 清单（失败静默 —— 回收是尽力而为，不该影响会话收尾）。
//
// 字节契约：Python 是 `json.dumps({"pids": [...]})`（默认分隔符 `, ` / `: `、无尾换行），
// 所以不能直接用 `encoding/json`（它给的是紧凑形式）；这里按同一形状手写。
func WriteBGPIDs(sessionDir string, pids []int) {
	parts := make([]string, 0, len(pids))
	for _, pid := range pids {
		parts = append(parts, strconv.Itoa(pid))
	}
	payload := `{"pids": [` + strings.Join(parts, ", ") + `]}`
	_ = os.WriteFile(filepath.Join(sessionDir, "bg_pids.json"), []byte(payload), 0o644)
}

// ReadBGPIDs 读后台 pid 清单（缺失/坏了 → 空，绝不抛）。
//
// 两条 Python 语义（都对不上就会静默漏杀）：
//   - `isinstance(p, int)` **收 bool**（JSON `true` → 1、`false` → 0）；
//   - 但**不收 JSON 浮点**：`json.loads` 把带小数点/指数的字面量解析成 float（`4321.0` 会被丢），
//     所以必须看字面量而不是"值是否整"——靠 `pyjson.IntLiteral`（`json.Number` 保住了字面量）。
//
// 已知边界：Python 的 int 无上限、Go 的 `int` 是 64 位 —— 超出 int64 的 pid 这边会跳过
// （pid 现实中远小于此，且这类值不可能是真 pid）。
func ReadBGPIDs(sessionDir string) []int {
	raw, err := os.ReadFile(filepath.Join(sessionDir, "bg_pids.json"))
	if err != nil {
		return []int{}
	}
	obj, err := pyjson.DecodeObject(raw)
	if err != nil {
		return []int{}
	}
	value, ok := obj.Get("pids")
	if !ok {
		return []int{}
	}
	items, ok := value.([]any)
	if !ok {
		return []int{}
	}
	out := []int{}
	for _, item := range items {
		switch typed := item.(type) {
		case bool:
			if typed {
				out = append(out, 1)
			} else {
				out = append(out, 0)
			}
		case json.Number:
			if n := pyjson.IntLiteral(typed.String()); n != nil && n.IsInt64() {
				out = append(out, int(n.Int64()))
			}
		}
	}
	return out
}

// bgLogRe 与 Python 侧同款：`bg-<name>-<pid>-<ts>.log`。
var bgLogRe = regexp.MustCompile(`^bg-(?P<name>.+)-(?P<pid>\d+)-\d+\.log$`)

// BGPIDsFromLogs 兜底登记（v0.8.17）：从日志文件名反推 pid —— "日志名即登记册"。
//
// **目录也算**：Python 侧是 `logs_dir.glob("bg-*.log")`，glob 不会区分文件与目录
// （同名目录也会被正则取到 pid）—— 这里保持同一语义，别自作聪明加 `IsDir()` 过滤。
func BGPIDsFromLogs(sessionDir string) []int {
	logsDir := filepath.Join(sessionDir, "logs")
	info, err := os.Stat(logsDir)
	if err != nil || !info.IsDir() {
		return []int{}
	}
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		return []int{}
	}
	out := []int{}
	for _, entry := range entries {
		match := bgLogRe.FindStringSubmatch(entry.Name())
		if match == nil {
			continue
		}
		pid, err := strconv.Atoi(match[2])
		if err != nil {
			continue
		}
		out = append(out, pid)
	}
	return out
}

// OrphanMinAgeDays 是孤儿会话目录的**年龄闸门**（v0.56.101）：整棵目录树最新一次改动
// 早于 `now - OrphanMinAgeDays*24h` 才认作孤儿。尺度取 14 天，与 `PruneSessions` 的
// `maxAgeDays` 同量级（同一批"多久没动就算过时"的判断，不该一个 14 天一个 3 天）。
const OrphanMinAgeDays = 14

// PruneOrphanDirs 回收孤儿会话目录（v0.8.16）：`sessions/` 下存在但 DB 无行的目录
// （崩溃中断/手动删库等残留 —— `PruneSessions` 只从 DB 行出发，覆盖不到这类磁盘泄漏）。
//
// `minAgeDays` 是 v0.56.101 加的**年龄闸门**：`> 0` 时只有"整棵树都超过这个年龄"的目录才回收；
// `<= 0` 表示不设闸门（**冻结金标的口径**：v0.8.16 的 Python 实现就是"不在 known 里就删"）。
//
// 为什么生产必须有这道闸门（`knownIDs` 只是**一次快照**，"行不在库里"有多种与"垃圾"无关的来源）：
//
//   - 行是**另一条 goroutine** 写的，而且写失败**不阻断会话** —— `web/run.go` 的
//     `recordStarted` 明说"库里没有这一行，会话照跑（这是记审计，不是闸门）"；
//   - 库被换/回滚一份（恢复备份、删掉 `sessions.db` 重来）时，**所有**目录一时都成了"孤儿"；
//   - 用户刚在界面上删掉一条会话，目录还在（删除与回收之间总有一段时间差）；
//   - 崩溃中断的目录里躺着的正是**最该留下的那份证据**：`transcript.jsonl`、`logs/`、补丁。
//
// 而 `os.RemoveAll` 是**不可逆**的：判错的代价不是"多留几天垃圾"，是"证据当场蒸发"。
// 14 天的宽限既不耽误回收真正的残留，又让"刚被写出来的会话"绝不可能被误删。
func PruneOrphanDirs(sessionsDir string, knownIDs map[string]bool, minAgeDays int, now time.Time) []string {
	removed := []string{}
	info, err := os.Stat(sessionsDir)
	if err != nil || !info.IsDir() {
		return removed
	}
	entries, err := os.ReadDir(sessionsDir)
	if err != nil {
		return removed
	}
	cutoff := now.Add(-24 * time.Hour * time.Duration(minAgeDays))
	for _, entry := range entries {
		if !entry.IsDir() || knownIDs[entry.Name()] {
			continue
		}
		target := filepath.Join(sessionsDir, entry.Name())
		if minAgeDays > 0 && touchedSince(target, cutoff) {
			continue // 还年轻（或读不出年龄）：宁可留着证据，也不删错
		}
		_ = os.RemoveAll(target)
		if _, err := os.Stat(target); os.IsNotExist(err) {
			removed = append(removed, entry.Name())
		}
	}
	return removed
}

// touchedSince 判断目录**或它的任何一个后代**在 `cutoff` 之后动过。
//
// 读不出年龄（`os.Stat` 失败、树里任何一层 `WalkDir` 报错）一律当作"动过"——
// 这道闸门的判错方向只能是"留着"，不能是"删掉"。
func touchedSince(root string, cutoff time.Time) bool {
	// ① 目录自己（一次 stat）：还在写字的会话目录绝大多数在这里就返回了，不必走树。
	if info, err := os.Stat(root); err != nil || info.ModTime().After(cutoff) {
		return true
	}
	// ② 目录自己旧了，但**后代可能还在写** —— 往 `logs/` 追加日志、往会话目录里写
	// `transcript.jsonl` **都不会**改动父目录的 mtime，只看目录自身会把"正在写字"的
	// 会话判成古董 ⇒ 这里必须走整棵树。
	newest, ok := newestMTime(root)
	if !ok {
		return true
	}
	return newest.After(cutoff)
}

// newestMTime 是目录树里最新一次改动时间（含根自身与所有后代）；读不动任何一层回 ok=false。
func newestMTime(root string) (time.Time, bool) {
	var newest time.Time
	err := filepath.WalkDir(root, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		return nil
	})
	if err != nil {
		return time.Time{}, false
	}
	return newest, true
}

// SessionLister 是这一层对会话库的全部要求（Go 的鸭子类型：`*store.Store` 天然满足；
// 金标/单测给个假实现即可，不必起 sqlite —— Python 侧同样是鸭子类型）。
type SessionLister interface {
	List(limit int) ([]*pyjson.Object, error)
	Delete(sessionID string) error
}

// PruneSessions 回收最旧且已终态、超期的会话；返回被删除的会话 id 列表。
//
// `now` 注入是为了可测（Python 侧用 `datetime.now(timezone.utc)`）；调用方传 `time.Now().UTC()`。
func PruneSessions(db SessionLister, sessionsDir string, keep, maxAgeDays int, now time.Time) []string {
	rows, err := db.List(1000)
	if err != nil {
		return []string{}
	}
	if len(rows) <= keep {
		return []string{}
	}
	removed := []string{}
	for _, row := range rows[keep:] {
		state := objStr(row, "state")
		if !Recyclable(state) {
			continue // 运行中/未终态：绝不回收
		}
		created, ok := store.ParseISO(objStr(row, "created_at"))
		if !ok || created.Unix() > now.Unix()-int64(maxAgeDays)*86400 {
			continue // 未超期
		}
		sid := objStr(row, "id")
		_ = db.Delete(sid)
		dir := filepath.Join(sessionsDir, sid)
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			_ = os.RemoveAll(dir)
		}
		removed = append(removed, sid)
	}
	return removed
}

// CollectStaleBGPIDs 终态会话里记录过的后台进程（可能残留）→ `{session_id: [pids]}`。
//
// 数据源：`bg_pids.json`（正常 finally 落盘）优先；缺失时从 `bg-*.log` 文件名反推。
func CollectStaleBGPIDs(sessionsDir string, db SessionLister, activeIDs map[string]bool) map[string][]int {
	out := map[string][]int{}
	rows, err := db.List(1000)
	if err != nil {
		return out
	}
	for _, row := range rows {
		state := objStr(row, "state")
		if !Recyclable(state) || activeIDs[objStr(row, "id")] {
			continue
		}
		sid := objStr(row, "id")
		dir := filepath.Join(sessionsDir, sid)
		pids := ReadBGPIDs(dir)
		if len(pids) == 0 {
			pids = BGPIDsFromLogs(dir)
		}
		if len(pids) > 0 {
			out[sid] = pids
		}
	}
	return out
}

// Deps 是终止进程所需的平台原语（全部可注入）。
type Deps struct {
	NativeWindows bool
	PidAlive      func(pid int) bool
	KillPID       func(pid int) bool
	CmdlineFirst  func(pid int) string
}

// System 生产用 Deps（走 internal/winhost：Windows 上既没有 /proc 也没有 SIGTERM）。
func System() Deps {
	win := winhost.System()
	return Deps{
		NativeWindows: winhost.NativeWindows(win),
		PidAlive:      func(pid int) bool { return winhost.PidAlive(win, pid) },
		KillPID:       func(pid int) bool { return winhost.KillPID(win, pid, true, true) },
		CmdlineFirst:  func(pid int) string { return CmdlineFirst(win, pid) },
	}
}

// CmdlineFirst 进程首个 argv（pid 复用防护就靠这个"还是不是原来那个进程"的校验）。
//
// Windows：CIM 拿命令行，**带引号的路径要先处理**（`C:\Program Files\...` 按空格切会切出
// `C:\Program` —— 实测踩到）；POSIX：`/proc/<pid>/cmdline` 的第一段。拿不到 → 空串
// （调用方据此**保守跳过，绝不误杀**）。
func CmdlineFirst(win winhost.Deps, pid int) string {
	if winhost.NativeWindows(win) {
		command := winhost.ProcessCommand(win, pid)
		if command == "" {
			return ""
		}
		if len(command) > 0 && command[0] == '"' {
			if end := indexByte(command[1:], '"'); end >= 0 {
				return command[1 : 1+end]
			}
			return trimQuotes(command)
		}
		if index := indexByte(command, ' '); index >= 0 {
			return command[:index]
		}
		return command
	}
	return winhost.ProcessCommand(win, pid) // winhost 的 POSIX 分支就是 /proc/<pid>/cmdline 首段
}

// KillPIDs 逐个终止；返回 `{pid: 是否已不存在或已发出终止}`。
//
// **防 pid 复用误杀**（v0.8.16）：`sessionDir` 给定时，仅当进程首个 argv 能对应上
// `logs/bg-<argv0 斜杠转横线>-*.log` 才终止 —— "进程存在"只能验证"有东西在"，
// 不能验证"还是原来那个进程"。不可校验/不对应 → **保守跳过并记 false**。
func KillPIDs(deps Deps, pids []int, sessionDir string) map[int]bool {
	result := map[int]bool{}
	if deps.PidAlive == nil {
		deps.PidAlive = func(int) bool { return false }
	}
	for _, pid := range pids {
		if !deps.PidAlive(pid) {
			result[pid] = true // 已退出
			continue
		}
		if sessionDir != "" {
			logsDir := filepath.Join(sessionDir, "logs")
			if info, err := os.Stat(logsDir); err == nil && info.IsDir() {
				cmd0 := ""
				if deps.CmdlineFirst != nil {
					cmd0 = deps.CmdlineFirst(pid)
				}
				prefix := replaceSlashes(cmd0)
				if prefix == "" || !hasBGPrefixLog(logsDir, prefix) {
					result[pid] = false // 无可信对应（pid 复用/已改名）→ 保守不杀
					continue
				}
			}
		}
		killed := false
		if deps.KillPID != nil {
			killed = deps.KillPID(pid)
		}
		result[pid] = killed
	}
	return result
}

// hasBGPrefixLog 该会话的日志目录里有没有 `bg-<prefix>-*.log`。
//
// **字面匹配**（`QuoteMeta`），而 Python 侧走 `glob`：prefix 里如果带 `[`/`?`/`*`
// 会被 glob 当成模式（Go 这边当字面量）。这是**有意保留的差异**：真 argv0 里不会有这些字符，
// 而字面匹配严格更安全（不会因为一个 `[` 就匹到别人的日志）。已记在 `docs/dev/go-architecture.md` §10.4。
// 目录与文件一样算（glob 不区分）。
func hasBGPrefixLog(logsDir, prefix string) bool {
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		return false
	}
	pattern := regexp.MustCompile(`^bg-` + regexp.QuoteMeta(prefix) + `-.*\.log$`)
	for _, entry := range entries {
		if pattern.MatchString(entry.Name()) {
			return true
		}
	}
	return false
}

// objStr 从 `store.List` 返回的保序对象里读一个字符串字段（缺失/非字符串 → 空）。
func objStr(obj *pyjson.Object, key string) string {
	if obj == nil {
		return ""
	}
	value, ok := obj.Get(key)
	if !ok || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprintf("%v", value)
}

func indexByte(text string, want byte) int {
	for i := 0; i < len(text); i++ {
		if text[i] == want {
			return i
		}
	}
	return -1
}

func trimQuotes(text string) string {
	start, end := 0, len(text)
	if start < end && text[start] == '"' {
		start++
	}
	if end > start && text[end-1] == '"' {
		end--
	}
	return text[start:end]
}

func replaceSlashes(text string) string {
	out := []byte(text)
	for i := range out {
		if out[i] == '/' {
			out[i] = '-'
		}
	}
	return string(out)
}
