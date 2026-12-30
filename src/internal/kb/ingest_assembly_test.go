package kb_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/kb"
)

// 摄取面（G2）的装配守卫与两道闸门（P2 第二十五块）。
//
// 与 `assembly_test.go` 同形（那是检索面 7 项 / 落案例 10 项）：
// **逐项非 nil + 与 `InjectionPointCount()` 对账 + 逐项 drop 点名 panic**；
// 值类型装箱进 `any` 之后不等于 nil，所以必须直接置 nil 再判（docs §10.4 第 69 条）。
//
// 单独一个文件（而不是扩 `assembly_test.go`）是为了让"这一轮新增的那张表"
// 与既有的两张表在文件层面分开 —— 谁动了哪一张，`git diff --stat` 上一眼看得见。

// TestIngestSystemHasEveryInjectionPoint 摄取面生产装配 10 项逐项非 nil
// （检索面 7 + 摄取面 3）。
func TestIngestSystemHasEveryInjectionPoint(t *testing.T) {
	system := kb.IngestSystem(kb.SystemOptions{GateEnv: closeAllGates})
	checks := []struct {
		name  string
		value any
	}{
		{"FS", system.FS}, {"SQLite", system.SQLite}, {"ExpandUser", system.ExpandUser},
		{"HTTP", system.HTTP}, {"Env", system.Env}, {"GateEnv", system.GateEnv},
		{"NewVectorStore", system.NewVectorStore},
		{"SQLiteWrite", system.SQLiteWrite}, {"NowUTCISO", system.NowUTCISO}, {"Sleep", system.Sleep},
	}
	if len(checks) != kb.IngestInjectionPointCount() {
		t.Fatalf("摄取面注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), kb.IngestInjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("摄取面生产装配漏了注入点：%s", check.name)
		}
	}
	// 另外两张**已经冻住**的表一个点都不能动（真机验收逐项对账的是它们）。
	if kb.InjectionPointCount() != 7 {
		t.Errorf("检索面注入点个数不该动（acceptance/p224 ①.1 按 7 项对账）：%d", kb.InjectionPointCount())
	}
	if kb.HarvestInjectionPointCount() != 10 {
		t.Errorf("落案例注入点个数不该动（acceptance/48 ① 按 10 项对账）：%d", kb.HarvestInjectionPointCount())
	}
}

// TestIngestRequireNamesEveryMissingPoint 摄取面逐项 drop → 必须 panic 且**点名那一个**。
func TestIngestRequireNamesEveryMissingPoint(t *testing.T) {
	base := kb.IngestSystem(kb.SystemOptions{GateEnv: closeAllGates})
	drops := []struct {
		name string
		drop func(d *kb.IngestDeps)
	}{
		{"SQLiteWrite", func(d *kb.IngestDeps) { d.SQLiteWrite = nil }},
		{"NowUTCISO", func(d *kb.IngestDeps) { d.NowUTCISO = nil }},
		{"Sleep", func(d *kb.IngestDeps) { d.Sleep = nil }},
	}
	for _, drop := range drops {
		func() {
			broken := base
			drop.drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("摄取面 drop %s 之后 Require() 没有 panic（= 假判据的入口）", drop.name)
					return
				}
				message := ""
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message, _ = recovered.(string)
				}
				if !strings.Contains(message, drop.name) {
					t.Errorf("摄取面 drop %s 的 panic 没有点名它：%s", drop.name, message)
				}
			}()
			broken.Require()
		}()
	}
	// 检索面那 7 项由**嵌入的那一份** `Deps.Require()` 点名。
	broken := base
	broken.GateEnv = nil
	func() {
		defer func() {
			recovered := recover()
			if recovered == nil {
				t.Error("摄取面装配里检索面的 GateEnv 缺了却不 panic（嵌入的 Deps 没走 Require）")
				return
			}
			if !strings.Contains(recovered.(string), "GateEnv") {
				t.Errorf("嵌入的 Deps.Require 没有点名 GateEnv：%v", recovered)
			}
		}()
		broken.Require()
	}()
}

