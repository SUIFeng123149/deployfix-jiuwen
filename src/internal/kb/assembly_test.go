package kb_test

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/pyjson"
)

// 装配守卫（每个新包两条，逐项点名）——
// 一个注入点没接上就是**假判据**（缺 SQLite 检索恒为空、缺 GateEnv 出网闸门判定失效、
// 缺 NewVectorStore 向量降级分支永远走不到），所以这里既钉"全接上"，
// 也钉"少一个必须点名 panic"（docs §10.4 第 69 条）。

// TestSystemHasEveryInjectionPoint 生产装配 7 项逐项非 nil。
func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := kb.System(kb.SystemOptions{GateEnv: func(string) string { return "" }})
	checks := []struct {
		name  string
		value any
	}{
		{"FS", system.FS}, {"SQLite", system.SQLite}, {"ExpandUser", system.ExpandUser},
		{"HTTP", system.HTTP}, {"Env", system.Env}, {"GateEnv", system.GateEnv},
		{"NewVectorStore", system.NewVectorStore},
	}
	if len(checks) != kb.InjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), kb.InjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
}

func TestProductionHTTPKeepsGitHubRateLimitGuidance(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Retry-After", "7")
		response.WriteHeader(http.StatusForbidden)
		_, _ = response.Write([]byte(`{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again."}`))
	}))
	defer server.Close()

	system := kb.System(kb.SystemOptions{
		GateEnv: func(name string) string {
			if name == kb.EnvAllowNetwork {
				return "1"
			}
			return ""
		},
	})
	_, err := system.HTTP(kb.HTTPGet{URL: server.URL, TimeoutSeconds: 2})
	var httpErr *kb.PyHTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("403 没有保留为 PyHTTPError：%T / %v", err, err)
	}
	if httpErr.Status != 403 || httpErr.RetryAfter != "7" || httpErr.Kind != "secondary_rate_limit" {
		t.Fatalf("没有保留 GitHub 的二次限流说明：%+v", httpErr)
	}
}

func TestProductionHTTPReachesGitHubSearch(t *testing.T) {
	if os.Getenv("DEPLOYFIX_KB_LIVE_TEST") != "1" {
		t.Skip("set DEPLOYFIX_KB_LIVE_TEST=1 and GITHUB_TOKEN to exercise the real GitHub transport")
	}
	token := os.Getenv(kb.TokenEnv)
	if token == "" {
		t.Skip("live test skipped: GITHUB_TOKEN is not set")
	}
	system := kb.System(kb.SystemOptions{GateEnv: os.Getenv})
	request := kb.HTTPGet{
		URL: kb.IngestSearchURL(kb.BuildSearchQueries("docker/compose")[0], 1),
		Headers: [][2]string{
			{"Accept", kb.IngestAccept},
			{"Authorization", "Bearer " + token},
		},
		TimeoutSeconds: kb.IngestTimeoutSeconds,
	}
	body, err := system.HTTP(request)
	if err != nil {
		var httpErr *kb.PyHTTPError
		if errors.As(err, &httpErr) {
			t.Fatalf("GitHub Search failed: status=%d kind=%q retry_after=%q", httpErr.Status, httpErr.Kind, httpErr.RetryAfter)
		}
		t.Fatalf("GitHub Search failed: %T %v", err, err)
	}
	if len(body) == 0 {
		t.Fatal("GitHub Search returned an empty body")
	}
}

// TestRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
//
// **值类型装箱进 `any` 之后不等于 nil**（§10.4 第 69 条）—— 所以这里必须在
// `Deps` 上直接置 nil 再判，不能走 `any` 中转。
func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := kb.System(kb.SystemOptions{GateEnv: func(string) string { return "" }})
	drops := []struct {
		name string
		drop func(d *kb.Deps)
	}{
		{"FS", func(d *kb.Deps) { d.FS = nil }},
		{"SQLite", func(d *kb.Deps) { d.SQLite = nil }},
		{"ExpandUser", func(d *kb.Deps) { d.ExpandUser = nil }},
		{"HTTP", func(d *kb.Deps) { d.HTTP = nil }},
		{"Env", func(d *kb.Deps) { d.Env = nil }},
		{"GateEnv", func(d *kb.Deps) { d.GateEnv = nil }},
		{"NewVectorStore", func(d *kb.Deps) { d.NewVectorStore = nil }},
	}
	if len(drops) != kb.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), kb.InjectionPointCount())
	}
	for _, drop := range drops {
		func() {
			broken := base
			drop.drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("drop %s 之后 Require() 没有 panic（= 假判据的入口）", drop.name)
					return
				}
				message := ""
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message, _ = recovered.(string)
				}
				if !strings.Contains(message, drop.name) {
					t.Errorf("drop %s 的 panic 没有点名它：%s", drop.name, message)
				}
			}()
			broken.Require()
		}()
	}
}

// TestGateConstantsAreDistinctAndNamed 本层的出网闸门是**一道新闸门**：
// 命名沿用家族（`DEPLOYFIX_<层>_ALLOW_NETWORK`），但**不能**与既有三道撞名
// （工具层 http_probe / verify 探本机端口 / 子进程那道，各自探的目标不同）。
func TestGateConstantsAreDistinctAndNamed(t *testing.T) {
	if !strings.HasPrefix(kb.EnvAllowNetwork, "DEPLOYFIX_") ||
		!strings.HasSuffix(kb.EnvAllowNetwork, "_ALLOW_NETWORK") {
		t.Errorf("闸门名不符合家族命名：%q", kb.EnvAllowNetwork)
	}
	others := []string{
		"DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS",
		"DEPLOYFIX_TOOLS_ALLOW_NETWORK",
		"DEPLOYFIX_VERIFY_ALLOW_NETWORK",
		"DEPLOYFIX_SELFCHECK_ALLOW_NETWORK",
		"DEPLOYFIX_DEPS_ALLOW_WRITE",
	}
	for _, other := range others {
		if kb.EnvAllowNetwork == other {
			t.Errorf("kb 的出网闸门与 %s 撞名（两道闸门探的目标不同，不能共用）", other)
		}
	}
	if !strings.Contains(kb.GateNote(kb.EnvAllowNetwork), kb.EnvAllowNetwork) {
		t.Error("GateNote 没有点名环境变量")
	}
}

