package web_test

// `backfill` 金标重放（P3 第十三块 · W3 `_backfill_deployed`）。
//
// 冻的是：交给 `register` 的那一份 **kwargs**（`ports` / `port` / `start_cmds` / `start_cwd` /
// `entry` / `log_hint` / `env_patches` / `last_result` / `last_message` / `url` / `source` /
// `commit` / `session_id`，以及 `form` 的**唯一分支**）、七处调用的**次序**与实参、
// 以及最后那笔"清掉老版本假登记"的**逐条 remove**。
//
// **注入面与 regen.py 一一对应**（本文件用的全是假件 —— 真原语/真 IO 那条路由
// `backfill_test.go` 单独钉）：
//
//	`facts_of` / `procs.for_root` / `find_run_script` / `store.commands` /
//	`deployed.register` / `deployed.load` / `deployed.remove`
//
// 唯一"真"的两处与 regen 侧一致：`deployed.looks_like_url`（纯正则）与 `reuse` 的三个函数
// （`env_patches_from_scripts` 真读临时目录里的真脚本 —— 见 `writeBackfillScripts`）。
//
// ⚠ 本域**不验闸门**（这一层没有闸门 —— 一个机器原语都不新起）。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/deployed"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/reuse"
	"deployfix/src/internal/web"
)

func TestGoldenBackfill(t *testing.T) {
	const wantCases = 20 // 与 cases.json 对账（少一条 = 用例被静默丢掉）

	cases, expected, err := golden.Load("backfill")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	allowed, err := golden.LoadAllowed("backfill")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	cases = replaceBackfillHome(cases)
	seen := 0
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		got := runBackfillCase(t, c)
		if reason, overridden := allowed[id]; overridden {
			if reason.GoResult == "error" && got != nil {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错", id, reason.Reason)
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenBackfill(wantCanon, 1500), shortenBackfill(gotCanon, 1500))
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

func shortenBackfill(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

// ── `<LIVE_HOME>` / `<REAL_HOME>` 的 Go 侧对位 ──────────────────────────────
//
// regen 侧：`<LIVE_HOME>` → 固定 home、`<REAL_HOME>` → **跑 regen 那台机器**的真 home，
// 掩码之后两者都变成 `<HOME>`。Go 侧把两个占位符都换成 `<HOME>`，于是两侧比的是**掩码之后**
// 的文本（`<TMP>` 不在这里换：它由 `writeBackfillScripts` 按用例真建一个临时目录）。
func replaceBackfillHome(cases *pyjson.Object) *pyjson.Object {
	return replaceBackfillObject(cases, 0)
}

func replaceBackfillText(text string) string {
	return strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>").Replace(text)
}

func replaceBackfillObject(value any, depth int) *pyjson.Object {
	if depth > 12 {
		return nil
	}
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		out.Set(replaceBackfillText(field.Key), replaceBackfillAny(field.Value, depth+1))
	}
	return out
}

func replaceBackfillAny(value any, depth int) any {
	switch typed := value.(type) {
	case string:
		return replaceBackfillText(typed)
	case *pyjson.Object:
		return replaceBackfillObject(typed, depth+1)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, replaceBackfillAny(item, depth+1))
		}
		return out
	}
	return value
}

// backfillRecorder 是这一域的重放装置：记下每一次注入点调用（形状与 regen 侧的假件逐条相同）。
type backfillRecorder struct {
	calls []*pyjson.Object
}

func (r *backfillRecorder) record(op string, payload any) {
	r.calls = append(r.calls, pyjson.NewObjectFrom(pyjson.F(op, payload)))
}

