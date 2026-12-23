package cli_test

// 第十二批 · S 轨：`report` / `replay` / `rollback` 三条命令体的判据。
//
// 形状照抄 `run_kb_test.go` / `run_gc_diag_tools_test.go`：**注入钩子 → 断言退出码 +
// 用户可见文案**。这三条**不在** `testdata/golden/cli` 的 34 条 invocation 里
//（活的会话库 / 真 git 子进程 / 真文件恢复，没法在 click 的进程内重放）——
// 与 `setup` / `doctor` / `pick-folder` 同一档；判据本体在金标域 `session`(25) /
// `uireport`(35)，真机装配在 `acceptance/61`。
//
// 每组都钉住**闸门关着那一档的形状**：响亮说"未执行（闸门未开：…）" + **非 0**，
// **绝不**折成"没有改动 / 完成 0 条"（§10.4 第 72 / 75 条）。

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/cli"
	"deployfix/src/internal/connections"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/store"
	"deployfix/src/internal/ui"
)

// mkdirAll / writeFile 是测试里造**真**目录/文件的两个小助手（`internal/cli` 的生产文件
// 不许 import `os`，但测试文件没这条限制 —— 这里走真文件系统，不打桩）。
func mkdirAll(path string) error { return os.MkdirAll(path, 0o755) }

func writeFile(path string, text string) error {
	return os.WriteFile(path, []byte(text), 0o644)
}

// sessionRecord 造一条最小可用的会话记录（`ui.SessionReport` 硬取那四个键）。
func sessionRecord(projectRoot string) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("id", "s1"),
		pyjson.F("project_root", projectRoot),
		pyjson.F("deploy_method", "compose"),
		pyjson.F("state", "DONE"),
		pyjson.F("iteration", 3),
		pyjson.F("summary", "compose 起不来"),
		pyjson.F("tokens", `{"prompt_tokens": 700, "completion_tokens": 400}`),
	)
}

// reportDeps 是 `report` 那一组的假件（**六个钩子全注入，不碰机器**）。
func reportDeps(t *testing.T) (cli.Deps, *[]string) {
	t.Helper()
	deps := systemForTest(t)
	touched := &[]string{}
	note := func(name string) { *touched = append(*touched, name) }

	deps.SessionGet = func(sessionID string) (*pyjson.Object, error) {
		note("SessionGet")
		return sessionRecord("/tmp/proj"), nil
	}
	deps.SessionCommands = func(string) ([]*pyjson.Object, error) {
		note("SessionCommands")
		return []*pyjson.Object{pyjson.NewObjectFrom(
			pyjson.F("argv", `["git", "status"]`), pyjson.F("tier", 1),
			pyjson.F("approval", "auto"), pyjson.F("exit_code", 0),
			pyjson.F("ts", "2026-09-22T10:00:00Z"))}, nil
	}
	deps.SessionPatches = func(string) ([]*pyjson.Object, error) {
		note("SessionPatches")
		return []*pyjson.Object{pyjson.NewObjectFrom(
			pyjson.F("path", "docker-compose.yml"),
			pyjson.F("diff", "--- a/x\n+++ b/x\n-old\n+new\n"),
			pyjson.F("ts", "2026-09-22T10:01:00Z"))}, nil
	}
	deps.GitDiffStat = func(string) (string, error) { note("GitDiffStat"); return "", nil }
	deps.ReportCase = func(string) (*ui.ReportCase, error) { note("ReportCase"); return nil, nil }
	deps.WriteUserFile = func(string, string) error { note("WriteUserFile"); return nil }
	return deps, touched
}

