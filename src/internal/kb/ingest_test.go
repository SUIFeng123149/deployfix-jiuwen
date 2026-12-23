package kb_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/kb"
	"deployfix/src/internal/pyjson"
)

// 摄取面 / 降级分支里**金标盖不到**的那几档（P2 第二十五块）。
//
// 金标冻的是"参考实现发出去的请求长什么样、写了哪几条 SQL"；下面这些是 Go 侧独有的形状
// （URL 编码的边界、字节 vs 码点、生产 sleep 真的接上了、未迁移那一支要响亮），
// 只有直接判它们才有人守（docs §10.4 第 223 条：**金标覆盖不到"默认值/边界"那一档**）。

// TestIngestSearchURLIsQuotePlus 冻结请求 URL 的**编码口径**：
// `urlencode` / `quote_plus` 的默认 `quote_via` —— 空格 → `+`、`/` 要编、`~` **不**编。
//
// 换 `url.QueryEscape`（`~` → `%7E`）或 `url.PathEscape`（空格 → `%20`）这条立刻红；
// 而这条 URL 是**逐字进金标**的（`kbingest` 的 `fetch_*` 用例），GitHub 那边也按它解 `repo:`。
func TestIngestSearchURLIsQuotePlus(t *testing.T) {
	url := kb.IngestSearchURL("repo:owner/name is:issue a~b c", 30)
	want := "https://api.github.com/search/issues?q=repo%3Aowner%2Fname+is%3Aissue+a~b+c" +
		"&per_page=30&sort=updated&order=desc"
	if url != want {
		t.Fatalf("请求 URL 的形状变了：\n  期望: %s\n  实际: %s", want, url)
	}
	// 三条边界各自单判（错一条就是另一种编码）。
	for _, check := range []struct{ needle, why string }{
		{"a~b", "`~` 是 Python `always_safe` 里的字符，不能被编成 %7E"},
		{"%2F", "`/` 必须被编（safe=''）"},
		{"+c", "空格必须编成 `+`（form 编码），不是 %20"},
	} {
		if !strings.Contains(url, check.needle) {
			t.Errorf("URL 里少了 %q：%s", check.needle, check.why)
		}
	}
	// 中文按 UTF-8 大写十六进制（与 Python `quote_plus` 同口径）。
	if got := kb.IngestSearchURL("失败", 1); !strings.Contains(got, "%E5%A4%B1%E8%B4%A5") {
		t.Errorf("非 ASCII 的编码口径不对：%s", got)
	}
	// 每条子句都要走这条编码（两条子句族的字面量是契约）。
	queries := kb.BuildSearchQueries("docker/compose")
	if len(queries) != 2 {
		t.Fatalf("子句条数变了：%d", len(queries))
	}
	for _, query := range queries {
		if !strings.HasPrefix(query, "repo:docker/compose type:issue is:issue state:closed ") {
			t.Errorf("子句前缀变了：%q", query)
		}
	}
}

// TestQualityGateCountsCodepoints 质量闸门的长度判据按**码点**算（Python 的 `len(str)`）。
//
// 20 个汉字 = Python 20 / Go `len()` 60 ⇒ 用 `len` 会让**所有中文 issue** 被误判成"太短"
// （中文语料是这套知识库的主力）。这条判据只有这里能钉。
func TestQualityGateCountsCodepoints(t *testing.T) {
	// 恰好 60 个字符：**不过**（`> 60`）。
	if kb.QualityGate(&kb.IngestItem{Title: "error", Body: strings.Repeat("x", 60)}) {
		t.Error("正文恰好 60 个字符时不该过闸（判据是 > 60）")
	}
	if !kb.QualityGate(&kb.IngestItem{Title: "error", Body: strings.Repeat("x", 61)}) {
		t.Error("正文 61 个字符应当过闸")
	}
	// 20 个汉字 = 60 字节：bytes 口径会放过，码点口径必须拦。
	chinese60bytes := strings.Repeat("失", 20)
	if len(chinese60bytes) != 60 {
		t.Fatalf("这条用例的前提变了（字节数 %d）", len(chinese60bytes))
	}
	if kb.QualityGate(&kb.IngestItem{Title: "端口冲突", Body: chinese60bytes}) {
		t.Error("20 个汉字（60 字节 / 20 码点）不该过闸 —— 长度判据退化成字节了")
	}
	// 31 个汉字 = 62 码点 ⇒ 过；而且关键词在**正文**里也算。
	if !kb.QualityGate(&kb.IngestItem{Title: "端口冲突", Body: strings.Repeat("失败", 31)}) {
		t.Error("62 个码点的中文正文应当过闸")
	}
	// 关键词只看正文与标题（大小写不敏感）。
	if !kb.QualityGate(&kb.IngestItem{Title: "TRACEBACK", Body: strings.Repeat("x", 61)}) {
		t.Error("关键词应当大小写不敏感")
	}
	if kb.QualityGate(&kb.IngestItem{Title: "how to", Body: strings.Repeat("x", 200)}) {
		t.Error("没有任何错误特征词时不该过闸")
	}
}