// TestIngestGatesCloseLoudly 两道闸门关着时的**形状**：
// 出网闸门 → 一次请求都不发、回"这一步没做"；写闸门 → 一个目录都不建、一个文件都不开。
//
// 判别性（三档都在这里）：
//   - 出网闸门关 + **没注入 fetch** ⇒ 响亮回 `ErrNetworkGateClosed`，**连状态库都不建**；
//   - 出网闸门关 + **注入了 fetch** ⇒ 照常工作（参考实现的可注入 fetcher 就是给离线测试用的，
//     那一路本来就不出网 ⇒ 不该被闸门拦住）；
//   - 写闸门关 + 注入 fetch ⇒ `ErrWriteGateClosed`、哨兵 0、目录不存在。
func TestIngestGatesCloseLoudly(t *testing.T) {
	rawDir := t.TempDir()
	statePath := filepath.Join(t.TempDir(), "nested", "fetch_state.db")
	whitelist := []string{"owner/repo"}

	// ① 出网闸门关 + 没注入 fetch。
	kb.ResetSentinels()
	closed := kb.IngestSystem(kb.SystemOptions{GateEnv: closeAllGates})
	if items, failed, err := kb.GithubFetchSync(closed, whitelist, "", 30, kb.IngestDelaySeconds); !errors.Is(err, kb.ErrNetworkGateClosed) {
		t.Fatalf("出网闸门关着时 GithubFetchSync 必须回 ErrNetworkGateClosed：%v", err)
	} else if items != nil || failed != nil {
		t.Errorf("闸门关着时不该回任何 items/failed（那是'试过了但没结果'的形状）：%v / %v", items, failed)
	}
	if docs, failed, err := kb.IngestGithub(closed, whitelist, rawDir, statePath, "", 30, nil, ""); !errors.Is(err, kb.ErrNetworkGateClosed) {
		t.Fatalf("出网闸门关着时 IngestGithub 必须回 ErrNetworkGateClosed：%v", err)
	} else if docs != nil || failed != nil {
		t.Errorf("闸门关着时不该回任何 docs/failed：%v / %v", docs, failed)
	}
	if calls := kb.NetworkCalls(); calls != 0 {
		t.Errorf("出网闸门关着却记到了 %d 次出网", calls)
	}
	if calls := kb.WriteCalls(); calls != 0 {
		t.Errorf("出网闸门关着时不该碰盘（'第一步'应当在建目录之前）：%d", calls)
	}
	if _, err := os.Stat(filepath.Dir(statePath)); !os.IsNotExist(err) {
		t.Errorf("出网闸门关着却建了状态库目录 %s（err=%v）", filepath.Dir(statePath), err)
	}
	if !strings.Contains(kb.ErrNetworkGateClosed.Error(), kb.EnvAllowNetwork) {
		t.Errorf("出网闸门的文案没有点名环境变量：%q", kb.ErrNetworkGateClosed.Error())
	}

	// ② 出网闸门关但注入了 fetch：离线路径不该被拦。
	offline := kb.IngestSystem(kb.SystemOptions{GateEnv: func(name string) string {
		if name == kb.EnvAllowWrite {
			return "1"
		}
		return ""
	}})
	fake := func([]string, string, int) ([]*kb.IngestItem, []string, error) {
		return []*kb.IngestItem{{Repo: "owner/repo", Number: 1,
			Title: "compose error", Body: strings.Repeat("x", 80),
			HTMLURL: "https://github.com/owner/repo/issues/1"}}, nil, nil
	}
	docs, _, err := kb.IngestGithub(offline, whitelist, rawDir, statePath, "", 30, fake, "2026-09-22T00:00:00+00:00")
	if err != nil {
		t.Fatalf("注入了假 fetch 的离线路径不该被出网闸门拦住：%v", err)
	}
	if len(docs) == 0 {
		t.Fatal("离线路径没有产出任何文档块")
	}

	// ③ 写闸门关 + 注入 fetch：回 ErrWriteGateClosed、零落痕、目录不存在。
	kb.ResetSentinels()
	writeClosed := kb.IngestSystem(kb.SystemOptions{GateEnv: func(name string) string {
		if name == kb.EnvAllowNetwork {
			return "1"
		}
		return ""
	}})
	blockedPath := filepath.Join(t.TempDir(), "nested2", "fetch_state.db")
	if _, _, err := kb.IngestGithub(writeClosed, whitelist, rawDir, blockedPath, "", 30, fake, ""); !errors.Is(err, kb.ErrWriteGateClosed) {
		t.Fatalf("写闸门关着时必须回 ErrWriteGateClosed：%v", err)
	}
	if calls := kb.WriteCalls(); calls != 0 {
		t.Errorf("写闸门关着却记到了 %d 次写落痕", calls)
	}
	if _, err := os.Stat(filepath.Dir(blockedPath)); !os.IsNotExist(err) {
		t.Errorf("写闸门关着却建了目录 %s（err=%v）", filepath.Dir(blockedPath), err)
	}
}

