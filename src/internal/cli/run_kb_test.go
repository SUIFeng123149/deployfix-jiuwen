package cli_test

// 第十一批 · H 轨（G 轨交付 KB 写面之后）：`kb sync` / `kb drop` / `kb reindex` /
// `kb review` / `kb vote` 五条**写面/出网面**命令体的判据。
//
// 这一组的核心是 G 轨 §⑤ 的两条硬要求（这里逐条钉住）：
//
//	① **写闸门关着 ⇒ 原样打印 `kb.ErrWriteGateClosed` 的文案 + 非 0 退出** ——
//	   **绝不**折成"无匹配文档块／完成 0 条"那个"看起来做了"的形状；
//	② **出网闸门关着 ⇒ `kb sync` 的第一步就停**（`kb.ErrNetworkGateClosed`），
//	   不进白名单之后的任何一步。

import (
	"errors"
	"os"
	"strings"
	"testing"

	"deployfix/src/internal/cli"
	"deployfix/src/internal/kb"
)

func kbWriteDeps(t *testing.T) cli.Deps {
	t.Helper()
	deps := systemForTest(t)
	deps.LoadConfig = func() (map[string]any, error) {
		return map[string]any{
			"kb":        map[string]any{"github_repos": []any{"docker/compose"}, "github_token": ""},
			"embedding": map[string]any{"model": "bge-small-zh-v1.5"},
		}, nil
	}
	deps.KBGithubToken = func(map[string]any) string { return "" }
	return deps
}

// TestKBReviewStatusGateAndMissingCase ① `--status` 白名单；② 改成功；③ 案例不存在 → 1。
func TestKBReviewStatusGateAndMissingCase(t *testing.T) {
	deps := kbWriteDeps(t)
	seen := []string{}
	deps.KBSetCaseStatus = func(_ map[string]any, caseID string, status string) (bool, error) {
		seen = append(seen, caseID+"/"+status)
		return caseID != "missing", nil
	}
	// ① `--status` 只认 confirmed / rejected（参考实现那句红字 + 退出码 1）。
	code, out, _ := runCommandForTest(t, deps, "kb", "review", "c1", "--status", "nope")
	if code != cli.ExitBusiness || !strings.Contains(out, "status 只能是 confirmed / rejected") {
		t.Fatalf("非法 status：code=%d out=%q", code, out)
	}
	if len(seen) != 0 {
		t.Error("非法 status 不该走到写面")
	}
	// ② 默认 status=confirmed（参考实现的默认值）。
	code, out, _ = runCommandForTest(t, deps, "kb", "review", "c1")
	if code != cli.ExitOK || !strings.Contains(out, "✓ 案例 c1 → confirmed") {
		t.Fatalf("改状态：code=%d out=%q", code, out)
	}
	// ③ 案例不存在 → 红字 + 退出码 1。
	code, out, _ = runCommandForTest(t, deps, "kb", "review", "missing", "--status", "rejected")
	if code != cli.ExitBusiness || !strings.Contains(out, "案例不存在: missing") {
		t.Fatalf("案例不存在：code=%d out=%q", code, out)
	}
	if len(seen) != 2 || seen[0] != "c1/confirmed" || seen[1] != "missing/rejected" {
		t.Errorf("入参没转发对：%v", seen)
	}
}

// TestKBReviewWriteGateIsPrintedVerbatim 写闸门关着 → **原样**打印 + 非 0（不许折成"没匹配"）。
func TestKBReviewWriteGateIsPrintedVerbatim(t *testing.T) {
	deps := kbWriteDeps(t)
	deps.KBSetCaseStatus = func(map[string]any, string, string) (bool, error) {
		return false, kb.ErrWriteGateClosed
	}
	code, out, _ := runCommandForTest(t, deps, "kb", "review", "c1")
	if code != cli.ExitBusiness {
		t.Fatalf("写闸门关着必须非 0，实际 %d", code)
	}
	if !strings.Contains(out, "未执行（闸门未开：") || !strings.Contains(out, "DEPLOYFIX_KB") {
		t.Errorf("必须原样打印闸门文案（点名环境变量）：%q", out)
	}
	if strings.Contains(out, "案例不存在") {
		t.Errorf("① 的文案不许盖住闸门那一档：%q", out)
	}
}

