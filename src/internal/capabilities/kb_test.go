package capabilities_test

import (
	"fmt"
	"strings"
	"testing"

	"deployfix/src/internal/capabilities"
)

// ── 知识库探测面的注入件（单测用的最简假件；金标那套在 golden_test.go 里）────────

type stubKBFS struct {
	files map[string]bool
	dirs  map[string]bool
}

func (s stubKBFS) IsFile(path string) bool { return s.files[path] }
func (s stubKBFS) IsDir(path string) bool  { return s.dirs[path] }

type stubKBCounter struct {
	value  int64
	hasRow bool
	err    error
	closed int
}

func (s *stubKBCounter) Count(string) (int64, bool, error) { return s.value, s.hasRow, s.err }
func (s *stubKBCounter) Close()                            { s.closed++ }

type stubKBDB struct {
	counter  *stubKBCounter
	openErr  error
	dsn      string
	openCall int
}

func (s *stubKBDB) Open(dsn string) (capabilities.KBCounter, error) {
	s.dsn = dsn
	s.openCall++
	if s.openErr != nil {
		return nil, s.openErr
	}
	return s.counter, nil
}

func stubKBDeps() (capabilities.KBDeps, *stubKBDB) {
	db := &stubKBDB{counter: &stubKBCounter{}}
	return capabilities.KBDeps{
		ExpandUser: func(path string) string { return path },
		FS:         stubKBFS{},
		SQLite:     db,
		FindSpec:   func(string) bool { return false },
	}, db
}

// 装配守卫：知识库探测面的四个注入点**一个都不能缺**（§10.4 第 43 条）。
//
// 每个零值注入点都会静默给出假结论：没有家目录 → 路径错、没有文件系统 → 永远"没建索引"、
// 没有 sqlite → 永远 0 条案例、没有 find_spec → 永远"可选依赖没装"。
// 金标冻不住装配（金标里它们永远是注入的），所以这里逐个钉住。
func TestKBRequiresEveryInjectionPoint(t *testing.T) {
	base, _ := stubKBDeps()
	cases := map[string]capabilities.KBDeps{
		"ExpandUser": {FS: base.FS, SQLite: base.SQLite, FindSpec: base.FindSpec},
		"FS":         {ExpandUser: base.ExpandUser, SQLite: base.SQLite, FindSpec: base.FindSpec},
		"SQLite":     {ExpandUser: base.ExpandUser, FS: base.FS, FindSpec: base.FindSpec},
		"FindSpec":   {ExpandUser: base.ExpandUser, FS: base.FS, SQLite: base.SQLite},
	}
	for name, deps := range cases {
		func() {
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Fatalf("缺 %s 时应当 panic（装配缺口不许静默降级）", name)
				}
				if !strings.Contains(fmt.Sprint(recovered), name) {
					t.Fatalf("panic 文案应当点明缺的是 %s：%v", name, recovered)
				}
			}()
			_ = capabilities.KB(deps, nil)
		}()
	}
}

// `kb` 对象的**键序**是契约（原样进 `/api/v1/capabilities` 的 JSON），而金标比对走
// `CanonicalString`（键排序）看不出顺序 —— docs §10.4 第 49 条。
//
// `vector_error` 是**追加在最后**的那一列（参考实现用 `out["vector_error"] = …`）。
func TestKBKeepsFieldOrder(t *testing.T) {
	deps, _ := stubKBDeps()
	base := []string{"mode", "vector", "vector_requested", "vector_deps",
		"vector_index_present", "cases"}

	compareFieldOrder(t, "kb", fieldKeys(capabilities.KB(deps, nil)), base)

	withError := capabilities.KB(deps, map[string]any{
		"kb": map[string]any{"vector": true}})
	compareFieldOrder(t, "kb(vector_error)",
		fieldKeys(withError), append(append([]string{}, base...), "vector_error"))
}

// `_kb_cases` 的三条纪律单测（金标只覆盖了假件那条；这里把它们落到真实现上）：
//
//   - `kb.db` 不在 → **一次 sqlite 调用都没有**；
//   - 连接失败 → 0（没有连接可关）；
//   - 计数炸掉 → 0，但**连接必须关**（参考实现的 `finally`）。
func TestKBCasesClosesAndDegrades(t *testing.T) {
	deps, db := stubKBDeps()
	if got := capabilities.KBCases(deps, "/srv/kb"); got != 0 || db.openCall != 0 {
		t.Fatalf("库不存在时不该打开 sqlite：count=%d open=%d", got, db.openCall)
	}

	deps.FS = stubKBFS{files: map[string]bool{"/srv/kb/kb.db": true}}
	deps.SQLite = &stubKBDB{openErr: fmt.Errorf("connect boom")}
	if got := capabilities.KBCases(deps, "/srv/kb"); got != 0 {
		t.Fatalf("连接失败应当是 0，得到 %d", got)
	}

	counter := &stubKBCounter{err: fmt.Errorf("execute boom")}
	deps.SQLite = &stubKBDB{counter: counter}
	if got := capabilities.KBCases(deps, "/srv/kb"); got != 0 || counter.closed != 1 {
		t.Fatalf("执行失败应当回 0 且关连接：count=%d closed=%d", got, counter.closed)
	}

	counter = &stubKBCounter{value: 9, hasRow: true}
	deps.SQLite = &stubKBDB{counter: counter}
	if got := capabilities.KBCases(deps, "/srv/kb"); got != 9 || counter.closed != 1 {
		t.Fatalf("正常计数应当是 9 且关连接：count=%d closed=%d", got, counter.closed)
	}
}

// 只读 DSN 的形状是契约（`file:<db>?mode=ro`）：**绝不建库建表**是能力上报的底线。
func TestKBCasesUsesReadOnlyDSN(t *testing.T) {
	deps, db := stubKBDeps()
	deps.FS = stubKBFS{files: map[string]bool{"/srv/kb/kb.db": true}}
	db.counter = &stubKBCounter{value: 1, hasRow: true}
	_ = capabilities.KBCases(deps, "/srv/kb")
	if db.dsn != "file:/srv/kb/kb.db?mode=ro" {
		t.Fatalf("只读 DSN 形状不对：%q", db.dsn)
	}
}
