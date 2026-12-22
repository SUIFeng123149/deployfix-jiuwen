package store_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/goldentest"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
)

// 会话库金标对账（阶段二）：同一串写操作 → Python 参考实现 vs Go 实现。
//
// 三层判据：
//  1. **结构**：三张表的列元组 + 规范化 DDL（token 序列）一致 —— 保证 Go 建的库 Python 能读、反之亦然；
//  2. **读回**：get/list/commands/patches/facts 的规范化文本一致（时间戳掩码成 <TS>，格式另由 ts_regex 钉）；
//  3. **双向**：Go 写的库让 **Python**（真实现，经 internal/proc 调）读，Python 写的库让 Go 读，
//     两侧读回包都必须等于金标里那份。
func TestGoldenStore(t *testing.T) {
	cases, expected, err := golden.Load("store")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	tsRe, err := regexp.Compile(golden.Str(expected, "ts_regex"))
	if err != nil {
		t.Fatalf("金标里的 ts_regex 坏了：%v", err)
	}

	// 两条"双向"子测试都要**真 Python**（Go 写的库让 Python 读、Python 写的库让 Go 读）——
	// 参考实现已归档出 `src/`（2026-10-07，见 python-reference/README.md），
	// 没解包出来就**响亮 skip**（不静默、不降级成"只跟自比"）。
	pyRef := goldentest.PyRefDir(t)
	pyEnv := goldentest.PyEnv(pyRef)

	t.Run("schema", func(t *testing.T) {
		db := filepath.Join(t.TempDir(), "sessions.db")
		st, err := store.Open(db)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		got, err := st.SchemaDigest()
		if err != nil {
			t.Fatal(err)
		}
		want := golden.Obj(golden.Value(expected, "schema"))
		if want == nil {
			t.Fatal("金标里没有 schema")
		}
		if !sameSchema(want, got) {
			t.Errorf("schema 不一致\n  参考: %s\n  Go  : %s",
				pyjson.CanonicalString(want), pyjson.CanonicalString(got))
		}
	})

	t.Run("sequences", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "sequences") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			want := mustRecord(t, expected, "sequence", id)
			t.Run(id, func(t *testing.T) {
				db := filepath.Join(t.TempDir(), "sessions.db")
				st, err := store.Open(db)
				if err != nil {
					t.Fatal(err)
				}
				defer st.Close()
				applyOps(t, st, golden.Arr(c, "ops"))
				assertTimestamps(t, st, tsRe, id)

				if got := bundleCanon(t, st, golden.Arr(c, "ops")); got != golden.Str(want, "bundle") {
					t.Errorf("读回包不一致\n  参考: %s\n  Go  : %s", golden.Str(want, "bundle"), got)
				}
				// 重新打开再读（写盘 → 再读这一路不能丢东西）
				if err := st.Close(); err != nil {
					t.Fatal(err)
				}
				reopened, err := store.Open(db)
				if err != nil {
					t.Fatal(err)
				}
				defer reopened.Close()
				if got := bundleCanon(t, reopened, golden.Arr(c, "ops")); got != golden.Str(want, "reopen_bundle") {
					t.Errorf("重开后读回包不一致\n  参考: %s\n  Go  : %s",
						golden.Str(want, "reopen_bundle"), got)
				}
			})
		}
	})

	t.Run("duration", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "duration"))
		if want == nil {
			t.Fatal("金标里没有 duration")
		}
		for _, item := range golden.Arr(cases, "duration_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			expectedText, ok := want.Get(id)
			if !ok {
				t.Fatalf("金标没有耗时用例 %q", id)
			}
			got := store.DurationText(textOrNil(golden.Value(c, "created")), textOrNil(golden.Value(c, "updated")))
			if got != expectedText {
				t.Errorf("[%s] DurationText = %q，参考 %v", id, got, expectedText)
			}
		}
	})

	// ── 双向读写（跨语言的真凭据）────────────────────────────────────────────
	t.Run("go_writes_python_reads", func(t *testing.T) {
		script := filepath.Join(golden.Dir("store"), "readback.py")
		for _, item := range golden.Arr(cases, "sequences") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			want := mustRecord(t, expected, "sequence", id)
			t.Run(id, func(t *testing.T) {
				db := filepath.Join(t.TempDir(), "go-written.db")
				st, err := store.Open(db)
				if err != nil {
					t.Fatal(err)
				}
				applyOps(t, st, golden.Arr(c, "ops"))
				checkpoint(t, st)
				if err := st.Close(); err != nil {
					t.Fatal(err)
				}

				out, err := pythonReadback(script, db, id, pyEnv)
				if err != nil {
					t.Fatalf("Python 读 Go 写的库失败：%v\n%s", err, out)
				}
				var payload struct {
					Bundle string          `json:"bundle"`
					Schema json.RawMessage `json:"schema"`
				}
				if err := json.Unmarshal([]byte(out), &payload); err != nil {
					t.Fatalf("解析 Python 输出失败：%v\n%s", err, out)
				}
				if payload.Bundle != golden.Str(want, "bundle") {
					t.Errorf("Python 读 Go 写的库，读回包与金标不一致\n  金标: %s\n  py  : %s",
						golden.Str(want, "bundle"), payload.Bundle)
				}
			})
		}
	})

	t.Run("python_writes_go_reads", func(t *testing.T) {
		script := filepath.Join(golden.Dir("store"), "make_py_db.py")
		for _, item := range golden.Arr(cases, "sequences") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			want := mustRecord(t, expected, "sequence", id)
			t.Run(id, func(t *testing.T) {
				db := filepath.Join(t.TempDir(), "py-written.db")
				if out, err := proc.RunText([]string{"python3", script, db, id},
					proc.Options{Env: pyEnv}); err != nil {
					t.Fatalf("Python 写库失败：%v\n%s", err, out.Stdout+out.Stderr)
				}
				st, err := store.Open(db)
				if err != nil {
					t.Fatal(err)
				}
				defer st.Close()
				if got := bundleCanon(t, st, golden.Arr(c, "ops")); got != golden.Str(want, "bundle") {
					t.Errorf("Go 读 Python 写的库，读回包与金标不一致\n  金标: %s\n  Go  : %s",
						golden.Str(want, "bundle"), got)
				}
			})
		}
	})
}