func TestCommitSeenRunsAfterIndexing(t *testing.T) {
	deps := kb.IngestSystem(kb.SystemOptions{GateEnv: openAllGates})
	deps.DeferSeen = true
	statePath := filepath.Join(t.TempDir(), "fetch_state.db")
	fetch := func([]string, string, int) ([]*kb.IngestItem, []string, error) {
		return []*kb.IngestItem{{
			Repo:    "docker/compose",
			Title:   "compose error",
			Body:    strings.Repeat("x", 80),
			HTMLURL: "https://github.com/docker/compose/issues/1",
		}}, nil, nil
	}

	docs, _, err := kb.IngestGithub(deps, []string{"docker/compose"},
		t.TempDir(), statePath, "", 30, fetch, "2026-12-20T00:00:00+00:00")
	if err != nil {
		t.Fatal(err)
	}
	if got := seenURLCount(t, deps, statePath); got != 0 {
		t.Fatalf("索引之前 kb_seen 不得前进：%d", got)
	}
	if err := kb.CommitSeen(deps, statePath, docs, "2026-12-20T00:00:00+00:00"); err != nil {
		t.Fatalf("索引成功后提交状态失败：%v", err)
	}
	if got := seenURLCount(t, deps, statePath); got != 1 {
		t.Fatalf("索引成功后应只记录一个文档 URL：%d", got)
	}
}

func TestIndexFailureDoesNotCommitSeen(t *testing.T) {
	deps := kb.IngestSystem(kb.SystemOptions{GateEnv: openAllGates})
	deps.DeferSeen = true
	statePath := filepath.Join(t.TempDir(), "fetch_state.db")
	docs, _, err := kb.IngestGithub(deps, []string{"docker/compose"}, t.TempDir(), statePath,
		"", 30, func([]string, string, int) ([]*kb.IngestItem, []string, error) {
			return []*kb.IngestItem{{
				Repo: "docker/compose", Title: "compose error", Body: strings.Repeat("x", 80),
				HTMLURL: "https://github.com/docker/compose/issues/1",
			}}, nil, nil
		}, "2026-12-20T00:00:00+00:00")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kb.IndexDocs(kb.HarvestSystem(kb.SystemOptions{GateEnv: func(string) string { return "" }}),
		map[string]any{"kb": map[string]any{"path": filepath.Join(t.TempDir(), "kb")}}, docs); err == nil {
		t.Fatal("写闸门关着时索引必须失败")
	}
	if got := seenURLCount(t, deps, statePath); got != 0 {
		t.Fatalf("索引失败后 kb_seen 不得前进：%d", got)
	}
}

func seenURLCount(t *testing.T, deps kb.IngestDeps, statePath string) int {
	t.Helper()
	conn, err := deps.SQLiteWrite.Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	cursor, err := conn.Execute(kb.IngestSeenSelectSQL)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := cursor.FetchAll()
	if err != nil {
		t.Fatal(err)
	}
	return len(rows)
}