// TestKBVotePrintsVotesOrMissing ② 票数那一行；找不到案例 → 退出码 1。
func TestKBVotePrintsVotesOrMissing(t *testing.T) {
	deps := kbWriteDeps(t)
	deps.KBAddVote = func(_ map[string]any, caseID string, delta int) (int, bool, error) {
		if delta != 1 {
			t.Errorf("参考实现的 `add_vote(case_id)` 默认票数是 1，实际 %d", delta)
		}
		if caseID == "missing" {
			return 0, false, nil
		}
		return 7, true, nil
	}
	code, out, _ := runCommandForTest(t, deps, "kb", "vote", "c1")
	if code != cli.ExitOK || !strings.Contains(out, "✓ 案例 c1 票数 → 7") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	code, out, _ = runCommandForTest(t, deps, "kb", "vote", "missing")
	if code != cli.ExitBusiness || !strings.Contains(out, "案例不存在: missing") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

// TestKBDropAppendsPercentWildcard `"%"` 后缀是**命令体**的事（G 轨 §⑤ 专门点了这一处）。
func TestKBDropAppendsPercentWildcard(t *testing.T) {
	deps := kbWriteDeps(t)
	pattern := ""
	deps.KBDropDocs = func(_ map[string]any, urlPattern string) (int, error) {
		pattern = urlPattern
		return 3, nil
	}
	code, out, _ := runCommandForTest(t, deps, "kb", "drop", "https://github.com/docker/compose")
	if code != cli.ExitOK || !strings.Contains(out, "✓ 已删除 3 条文档块") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if pattern != "https://github.com/docker/compose%" {
		t.Errorf("命令体必须补 `%%` 通配：%q", pattern)
	}

	deleted := false
	deps.KBDropDocs = func(map[string]any, string) (int, error) { deleteMarker(&deleted); return 0, nil }
	code, out, _ = runCommandForTest(t, deps, "kb", "drop", "x")
	if code != cli.ExitOK || !strings.Contains(out, "无匹配文档块") || !deleted {
		t.Fatalf("0 条那一档：code=%d out=%q deleted=%v", code, out, deleted)
	}
}

func deleteMarker(flag *bool) { *flag = true }

// TestKBReindexDegradedBranchIsNotFailure ③ 降级那一支（生产常态）：三行 + **退出码 0**。
func TestKBReindexDegradedBranchIsNotFailure(t *testing.T) {
	deps := kbWriteDeps(t)
	reindexed := false
	deps.KBReindexState = func(map[string]any) (bool, string, error) {
		return false, "chromadb / fastembed 未安装：向量检索降级为纯 BM25", nil
	}
	deps.KBReindex = func(map[string]any) (int, error) { reindexed = true; return 0, nil }

	code, out, _ := runCommandForTest(t, deps, "kb", "reindex")
	if code != cli.ExitOK {
		t.Fatalf("降级那一支是**正常**路径（参考实现 return），实际退出码 %d", code)
	}
	for _, want := range []string{kb.ReindexDisabledMessage, "chromadb / fastembed 未安装",
		kb.ReindexNoNeedMessage} {
		if !strings.Contains(out, want) {
			t.Errorf("输出里没有 %q：\n%s", want, out)
		}
	}
	if reindexed {
		t.Error("`vector is None` 时不该去调 reindex（参考实现直接 return）")
	}
}

// TestKBReindexVectorBranchIsLoud 未知向量后端的重建错误**响亮** + 非 0。
func TestKBReindexVectorBranchIsLoud(t *testing.T) {
	deps := kbWriteDeps(t)
	deps.KBReindexState = func(map[string]any) (bool, string, error) { return true, "", nil }
	deps.KBReindex = func(map[string]any) (int, error) { return 0, kb.ErrVectorReindexNotMigrated }

	code, out, _ := runCommandForTest(t, deps, "kb", "reindex")
	if code != cli.ExitBusiness {
		t.Fatalf("未迁移那一支必须非 0，实际 %d", code)
	}
	if !strings.Contains(out, "注入的向量后端不支持 Rebuild") {
		t.Errorf("必须原样打印未知后端错误：%q", out)
	}
	if strings.Contains(out, "✓ 已重建向量索引") {
		t.Errorf("绝不许假装重建成功：%q", out)
	}
}

func TestKBReindexReportsAPIModel(t *testing.T) {
	deps := kbWriteDeps(t)
	deps.LoadConfig = func() (map[string]any, error) {
		return map[string]any{
			"embedding": map[string]any{
				"mode":      "api",
				"model":     kb.EmbeddingModelDefault,
				"api_model": "bge-m3:latest",
			},
		}, nil
	}
	deps.KBReindexState = func(map[string]any) (bool, string, error) { return true, "", nil }
	deps.KBReindex = func(map[string]any) (int, error) { return 5083, nil }

	code, out, _ := runCommandForTest(t, deps, "kb", "reindex")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if !strings.Contains(out, "模型 bge-m3:latest") {
		t.Errorf("API 模式应显示实际调用的 api_model：%q", out)
	}
	if strings.Contains(out, kb.EmbeddingModelDefault) {
		t.Errorf("API 模式不应误报本地 model：%q", out)
	}
}

// TestKBSyncStopsAtNetworkGate ④ 出网闸门关着 → **第一步就停**（点名环境变量）+ 非 0。
func TestKBSyncStopsAtNetworkGate(t *testing.T) {
	deps := kbWriteDeps(t)
	ingestCalled := false
	deps.KBIngest = func(map[string]any, []string, string, int) ([]kb.KBDoc, []string, error) {
		ingestCalled = true
		return nil, nil, kb.ErrNetworkGateClosed
	}
	code, out, _ := runCommandForTest(t, deps, "kb", "sync")
	if code != cli.ExitBusiness {
		t.Fatalf("出网闸门关着必须非 0，实际 %d", code)
	}
	if !ingestCalled {
		t.Error("白名单有值时应当走到摄取（闸门判定在 `internal/kb` 里）")
	}
	if !strings.Contains(out, "未执行（闸门未开：") || !strings.Contains(out, "DEPLOYFIX_KB_ALLOW_NETWORK") {
		t.Errorf("必须原样打印出网闸门文案：%q", out)
	}
	if strings.Contains(out, "本次无新增文档") || strings.Contains(out, "已入库") {
		t.Errorf("闸门那一档不许折成「没有新增/成功 0 条」：%q", out)
	}
}

// TestKBSyncWhitelistTokenAndIndexing ⑤ 白名单（`--repos` 覆盖）/ token 两档 / 失败提示 / 建索引。
func TestKBSyncWhitelistTokenAndIndexing(t *testing.T) {
	deps := kbWriteDeps(t)
	repos := []string{}
	tokenSeen := ""
	maxIssuesSeen := 0
	deps.KBGithubToken = func(map[string]any) string { return "" }
	deps.KBIngest = func(_ map[string]any, list []string, token string,
		maxIssues int) ([]kb.KBDoc, []string, error) {
		repos, tokenSeen, maxIssuesSeen = list, token, maxIssues
		return []kb.KBDoc{
			{DocID: "i1", Source: kb.IngestDocSource, URL: "https://github.com/docker/compose/issues/1"},
			{DocID: "i2", Source: kb.IngestDocSource, URL: "https://github.com/docker/compose/issues/1"},
			{DocID: "r1", Source: kb.DocsSource, URL: "https://github.com/docker/compose/blob/main/README.md"},
		}, []string{"docker/compose: HTTP 401"}, nil
	}
	deps.KBIndexDocs = func(_ map[string]any, docs []kb.KBDoc) (int, error) { return 2, nil }

	code, out, _ := runCommandForTest(t, deps, "kb", "sync", "--repos", "a/b, c/d")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if strings.Join(repos, "|") != "a/b|c/d" {
		t.Errorf("`--repos` 应当覆盖配置并按逗号切：%v", repos)
	}
	if tokenSeen != "" || maxIssuesSeen != 30 {
		t.Errorf("token / max_issues 不对：%q / %d", tokenSeen, maxIssuesSeen)
	}
	for _, want := range []string{
		"⚠ 未读取到 GITHUB_TOKEN：请 export 到 ~/.bashrc 并新开终端",
		"⚠ 同步失败: docker/compose: HTTP 401（HTTP 401 = token 无效，请重新生成）",
		"✓ 已入库 2 条文档块（模型 bge-small-zh-v1.5）",
		"其中 Issue 语料 2 条（1 个 Issue）",
		"其中 README 语料 1 条（1 份文档）",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("输出里没有 %q：\n%s", want, out)
		}
	}
	unwrapped := strings.Join(strings.Fields(out), " ")
	if !strings.Contains(unwrapped,
		"corpus layers: 2 sources (2 enabled, 0 disabled); "+
			"infrastructure: 0 enabled, 0 disabled; product: 2 enabled, 0 disabled; "+
			"local_case: 0 enabled, 0 disabled") {
		t.Errorf("layer summary missing or wrapped unexpectedly: %q", out)
	}

	// 白名单空（配置与 `--repos` 都没有）→ 黄字 + 退出码 1（**不进**摄取）。
	deps.LoadConfig = func() (map[string]any, error) { return map[string]any{}, nil }
	code, out, _ = runCommandForTest(t, deps, "kb", "sync")
	if code != cli.ExitBusiness ||
		!strings.Contains(out, "无仓库白名单（配置 kb.github_repos 或 --repos 指定）") {
		t.Fatalf("空白名单：code=%d out=%q", code, out)
	}

	// token 非空 → 只确认已配置且隐藏值；没有新增文档 → 黄字 + 退出码 0。
	deps.LoadConfig = func() (map[string]any, error) {
		return map[string]any{"kb": map[string]any{
			"github_repos": []any{"docker/compose"}, "github_token": "secret-token-sentinel"}}, nil
	}
	deps.KBGithubToken = func(map[string]any) string { return "secret-token-sentinel" }
	deps.KBIngest = func(map[string]any, []string, string, int) ([]kb.KBDoc, []string, error) {
		return nil, nil, nil
	}
	code, out, _ = runCommandForTest(t, deps, "kb", "sync")
	if code != cli.ExitOK || !strings.Contains(out, "✓ 已读取 GITHUB_TOKEN（值已隐藏）") {
		t.Fatalf("token 那一档：code=%d out=%q", code, out)
	}
	const want = "corpus layers: 1 sources (1 enabled, 0 disabled); " +
		"infrastructure: 0 enabled, 0\ndisabled; product: 1 enabled, 0 disabled; " +
		"local_case: 0 enabled, 0 disabled\n" +
		"✓ 已读取 GITHUB_TOKEN（值已隐藏）\n" +
		"本次无新增文档（已全部同步）\n"
	if out != want {
		t.Fatalf("已配置 token 时 CLI 输出必须完全固定且不含 token 材料：\n got: %q\nwant: %q", out, want)
	}
	if !strings.Contains(out, "本次无新增文档（已全部同步）") {
		t.Errorf("没有新增那一档没打：%q", out)
	}
}

