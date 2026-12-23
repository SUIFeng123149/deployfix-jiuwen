package kb_test

import (
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/pyjson"
)

// 金标域 `kbharvest` 的 Go 侧重放（P3 第十四块）：**Agent 成功路径的两个写面**。
//
// 冻的是（详见 `testdata/golden/kbharvest/regen.py` 文件头的判据表）：
//  1. 案例落库那一次写（SQL + 14 列参数，**打码之后**的）+ 返回的案例（**没打码**的那一份）；
//  2. 命令/补丁记录的筛选与截断（噪声命令、`exit_code == 0`、`int(tier) >= 1`、
//     `[:200]` / `[:120]` / 最多 4 行）；
//  3. write-through 索引的 `[kb].index_on_harvest` 假值回落 + 正文拼法 + 500/50 分块 +
//     每个分块三条写语句（`DELETE` → `kb_chunks` → `kb_fts`）的次序与参数。
//
// **假件与 regen 侧一一对应**：假**可写**连接（connect 的 DSN 进 `opens`、DML 的 SQL+参数进
// `calls`；建表/`commit`/`sqlite_master` 探测**不进**契约 —— 那是驱动形态）、假 uuid、
// 假时钟。`GateEnv` 一律"全开" —— 金标重放走的是注入的假件，生产闸门由 `assembly_test.go`
// 的哨兵单测单独钉。
func TestGoldenKBHarvest(t *testing.T) {
	cases, expected, err := golden.Load("kbharvest")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = liveHomeReplace(cases) // `<LIVE_HOME>` / `<REAL_HOME>` → `<HOME>`（与 regen 的掩码口径一致）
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

// hbDDLPrefixes 与 regen 的 `_WRITE_DDL_PREFIXES` 逐字一致：
// 建表 / pragma / 事务控制**不进契约**（Go 侧只有 Execute 一个原语，参考实现是
// `executescript` + `commit` —— 驱动形态不同，见 regen 文件头第 1 条）。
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

// Close **刻意不进 calls**：参考实现从不 close（Go 侧必须 close，关闭时机不是判据）。
func (c *hbConn) Close() {}

// hbCursor 是写语句的游标：Go 侧必须把结果集读干净（`database/sql` 的连接释放），
// 参考实现不读 —— **不记 calls**（驱动形态）。
type hbCursor struct{}

func (hbCursor) FetchOne() (kb.Row, bool, error) { return nil, false, nil }
func (hbCursor) FetchAll() ([]kb.Row, error)     { return []kb.Row{}, nil }

func (f *hbFake) IsFile(string) bool { return false }
func (f *hbFake) IsDir(string) bool  { return false }

// hbExpandUser 与 regen 的 `os.path.expanduser` 假件同形（`~` 展开成金标里的 `<HOME>`）。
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

// ── 逐条用例 ────────────────────────────────────────────────────────────────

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

// hbFixCaseOf 复用**生产的那一份** `kb.CaseFromObject`（键名与列序同一个事实来源）：
// 补齐 14 列再解回 `*kb.FixCase`，而不是在测试里手搓一个转换。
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

// hbCase 把结果与 `calls` / `opens` 折成一条金标行（`result == nil` 表示"这一条必须报错"）。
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

// hbConstants 走**生产的那一份**常量（§10.4 第 133 条：测试要重放生产那一份）。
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