// TestGateClosedNeverTouchesPrimitives 闸门关着时**一个请求都不发**，
// 而且措辞是"这一步没做"（点名环境变量）——
// **不是**参考实现里"试过了但没结果"那个形状。
//
// **判据是落痕哨兵**：把闸门判定从生产原语上摘掉，这条立刻红；
// 而且它红的时候**不会真的出网**（下面那个 URL 是**畸形**的：`http.NewRequest` 直接失败，
// 一次连接都不会尝试 —— 本机"真连一个 https 地址"是断网事故原型，docs §10.4 第 55 条）。
func TestGateClosedNeverTouchesPrimitives(t *testing.T) {
	kb.ResetSentinels()
	closed := func(string) string { return "" }
	system := kb.System(kb.SystemOptions{GateEnv: closed})

	if !kb.GateClosedNetwork(closed) {
		t.Fatal("闸门关着却仍报关着=false")
	}
	if kb.GateClosedNetwork(func(string) string { return "1" }) {
		t.Fatal("闸门开着却仍报关着")
	}

	// ① 生产出网原语：畸形 URL + 闸门关着 → 回"闸门未开"且一次请求都不发。
	_, err := system.HTTP(kb.HTTPGet{URL: "http://[::1", TimeoutSeconds: 1})
	if err == nil {
		t.Fatal("闸门关着时 HTTP 原语没有如实回错")
	}
	if !errors.Is(err, kb.ErrNetworkGateClosed) {
		t.Errorf("闸门关着时的错误不是 ErrNetworkGateClosed：%v", err)
	}
	if !strings.Contains(err.Error(), kb.EnvAllowNetwork) {
		t.Errorf("闸门关着的错误没有点名环境变量：%v", err)
	}
	if calls := kb.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着却记到了 %d 次出网（落痕哨兵）", calls)
	}

	// ② 业务层**进门第一步**：关着时连 HTTP 原语都不该被走到（假件被调用即失败）。
	touched := false
	guard := kb.Deps{
		FS:             system.FS,
		SQLite:         system.SQLite,
		ExpandUser:     system.ExpandUser,
		Env:            system.Env,
		GateEnv:        closed,
		NewVectorStore: system.NewVectorStore,
		HTTP: func(kb.HTTPGet) ([]byte, error) {
			touched = true
			return nil, errors.New("不该走到这里")
		},
	}
	issues, err := kb.SearchProjectIssues(guard, "owner/repo", "docker compose 启动失败", 3, nil)
	if !errors.Is(err, kb.ErrNetworkGateClosed) {
		t.Fatalf("闸门关着时 SearchProjectIssues 没有如实回 ErrNetworkGateClosed：%v", err)
	}
	if len(issues) != 0 {
		t.Errorf("闸门关着时竟然回了 %d 条 issue", len(issues))
	}
	if touched {
		t.Error("闸门关着时仍然走到了 HTTP 原语（业务层没有'进门第一步'）")
	}
	if calls := kb.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着却记到了 %d 次出网（落痕哨兵）", calls)
	}
	// ③ 没开闸但**本来就不会出网**的那条路（一个词都不剩）也不该被当成"闸门关着"。
	open := kb.System(kb.SystemOptions{GateEnv: func(string) string { return "1" }})
	empty, err := kb.SearchProjectIssues(open, "owner/repo", "a ab :: //", 3, nil)
	if err != nil || len(empty) != 0 {
		t.Errorf("没有查询词时应当回空表且不报错：%v / %d", err, len(empty))
	}
	if calls := kb.NetworkCalls(); calls != 0 {
		t.Errorf("没有查询词时不该出网：%d", calls)
	}
}

// TestProductionVectorBackendDegradesWithoutAPIKey 可选向量后端在缺配置/缺 key 时明确降级。
func TestProductionVectorBackendDegradesWithoutAPIKey(t *testing.T) {
	kb.ResetSentinels()
	system := kb.System(kb.SystemOptions{GateEnv: func(string) string { return "" }})
	store, err := system.NewVectorStore("/x/chroma", kb.NewEmbedder(nil))
	if store != nil {
		t.Error("未配置 embedding API 时不应构造向量后端")
	}
	var missing kb.VectorDepsMissing
	if !errors.As(err, &missing) {
		t.Fatalf("未配置 embedding API 时没有如实回 VectorDepsMissing：%v", err)
	}
	if !strings.Contains(missing.Missing, "embedding") {
		t.Errorf("降级原因没有点名 embedding 配置：%q", missing.Missing)
	}
	if !strings.Contains(missing.Error(), "纯 BM25 关键词检索") {
		t.Errorf("降级文案没有说明 BM25 兜底：%q", missing.Error())
	}
	if calls := kb.VectorBackendCalls(); calls != 1 {
		t.Errorf("向量后端原语的调用计数不对：%d", calls)
	}

	// 整条链上的形态：`[kb] vector = true` → mode bm25 + vector_error 记原因（**不崩**）。
	fake := &kbFake{env: map[string]string{}, vectorBackend: "missing"}
	engine, err := kb.NewKnowledgeBase(fake.deps(), map[string]any{"kb": map[string]any{"vector": true}})
	if err != nil {
		t.Fatalf("开了 vector 但缺依赖时不该报错（参考实现降级）：%v", err)
	}
	defer engine.Close()
	if engine.Mode() != "bm25" {
		t.Errorf("缺依赖时模式应当是 bm25：%q", engine.Mode())
	}
	if !engine.VectorEnabled {
		t.Error("vector_enabled 应当如实反映配置（true），而不是被降级改掉")
	}
	if !strings.Contains(engine.VectorError, "chromadb") {
		t.Errorf("vector_error 没有记下降级原因：%q", engine.VectorError)
	}
	if engine.Vector != nil {
		t.Error("降级之后 vector 必须为 nil（否则 mode 会自称 vector）")
	}
}