func TestKBSyncFailureHintsOnlyDescribeHTTPStatus(t *testing.T) {
	deps := kbWriteDeps(t)
	deps.KBIngest = func(map[string]any, []string, string, int) ([]kb.KBDoc, []string, error) {
		return nil, []string{
			"systemd/systemd (NetworkError)",
			"comments: budget reached for repository (10 requests)",
			"redis/redis: HTTP 403",
		}, nil
	}

	code, out, _ := runCommandForTest(t, deps, "kb", "sync")
	if code != cli.ExitOK {
		t.Fatalf("exit code %d: %q", code, out)
	}
	if strings.Contains(out, "systemd/systemd (NetworkError) （HTTP 422/403") ||
		strings.Contains(out, "budget reached for repository (10 requests) （HTTP 422/403") {
		t.Fatalf("non-HTTP failures must not receive HTTP hints: %q", out)
	}
	if !strings.Contains(out, "redis/redis: HTTP 403（HTTP 422/403 = 未认证或限额，需有效 token）") {
		t.Fatalf("HTTP 403 hint missing: %q", out)
	}
}

func TestKBSyncLayeredConfigPrintsSummaryAndSyncsEnabledOnly(t *testing.T) {
	deps := kbWriteDeps(t)
	repos := []string{}
	tokenCalled := false
	ingestCalled := false
	deps.LoadConfig = func() (map[string]any, error) {
		return map[string]any{
			"kb": map[string]any{
				"github_repos": []any{
					map[string]any{
						"repo":    "systemd/systemd",
						"layer":   "infrastructure",
						"purpose": "service manager failures",
						"enabled": false,
					},
					map[string]any{
						"repo":    "docker/compose",
						"layer":   "product",
						"purpose": "compose diagnostics",
					},
					map[string]any{
						"repo":  "acme/local",
						"layer": "local_case",
					},
				},
			},
			"embedding": map[string]any{"model": "bge-small-zh-v1.5"},
		}, nil
	}
	deps.KBGithubToken = func(map[string]any) string {
		tokenCalled = true
		return ""
	}
	deps.KBIngest = func(_ map[string]any, list []string, _ string, _ int) ([]kb.KBDoc, []string, error) {
		ingestCalled = true
		repos = list
		return nil, nil, nil
	}

	code, out, _ := runCommandForTest(t, deps, "kb", "sync")
	if code != cli.ExitOK {
		t.Fatalf("exit code %d: %q", code, out)
	}
	if !tokenCalled || !ingestCalled {
		t.Fatalf("valid layered config must reach token and ingest: token=%v ingest=%v", tokenCalled, ingestCalled)
	}
	if strings.Join(repos, "|") != "docker/compose|acme/local" {
		t.Fatalf("disabled source leaked into sync: %v", repos)
	}
	const summary = "corpus layers: 3 sources (2 enabled, 1 disabled); infrastructure: 0 enabled, 1 disabled; product: 1 enabled, 0 disabled; local_case: 1 enabled, 0 disabled"
	unwrapped := strings.Join(strings.Fields(out), " ")
	summaryAt := strings.Index(unwrapped, summary)
	tokenAt := strings.Index(unwrapped, "⚠ 未读取到 GITHUB_TOKEN")
	if summaryAt < 0 {
		t.Fatalf("missing deterministic layer summary: %q", out)
	}
	if tokenAt < 0 || summaryAt > tokenAt {
		t.Fatalf("summary must print before sync output: %q", out)
	}
}