// applyOps 按金标 ops 调 Go 的 store API（与 Python 侧 _ops.apply_ops 一一对应）。
func applyOps(t *testing.T, st *store.Store, ops []any) {
	t.Helper()
	for _, raw := range ops {
		op := golden.Obj(raw)
		name := golden.Str(op, "op")
		sessionID := golden.Str(op, "session_id")
		switch name {
		case "create":
			if err := st.Create(sessionID, golden.Str(op, "project_root"),
				golden.Str(op, "deploy_method"), golden.Value(op, "payload")); err != nil {
				t.Fatal(err)
			}
		case "set_state":
			var iteration *int
			if golden.Has(op, "iteration") && golden.Value(op, "iteration") != nil {
				value := int(golden.Int(op, "iteration"))
				iteration = &value
			}
			if err := st.SetState(sessionID, golden.Str(op, "state"), iteration); err != nil {
				t.Fatal(err)
			}
		case "set_summary":
			text := golden.Str(op, "summary")
			if golden.Has(op, "summary_text") {
				text = repeat(golden.Str(op, "summary_text"), int(golden.Int(op, "summary_repeat")))
			}
			if err := st.SetSummary(sessionID, text); err != nil {
				t.Fatal(err)
			}
		case "set_tokens":
			if err := st.SetTokens(sessionID, golden.Value(op, "usage")); err != nil {
				t.Fatal(err)
			}
		case "set_project_facts":
			if err := st.SetProjectFacts(sessionID, golden.Value(op, "facts")); err != nil {
				t.Fatal(err)
			}
		case "add_command":
			var exitCode *int
			if golden.Value(op, "exit_code") != nil {
				value := int(golden.Int(op, "exit_code"))
				exitCode = &value
			}
			if err := st.AddCommand(sessionID, golden.Value(op, "argv"),
				int(golden.Int(op, "tier")), golden.Str(op, "approval"), exitCode); err != nil {
				t.Fatal(err)
			}
		case "add_patch":
			if err := st.AddPatch(sessionID, golden.Str(op, "path"),
				golden.Bool(op, "approved"), golden.Str(op, "diff")); err != nil {
				t.Fatal(err)
			}
		case "delete":
			if err := st.Delete(sessionID); err != nil {
				t.Fatal(err)
			}
		case "raw_sql":
			if err := st.ExecRaw(golden.Str(op, "sql")); err != nil {
				t.Fatal(err)
			}
		case "get":
			// 读操作：读回包里体现
		default:
			t.Fatalf("未知 op：%s", name)
		}
	}
}

// bundleCanon 复刻 Python `_ops.read_bundle` + mask + canon（两侧比这个字符串）。
func bundleCanon(t *testing.T, st *store.Store, ops []any) string {
	t.Helper()
	targets := []string{}
	for _, raw := range ops {
		op := golden.Obj(raw)
		if kind := golden.Str(op, "op"); kind == "create" || kind == "get" {
			targets = append(targets, golden.Str(op, "session_id"))
		}
	}
	gets := pyjson.NewObject()
	for _, sid := range targets {
		rec, err := st.Get(sid)
		if err != nil {
			t.Fatal(err)
		}
		gets.Set(sid, rec)
	}
	list, err := st.List(20)
	if err != nil {
		t.Fatal(err)
	}
	commands, err := st.Commands("s1")
	if err != nil {
		t.Fatal(err)
	}
	patches, err := st.Patches("s1")
	if err != nil {
		t.Fatal(err)
	}
	facts, err := st.ProjectFacts("s1")
	if err != nil {
		t.Fatal(err)
	}
	bundle := pyjson.NewObjectFrom(
		pyjson.F("get", gets),
		pyjson.F("list", toAnySlice(list)),
		pyjson.F("commands", toAnySlice(commands)),
		pyjson.F("patches", toAnySlice(patches)),
		pyjson.F("facts", facts),
	)
	return pyjson.CanonicalString(maskTimestamps(bundle))
}