// TestParseSearchItemsRejectsOddShapes 响应形状坏掉要**响亮**，不静默回空表。
//
// 参考实现那几档是 `JSONDecodeError` / `AttributeError`（**不在** `except HTTPError` 里），
// 会一路冒到调用方 —— Go 侧照抄"响亮"，静默回空表会让"GitHub 挂了"看起来像"没有相似报错"。
func TestParseSearchItemsRejectsOddShapes(t *testing.T) {
	fetch := func(body string) error {
		deps := kb.IngestSystem(kb.SystemOptions{GateEnv: openAllGates})
		deps.HTTP = func(kb.HTTPGet) ([]byte, error) { return []byte(body), nil }
		deps.Sleep = func(float64) {}
		_, _, err := kb.GithubFetchSync(deps, []string{"owner/repo"}, "", 30, 0)
		return err
	}
	if err := fetch("not json at all"); err == nil {
		t.Error("坏掉的 JSON 必须响亮报错（参考实现里 JSONDecodeError 会冒出去）")
	}
	if err := fetch(`["not", "an", "object"]`); err == nil {
		t.Error("顶层不是对象时必须响亮报错（`.get` 的 AttributeError）")
	}
	if err := fetch(`{"items": [1, 2]}`); err == nil {
		t.Error("items 里不是对象时必须响亮报错")
	}
	if err := fetch(`{"items": []}`); err != nil {
		t.Errorf("正常的空 items 不该报错：%v", err)
	}
}

// TestIngestProductionSleepIsRealAndWired 生产 `Sleep` 真的接上了 `time.Sleep`
// （限流不是"写在文档里"）。
//
// 判据是**可测量的真等待**：`Sleep(0.05)` 至少花掉 40ms。把生产实现换成空函数（或忘了
// 在 `IngestSystem` 里接上）这条立刻红 —— 而未认证配额是 10 次/分，吃掉限流会被 GitHub 限流。
func TestIngestProductionSleepIsRealAndWired(t *testing.T) {
	deps := kb.IngestSystem(kb.SystemOptions{GateEnv: openAllGates})
	if deps.Sleep == nil {
		t.Fatal("生产装配没有接上 Sleep")
	}
	start := time.Now()
	deps.Sleep(0.05)
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Errorf("生产 Sleep 没有真的等（实测 %v）—— 6s 限流被吃掉了", elapsed)
	}
	start = time.Now()
	deps.Sleep(0) // 0 秒不该等（也不该 panic）
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Errorf("Sleep(0) 不该真的等：%v", elapsed)
	}
}