// TestFetchSleepsOncePerQuery 限流 sleep 是**逐条子句一次**（含失败那一档），
// 一次不漏、一次不多。
//
// 判据：2 个仓库 × 2 条子句 = **4 次** sleep，每次都是 `delay_s`；成功那一档与
// 非 200 那一档**都要等**（参考实现把 `time.sleep` 放在 try/except 之外）。
// 把 sleep 挪进 try、或只在成功时等 ⇒ 这条当场红（那正是"限流被吃掉"的形状）。
func TestFetchSleepsOncePerQuery(t *testing.T) {
	sleeps := []float64{}
	requestURLs := []string{}
	deps := kb.IngestSystem(kb.SystemOptions{GateEnv: openAllGates})
	deps.HTTP = func(req kb.HTTPGet) ([]byte, error) {
		requestURLs = append(requestURLs, req.URL)
		if len(requestURLs) == 2 {
			return nil, &kb.PyHTTPError{Status: 403} // 第二条子句被限流
		}
		return []byte(`{"items":[]}`), nil
	}
	deps.Sleep = func(seconds float64) { sleeps = append(sleeps, seconds) }

	items, failed, err := kb.GithubFetchSync(deps, []string{"a/b", "c/d"}, "", 30, kb.IngestDelaySeconds)
	if err != nil {
		t.Fatalf("这一轮不该报错（每条失败都只记账）：%v", err)
	}
	if len(items) != 0 {
		t.Errorf("没有 items 时不该回东西：%v", items)
	}
	if len(requestURLs) != 4 {
		t.Fatalf("每次子句发一次请求（没有分页）：实际 %d 条 %v", len(requestURLs), requestURLs)
	}
	if len(sleeps) != 4 {
		t.Fatalf("sleep 次数必须是 4（2 仓库 × 2 子句，含失败那一条）：实际 %d", len(sleeps))
	}
	for index, value := range sleeps {
		if value != kb.IngestDelaySeconds {
			t.Errorf("第 %d 次 sleep 的时长不对：%v", index, value)
		}
	}
	if len(failed) != 1 || failed[0] != "a/b (HTTP 403)" {
		t.Errorf("非 200 的失败文案不对（应当是 `repo (HTTP 403)`）：%v", failed)
	}
}

// TestFetchRetriesSecondaryRateLimitWithServerDelay 钉住 GitHub Search 的
// Secondary Rate Limit：一次 `403 + Retry-After` 不是 token 坏了，必须按服务端
// 指定时长重试同一查询；重试成功后该子句只记一次成功，不能伪造失败清单。
func TestFetchRetriesSecondaryRateLimitWithServerDelay(t *testing.T) {
	requests := 0
	requestURLs := []string{}
	sleeps := []float64{}
	deps := kb.IngestSystem(kb.SystemOptions{GateEnv: openAllGates})
	deps.HTTP = func(req kb.HTTPGet) ([]byte, error) {
		requests++
		requestURLs = append(requestURLs, req.URL)
		if requests == 1 {
			return nil, &kb.PyHTTPError{
				Status:     403,
				RetryAfter: "7",
				Kind:       "secondary_rate_limit",
			}
		}
		return []byte(`{"items":[]}`), nil
	}
	deps.Sleep = func(seconds float64) {
		sleeps = append(sleeps, seconds)
	}

	_, failed, err := kb.GithubFetchSync(deps, []string{"a/b"}, "", 30, 6)
	if err != nil {
		t.Fatalf("一次可恢复的 Secondary Rate Limit 不应整轮失败：%v", err)
	}
	if requests != 3 {
		t.Fatalf("一条子句重试一次 + 另一条正常请求：请求数=%d，期望 3", requests)
	}
	if requestURLs[0] != requestURLs[1] {
		t.Fatalf("重试必须发同一查询：\n%s\n%s", requestURLs[0], requestURLs[1])
	}
	if len(failed) != 0 {
		t.Fatalf("重试成功后不得记假失败：%v", failed)
	}
	if len(sleeps) != 3 || sleeps[0] != 7 || sleeps[1] != 6 || sleeps[2] != 6 {
		t.Fatalf("应先等 Retry-After=7，再按每条子句结束等 6：%v", sleeps)
	}
}

func TestFetchStopsAfterOneSecondaryRateLimitRetry(t *testing.T) {
	requests := 0
	deps := kb.IngestSystem(kb.SystemOptions{GateEnv: openAllGates})
	deps.HTTP = func(kb.HTTPGet) ([]byte, error) {
		requests++
		return nil, &kb.PyHTTPError{
			Status:     403,
			RetryAfter: "1",
			Kind:       "secondary_rate_limit",
		}
	}
	deps.Sleep = func(float64) {}

	_, failed, err := kb.GithubFetchSync(deps, []string{"a/b"}, "", 30, 6)
	if err != nil {
		t.Fatalf("单条子句重试耗尽不应中断整轮：%v", err)
	}
	if requests != 4 {
		t.Fatalf("两条子句各一次原始请求 + 一次重试：请求数=%d，期望 4", requests)
	}
	if len(failed) != 2 || failed[0] != "a/b (HTTP 403)" || failed[1] != "a/b (HTTP 403)" {
		t.Fatalf("重试耗尽后应逐条保留真实失败：%v", failed)
	}
}