func TestKBSyncRejectsMalformedConfigBeforeSideEffects(t *testing.T) {
	deps := kbWriteDeps(t)
	tokenCalled := false
	ingestCalled := false
	indexCalled := false
	deps.LoadConfig = func() (map[string]any, error) {
		return map[string]any{"kb": map[string]any{
			"github_repos": []any{
				map[string]any{"repo": "docker/compose", "layer": "random"},
			},
		}}, nil
	}
	deps.KBGithubToken = func(map[string]any) string {
		tokenCalled = true
		return ""
	}
	deps.KBIngest = func(map[string]any, []string, string, int) ([]kb.KBDoc, []string, error) {
		ingestCalled = true
		return nil, nil, nil
	}
	deps.KBIndexDocs = func(map[string]any, []kb.KBDoc) (int, error) {
		indexCalled = true
		return 0, nil
	}

	code, out, _ := runCommandForTest(t, deps, "kb", "sync")
	if code != cli.ExitBusiness {
		t.Fatalf("malformed config must be a business error, got %d: %q", code, out)
	}
	if !strings.Contains(out, "kb.github_repos") || !strings.Contains(out, "layer") {
		t.Fatalf("malformed config error must be clear: %q", out)
	}
	if tokenCalled || ingestCalled || indexCalled {
		t.Fatalf("parse failure had side effects: token=%v ingest=%v index=%v",
			tokenCalled, ingestCalled, indexCalled)
	}
}