// TestReindexDegradesAndTheOtherBranchIsLoud 降级那一支**照参考实现**（回 0、不报错），
// 而"真有向量库"那一支**响亮登记未迁移**（绝不静默回 0）。
//
// 第二半是这条测试的重点：静默回 0 会让 `deployfix kb reindex` 显示"重建成功、0 条"——
// 那是"给了个看起来正常的结果"（docs §10.4 第 82 条同族）。
func TestReindexDegradesAndTheOtherBranchIsLoud(t *testing.T) {
	degraded := &kb.KnowledgeBase{VectorEnabled: true,
		VectorError: kb.VectorDepsMissing{Missing: "chromadb"}.Error()}
	count, err := degraded.Reindex()
	if err != nil || count != 0 {
		t.Fatalf("缺向量依赖时 reindex 必须回 (0, nil)：count=%d err=%v", count, err)
	}
	if degraded.Mode() != "bm25" {
		t.Errorf("降级之后模式必须是 bm25：%q", degraded.Mode())
	}

	installed := &kb.KnowledgeBase{VectorEnabled: true, Vector: fakeVectorStore{}}
	if _, err := installed.Reindex(); !errors.Is(err, kb.ErrVectorReindexNotMigrated) {
		t.Fatalf("真有向量库时必须响亮回 ErrVectorReindexNotMigrated：%v", err)
	}
	if !strings.Contains(kb.ErrVectorReindexNotMigrated.Error(), "未迁移") {
		t.Errorf("未迁移的措辞必须自报：%q", kb.ErrVectorReindexNotMigrated.Error())
	}
}

// fakeVectorStore 是"真的有一个可用向量库"的假件（只为走那一支判断；不做任何嵌入）。
type fakeVectorStore struct{}

func (fakeVectorStore) Search(string, int) ([]*pyjson.Object, error) { return nil, nil }

// TestReindexCopyIsVerbatim 降级分支给用户看的三句话**逐字**（它们会被 `deployfix kb reindex`
// 原样打印，也可能进客户端界面）—— 命令体由 H 轨接线，常量只有这一份。
func TestReindexCopyIsVerbatim(t *testing.T) {
	if kb.ReindexDisabledMessage != "当前未启用向量检索（默认纯 BM25，不需要向量索引）" {
		t.Errorf("第一句变了：%q", kb.ReindexDisabledMessage)
	}
	if kb.ReindexNoNeedMessage != "纯 BM25 无需 reindex：案例/文档入库即被检索到" {
		t.Errorf("第三句变了：%q", kb.ReindexNoNeedMessage)
	}
	if !strings.Contains(kb.VectorDepsMissing{Missing: "chromadb"}.Error(), "缺少 chromadb") {
		t.Error("中间那句（VectorDepsMissing）必须说清缺的是哪个依赖")
	}
}

// TestLastRepoSegment 复刻 `repo.split("/")[-1]`（`"a/"` → `""`，不是 `"a/"`）。
func TestLastRepoSegment(t *testing.T) {
	deps := kb.IngestSystem(kb.SystemOptions{GateEnv: openAllGates})
	deps.SQLiteWrite = &kiFake{model: &kiModel{votes: map[string]int{}}}
	deps.Sleep = func(float64) {}
	fetcher := func([]string, string, int) ([]*kb.IngestItem, []string, error) {
		return []*kb.IngestItem{
			{Repo: "docker/compose", Title: "error one", Body: strings.Repeat("x", 61),
				HTMLURL: "https://github.com/docker/compose/issues/1"},
			{Repo: "trailing/", Title: "error two", Body: strings.Repeat("x", 61),
				HTMLURL: "https://github.com/docker/compose/issues/2"},
		}, nil, nil
	}
	docs, _, err := kb.IngestGithub(deps, []string{"docker/compose"},
		"/x/kb", "/x/kb/fetch_state.db", "", 30, fetcher, "2026-09-22T00:00:00+00:00")
	if err != nil {
		t.Fatalf("摄取不该报错：%v", err)
	}
	if len(docs) != 2 {
		t.Fatalf("应当得到 2 条文档块：%d", len(docs))
	}
	if docs[0].Stack != "compose" {
		t.Errorf("stack 应当是最后一段：%q", docs[0].Stack)
	}
	if docs[1].Stack != "" {
		t.Errorf("repo 以 `/` 结尾时 stack 必须是空串（Python 的 split 口径）：%q", docs[1].Stack)
	}
	if docs[0].DocID != "https:__github.com_docker_compose_issues_1#c0" {
		t.Errorf("doc_id 里的 `/` 必须全换成 `_`：%q", docs[0].DocID)
	}
	if docs[0].CreatedAt != "2026-09-22T00:00:00+00:00" {
		t.Errorf("created_at 应当取 now 参数：%q", docs[0].CreatedAt)
	}
}