// runBackfillCase 把一条用例翻译成 `web.BackfillDeployed` 的一次调用。
func runBackfillCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	if fn := golden.Str(c, "fn"); fn != "backfill" {
		t.Fatalf("未知 fn：%s", fn)
	}
	root := golden.Str(c, "root")
	profileRoot := golden.Str(c, "profile_root")
	if profileRoot == "" {
		profileRoot = root
	}
	// `<TMP>` 已经是"这一条用例的工程目录"（regen 侧真建了它）—— Go 侧同样**真建一个临时目录**
	// 并把用例声明的启动脚本写进去（`env_patches_from_scripts` 真读盘；判据与 regen 同源）。
	liveRoot := writeBackfillScripts(t, c)

	facts := golden.Obj(golden.Value(c, "facts"))
	project := &models.ProjectProfile{Root: root}
	for _, raw := range golden.Arr(c, "health_targets") {
		target := golden.Obj(raw)
		port := int(golden.Int(target, "port"))
		composeService := golden.Str(target, "compose_service")
		entry := models.HealthTarget{Origin: "ports"}
		if port != 0 {
			entry.Port = &port
		}
		if composeService != "" {
			entry.ComposeService = &composeService
		}
		project.HealthTargets = append(project.HealthTargets, entry)
	}
	profile := &models.ProjectProfile{Root: profileRoot}

	recorder := &backfillRecorder{}
	procs := golden.Arr(c, "procs")
	alive := map[int]bool{}
	for _, raw := range golden.Arr(c, "alive_pids") {
		alive[asCount(raw)] = true
	}
	rows := golden.Arr(c, "rows")
	commands := golden.Arr(c, "commands")

	deps := web.BackfillDeps{
		Register: func(options deployed.RegisterOptions) error {
			// **先记账、再抛**（regen 侧的假件就是这个次序：`rec(...)` 之后才 `raise`）。
			recorder.record("register", registerOptionsPayload(options))
			if registerRaises(c) {
				return errBackfillRegister
			}
			return nil
		},
		ForRoot: func(forRoot string, aliveOnly bool) []*registry.Item {
			recorder.record("for_root", []any{forRoot, aliveOnly})
			out := []*registry.Item{}
			if forRoot != root {
				return out
			}
			for _, raw := range procs {
				item := procsItem(golden.Obj(raw))
				if aliveOnly && !alive[item.Int("pid")] {
					continue
				}
				out = append(out, item)
			}
			return out
		},
		FactsOf: func(got *models.ProjectProfile) *pyjson.Object {
			recorder.record("facts_of", got.Root)
			return cloneObject(facts)
		},
		FindRunScript: func(forRoot string) *string {
			recorder.record("find_run_script", forRoot)
			if !golden.Has(c, "find_run_script") {
				return nil
			}
			script := golden.Str(c, "find_run_script")
			if script == "" {
				return nil
			}
			return &script
		},
		EnvPatchesFromScripts: func(forRoot string) []any {
			// **真实现 + 真 IO**：reuse 去读临时目录里那些真脚本（与 regen 侧同一个函数）。
			return patchesAsAny(reuse.System(reuse.SystemOptions{
				GateEnv: func(string) string { return "" },
			}).EnvPatchesFromScripts(scriptRoot(root, forRoot, liveRoot)))
		},
		EnvPatchesFromCommands: func(items []any) []any {
			return patchesAsAny(reuse.EnvPatchesFromCommands(items, ""))
		},
		MergeEnvPatches: func(groups ...[]any) []any {
			return patchesAsAny(reuse.MergeEnvPatches(groups...))
		},
		LoadRows: func() ([]*registry.Item, error) {
			recorder.record("load", true)
			out := []*registry.Item{}
			for _, raw := range rows {
				out = append(out, rowsItem(golden.Obj(raw)))
			}
			return out, nil
		},
		Remove: func(id string) bool {
			recorder.record("remove", id)
			return true
		},
		LooksLikeURL: func(text string) bool { return deployed.LooksLikeURL(text) },
	}
	if useStore(c) {
		deps.Commands = func(sessionID string) ([]*pyjson.Object, error) {
			recorder.record("commands", sessionID)
			out := []*pyjson.Object{}
			for _, raw := range commands {
				out = append(out, golden.Obj(raw))
			}
			return out, nil
		}
	}

	_, err := web.BackfillDeployed(deps, web.BackfillInput{
		Project: project, Profile: profile,
		State:     golden.Str(c, "state"),
		Summary:   liveSummary(c),
		SessionID: golden.Str(c, "session_id"),
		Location:  golden.Str(c, "location"),
	})
	registered := err == nil && !registerRaises(c)
	calls := make([]any, 0, len(recorder.calls))
	for _, item := range recorder.calls {
		calls = append(calls, item)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("result", pyjson.NewObjectFrom(pyjson.F("registered", registered))),
		pyjson.F("calls", calls),
	)
}

var errBackfillRegister = &backfillRegisterError{}

type backfillRegisterError struct{}

func (e *backfillRegisterError) Error() string { return "登记表写不进去（用例注入）" }

func registerRaises(c *pyjson.Object) bool {
	value, present := c.Get("register_raises")
	return present && value == true
}