// TestReportRendersMarkdownAndExports ① 报告正文逐段 + `--out` 落盘（原样 Markdown）。
func TestReportRendersMarkdownAndExports(t *testing.T) {
	deps, _ := reportDeps(t)
	deps.GitDiffStat = func(root string) (string, error) {
		if root != "/tmp/proj" {
			t.Errorf("`git -C` 的 root 应当是会话记录里的 project_root，实际 %q", root)
		}
		return " docker-compose.yml | 4 ++--\n 1 file changed", nil
	}
	deps.ReportCase = func(string) (*ui.ReportCase, error) {
		return &ui.ReportCase{ID: "case-1", Status: "confirmed", RootCause: "端口占用"}, nil
	}

	code, out, errText := runCommandForTest(t, deps, "report", "s1")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d（期望 0）：%q", code, out+errText)
	}
	for _, want := range []string{
		"# 妙手（DeployFix）会话报告 — s1",
		"- 项目: `/tmp/proj`",
		"- 部署方式: compose | 状态: DONE | 迭代: 3 | tokens: 1.1k",
		"- 摘要: compose 起不来",
		"## 执行命令",
		"## 文件修改",
		"## 改动摘要（git diff --stat）",
		"1 file changed",
		"## 沉淀案例",
		"- case-1（confirmed）: 端口占用",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("报告里没有 %q：\n%s", want, out)
		}
	}
	if errText != "" {
		t.Errorf("成功那一档 stderr 必须为空（闸门开着）：%q", errText)
	}

	// `--out`：写下去的是**原样 Markdown**，控制台上只多一行"已导出"。
	written := map[string]string{}
	deps.WriteUserFile = func(path string, text string) error {
		written[path] = text
		return nil
	}
	code, out, _ = runCommandForTest(t, deps, "report", "s1", "--out", "/tmp/r.md")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d（期望 0）", code)
	}
	if !strings.Contains(out, "✓ 已导出: /tmp/r.md") {
		t.Errorf("没有那句导出成功：%q", out)
	}
	if !strings.HasPrefix(written["/tmp/r.md"], "# 妙手（DeployFix）会话报告 — s1") {
		t.Errorf("写盘内容不是报告本体：%q", written["/tmp/r.md"])
	}
	if strings.Contains(written["/tmp/r.md"], "✓ 已导出") {
		t.Errorf("写盘内容不许把控制台那一行也带上")
	}
}

// TestReportGitGateClosedIsLoudAndNonZero ② `git diff --stat` 闸门关着：
// **响亮 + 非 0**，且**绝不许**折成"没有改动"那个形状。
func TestReportGitGateClosedIsLoudAndNonZero(t *testing.T) {
	deps, _ := reportDeps(t)
	deps.GitDiffStat = func(string) (string, error) { return "", sandbox.ErrSubprocessGateClosed }

	code, out, errText := runCommandForTest(t, deps, "report", "s1")
	if code == cli.ExitOK {
		t.Fatalf("闸门关着必须**非 0**，实际 0：%q", out)
	}
	// 报告本体照常给全（用户要的东西一个不少）……
	if !strings.Contains(out, "# 妙手（DeployFix）会话报告 — s1") {
		t.Errorf("闸门关着也不该把报告本体吞掉：%q", out)
	}
	// ……但那一步**没做**这件事必须在 stderr 上如实说出来（点名环境变量）。
	if !strings.Contains(errText, "未执行（闸门未开：") {
		t.Errorf("必须原样打出「未执行（闸门未开：…）」：%q", errText)
	}
	if !strings.Contains(errText, sandbox.EnvAllowSubprocess) {
		t.Errorf("闸门文案必须点名环境变量 %s：%q", sandbox.EnvAllowSubprocess, errText)
	}
	if strings.Contains(out+errText, "## 改动摘要") {
		t.Errorf("闸门关着时不许出现「改动摘要」那一段（与「工作区干净」同形）：%q", out+errText)
	}
}

// TestReportOtherGitFailuresAreSwallowed ③ 参考实现的吞异常那一档（git 没装 / 超时）：
// **不响亮、退出码 0、那一段不出现**（与闸门那一档分开 —— 那是"试过了没成"）。
func TestReportOtherGitFailuresAreSwallowed(t *testing.T) {
	deps, _ := reportDeps(t)
	deps.GitDiffStat = func(string) (string, error) { return "", errors.New("exec: git: not found") }

	code, out, errText := runCommandForTest(t, deps, "report", "s1")
	if code != cli.ExitOK {
		t.Fatalf("`except (OSError, TimeoutExpired): pass` 那一档应当是成功：code=%d %q", code, out)
	}
	if strings.Contains(out, "## 改动摘要") {
		t.Errorf("那一段不该出现：%q", out)
	}
	if strings.Contains(errText, "未执行") {
		t.Errorf("「试过了没成」不许写成「未执行（闸门未开）」：%q", errText)
	}
}

