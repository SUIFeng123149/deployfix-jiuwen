package kb_test

import (
	"errors"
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
