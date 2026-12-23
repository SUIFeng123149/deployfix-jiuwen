package gc_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"testing"
	"time"

	"deployfix/src/internal/gc"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
	"deployfix/src/internal/winhost"
)

// 会话资源回收金标（P1 第四包）。
//
// 这一层是**唯一会删用户目录、杀用户进程**的地方，所以三件历史事故都在这里钉住：
// v0.8.16 的"pid 复用误杀"（只有 argv 能对应上 `logs/bg-<argv0>-*.log` 才杀）、
// v0.8.17 的"kill -9 没走 finally → bg_pids.json 缺失"（日志文件名即登记册）、
// v0.42.0 的"BLOCKED 会话永远不回收"（终态集合漏了它）。
// 平台原语（存在性/终止/命令行）与时间全部注入 → Linux 上也能逐条对账；
// 会话库用鸭子类型的假 store（与 Python 侧同一批行），真 sqlite 走 gc_test.go 的端到端用例。
func TestGoldenGC(t *testing.T) {
	cases, expected, err := golden.Load("gc")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}

	t.Run("write", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "write"))
		for _, raw := range golden.Arr(cases, "write_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				sessionDir := filepath.Join(t.TempDir(), "s")
				if !golden.Bool(c, "no_dir") {
					if err := os.MkdirAll(sessionDir, 0o755); err != nil {
						t.Fatalf("建会话目录失败：%v", err)
					}
				}
				gc.WriteBGPIDs(sessionDir, intsOf(golden.Arr(c, "pids")))
				var content any
				if data, err := os.ReadFile(filepath.Join(sessionDir, "bg_pids.json")); err == nil {
					content = string(data)
				}
				compareJSON(t, id, map[string]any{"content": content}, golden.Value(want, id))
			})
		}
	})

	t.Run("bg_pids", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "bg_pids"))
		for _, raw := range golden.Arr(cases, "bg_pids_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				sessionDir := filepath.Join(t.TempDir(), "s")
				if err := os.MkdirAll(sessionDir, 0o755); err != nil {
					t.Fatalf("建会话目录失败：%v", err)
				}
				if golden.Has(c, "pids_json") && golden.Value(c, "pids_json") != nil {
					writeFile(t, filepath.Join(sessionDir, "bg_pids.json"), golden.Str(c, "pids_json"))
				}
				if !golden.Bool(c, "no_logs_dir") {
					for _, name := range golden.StrList(c, "log_names") {
						writeFile(t, filepath.Join(sessionDir, "logs", name), "")
					}
				}
				got := map[string]any{
					"read": intsToAny(gc.ReadBGPIDs(sessionDir)),
					// 金标侧已排序（Python 的 glob 无序）→ 这里同样按**数值**排序才可比
					"from_logs": intsToAny(sortInts(gc.BGPIDsFromLogs(sessionDir))),
				}
				compareJSON(t, id, got, golden.Value(want, id))
			})
		}
	})

	t.Run("orphan", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "orphan"))
		for _, raw := range golden.Arr(cases, "orphan_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				sessions := filepath.Join(t.TempDir(), golden.Str(cases, "sessions_dir"))
				if !golden.Bool(c, "no_dir") {
					if err := os.MkdirAll(sessions, 0o755); err != nil {
						t.Fatalf("建 sessions 目录失败：%v", err)
					}
					for _, name := range golden.StrList(c, "dirs") {
						if err := os.MkdirAll(filepath.Join(sessions, name), 0o755); err != nil {
							t.Fatalf("建目录 %s 失败：%v", name, err)
						}
					}
					for _, name := range golden.StrList(c, "files") {
						writeFile(t, filepath.Join(sessions, name), "")
					}
				}
				known := map[string]bool{}
				for _, name := range golden.StrList(c, "known") {
					known[name] = true
				}
				// `minAgeDays=0` = **不设年龄闸门**：这一域冻结的是 v0.8.16 的 Python 口径
				// （"不在 known 里就删"），年龄闸门（v0.56.101）另有自己的判据，不在这里改金标。
				removed := gc.PruneOrphanDirs(sessions, known, 0, time.Now().UTC())
				got := map[string]any{
					"removed":    stringsToAny(sortStrings(removed)),
					"dirs_left":  stringsToAny(listNames(sessions, true)),
					"files_left": stringsToAny(listNames(sessions, false)),
				}
				compareJSON(t, id, got, golden.Value(want, id))
			})
		}
	})

	t.Run("prune", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "prune"))
		now, ok := store.ParseISO(golden.Str(cases, "now"))
		if !ok {
			t.Fatalf("金标 now 解析失败：%s", golden.Str(cases, "now"))
		}
		for _, raw := range golden.Arr(cases, "prune_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				sessions := filepath.Join(t.TempDir(), golden.Str(cases, "sessions_dir"))
				if err := os.MkdirAll(sessions, 0o755); err != nil {
					t.Fatalf("建 sessions 目录失败：%v", err)
				}
				for _, name := range golden.StrList(c, "dirs") {
					if err := os.MkdirAll(filepath.Join(sessions, name), 0o755); err != nil {
						t.Fatalf("建目录 %s 失败：%v", name, err)
					}
				}
				fake := &fakeStore{rows: rowsOf(c)}
				removed := gc.PruneSessions(fake, sessions, int(golden.Int(c, "keep")),
					int(golden.Int(c, "max_age_days")), now)
				got := map[string]any{
					"removed":   stringsToAny(removed),
					"deleted":   stringsToAny(fake.deleted),
					"remaining": stringsToAny(fake.ids()),
					"dirs_left": stringsToAny(listNames(sessions, true)),
				}
				compareJSON(t, id, got, golden.Value(want, id))
			})
		}
	})

	t.Run("collect", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "collect"))
		for _, raw := range golden.Arr(cases, "collect_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				sessions := filepath.Join(t.TempDir(), golden.Str(cases, "sessions_dir"))
				if err := os.MkdirAll(sessions, 0o755); err != nil {
					t.Fatalf("建 sessions 目录失败：%v", err)
				}
				if table := golden.Obj(golden.Value(c, "pids_json")); table != nil {
					for _, f := range table.Fields() {
						text, _ := f.Value.(string)
						writeFile(t, filepath.Join(sessions, f.Key, "bg_pids.json"), text)
					}
				}
				if table := golden.Obj(golden.Value(c, "log_names")); table != nil {
					for _, f := range table.Fields() {
						for _, name := range asStrings(f.Value) {
							writeFile(t, filepath.Join(sessions, f.Key, "logs", name), "")
						}
					}
				}
				active := map[string]bool{}
				for _, name := range golden.StrList(c, "active") {
					active[name] = true
				}
				found := gc.CollectStaleBGPIDs(sessions, &fakeStore{rows: rowsOf(c)}, active)
				got := map[string]any{}
				for sid, pids := range found {
					got[sid] = intsToAny(sortInts(pids))
				}
				compareJSON(t, id, got, golden.Value(want, id))
			})
		}
	})

	t.Run("cmdline", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "cmdline"))
		native := true
		for _, raw := range golden.Arr(cases, "cmdline_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				rawCommand := golden.Str(c, "raw")
				deps := winhost.Deps{
					NativeWindows: &native,
					Which:         func(string) string { return "powershell.exe" },
					RunText: func([]string, time.Duration) (int, string) {
						return 0, rawCommand
					},
				}
				got := map[string]any{"first": gc.CmdlineFirst(deps, 4321)}
				compareJSON(t, id, got, golden.Value(want, id))
			})
		}
	})

	t.Run("kill", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "kill"))
		for _, raw := range golden.Arr(cases, "kill_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				sessionDir := filepath.Join(t.TempDir(), "s")
				passDir := true
				if golden.Has(c, "session_dir") && golden.Value(c, "session_dir") == nil {
					passDir = false
				} else {
					if err := os.MkdirAll(sessionDir, 0o755); err != nil {
						t.Fatalf("建会话目录失败：%v", err)
					}
					if golden.Has(c, "logs") && golden.Value(c, "logs") != nil {
						for _, name := range golden.StrList(c, "logs") {
							writeFile(t, filepath.Join(sessionDir, "logs", name), "")
						}
					}
				}
				deps := killDeps(c)
				target := ""
				if passDir {
					target = sessionDir
				}
				killed := gc.KillPIDs(deps, intsOf(golden.Arr(c, "pids")), target)
				got := map[string]any{"killed": boolsToAny(killed)}
				compareJSON(t, id, got, golden.Value(want, id))
			})
		}
	})
}