// TestReportMissingSessionIsBusinessFailure ④ 会话不存在 → 红字 + 退出码 1（参考实现原话）。
func TestReportMissingSessionIsBusinessFailure(t *testing.T) {
	deps, touched := reportDeps(t)
	deps.SessionGet = func(string) (*pyjson.Object, error) { return nil, nil }

	code, out, _ := runCommandForTest(t, deps, "report", "s9")
	if code != cli.ExitBusiness || !strings.Contains(out, "会话不存在: s9") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if len(*touched) != 0 {
		t.Errorf("会话不存在时不该再读别的（碰了 %v）", *touched)
	}
}

// ── `replay` ────────────────────────────────────────────────────────────────

func replayDeps(t *testing.T) (cli.Deps, *[]string) {
	t.Helper()
	deps := systemForTest(t)
	touched := &[]string{}
	note := func(name string) { *touched = append(*touched, name) }
	deps.SessionDir = func(sessionID string) string { note("SessionDir"); return "/sess/" + sessionID }
	deps.TranscriptIsFile = func(string) bool { note("TranscriptIsFile"); return false }
	deps.ReplayRun = func(string, bool) (int, error) { note("ReplayRun"); return 0, nil }
	return deps, touched
}

// TestReplayMissingTranscriptIsLoud ① 轨迹不存在 → 参考实现原话 + 退出码 1 + **不**去回放。
func TestReplayMissingTranscriptIsLoud(t *testing.T) {
	deps, touched := replayDeps(t)
	code, out, _ := runCommandForTest(t, deps, "replay", "s1")
	if code != cli.ExitBusiness || !strings.Contains(out, "会话轨迹不存在: s1") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if strings.Contains(strings.Join(*touched, ","), "ReplayRun") {
		t.Errorf("预检没过就不该进回放本体（碰了 %v）", *touched)
	}
}