func TestKBSyncReposOverrideRemainsCommaSeparated(t *testing.T) {
	deps := kbWriteDeps(t)
	repos := []string{}
	deps.KBIngest = func(_ map[string]any, list []string, _ string, _ int) ([]kb.KBDoc, []string, error) {
		repos = list
		return nil, nil, nil
	}
	code, out, _ := runCommandForTest(t, deps, "kb", "sync", "--repos", "a/b, c/d,a/B")
	if code != cli.ExitOK {
		t.Fatalf("exit code %d: %q", code, out)
	}
	if strings.Join(repos, "|") != "a/b|c/d" {
		t.Fatalf("override must keep legacy comma behavior and dedup: %v", repos)
	}
}

func TestKBSyncSourceFilterPreservesLayeredConfig(t *testing.T) {
	deps := kbWriteDeps(t)
	repos := []string{}
	deps.LoadConfig = func() (map[string]any, error) {
		return map[string]any{
			"kb": map[string]any{
				"github_repos": []any{
					map[string]any{
						"repo":    "docker/compose",
						"layer":   "product",
						"enabled": true,
					},
					map[string]any{
						"repo":    "systemd/systemd",
						"layer":   "infrastructure",
						"enabled": true,
					},
					map[string]any{
						"repo":    "redis/redis",
						"layer":   "infrastructure",
						"enabled": false,
					},
				},
			},
		}, nil
	}
	deps.KBIngest = func(_ map[string]any, list []string, _ string, _ int) ([]kb.KBDoc, []string, error) {
		repos = list
		return nil, nil, nil
	}

	code, out, _ := runCommandForTest(
		t,
		deps,
		"kb", "sync", "--source", "systemd/systemd,docker/compose",
	)
	if code != cli.ExitOK {
		t.Fatalf("exit code %d: %q", code, out)
	}
	if strings.Join(repos, "|") != "docker/compose|systemd/systemd" {
		t.Fatalf("source filter must preserve manifest order: %v", repos)
	}
	const summary = "corpus layers: 3 sources (2 enabled, 1 disabled); " +
		"infrastructure: 1 enabled, 1 disabled; product: 1 enabled, 0 disabled; " +
		"local_case: 0 enabled, 0 disabled"
	if !strings.Contains(strings.Join(strings.Fields(out), " "), summary) {
		t.Fatalf("summary must describe the full declared manifest, got %q", out)
	}
}