func toAnySlice(items []*pyjson.Object) []any {
	out := make([]any, len(items))
	for i, item := range items {
		out[i] = item
	}
	return out
}

// maskTimestamps 把 ISO 时间戳值换成 `<TS>`（写入时的 now 两侧必然不同）。
func maskTimestamps(v any) any {
	switch x := v.(type) {
	case string:
		if isISOTimestamp(x) {
			return "<TS>"
		}
		return x
	case *pyjson.Object:
		if x == nil {
			return nil
		}
		out := pyjson.NewObject()
		for _, f := range x.Fields() {
			out.Set(f.Key, maskTimestamps(f.Value))
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = maskTimestamps(item)
		}
		return out
	default:
		return v
	}
}

var isoRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\+00:00|Z)$`)

func isISOTimestamp(text string) bool { return isoRe.MatchString(text) }

// assertTimestamps 钉住写盘时间戳的**格式**（金标里被掩码了，格式单独断言）。
func assertTimestamps(t *testing.T, st *store.Store, pattern *regexp.Regexp, label string) {
	t.Helper()
	rows, err := st.DB().Query("SELECT id, created_at, updated_at FROM sessions")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var id, created, updated string
		if err := rows.Scan(&id, &created, &updated); err != nil {
			t.Fatal(err)
		}
		seen++
		if !pattern.MatchString(created) || !pattern.MatchString(updated) {
			t.Errorf("[%s] %s 的时间戳格式不对：created=%q updated=%q（期望匹配 %s）",
				label, id, created, updated, pattern.String())
		}
	}
	_ = seen
}

func checkpoint(t *testing.T, st *store.Store) {
	t.Helper()
	if err := st.ExecRaw("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
}

// pythonReadback 用真 Python 读一个库（经 internal/proc，顺带用上容错解码）。
// env 里挂着 `DEPLOYFIX_REF`（参考实现已归档，见 python-reference/README.md）。
func pythonReadback(script, db, seqID string, env []string) (string, error) {
	res, err := proc.RunText([]string{"python3", script, db, seqID}, proc.Options{Env: env})
	out := res.Stdout + res.Stderr
	if err != nil {
		return out, err
	}
	trimmed := out
	for len(trimmed) > 0 && (trimmed[len(trimmed)-1] == '\n' || trimmed[len(trimmed)-1] == '\r') {
		trimmed = trimmed[:len(trimmed)-1]
	}
	if trimmed == "" {
		return out, errors.New("Python 没有输出")
	}
	// 只取最后一行 JSON（前面的 stderr 噪声可能混进来）
	if idx := lastIndexByte(trimmed, '\n'); idx >= 0 {
		trimmed = trimmed[idx+1:]
	}
	return trimmed, nil
}

func lastIndexByte(text string, b byte) int {
	for i := len(text) - 1; i >= 0; i-- {
		if text[i] == b {
			return i
		}
	}
	return -1
}

func sameSchema(want, got *pyjson.Object) bool {
	if want.Len() != got.Len() {
		return false
	}
	for _, f := range want.Fields() {
		other, ok := got.Get(f.Key)
		if !ok {
			return false
		}
		wantRec, _ := f.Value.(*pyjson.Object)
		gotRec, _ := other.(*pyjson.Object)
		if wantRec == nil || gotRec == nil {
			return false
		}
		wantCols, _ := wantRec.Get("columns")
		gotCols, _ := gotRec.Get("columns")
		if pyjson.CanonicalString(wantCols) != pyjson.CanonicalString(gotCols) {
			return false
		}
		// DDL 比"去掉所有空白后的 token 序列"（格式差异不算差异，token 差异算）
		wantDDL, _ := wantRec.Get("ddl")
		gotDDL, _ := gotRec.Get("ddl")
		if stripSpaces(asString(wantDDL)) != stripSpaces(asString(gotDDL)) {
			return false
		}
	}
	return true
}

func asString(v any) string {
	text, _ := v.(string)
	return text
}

func stripSpaces(text string) string {
	out := make([]rune, 0, len(text))
	for _, r := range text {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			continue
		}
		out = append(out, r)
	}
	return string(out)
}

func repeat(text string, times int) string {
	out := ""
	for i := 0; i < times; i++ {
		out += text
	}
	return out
}

func textOrNil(v any) any {
	if v == nil {
		return nil
	}
	if s, ok := v.(string); ok {
		return s
	}
	return nil
}

func mustRecord(t *testing.T, expected *pyjson.Object, group, id string) *pyjson.Object {
	t.Helper()
	groupObj := golden.Obj(golden.Value(expected, group))
	if groupObj == nil {
		t.Fatalf("expected.json 里没有分组 %q", group)
	}
	record := golden.Obj(golden.Value(groupObj, id))
	if record == nil {
		t.Fatalf("expected.json 的 %s 里没有用例 %q", group, id)
	}
	return record
}

var _ = os.Getenv