// TestReadOnlyDSNAndWritesRejected **只读底线**：真 sqlite 上"读得到、写不了"。
//
// 判据（换掉 DSN 就是另一个判据）：`ReadOnlyDSN` 的形状 + 真库上 `CREATE TABLE` 被拒。
// 这是本层的**安全判据**：Go 版这一层绝不写知识库（写面根本没迁）。
func TestReadOnlyDSNAndWritesRejected(t *testing.T) {
	if got := kb.ReadOnlyDSN("/srv/kb/kb.db"); got != "file:/srv/kb/kb.db?mode=ro" {
		t.Fatalf("只读 DSN 的形状变了：%q", got)
	}
	if got := kb.ReadOnlyDSN("file:/x?mode=ro"); got != "file:/x?mode=ro" {
		t.Errorf("已经是 DSN 的入参应当原样透传：%q", got)
	}

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "kb.db")
	writer, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("建测试库失败：%v", err)
	}
	if _, err := writer.Exec("CREATE TABLE cases (id TEXT, sig_hash TEXT)"); err != nil {
		t.Fatalf("建表失败：%v", err)
	}
	if _, err := writer.Exec("INSERT INTO cases (id, sig_hash) VALUES ('c1', 's1')"); err != nil {
		t.Fatalf("插行失败：%v", err)
	}
	_ = writer.Close()

	system := kb.System(kb.SystemOptions{GateEnv: func(string) string { return "" }})
	conn, err := system.SQLite.Open(dbPath)
	if err != nil {
		t.Fatalf("只读打开真库失败：%v", err)
	}
	defer conn.Close()
	cursor, err := conn.Execute("SELECT id, sig_hash FROM cases WHERE sig_hash=?", "s1")
	if err != nil {
		t.Fatalf("只读查询失败：%v", err)
	}
	row, hasRow, err := cursor.FetchOne()
	if err != nil || !hasRow {
		t.Fatalf("只读查询没拿到行：%v / %v", err, hasRow)
	}
	if len(row) != 2 || row[0] != "c1" || row[1] != "s1" {
		t.Fatalf("行内容不对：%#v", row)
	}
	for _, statement := range []string{
		"CREATE TABLE t2 (x TEXT)",
		"INSERT INTO cases (id) VALUES ('c2')",
		"DELETE FROM cases",
	} {
		if _, err := conn.Execute(statement); err == nil {
			t.Errorf("只读连接竟然执行成功：%q（DSN 被改成可写了？）", statement)
		}
	}
}