func TestGithubFetchSyncUsesExplicitTokenForIssueComments(t *testing.T) {
	const explicitToken = "configured-token"
	const envToken = "environment-token"
	requests := []kb.HTTPGet{}
	deps := kb.IngestSystem(kb.SystemOptions{GateEnv: openAllGates})
	deps.EnableComments = true
	deps.Env = func(name string) string {
		if name == kb.TokenEnv {
			return envToken
		}
		return ""
	}
	deps.Sleep = func(float64) {}
	deps.HTTP = func(req kb.HTTPGet) ([]byte, error) {
		requests = append(requests, req)
		switch {
		case strings.Contains(req.URL, "/search/issues?"):
			if len(requests) == 1 {
				return ingestSearchJSON(ingestSearchItemJSON(
					42,
					"compose error",
					strings.Repeat("error ", 11),
					"https://github.com/acme/app/issues/42",
				)), nil
			}
			return ingestSearchJSON(), nil
		case req.URL == issueCommentsEndpoint42:
			return issueCommentArray(), nil
		default:
			t.Fatalf("unexpected request: %s", req.URL)
			return nil, nil
		}
	}

	items, failed, err := kb.GithubFetchSync(deps, []string{"acme/app"}, explicitToken, 30, 0)
	if err != nil || len(failed) != 0 || len(items) != 1 {
		t.Fatalf("production fetch with comments failed: items=%d failed=%v err=%v", len(items), failed, err)
	}
	if len(requests) != 3 {
		t.Fatalf("expected two searches and one comments request: %d", len(requests))
	}
	headerValue := func(req kb.HTTPGet, name string) string {
		for _, header := range req.Headers {
			if header[0] == name {
				return header[1]
			}
		}
		return ""
	}
	for index := 0; index < 2; index++ {
		if !strings.Contains(requests[index].URL, "/search/issues?") {
			t.Fatalf("request %d is not a legacy search request: %s", index, requests[index].URL)
		}
		if got := headerValue(requests[index], "Authorization"); got != "Bearer "+explicitToken {
			t.Errorf("legacy search request must use the explicit token: %q", got)
		}
		if got := headerValue(requests[index], "User-Agent"); got != "" {
			t.Errorf("legacy search request must not gain User-Agent: %q", got)
		}
	}
	commentRequest := requests[2]
	if commentRequest.URL != issueCommentsEndpoint42 {
		t.Fatalf("comment endpoint mismatch: %q", commentRequest.URL)
	}
	envDeps := deps
	envDeps.Env = func(name string) string {
		if name == kb.TokenEnv {
			return envToken
		}
		return ""
	}
	envComments, envFailure, envErr := kb.FetchIssueComments(envDeps,
		&kb.IngestItem{
			Repo:    "acme/app",
			Number:  42,
			Title:   "compose error",
			Body:    strings.Repeat("error ", 11),
			HTMLURL: "https://github.com/acme/app/issues/42",
		})
	if envErr != nil || envFailure != "" || len(envComments) != 0 {
		t.Fatalf("environment-backed wrapper control failed: comments=%d failure=%q err=%v",
			len(envComments), envFailure, envErr)
	}
	if len(requests) != 4 {
		t.Fatalf("expected one control comment request from the public wrapper: %d", len(requests))
	}
	configuredComment := requests[2]
	environmentComment := requests[3]
	if got := headerValue(configuredComment, "Authorization"); got != "Bearer "+explicitToken {
		t.Fatalf("comment request must use GithubFetchSync's explicit token: %q", got)
	}
	if got := headerValue(environmentComment, "Authorization"); got != "Bearer "+envToken {
		t.Fatalf("public wrapper must retain its environment-backed token behavior: %q", got)
	}
	if got := headerValue(configuredComment, "User-Agent"); got != kb.IngestUserAgent {
		t.Fatalf("comment request must identify the client: %q", got)
	}
	if strings.Contains(fmt.Sprint(configuredComment.Headers), envToken) {
		t.Fatalf("GithubFetchSync comment request incorrectly read the environment token: %v", configuredComment.Headers)
	}
}