func TestKBSyncSourceFilterRejectsDisabledBeforeSideEffects(t *testing.T) {
	deps := kbWriteDeps(t)
	tokenCalled := false
	ingestCalled := false
	deps.LoadConfig = func() (map[string]any, error) {
		return map[string]any{
			"kb": map[string]any{
				"github_repos": []any{
					map[string]any{
						"repo":    "redis/redis",
						"layer":   "infrastructure",
						"enabled": false,
					},
				},
			},
		}, nil
	}
	deps.KBGithubToken = func(map[string]any) string {
		tokenCalled = true
		return ""
	}
	deps.KBIngest = func(map[string]any, []string, string, int) ([]kb.KBDoc, []string, error) {
		ingestCalled = true
		return nil, nil, nil
	}

	code, out, _ := runCommandForTest(
		t,
		deps,
		"kb", "sync", "--source", "redis/redis",
	)
	if code != cli.ExitBusiness || !strings.Contains(out, "disabled") {
		t.Fatalf("disabled source must fail clearly: code=%d out=%q", code, out)
	}
	if tokenCalled || ingestCalled {
		t.Fatalf("disabled source filter had side effects: token=%v ingest=%v",
			tokenCalled, ingestCalled)
	}
}

func TestKBSyncSourceFilterRejectsUndeclaredBeforeSideEffects(t *testing.T) {
	deps := kbWriteDeps(t)
	ingestCalled := false
	deps.LoadConfig = func() (map[string]any, error) {
		return map[string]any{
			"kb": map[string]any{
				"github_repos": []any{
					map[string]any{
						"repo":    "systemd/systemd",
						"layer":   "infrastructure",
						"enabled": true,
					},
				},
			},
		}, nil
	}
	deps.KBIngest = func(map[string]any, []string, string, int) ([]kb.KBDoc, []string, error) {
		ingestCalled = true
		return nil, nil, nil
	}

	code, out, _ := runCommandForTest(
		t,
		deps,
		"kb", "sync", "--source", "redis/redis",
	)
	if code != cli.ExitBusiness || !strings.Contains(out, "not declared") {
		t.Fatalf("undeclared source must fail clearly: code=%d out=%q", code, out)
	}
	if ingestCalled {
		t.Fatal("undeclared source filter must not ingest")
	}
}

func TestKBSyncRejectsInvalidReposOverrideBeforeSideEffects(t *testing.T) {
	deps := kbWriteDeps(t)
	tokenCalled := false
	ingestCalled := false
	deps.KBGithubToken = func(map[string]any) string {
		tokenCalled = true
		return ""
	}
	deps.KBIngest = func(map[string]any, []string, string, int) ([]kb.KBDoc, []string, error) {
		ingestCalled = true
		return nil, nil, nil
	}

	code, out, _ := runCommandForTest(t, deps, "kb", "sync", "--repos", "docker/compose,not-a-repo")
	if code != cli.ExitBusiness {
		t.Fatalf("invalid override must be a business error, got %d: %q", code, out)
	}
	if !strings.Contains(out, "owner/name") {
		t.Fatalf("invalid override error must be clear: %q", out)
	}
	if tokenCalled || ingestCalled {
		t.Fatalf("invalid override had side effects: token=%v ingest=%v", tokenCalled, ingestCalled)
	}
}