// TestNotMigratedModulesAreLoudAndNamed 缺口清单**响亮登记**（点名模块、写清为什么），
// 而且不含"替身桩"：本层跑得到的部分全都迁完了。
//
// **P3 第十四块销账两条**（订正、不删历史）：`kb/db.py` 的建表 + `upsert_case` 与
// `rag/bm25.py` 的整条写面（建表 / `_migrate_legacy_fts` / `add`）已经接上。
//
// **第十一批 G 轨再销账四条**：`set_case_status` / `add_vote`（`write.go`）、
// `drop_docs` / `index_docs`（`write.go`）、`kb/ingest.py` 整条（`ingest.go`）、
// `reindex`（`reindex.go`）—— 清单缩到 3 条，
// 且每一条都必须是"参考实现里本来就有的那一档"（可选依赖 / 无调用方的死代码）。
func TestNotMigratedModulesAreLoudAndNamed(t *testing.T) {
	names := kb.NotMigratedNames()
	if len(names) != 3 {
		t.Fatalf("缺口清单条数变了：%d", len(names))
	}
	joined := strings.Join(names, "\n")
	for _, needle := range []string{"record_signature", "_rerank", "rag/store.py"} {
		if !strings.Contains(joined, needle) {
			t.Errorf("缺口清单没有点名 %s", needle)
		}
	}
	// 销账的四条**不许**再出现在清单里（登记销掉但代码没接 = 假账）。
	for _, gone := range []string{"kb/harvest.py", "rag/bm25.py", "kb/ingest.py",
		"set_case_status", "add_vote", "drop_docs", "index_docs"} {
		if strings.Contains(joined, gone) {
			t.Errorf("%s 的写面已经迁完，清单里不该还有它：%s", gone, joined)
		}
	}
	vectorReason := ""
	for _, item := range kb.NotMigratedModules {
		if strings.Contains(item.Module, "rag/store.py") {
			vectorReason = item.Reason
		}
		if strings.TrimSpace(item.Reason) == "" {
			t.Errorf("缺口 %q 没写理由", item.Module)
		}
	}
	if !strings.Contains(vectorReason, "OpenAI-compatible") ||
		!strings.Contains(vectorReason, "降级 BM25") {
		t.Errorf("向量后端的登记必须说清已迁 API 后端与缺配置降级 BM25：%q", vectorReason)
	}
	if kb.ReindexSelectSQL != "SELECT doc_id, title, url, text FROM kb_fts ORDER BY doc_id" {
		t.Errorf("向量重建读全表的 SQL 变了：%q", kb.ReindexSelectSQL)
	}
}

// ── 写面（P3 第十四块）：`HarvestDeps` 10 项 + 写闸门 ─────────────────────────

// TestHarvestSystemHasEveryInjectionPoint 写面生产装配 10 项逐项非 nil
// （检索面 7 + 写面 3）。
func TestHarvestSystemHasEveryInjectionPoint(t *testing.T) {
	system := kb.HarvestSystem(kb.SystemOptions{GateEnv: func(string) string { return "" }})
	checks := []struct {
		name  string
		value any
	}{
		{"FS", system.FS}, {"SQLite", system.SQLite}, {"ExpandUser", system.ExpandUser},
		{"HTTP", system.HTTP}, {"Env", system.Env}, {"GateEnv", system.GateEnv},
		{"NewVectorStore", system.NewVectorStore},
		{"SQLiteWrite", system.SQLiteWrite}, {"UUID", system.UUID}, {"NowUTCISO", system.NowUTCISO},
	}
	if len(checks) != kb.HarvestInjectionPointCount() {
		t.Fatalf("写面注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), kb.HarvestInjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("写面生产装配漏了注入点：%s", check.name)
		}
	}
	// 检索面那份装配**一个点都没变**（`acceptance/p224` ①.1 逐项对账的是它）。
	if kb.InjectionPointCount() != 7 {
		t.Errorf("检索面注入点个数不该动（真机验收按 7 项对账）：%d", kb.InjectionPointCount())
	}
}