// killDeps 从金标用例造注入版 Deps（存在性 / 终止 / 首个 argv 全部可控）。
func killDeps(c *pyjson.Object) gc.Deps {
	alive := map[int]bool{}
	for _, pid := range intsOf(golden.Arr(c, "alive")) {
		alive[pid] = true
	}
	killable := map[int]bool{}
	for _, pid := range intsOf(golden.Arr(c, "kill_ok")) {
		killable[pid] = true
	}
	cmdlines := map[int]string{}
	if table := golden.Obj(golden.Value(c, "cmdline")); table != nil {
		for _, f := range table.Fields() {
			// 键是字符串形式的 pid（JSON 对象的键只能是字符串）
			key, err := strconv.Atoi(f.Key)
			if err != nil {
				continue
			}
			cmdlines[key] = mustString(f.Value)
		}
	}
	native := golden.Str(c, "platform") == "windows"
	return gc.Deps{
		NativeWindows: native,
		PidAlive:      func(pid int) bool { return alive[pid] },
		KillPID:       func(pid int) bool { return killable[pid] },
		CmdlineFirst:  func(pid int) string { return cmdlines[pid] },
	}
}

// fakeStore 是 `gc.SessionLister` 的鸭子类型假实现（与 regen 的 FakeStore 同一形状）。
type fakeStore struct {
	rows    []*pyjson.Object
	deleted []string
}