// TestReplayDelegatesFastFlagAndRuns ② `--fast` 逐字转发；回放本体报错 → 退出码 1。
func TestReplayDelegatesFastFlagAndRuns(t *testing.T) {
	deps, _ := replayDeps(t)
	deps.TranscriptIsFile = func(string) bool { return true }
	seenDir, seenFast := "", false
	deps.ReplayRun = func(sessionDir string, fast bool) (int, error) {
		seenDir, seenFast = sessionDir, fast
		return 3, nil
	}
	if code, out, _ := runCommandForTest(t, deps, "replay", "s1", "--fast"); code != cli.ExitOK {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if seenDir != "/sess/s1" || !seenFast {
		t.Errorf("入参没转对：dir=%q fast=%v", seenDir, seenFast)
	}
	// 不给 `--fast` 时是**假**（参考实现的 `fast: bool = False`）。
	if _, _, _ = runCommandForTest(t, deps, "replay", "s1"); seenFast {
		t.Error("不给 --fast 时不该是真")
	}

	deps.ReplayRun = func(string, bool) (int, error) {
		return 0, errors.New("回放记录不是对象（参考实现在这里抛 AttributeError）")
	}
	code, out, _ := runCommandForTest(t, deps, "replay", "s1", "--fast")
	if code != cli.ExitBusiness || !strings.Contains(out, "AttributeError") {
		t.Fatalf("判据层报错必须非 0 且原样打出来：code=%d out=%q", code, out)
	}
}

// ── `rollback` ──────────────────────────────────────────────────────────────

func rollbackDeps(t *testing.T) cli.Deps {
	t.Helper()
	deps := systemForTest(t)
	deps.SessionGet = func(string) (*pyjson.Object, error) { return sessionRecord("/tmp/proj"), nil }
	deps.SessionDir = func(string) string { return "/sess/s1" }
	deps.RollbackRun = func(string, string, string) ([]string, error) { return nil, nil }
	return deps
}

// TestRollbackGateClosedIsLoudAndNonZero ① 闸门关着（`agent.GatesClosedError`）：
// **非 0** + 文案点名环境变量 + **一行过程行都不打**。
func TestRollbackGateClosedIsLoudAndNonZero(t *testing.T) {
	deps := rollbackDeps(t)
	deps.RollbackRun = func(string, string, string) ([]string, error) {
		return nil, agent.GatesClosedError{What: "会话回滚",
			Envs: []string{agent.EnvAllowSubprocess}}
	}
	code, out, _ := runCommandForTest(t, deps, "rollback", "s1")
	if code == cli.ExitOK {
		t.Fatalf("闸门关着必须非 0：%q", out)
	}
	if !strings.Contains(out, "未执行（闸门未开：") ||
		!strings.Contains(out, agent.EnvAllowSubprocess) {
		t.Errorf("必须原样打出闸门文案并点名环境变量：%q", out)
	}
	if strings.Contains(out, "无已备份文件") || strings.Contains(out, "compose 服务已下线") {
		t.Errorf("闸门关着时不许出现任何过程行（那是「假装回滚过」）：%q", out)
	}
}

// TestRollbackRendersProcessLines ② 过程行的三段上色口径（恢复: / 含"注意" / 其余）。
func TestRollbackRendersProcessLines(t *testing.T) {
	deps := rollbackDeps(t)
	seen := [3]string{}
	deps.RollbackRun = func(sessionDir string, projectRoot string,
		deployMethod string) ([]string, error) {
		seen = [3]string{sessionDir, projectRoot, deployMethod}
		return []string{
			"恢复: docker-compose.yml",
			"compose 服务已下线（-f None）",
			"注意：git 工作区变更请用 git status/diff 人工确认；回滚不覆盖命令历史。",
		}, nil
	}
	code, out, _ := runCommandForTest(t, deps, "rollback", "s1")
	if code != cli.ExitOK {
		t.Fatalf("code=%d out=%q", code, out)
	}
	for _, want := range []string{"恢复: docker-compose.yml", "compose 服务已下线（-f None）", "注意："} {
		if !strings.Contains(out, want) {
			t.Errorf("过程行少了 %q：\n%s", want, out)
		}
	}
	if seen != [3]string{"/sess/s1", "/tmp/proj", "compose"} {
		t.Errorf("入参没转对（会话目录/项目根/部署方式）：%v", seen)
	}

	// 会话不存在 → 红字 + 退出码 1（与 `report` 同一条参考实现原话）。
	deps.SessionGet = func(string) (*pyjson.Object, error) { return nil, nil }
	code, out, _ = runCommandForTest(t, deps, "rollback", "s9")
	if code != cli.ExitBusiness || !strings.Contains(out, "会话不存在: s9") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

// TestRollbackRunKeepsSnapshotError 是**跨层签名缺口**那一处的判据：
//
// `agent.SnapshotRollback.RollbackFiles() []string` 没有 error，而
// `sandbox.SnapshotManager.RollbackFiles()` 有（读 `snapshots.jsonl` 坏了要报错）。
// 装配处的适配器把 error **留住**并拦下 —— 抹掉它就会把"快照读坏了"折成
// `PerformRollback` 的「无已备份文件（会话未做过文件修改）」（**假结论**）。
//
// 这一条走的是**真生产装配**（`cli.System` + 真 `sandbox` + 真会话目录）：
// 会话目录里放一行坏 `snapshots.jsonl`，子进程闸门"开着"（注入的 `Environ` 只回答那一个
// 变量，**不改环境**）⇒ 命令必须**非 0** 且把那条 error 原样打出来，**绝不**说"无已备份文件"。
func TestRollbackRunKeepsSnapshotError(t *testing.T) {
	home := t.TempDir()
	projectRoot := t.TempDir()
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	deps := cli.System(cli.SystemOptions{
		Version: "9.9.9-test", ProgName: "cli_test", Home: home,
		ConfigFile: filepath.Join(home, "config.toml"),
		Environ: func(name string) string {
			if name == sandbox.EnvAllowSubprocess {
				return "1"
			}
			return ""
		},
		Stdout: stdout, Stderr: stderr,
	})
	db, err := store.Open(filepath.Join(home, "sessions.db"))
	if err != nil {
		t.Fatalf("建会话库失败：%v", err)
	}
	if err := db.Create("s1", projectRoot, "local", map[string]any{}); err != nil {
		t.Fatalf("写会话失败：%v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("关库失败：%v", err)
	}
	sessionDir := deps.SessionDir("s1")
	if err := mkdirAll(sessionDir); err != nil {
		t.Fatalf("建会话目录失败：%v", err)
	}
	// 一行**读不出来**的快照（`SnapshotManager.Entries` 会回 error）。
	if err := writeFile(filepath.Join(sessionDir, "snapshots.jsonl"), "{ 这不是 JSON }\n"); err != nil {
		t.Fatalf("写坏快照失败：%v", err)
	}

	code, out, _ := runCommandForTest(t, deps, "rollback", "s1")
	if code != cli.ExitBusiness {
		t.Fatalf("快照读坏了必须非 0，实际 %d：%q", code, out)
	}
	if !strings.Contains(out, "snapshots.jsonl") {
		t.Errorf("必须把那条 error 原样打出来（点名坏在哪）：%q", out)
	}
	if strings.Contains(out, "无已备份文件") {
		t.Errorf("**不许**把「快照读坏了」折成「无已备份文件」那个假结论：%q", out)
	}
}

// TestRemoteDeployFailureExitCodeWithJSON `--json` **不改变退出码**：
// 参考实现是 `if as_json: print_json(...)` 之后**统一** `Exit(0 if ok else 1)` ——
// 第一版写成 `return writeJSON(...)`（提前返回 ⇒ `--json` 恒回 0），
// 真机 `acceptance/61` ⑦.2 抓到的。
func TestRemoteDeployFailureExitCodeWithJSON(t *testing.T) {
	deps, _ := remoteDeployDeps(t)
	deps.RemoteDeploy = func(connections.Entry,
		connections.DeployOptions) connections.RemoteDeployResult {
		return connections.RemoteDeployResult{Name: "prod", State: "FAILED",
			Events: []map[string]any{}, Approvals: []map[string]any{},
			Bootstrap: map[string]any{}, Replayable: true,
			Error: "打不开远端通道（ssh 连不上？先 `deployfix remote probe`）"}
	}
	code, out, _ := runCommandForTest(t, deps, "remote", "deploy", "prod", "/srv/app", "--yes", "--json")
	if code != cli.ExitBusiness {
		t.Fatalf("`ok=false` + `--json` 也必须非 0，实际 %d：%q", code, out)
	}
	if !strings.Contains(out, "\"ok\": false") {
		t.Errorf("--json 的结果本体照常要打出来（`ok=false`）：%q", out)
	}
}

// ── 生产装配（**真会话库 + 真闸门**那一档）────────────────────────────────────

// TestReportAgainstRealStoreAndRealGate 是这一组的"接线真的通"证据：
//
// 用 `cli.System(...)` 的**生产装配**（`systemForTest` 那一份），在临时数据目录里
// 建一个**真** `sessions.db`（`store.Open` + `Create` + `AddCommand` + `AddPatch`），
// 然后跑 `report`。两条口径同时钉住：
//
//	① `SessionGet` / `SessionCommands` / `SessionPatches` 真的读到了那张表；
//	② `GitDiffStat` 走的是**真** `sandbox.SnapshotSystem` 的 gated runner ——
//	   `Environ` 全空 ⇒ 闸门关着 ⇒ **响亮 + 非 0**（一个子进程都不起）。
func TestReportAgainstRealStoreAndRealGate(t *testing.T) {
	home := t.TempDir()
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	deps := cli.System(cli.SystemOptions{
		Version: "9.9.9-test", ProgName: "cli_test", Home: home,
		ConfigFile: filepath.Join(home, "config.toml"),
		Environ:    func(string) string { return "" },
		Stdout:     stdout, Stderr: stderr,
	})
	projectRoot := t.TempDir()
	db, err := store.Open(filepath.Join(home, "sessions.db"))
	if err != nil {
		t.Fatalf("建会话库失败：%v", err)
	}
	if err := db.Create("s1", projectRoot, "compose", map[string]any{}); err != nil {
		t.Fatalf("写会话失败：%v", err)
	}
	if err := db.SetState("s1", "DONE", nil); err != nil {
		t.Fatalf("写状态失败：%v", err)
	}
	if err := db.AddCommand("s1", []any{"git", "status"}, 0, "auto", nil); err != nil {
		t.Fatalf("写命令审计失败：%v", err)
	}
	if err := db.AddPatch("s1", "docker-compose.yml", true, "+a\n-b\n"); err != nil {
		t.Fatalf("写补丁失败：%v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("关库失败：%v", err)
	}

	code, out, errText := runCommandForTest(t, deps, "report", "s1")
	if code == cli.ExitOK {
		t.Fatalf("子进程闸门默认关着 ⇒ 必须非 0：%q", out)
	}
	if !strings.Contains(out, "# 妙手（DeployFix）会话报告 — s1") ||
		!strings.Contains(out, "docker-compose.yml") {
		t.Errorf("没读到真会话库：\n%s", out)
	}
	if !strings.Contains(errText, "未执行（闸门未开："+sandbox.EnvAllowSubprocess+"=1）") {
		t.Errorf("真闸门那一档必须响亮：%q", errText)
	}
	// 真会话目录也走生产那一份（`agent.SessionDirOf`）。
	if dir := deps.SessionDir("s1"); !strings.HasSuffix(dir, "s1") ||
		!strings.Contains(dir, "sessions") {
		t.Errorf("会话目录拼错了：%q", dir)
	}
	// `replay` 在同一个 home 上：轨迹不存在 ⇒ 参考实现原话 + 退出码 1。
	code, out, _ = runCommandForTest(t, deps, "replay", "s1")
	if code != cli.ExitBusiness || !strings.Contains(out, "会话轨迹不存在: s1") {
		t.Errorf("真会话目录里没有 transcript.jsonl ⇒ 应当如实说轨迹不存在：code=%d out=%q", code, out)
	}
	// `rollback` 在同一个 home 上：闸门关着 ⇒ 响亮 + 非 0（`agent.GatesClosedError`）。
	code, out, _ = runCommandForTest(t, deps, "rollback", "s1")
	if code == cli.ExitOK || !strings.Contains(out, "未执行（闸门未开：") {
		t.Errorf("回滚的闸门默认关着 ⇒ 必须响亮 + 非 0：code=%d out=%q", code, out)
	}
}

// TestReplayPrinterIsTheHostConsole `ui.Printer` 的 CLI 实现（`richConsole`）：
// `PrintNoMarkup` 是降级重试那一档，必须**一个标记都不解析**。
func TestReplayPrinterIsTheHostConsole(t *testing.T) {
	deps := systemForTest(t)
	stdout := &bytes.Buffer{}
	deps.Stdout = stdout
	printer := cli.NewHostConsole(deps)
	if err := printer.Print("[green]✓ 好[/green]"); err != nil {
		t.Fatalf("Print 报错：%v", err)
	}
	if got := stdout.String(); !strings.Contains(got, "✓ 好") || strings.Contains(got, "[green]") {
		t.Errorf("宿主 Console 该剥掉标记：%q", got)
	}
	stdout.Reset()
	if err := printer.PrintNoMarkup("[green]原样[/green]"); err != nil {
		t.Fatalf("PrintNoMarkup 报错：%v", err)
	}
	if got := stdout.String(); !strings.Contains(got, "[green]原样[/green]") {
		t.Errorf("降级那一档不许解析标记：%q", got)
	}
	stdout.Reset()
	if err := printer.PrintPanel(ui.Panel{Title: "标题", Body: "正文"}); err != nil {
		t.Fatalf("PrintPanel 报错：%v", err)
	}
	if got := stdout.String(); !strings.Contains(got, "标题") || !strings.Contains(got, "正文") ||
		!strings.Contains(got, "╭") {
		t.Errorf("面板没画出来：%q", got)
	}
}