func TestKBSyncEmptyReposOverrideDoesNotFallBackToConfig(t *testing.T) {
	deps := kbWriteDeps(t)
	ingestCalled := false
	deps.KBIngest = func(map[string]any, []string, string, int) ([]kb.KBDoc, []string, error) {
		ingestCalled = true
		return nil, nil, nil
	}

	code, out, _ := runCommandForTest(t, deps, "kb", "sync", "--repos", "")
	if code != cli.ExitBusiness {
		t.Fatalf("empty explicit override must fail, got %d: %q", code, out)
	}
	if !strings.Contains(out, "--repos") || !strings.Contains(out, "no corpus sources") {
		t.Fatalf("empty override error must be clear: %q", out)
	}
	if ingestCalled {
		t.Fatal("empty explicit override must not fall back to config")
	}
}

func TestKBSyncNoEnabledSourcesIsClearBusinessError(t *testing.T) {
	deps := kbWriteDeps(t)
	ingestCalled := false
	deps.LoadConfig = func() (map[string]any, error) {
		return map[string]any{"kb": map[string]any{
			"github_repos": []any{
				map[string]any{
					"repo":    "systemd/systemd",
					"layer":   "infrastructure",
					"enabled": false,
				},
			},
		}}, nil
	}
	deps.KBIngest = func(map[string]any, []string, string, int) ([]kb.KBDoc, []string, error) {
		ingestCalled = true
		return nil, nil, nil
	}
	code, out, _ := runCommandForTest(t, deps, "kb", "sync")
	if code != cli.ExitBusiness {
		t.Fatalf("disabled-only config must fail, got %d: %q", code, out)
	}
	if !strings.Contains(out, "no enabled corpus sources") {
		t.Fatalf("disabled-only error must be clear: %q", out)
	}
	if !strings.Contains(out, "corpus layers: 1 sources (0 enabled, 1 disabled)") {
		t.Fatalf("summary should report disabled source before the error: %q", out)
	}
	if ingestCalled {
		t.Fatal("disabled-only config must not ingest")
	}
}

// TestKBSyncWriteGateOnIndexing 建索引那一步的写闸门关着 → 响亮 + 非 0（不报"入库 0 条"）。
func TestKBSyncWriteGateOnIndexing(t *testing.T) {
	deps := kbWriteDeps(t)
	deps.KBIngest = func(map[string]any, []string, string, int) ([]kb.KBDoc, []string, error) {
		return []kb.KBDoc{{DocID: "d1"}}, nil, nil
	}
	deps.KBIndexDocs = func(map[string]any, []kb.KBDoc) (int, error) {
		return 0, errors.New("写盘未执行（闸门未开：DEPLOYFIX_KB_ALLOW_WRITE=1）")
	}
	code, out, _ := runCommandForTest(t, deps, "kb", "sync")
	if code != cli.ExitBusiness || !strings.Contains(out, "闸门未开：DEPLOYFIX_KB_ALLOW_WRITE=1") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if strings.Contains(out, "已入库") {
		t.Errorf("写闸门关着时不许报入库成功：%q", out)
	}
}

func TestLiveKBSyncUsesEnvironmentToken(t *testing.T) {
	if os.Getenv("DEPLOYFIX_KB_LIVE_TEST") != "1" {
		t.Skip("set DEPLOYFIX_KB_LIVE_TEST=1 and GITHUB_TOKEN to exercise the live CLI sync")
	}
	token := os.Getenv(kb.TokenEnv)
	if token == "" {
		t.Skip("live test skipped: GITHUB_TOKEN is not set")
	}
	seen := ""
	deps := kbWriteDeps(t)
	deps.KBGithubToken = func(map[string]any) string { return token }
	deps.KBIngest = func(_ map[string]any, repos []string, gotToken string, maxIssues int) ([]kb.KBDoc, []string, error) {
		seen = gotToken
		return nil, nil, nil
	}
	code, out, _ := runCommandForTest(t, deps, "kb", "sync", "--repos", "docker/compose")
	if code != cli.ExitOK {
		t.Fatalf("live sync command failed: code=%d out=%q", code, out)
	}
	if seen != token {
		t.Fatal("CLI did not pass the environment token unchanged")
	}
}