// TestHarvestRequireNamesEveryMissingPoint 写面逐项 drop → 必须 panic 且**点名那一个**。
func TestHarvestRequireNamesEveryMissingPoint(t *testing.T) {
	base := kb.HarvestSystem(kb.SystemOptions{GateEnv: func(string) string { return "" }})
	drops := []struct {
		name string
		drop func(d *kb.HarvestDeps)
	}{
		{"SQLiteWrite", func(d *kb.HarvestDeps) { d.SQLiteWrite = nil }},
		{"UUID", func(d *kb.HarvestDeps) { d.UUID = nil }},
		{"NowUTCISO", func(d *kb.HarvestDeps) { d.NowUTCISO = nil }},
	}
	for _, drop := range drops {
		func() {
			broken := base
			drop.drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("写面 drop %s 之后 Require() 没有 panic（= 假判据的入口）", drop.name)
					return
				}
				message := ""
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message, _ = recovered.(string)
				}
				if !strings.Contains(message, drop.name) {
					t.Errorf("写面 drop %s 的 panic 没有点名它：%s", drop.name, message)
				}
			}()
			broken.Require()
		}()
	}
	// 检索面那 7 项由**嵌入的那一份** `Deps.Require()` 点名（写面自己不再列一遍）。
	broken := base
	broken.FS = nil
	func() {
		defer func() {
			recovered := recover()
			if recovered == nil {
				t.Error("写面装配里检索面的 FS 缺了却不 panic（嵌入的 Deps 没走 Require）")
				return
			}
			if !strings.Contains(fmt.Sprint(recovered), "FS") {
				t.Errorf("嵌入的 Deps.Require 没有点名 FS：%v", recovered)
			}
		}()
		broken.Require()
	}()
}

// TestWriteGateConstantsAreDistinctAndNamed 写面那道闸门是**一道新闸门**：
// 命名沿用家族（`DEPLOYFIX_<层>_ALLOW_WRITE`），且与既有每一道写闸门都**不同名**。
func TestWriteGateConstantsAreDistinctAndNamed(t *testing.T) {
	if !strings.HasPrefix(kb.EnvAllowWrite, "DEPLOYFIX_") ||
		!strings.HasSuffix(kb.EnvAllowWrite, "_ALLOW_WRITE") {
		t.Errorf("写闸门名不符合家族命名：%q", kb.EnvAllowWrite)
	}
	others := []string{
		"DEPLOYFIX_DEPS_ALLOW_WRITE",
		"DEPLOYFIX_SELFCHECK_ALLOW_WRITE",
		"DEPLOYFIX_PACKAGING_ALLOW_WRITE",
		"DEPLOYFIX_ENGINE_ALLOW_WRITE",
		"DEPLOYFIX_INSTALL_ALLOW_WRITE",
		"DEPLOYFIX_AGENT_ALLOW_WRITE",
		"DEPLOYFIX_WINSERVICE_ALLOW_WRITE",
	}
	for _, other := range others {
		if kb.EnvAllowWrite == other {
			t.Errorf("kb 的写闸门与 %s 撞名（两道闸门会联动）", other)
		}
	}
	if kb.EnvAllowWrite == kb.EnvAllowNetwork {
		t.Error("同一层里写闸门与出网闸门撞名")
	}
	if !strings.Contains(kb.ErrWriteGateClosed.Error(), kb.EnvAllowWrite) {
		t.Errorf("写闸门的错误没有点名环境变量：%v", kb.ErrWriteGateClosed.Error())
	}
}