func (f *fakeStore) List(int) ([]*pyjson.Object, error) { return f.rows, nil }

func (f *fakeStore) Delete(sessionID string) error {
	f.deleted = append(f.deleted, sessionID)
	kept := make([]*pyjson.Object, 0, len(f.rows))
	for _, row := range f.rows {
		if strField(row, "id") != sessionID {
			kept = append(kept, row)
		}
	}
	f.rows = kept
	return nil
}

func (f *fakeStore) ids() []string {
	out := make([]string, 0, len(f.rows))
	for _, row := range f.rows {
		out = append(out, strField(row, "id"))
	}
	return out
}

// rowsOf 按金标给的键序造行（`state`/`created_at` 缺失就是缺失 —— Python 侧 `row["state"]`
// 会 KeyError，金标不覆盖那条崩溃路径）。
func rowsOf(c *pyjson.Object) []*pyjson.Object {
	out := []*pyjson.Object{}
	for _, raw := range golden.Arr(c, "rows") {
		row := golden.Obj(raw)
		fields := []pyjson.Field{}
		for _, f := range row.Fields() {
			fields = append(fields, pyjson.F(f.Key, f.Value))
		}
		out = append(out, pyjson.NewObjectFrom(fields...))
	}
	return out
}

func strField(obj *pyjson.Object, key string) string {
	value, _ := obj.Get(key)
	text, _ := value.(string)
	return text
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("写 %s 失败：%v", path, err)
	}
}

// listNames 列目录里的名字（排序后返回 —— 顺序不是契约）。
func listNames(dir string, wantDir bool) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []string{}
	}
	out := []string{}
	for _, entry := range entries {
		if entry.IsDir() == wantDir {
			out = append(out, entry.Name())
		}
	}
	sort.Strings(out)
	return out
}

func intsOf(items []any) []int {
	out := make([]int, 0, len(items))
	for _, item := range items {
		out = append(out, intOfValue(item))
	}
	return out
}

func intOfValue(value any) int {
	switch typed := value.(type) {
	case json.Number:
		number, err := typed.Int64()
		if err != nil {
			return 0
		}
		return int(number)
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	}
	return 0
}

func asStrings(value any) []string {
	items, _ := value.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

func sortInts(items []int) []int {
	out := append([]int{}, items...)
	sort.Ints(out)
	return out
}

func sortStrings(items []string) []string {
	out := append([]string{}, items...)
	sort.Strings(out)
	return out
}

func intsToAny(items []int) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func stringsToAny(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func boolsToAny(index map[int]bool) map[string]any {
	out := map[string]any{}
	for pid, ok := range index {
		out[strconv.Itoa(pid)] = ok
	}
	return out
}

func mustString(value any) string {
	text, _ := value.(string)
	return text
}

func compareJSON(t *testing.T, label string, got any, want any) {
	t.Helper()
	gotText := pyjson.CanonicalString(got)
	wantText := pyjson.CanonicalString(want)
	if gotText != wantText {
		t.Errorf("%s 与参考实现不一致\n  参考: %s\n  Go  : %s", label, wantText, gotText)
	}
}
