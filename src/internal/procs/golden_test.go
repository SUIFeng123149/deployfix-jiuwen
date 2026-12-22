package procs_test

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/procs"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
)

// 后台进程登记与归属金标（P1 第二包）。
//
// 平台原语全部注入 → "pid 复用两道锁"与"谁占着这个目录"这两件真机上反复出事的事，
// 在 Linux 上也能逐条对账。**没跑真进程**：真机行为在 P1 出口用真机验收（§5）。
func TestGoldenProcs(t *testing.T) {
	cases, expected, err := golden.Load("procs")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}

	t.Run("first_token", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "first_token"))
		for _, raw := range golden.Arr(cases, "first_token_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := procs.FirstToken(golden.Str(c, "text"))
			if got != golden.Str(want, id) {
				t.Errorf("%s：FirstToken=%q，参考 %q", id, got, golden.Str(want, id))
			}
		}
	})

	t.Run("norm", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "norm"))
		deps := procs.Deps{}
		for _, raw := range golden.Arr(cases, "norm_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := procs.Norm(deps, golden.Str(c, "path"))
			if got != golden.Str(want, id) {
				t.Errorf("%s：Norm=%q，参考 %q", id, got, golden.Str(want, id))
			}
		}
	})

	t.Run("verdict", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "verdict"))
		for _, raw := range golden.Arr(cases, "verdict_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				deps := depsFrom(golden.Obj(golden.Value(c, "facts")))
				row := rowFrom(registry.Procs, golden.Obj(golden.Value(c, "row")))
				verdict, why := procs.Verdict(row, deps)
				compareJSON(t, id, map[string]any{"verdict": verdict, "why": why},
					golden.Value(want, id))
			})
		}
	})

	t.Run("registry", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "registry"))
		for _, raw := range golden.Arr(cases, "registry_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				home := t.TempDir()
				installProcs(t, home, golden.Arr(c, "rows"))
				deps := depsFrom(golden.Obj(golden.Value(c, "facts")))
				got := registryResult(home, c, deps)
				compareJSON(t, id, got, golden.Value(want, id))
			})
		}
	})

	t.Run("foreign", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "foreign"))
		for _, raw := range golden.Arr(cases, "foreign_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				cim := golden.Str(c, "cim")
				deps := procs.Deps{RunCIM: func() (int, string) { return 0, cim }}
				rows := procs.ForeignProcesses(deps)
				compareJSON(t, id, map[string]any{
					"rows":       foreignToAny(rows),
					"parent_map": procs.ParentMap(rows, deps),
				}, golden.Value(want, id))
			})
		}
	})
}

// depsFrom 把金标 facts 折成注入版 Deps。
func depsFrom(facts *pyjson.Object) procs.Deps {
	alive := map[int]bool{}
	for _, item := range golden.Arr(facts, "alive") {
		alive[intOf(item)] = true
	}
	cmdlines := map[int]string{}
	created := map[int]float64{}
	killOK := map[int]bool{}
	if table := golden.Obj(golden.Value(facts, "cmdline")); table != nil {
		for _, f := range table.Fields() {
			cmdlines[intOf(f.Key)] = mustString(f.Value)
		}
	}
	if table := golden.Obj(golden.Value(facts, "created")); table != nil {
		for _, f := range table.Fields() {
			created[intOf(f.Key)] = floatOf(f.Value)
		}
	}
	for _, item := range golden.Arr(facts, "kill_ok") {
		killOK[intOf(item)] = true
	}
	now := 1758180500.0
	if golden.Has(facts, "now") {
		now = floatOf(golden.Value(facts, "now"))
	}
	cim, hasCIM := golden.Value(facts, "cim").(string)
	deps := procs.Deps{
		Alive:   func(pid int) bool { return alive[pid] },
		Command: func(pid int) string { return cmdlines[pid] },
		Created: func(pid int) (float64, bool) {
			value, ok := created[pid]
			return value, ok
		},
		Kill: func(pid int) bool { return killOK[pid] },
		Now:  func() float64 { return now },
	}
	if hasCIM {
		deps.RunCIM = func() (int, string) { return 0, cim }
	} else {
		deps.RunCIM = func() (int, string) { return -1, "" }
	}
	return deps
}

// registryResult 复刻 regen 的 `registry_case`：跑完再 dump 一遍表。
func registryResult(home string, c *pyjson.Object, deps procs.Deps) map[string]any {
	args := golden.Obj(golden.Value(c, "args"))
	fn := golden.Str(c, "fn")
	var result any
	switch fn {
	case "for_root":
		rows := procs.ForRoot(home, golden.Str(args, "root"), deps, golden.Bool(args, "alive_only"))
		result = dumpRows(rows)
	case "stop_project":
		out := procs.StopProject(home, golden.Str(args, "root"), deps)
		result = map[string]any{
			"ok": out.OK, "stopped": out.Stopped, "exited": out.Exited,
			"reused": out.Reused, "failed": out.Failed, "count": out.Count,
		}
	case "holders":
		scan := true
		if golden.Has(args, "scan_foreign") {
			scan = golden.Bool(args, "scan_foreign")
		}
		result = procs.Holders(home, golden.Str(args, "root"), deps, scan)
	case "record":
		row := procs.Record(home, deps, intOf(golden.Value(args, "pid")),
			golden.Str(args, "root"), golden.Str(args, "cwd"), golden.StrList(args, "argv"),
			golden.Str(args, "session_id"), golden.Str(args, "session_dir"),
			intOf(golden.Value(args, "port")), golden.Str(args, "label"), golden.Str(args, "log_path"))
		if row == nil {
			result = nil
		} else {
			result = row.Dump()
		}
	case "forget":
		pids := []int{}
		for _, item := range golden.Arr(args, "pids") {
			pids = append(pids, intOf(item))
		}
		result = procs.Forget(home, pids)
	}
	after, _ := registry.Procs.Load(home)
	return map[string]any{"result": result, "rows_after": dumpRows(after)}
}

// installProcs 先在临时 HOME 里造一份 procs.json（与 regen 的 `P.save` 同源：走 registry.Save）。
func installProcs(t *testing.T, home string, rows []any) {
	t.Helper()
	items := []*registry.Item{}
	for _, raw := range rows {
		items = append(items, rowFrom(registry.Procs, golden.Obj(raw)))
	}
	if err := registry.Procs.Save(home, items, "2026-09-18T00:00:00Z"); err != nil {
		t.Fatalf("造登记表失败：%v", err)
	}
}

func rowFrom(kind registry.Kind, obj *pyjson.Object) *registry.Item {
	item := registry.NewItem(kind)
	if obj == nil {
		return item
	}
	for _, f := range obj.Fields() {
		item.Set(f.Key, f.Value)
	}
	return item
}

func dumpRows(rows []*registry.Item) []any {
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Dump())
	}
	return out
}

func foreignToAny(rows []map[string]any) []any {
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{
			"pid": row["pid"], "ppid": row["ppid"], "name": row["name"], "cmdline": row["cmdline"],
		})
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
	switch x := value.(type) {
	case string:
		number, _ := strconv.Atoi(x)
		return number
	}
	number, ok := registry.AsInt(value)
	if !ok {
		return 0
	}
	return number
}

func floatOf(value any) float64 {
	number, _ := registry.AsFloat(value)
	return number
}

func mustString(value any) string {
	text, _ := value.(string)
	return text
}

// 保证 temp HOME 的 env 不泄漏（regen 与本测试都靠 DEPLOYFIX_HOME 之外的显式 home 参数）。
var _ = os.Getenv
var _ = filepath.Join