// TestWriteGateClosedNeverTouchesPrimitives 写闸门关着时：**一个目录都不建、一个文件都不开**，
// 落痕哨兵恒 0，措辞是"未执行"（不是"试过了但失败"）。
//
// 判别性：同一条调用在**闸门开着**时哨兵 +1、文件真的出现 —— 证明这道闸门不是"写死的永远关"。
func TestWriteGateClosedNeverTouchesPrimitives(t *testing.T) {
	root := filepath.Join(t.TempDir(), "kb")
	config := map[string]any{"kb": map[string]any{"path": root}}
	input := kb.HarvestInput{SessionID: "s1", Summary: "docker compose 启动失败",
		DeployMethod: "compose", Stack: "node"}
	indexCase := &kb.FixCase{ID: "c1", Symptom: "端口冲突", Steps: []string{"docker compose up -d"}}

	closed := func(string) string { return "" }
	kb.ResetSentinels()
	system := kb.HarvestSystem(kb.SystemOptions{GateEnv: closed})
	if _, err := kb.HarvestSession(system, config, input); !errors.Is(err, kb.ErrWriteGateClosed) {
		t.Fatalf("写闸门关着时 HarvestSession 必须回 ErrWriteGateClosed：%v", err)
	}
	if _, err := kb.HarvestIndexCase(system, config, indexCase); !errors.Is(err, kb.ErrWriteGateClosed) {
		t.Fatalf("写闸门关着时 HarvestIndexCase 必须回 ErrWriteGateClosed：%v", err)
	}
	if calls := kb.WriteCalls(); calls != 0 {
		t.Errorf("写闸门关着却记到了 %d 次写落痕", calls)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("写闸门关着却建了目录 %s（err=%v）", root, err)
	}
	if !strings.Contains(kb.ErrWriteGateClosed.Error(), "未执行") {
		t.Errorf("闸门文案必须说「未执行」：%q", kb.ErrWriteGateClosed.Error())
	}

	// 判别性：闸门开着 → 哨兵 +1、目录与库文件真的出现（不是"写死的永远关"）。
	open := func(name string) string {
		if name == kb.EnvAllowWrite {
			return "1"
		}
		return ""
	}
	kb.ResetSentinels()
	opened := kb.HarvestSystem(kb.SystemOptions{GateEnv: open})
	caseRow, err := kb.HarvestSession(opened, config, input)
	if err != nil {
		t.Fatalf("写闸门开着时 HarvestSession 不该报错：%v", err)
	}
	if caseRow == nil || !strings.HasPrefix(caseRow.ID, kb.HarvestIDPrefix) {
		t.Fatalf("落案例没回一个像样的案例：%+v", caseRow)
	}
	if _, err := kb.HarvestIndexCase(opened, config, indexCase); err != nil {
		t.Fatalf("写闸门开着时 HarvestIndexCase 不该报错：%v", err)
	}
	if calls := kb.WriteCalls(); calls != 2 {
		t.Errorf("两次写操作应当各记一次落痕：%d", calls)
	}
	if _, err := os.Stat(filepath.Join(root, kb.DBFileName)); err != nil {
		t.Errorf("闸门开着却没有落下 %s：%v", kb.DBFileName, err)
	}
}

// TestSearchResultKeepsKeyOrder 用户可见的返回体键序（`CanonicalString` 看不见顺序 → 单配一条）。
func TestSearchResultKeepsKeyOrder(t *testing.T) {
	signature := &kb.SignatureView{SigHash: "h", Kind: "text", Structured: map[string]any{}}
	result := &kb.SearchResult{Signature: signature, Mode: "bm25"}
	keys := []string{}
	for _, field := range result.Object().Fields() {
		keys = append(keys, field.Key)
	}
	want := []string{"signature", "case", "hits", "mode"}
	if strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Errorf("SearchResult 的键序变了：%v", keys)
	}
	sigKeys := []string{}
	for _, field := range signature.Object().Fields() {
		sigKeys = append(sigKeys, field.Key)
	}
	if strings.Join(sigKeys, ",") != "sig_hash,kind,structured,normalized" {
		t.Errorf("signature 段的键序变了：%v", sigKeys)
	}
	row := &kb.FixCase{ID: "c1", Steps: []string{"a"}}
	caseKeys := []string{}
	for _, field := range row.Object().Fields() {
		caseKeys = append(caseKeys, field.Key)
	}
	if strings.Join(caseKeys, ",") != strings.Join(kb.CaseColumns, ",") {
		t.Errorf("FixCase 的键序必须等于 cases 表的列序：%v", caseKeys)
	}
	if empty, _ := row.Object().Get("env_snapshot"); empty == nil {
		t.Error("env_snapshot 为空时必须是 {} 而不是 null")
	}
	object, _ := row.Object().Get("env_snapshot")
	if _, ok := object.(*pyjson.Object); !ok {
		t.Errorf("env_snapshot 的形状不是保序对象：%#v", object)
	}
}