func useStore(c *pyjson.Object) bool {
	value, present := c.Get("store")
	if !present {
		return true
	}
	flag, ok := value.(bool)
	return !ok || flag
}

// liveSummary 复刻用例里的 `summary` / `summary_repeat`（`[:400]` 那一手由被测代码做）。
func liveSummary(c *pyjson.Object) string {
	if repeat := golden.Arr(c, "summary_repeat"); len(repeat) == 2 {
		if char, ok := repeat[0].(string); ok {
			return strings.Repeat(char, asCount(repeat[1]))
		}
	}
	return golden.Str(c, "summary")
}

// registerOptionsPayload 把 `RegisterOptions` 折成**参考实现 kwargs 的键序**（排序后）。
func registerOptionsPayload(options deployed.RegisterOptions) *pyjson.Object {
	startCmds := []any{}
	for _, cmd := range options.StartCmds {
		startCmds = append(startCmds, stringsToAnyValues(cmd))
	}
	ports := []any{}
	for _, port := range options.Ports {
		ports = append(ports, port)
	}
	patches := []any{}
	for _, patch := range options.EnvPatches {
		patches = append(patches, patch)
	}
	// **键按字典序**（regen 侧是 `sorted(kwargs.items())`）—— 用保序对象显式给出。
	fields := map[string]any{
		"commit": options.Commit, "entry": options.Entry, "env_patches": patches,
		"form": options.Form, "last_message": options.LastMessage,
		"last_result": options.LastResult, "log_hint": options.LogHint,
		"port": options.Port, "ports": ports, "root": options.Root,
		"session_id": options.SessionID, "source": options.Source,
		"start_cmd": stringsToAnyValues(options.StartCmd), "start_cmds": startCmds,
		"start_cwd": options.StartCwd, "url": options.URL,
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := pyjson.NewObject()
	for _, key := range keys {
		out.Set(key, fields[key])
	}
	return out
}

// procsItem 把用例里的一条进程折成 `*registry.Item`（**字段与 `procs.Proc` 同名**）。
func procsItem(row *pyjson.Object) *registry.Item {
	item := registry.NewItem(registry.Procs)
	for _, field := range row.Fields() {
		item.Set(field.Key, field.Value)
	}
	return item
}

// rowsItem 把用例里的一条登记折成 `*registry.Item`（清理那一段只读 id/root/source）。
func rowsItem(row *pyjson.Object) *registry.Item {
	item := registry.NewItem(registry.Deployed)
	for _, field := range row.Fields() {
		item.Set(field.Key, field.Value)
	}
	return item
}

func cloneObject(source *pyjson.Object) *pyjson.Object {
	if source == nil {
		return pyjson.NewObject()
	}
	out := pyjson.NewObject()
	for _, field := range source.Fields() {
		out.Set(field.Key, field.Value)
	}
	return out
}

func patchesAsAny(items []*pyjson.Object) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func stringsToAnyValues(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func asCount(value any) int {
	switch item := value.(type) {
	case int:
		return item
	case int64:
		return int(item)
	case float64:
		return int(item)
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return int(number)
		}
	}
	return 0
}

// writeBackfillScripts 把用例声明的启动脚本**真写**进一个临时目录，并返回它的路径。
//
// 两侧的口径完全一致：regen 侧用 `tempfile.TemporaryDirectory` + `<TMP>` 占位符；
// Go 侧同样真写盘、真读回（`env_patches_from_scripts` 走的是**生产的那个函数**）。
func writeBackfillScripts(t *testing.T, c *pyjson.Object) string {
	t.Helper()
	root := t.TempDir()
	files := golden.Obj(golden.Value(c, "files"))
	if files == nil {
		return root
	}
	for _, field := range files.Fields() {
		text, _ := field.Value.(string)
		path := filepath.Join(root, field.Key)
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			t.Fatalf("建目录失败：%v", err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatalf("写脚本 %s 失败：%v", field.Key, err)
		}
	}
	return root
}

// scriptRoot 把"逻辑 root"（用例里的 `<TMP>`）映射到真临时目录：只有它一致时才换成真目录
// （其余 root —— 例如"进程属于别的项目"那种 —— 原样传下去，于是真实现找不到目录、如实回空）。
func scriptRoot(root string, forRoot string, liveRoot string) string {
	if forRoot == root {
		return liveRoot
	}
	return forRoot
}
