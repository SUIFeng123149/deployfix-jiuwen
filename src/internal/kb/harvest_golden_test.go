package kb_test

import (
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/pyjson"
)

func TestGoldenKBHarvest(t *testing.T) {
	cases, expected, err := golden.Load("kbharvest")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = liveHomeReplace(cases)
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	seen := 0
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		got := runKBHarvestCase(t, c)
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id, shortenKB(wantCanon, 1600),
				shortenKB(gotCanon, 1600))
		}
	}
	if seen != 25 {
		t.Errorf("金标里共有 25 条用例，实际遍历到 %d 条", seen)
	}
}

// ── 假件（与 `testdata/golden/kbharvest/regen.py` 的 `_WriteConn` / `_FakeSQLite` 一一对应）──

type hbFake struct {
	calls []*pyjson.Object
	opens []any
}

// Open 记一次 `sqlite3.connect`（DSN 逐字进 opens）。
func (f *hbFake) Open(dsn string) (kb.SQLiteConn, error) {
	f.opens = append(f.opens, pyjson.NewObjectFrom(
		pyjson.F("sqlite", "connect"), pyjson.F("dsn", dsn)))
	return &hbConn{owner: f}, nil
}

var hbDDLPrefixes = []string{"create", "drop", "pragma", "begin", "commit"}

type hbConn struct{ owner *hbFake }

func (c *hbConn) Execute(sql string, args ...any) (kb.SQLiteCursor, error) {
	lowered := strings.ToLower(strings.TrimLeft(sql, " \t\n\r"))
	if strings.Contains(lowered, "sqlite_master") {
		return hbCursor{}, nil // `_migrate_legacy_fts` 的探测
	}
	for _, prefix := range hbDDLPrefixes {
		if strings.HasPrefix(lowered, prefix) {
			return hbCursor{}, nil
		}
	}
	params := make([]any, 0, len(args))
	params = append(params, args...)
	c.owner.calls = append(c.owner.calls, pyjson.NewObjectFrom(
		pyjson.F("sqlite", "execute"), pyjson.F("sql", sql), pyjson.F("params", params)))
	return hbCursor{}, nil
}

func (c *hbConn) Close() {}

type hbCursor struct{}

func (hbCursor) FetchOne() (kb.Row, bool, error) { return nil, false, nil }
func (hbCursor) FetchAll() ([]kb.Row, error)     { return []kb.Row{}, nil }

func (f *hbFake) IsFile(string) bool { return false }
func (f *hbFake) IsDir(string) bool  { return false }

func hbExpandUser(path string) string {
	if strings.HasPrefix(path, "~") {
		return "<HOME>" + path[1:]
	}
	return path
}

// harvestDeps 组装写面注入面：检索面 7 项（只有 `ExpandUser` 真的被用到）+ 写面 3 项。
func (f *hbFake) harvestDeps(c *pyjson.Object) kb.HarvestDeps {
	return kb.HarvestDeps{
		Deps: kb.Deps{
			FS:         f,
			SQLite:     f,
			ExpandUser: hbExpandUser,
			HTTP: func(kb.HTTPGet) ([]byte, error) {
				return nil, errors.New("kbharvest 域不出网")
			},
			Env:     func(string) string { return "" },
			GateEnv: func(string) string { return "1" },
			NewVectorStore: func(string, *kb.Embedder) (kb.VectorStore, error) {
				return nil, kb.VectorDepsMissing{Missing: "chromadb"}
			},
		},
		SQLiteWrite: f,
		UUID:        func() string { return golden.Str(c, "uuid") },
		NowUTCISO:   func() string { return golden.Str(c, "now") },
	}
}

func runKBHarvestCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	fake := &hbFake{}
	deps := fake.harvestDeps(c)
	switch fn := golden.Str(c, "fn"); fn {
	case "harvest_session":
		input := kb.HarvestInput{
			SessionID:     golden.Str(c, "session_id"),
			ProjectRoot:   golden.Str(c, "project_root"),
			DeployMethod:  golden.Str(c, "deploy_method"),
			Stack:         golden.Str(c, "stack"),
			Commands:      hbObjectsOf(golden.Value(c, "commands")),
			Patches:       hbObjectsOf(golden.Value(c, "patches")),
			SessionDir:    golden.Str(c, "session_dir"),
			Summary:       golden.Str(c, "summary"),
			FailingOutput: golden.Str(c, "failing_output"),
			EnvSnapshot:   asKBObject(golden.Value(c, "env_snapshot")),
		}
		caseRow, err := kb.HarvestSession(deps, kbConfigOf(c), input)
		if err != nil {
			return hbCase(fake, nil)
		}
		return hbCase(fake, caseRow.Object())

	case "harvest_index_case":
		count, err := kb.HarvestIndexCase(deps, kbConfigOf(c), hbFixCaseOf(c))
		if err != nil {
			return hbCase(fake, nil)
		}
		return hbCase(fake, pyjson.NewObjectFrom(pyjson.F("count", count)))

	case "constants":
		return hbCase(fake, hbConstants())

	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil
	}
}

// hbObjectsOf 把用例里的对象数组折成 `[]*pyjson.Object`（`commands` / `patches`）。
func hbObjectsOf(value any) []*pyjson.Object {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]*pyjson.Object, 0, len(items))
	for _, raw := range items {
		obj := asKBObject(raw)
		if obj != nil {
			out = append(out, obj)
		}
	}
	return out
}

func hbFixCaseOf(c *pyjson.Object) *kb.FixCase {
	given := asKBObject(golden.Value(c, "case"))
	fields := []pyjson.Field{
		pyjson.F("id", ""), pyjson.F("sig_hash", ""), pyjson.F("kind", "text"),
		pyjson.F("stack", ""), pyjson.F("deploy_method", ""), pyjson.F("symptom", ""),
		pyjson.F("root_cause", ""), pyjson.F("steps", []any{}),
		pyjson.F("verification", ""), pyjson.F("session_id", ""),
		pyjson.F("env_snapshot", pyjson.NewObject()), pyjson.F("status", "candidate"),
		pyjson.F("votes", 0), pyjson.F("created_at", ""),
	}
	merged := pyjson.NewObject()
	for _, field := range fields {
		if given != nil {
			if value, present := given.Get(field.Key); present {
				merged.Set(field.Key, value)
				continue
			}
		}
		merged.Set(field.Key, field.Value)
	}
	row, err := kb.CaseFromObject(merged)
	if err != nil {
		panic("kbharvest 用例的 case 形状不合法：" + err.Error())
	}
	return row
}

func hbCase(fake *hbFake, result *pyjson.Object) *pyjson.Object {
	callsAny := make([]any, 0, len(fake.calls))
	for _, item := range fake.calls {
		callsAny = append(callsAny, item)
	}
	if result == nil {
		result = pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
	}
	return pyjson.NewObjectFrom(
		pyjson.F("result", result),
		pyjson.F("opens", fake.opens),
		pyjson.F("calls", callsAny),
	)
}

func hbConstants() *pyjson.Object {
	noise := []any{}
	for _, item := range kb.HarvestNoiseCommands {
		noise = append(noise, item)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("harvest_id_prefix", kb.HarvestIDPrefix),
		pyjson.F("harvest_id_chars", kb.HarvestIDChars),
		pyjson.F("symptom_chars", kb.HarvestSymptomChars),
		pyjson.F("root_cause_chars", kb.HarvestRootCauseChars),
		pyjson.F("step_chars", kb.HarvestStepChars),
		pyjson.F("diff_lines", kb.HarvestDiffLines),
		pyjson.F("diff_line_chars", kb.HarvestDiffLineChars),
		pyjson.F("diff_join", kb.HarvestDiffJoin),
		pyjson.F("verification", kb.HarvestVerification),
		pyjson.F("status", kb.HarvestStatus),
		pyjson.F("patch_prefix", kb.HarvestPatchPrefix),
		pyjson.F("patch_unknown_path", kb.HarvestPatchUnknownPath),
		pyjson.F("noise_commands", noise),
		pyjson.F("index_doc_id_prefix", kb.IndexDocIDPrefix),
		pyjson.F("index_url_scheme", kb.IndexURLScheme),
		pyjson.F("index_title_prefix", kb.IndexTitlePrefix),
		pyjson.F("index_on_harvest_key", kb.IndexOnHarvestKey),
		pyjson.F("chunk_size_default", kb.ChunkSizeDefault),
		pyjson.F("chunk_overlap_default", kb.ChunkOverlapDefault),
	)
}