func TestGithubFetchSyncStopsCommentsWhenNetworkGateClosesAfterSearch(t *testing.T) {
	gateChecks := 0
	searchCalls := 0
	commentCalls := 0
	deps := kb.IngestSystem(kb.SystemOptions{GateEnv: func(name string) string {
		if name == kb.EnvAllowNetwork {
			gateChecks++
			if searchCalls >= 2 {
				return ""
			}
			return "1"
		}
		return "1"
	}})
	deps.EnableComments = true
	deps.Sleep = func(float64) {}
	deps.HTTP = func(req kb.HTTPGet) ([]byte, error) {
		switch {
		case strings.Contains(req.URL, "/search/issues?"):
			searchCalls++
			return ingestSearchJSON(ingestSearchItemJSON(
				42,
				"compose error",
				strings.Repeat("error ", 11),
				"https://github.com/acme/app/issues/42",
			)), nil
		case req.URL == issueCommentsEndpoint42:
			commentCalls++
			return issueCommentArray(), nil
		default:
			t.Fatalf("unexpected request: %s", req.URL)
			return nil, nil
		}
	}

	_, _, err := kb.GithubFetchSync(deps, []string{"acme/app"}, "comment-token", 30, 0)
	if !errors.Is(err, kb.ErrNetworkGateClosed) {
		t.Fatalf("a gate closing before comments must remain loud: %v", err)
	}
	if searchCalls != 2 {
		t.Fatalf("both legacy searches must complete before comments: %d", searchCalls)
	}
	if commentCalls != 0 {
		t.Fatalf("closed network gate must make zero comment requests: %d", commentCalls)
	}
}

func TestIngestGithubStopsCommentRequestsWhenNetworkGateClosesAfterSearch(t *testing.T) {
	searchCalls := 0
	commentCalls := 0
	deps := kb.IngestSystem(kb.SystemOptions{GateEnv: func(name string) string {
		if name == kb.EnvAllowNetwork && searchCalls >= 2 {
			return ""
		}
		return "1"
	}})
	deps.EnableComments = true
	deps.DeferSeen = true
	deps.Sleep = func(float64) {}
	deps.HTTP = func(req kb.HTTPGet) ([]byte, error) {
		switch {
		case strings.Contains(req.URL, "/search/issues?"):
			searchCalls++
			return ingestSearchJSON(ingestSearchItemJSON(
				42,
				"compose error",
				strings.Repeat("error ", 11),
				"https://github.com/acme/app/issues/42",
			)), nil
		case req.URL == issueCommentsEndpoint42:
			commentCalls++
			return issueCommentArray(), nil
		default:
			t.Fatalf("unexpected request: %s", req.URL)
			return nil, nil
		}
	}

	_, _, err := kb.IngestGithub(
		deps,
		[]string{"acme/app"},
		t.TempDir(),
		filepath.Join(t.TempDir(), "fetch_state.db"),
		"comment-token",
		30,
		nil,
		"2026-12-20T00:00:00+00:00",
	)
	if !errors.Is(err, kb.ErrNetworkGateClosed) {
		t.Fatalf("a gate closing before comments must remain loud in IngestGithub: %v", err)
	}
	if searchCalls != 2 {
		t.Fatalf("both legacy searches must complete before comments: %d", searchCalls)
	}
	if commentCalls != 0 {
		t.Fatalf("closed network gate must make zero comment requests: %d", commentCalls)
	}
}

func TestLiveGithubFetchSyncSingleRepo(t *testing.T) {
	if os.Getenv("DEPLOYFIX_KB_LIVE_TEST") != "1" {
		t.Skip("set DEPLOYFIX_KB_LIVE_TEST=1 and GITHUB_TOKEN to exercise the live search loop")
	}
	token := os.Getenv(kb.TokenEnv)
	if token == "" {
		t.Skip("live test skipped: GITHUB_TOKEN is not set")
	}
	deps := kb.IngestSystem(kb.SystemOptions{GateEnv: os.Getenv})
	items, failed, err := kb.GithubFetchSync(deps, []string{"docker/compose"}, token, 30, 0)
	if err != nil {
		t.Fatalf("live fetch failed: %v", err)
	}
	if len(failed) != 0 {
		t.Fatalf("live fetch reported failures: %v", failed)
	}
	if len(items) == 0 {
		t.Fatal("live fetch returned no issues")
	}
}
