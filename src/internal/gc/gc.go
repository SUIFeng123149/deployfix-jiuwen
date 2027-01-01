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

func Recyclable(state string) bool { return sessionstate.Terminal(state) }

func WriteBGPIDs(sessionDir string, pids []int) {
	parts := make([]string, 0, len(pids))
	for _, pid := range pids {
		parts = append(parts, strconv.Itoa(pid))
	}
	payload := `{"pids": [` + strings.Join(parts, ", ") + `]}`
	_ = os.WriteFile(filepath.Join(sessionDir, "bg_pids.json"), []byte(payload), 0o644)
}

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

const OrphanMinAgeDays = 14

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
			continue
		}
		_ = os.RemoveAll(target)
		if _, err := os.Stat(target); os.IsNotExist(err) {
			removed = append(removed, entry.Name())
		}
	}
	return removed
}

func touchedSince(root string, cutoff time.Time) bool {
	if info, err := os.Stat(root); err != nil || info.ModTime().After(cutoff) {
		return true
	}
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
					result[pid] = false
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
