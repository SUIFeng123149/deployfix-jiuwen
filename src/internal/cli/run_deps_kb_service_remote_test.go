package cli_test

// 第十一批 · H 轨：`deps up|down` / `kb search|case` / `service *` / `remote *` 四条命令组的判据。

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/cli"
	"deployfix/src/internal/connections"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/remote"
	"deployfix/src/internal/winservice"
)

// ── `deps up` / `deps down` ─────────────────────────────────────────────────

func depsGroupDeps(t *testing.T) (cli.Deps, *[]string) {
	t.Helper()
	ensured := &[]string{}
	depsOut := systemForTest(t)
	depsOut.PrepareProject = func(location string, _ *string) (*models.ProjectProfile, error) {
		profile := models.NewProjectProfile(location)
		profile.Stack = "java"
		profile.DeployMethod = "local"
		return &profile, nil
	}
	depsOut.DepsDetect = func(root string, stack string, method string) ([]deps.Dependency, error) {
		if root != "/tmp/proj" || stack != "java" || method != "local" {
			return nil, errors.New("入参不对：" + root + "/" + stack + "/" + method)
		}
		return []deps.Dependency{{Kind: "mysql", Port: 3306, Database: "app"}}, nil
	}
	depsOut.DepsEnsure = func(items []deps.Dependency, root string) ([]string, error) {
		*ensured = append(*ensured, root)
		return []string{"generated deployfix-deps.yml", "started mysql"}, nil
	}
	depsOut.DepsDown = func(root string) (string, error) { return "已下线 " + root, nil }
	return depsOut, ensured
}

// TestDepsUpDetectsAndStarts ① 有依赖：`依赖: …` 一行 + 逐条 `✓`。
func TestDepsUpDetectsAndStarts(t *testing.T) {
	depsOut, ensured := depsGroupDeps(t)
	code, out, _ := runCommandForTest(t, depsOut, "deps", "up", "/tmp/proj")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	for _, want := range []string{"依赖: mysql:3306(app)", "✓ generated deployfix-deps.yml",
		"✓ started mysql"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出里没有 %q：\n%s", want, out)
		}
	}
	if len(*ensured) != 1 || (*ensured)[0] != "/tmp/proj" {
		t.Errorf("ensure_deps 没拿到画像的 root：%v", *ensured)
	}
}

// TestDepsUpNoDependencyIsNotFailure ② 没有依赖 → **退出码 0** + 那句黄字（不是错误）。
func TestDepsUpNoDependencyIsNotFailure(t *testing.T) {
	depsOut, ensured := depsGroupDeps(t)
	depsOut.DepsDetect = func(string, string, string) ([]deps.Dependency, error) { return nil, nil }
	code, out, _ := runCommandForTest(t, depsOut, "deps", "up", "/tmp/proj")
	if code != cli.ExitOK {
		t.Fatalf("没有依赖不是失败（参考实现 `return`），实际 %d", code)
	}
	if !strings.Contains(out, "未检测到需要编排的服务依赖（仅 local 模式的 DB 类依赖）") {
		t.Errorf("缺少那句原话：%q", out)
	}
	if len(*ensured) != 0 {
		t.Error("没有依赖时不该调 ensure_deps")
	}
}

// TestDepsUpProjectFailureIsLoud ③ 项目接入失败 → 退出码 1（不进探测）。
func TestDepsUpProjectFailureIsLoud(t *testing.T) {
	depsOut, _ := depsGroupDeps(t)
	depsOut.PrepareProject = func(string, *string) (*models.ProjectProfile, error) {
		return nil, errors.New("/tmp/nope 不是有效目录")
	}
	code, out, _ := runCommandForTest(t, depsOut, "deps", "up", "/tmp/nope")
	if code != cli.ExitBusiness || !strings.Contains(out, "不是有效目录") {
		t.Fatalf("退出码 %d、输出 %q", code, out)
	}
}

// TestDepsDownPrintsTheLine ④ down 只有一行（`down_deps` 的返回值原样）。
func TestDepsDownPrintsTheLine(t *testing.T) {
	depsOut, _ := depsGroupDeps(t)
	code, out, _ := runCommandForTest(t, depsOut, "deps", "down", "/tmp/proj")
	if code != cli.ExitOK || !strings.Contains(out, "已下线 /tmp/proj") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

// ── `kb search` / `kb case` ─────────────────────────────────────────────────

// TestKBSearchNotReadyIsLoud ① 知识库没就绪 → 红字 + **那句提示** + 退出码 1。
func TestKBSearchNotReadyIsLoud(t *testing.T) {
	depsOut := systemForTest(t)
	depsOut.LoadConfig = func() (map[string]any, error) { return map[string]any{}, nil }
	depsOut.KBSearch = func(map[string]any, string, int) (*kb.SearchResult, error) {
		return nil, errors.New("no such table: docs")
	}
	code, out, _ := runCommandForTest(t, depsOut, "kb", "search", "some error")
	if code != cli.ExitBusiness {
		t.Fatalf("退出码 %d（期望 1）", code)
	}
	for _, want := range []string{"知识库未就绪: no such table: docs",
		"提示：先运行 deployfix kb sync 入库；embedding 模型首次调用需联网下载"} {
		if !strings.Contains(out, want) {
			t.Errorf("缺少 %q：\n%s", want, out)
		}
	}
}

// TestKBSearchPrintsCasePanelAndHitsTable ② 命中：签名行 + BM25 那行 + 案例面板 + 参考来源表。
func TestKBSearchPrintsCasePanelAndHitsTable(t *testing.T) {
	depsOut := systemForTest(t)
	depsOut.LoadConfig = func() (map[string]any, error) { return map[string]any{}, nil }
	depsOut.KBSearch = func(_ map[string]any, raw string, topK int) (*kb.SearchResult, error) {
		if raw != "boom" || topK != 5 {
			t.Errorf("参考实现固定 top_k=5，实际 raw=%q topK=%d", raw, topK)
		}
		return &kb.SearchResult{
			Signature: &kb.SignatureView{SigHash: "abc123", Kind: "structured"},
			Mode:      "bm25",
			Case: &kb.FixCase{ID: "case-1", Status: "confirmed",
				RootCause: strings.Repeat("根因", 10), Steps: []string{"先这样", "再那样"}},
			Hits: []*pyjson.Object{pyjson.NewObjectFrom(
				pyjson.F("score", 1.5), pyjson.F("title", "issue title"),
				pyjson.F("url", "https://example.com/1"),
			)},
		}, nil
	}
	code, out, _ := runCommandForTest(t, depsOut, "kb", "search", "boom")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	for _, want := range []string{
		"错误签名: abc123（structured）",
		"检索模式: 纯 BM25 关键词（默认，无需额外依赖）",
		"📦 自建案例 case-1（confirmed）",
		"根因: ",
		"1. 先这样",
		"2. 再那样",
		"参考来源（混合检索）",
		"https://example.com/1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("输出里没有 %q：\n%s", want, out)
		}
	}
}

func TestKBSearchWithholdsWeakAnyTermFallback(t *testing.T) {
	depsOut := systemForTest(t)
	depsOut.LoadConfig = func() (map[string]any, error) { return map[string]any{}, nil }
	depsOut.KBSearch = func(map[string]any, string, int) (*kb.SearchResult, error) {
		return &kb.SearchResult{
			Signature:  &kb.SignatureView{SigHash: "abc123", Kind: "text"},
			Mode:       "bm25",
			MatchMode:  kb.SearchMatchAnyTerms,
			QueryTerms: []string{"docker", "compose", "healthcheck", "dependency", "restart"},
			Hits: []*pyjson.Object{pyjson.NewObjectFrom(
				pyjson.F("doc_id", "github:issue:1"),
				pyjson.F("score", 1.5), pyjson.F("title", "weak hit"),
				pyjson.F("url", "https://example.com/weak"),
				pyjson.F("text", "compose restart"),
			)},
			KeywordHits: []*pyjson.Object{pyjson.NewObjectFrom(
				pyjson.F("doc_id", "github:issue:1"),
				pyjson.F("url", "https://example.com/weak"),
				pyjson.F("title", "weak hit"),
				pyjson.F("text", "compose restart"),
			)},
		}, nil
	}
	code, out, _ := runCommandForTest(t, depsOut, "kb", "search", "docker compose")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if !strings.Contains(out, "证据不足") {
		t.Fatalf("CLI 必须明确说明证据不足：\n%s", out)
	}
	for _, unwanted := range []string{"参考来源（混合检索）", "weak hit", "https://example.com/weak"} {
		if strings.Contains(out, unwanted) {
			t.Fatalf("弱 OR 候选不能展示为参考来源（发现了 %q）：\n%s", unwanted, out)
		}
	}
}

// TestKBSearchNoHitIsNotFailure ③ 无命中 → 那句引导话术 + **退出码 0**。
func TestKBSearchNoHitIsNotFailure(t *testing.T) {
	depsOut := systemForTest(t)
	depsOut.LoadConfig = func() (map[string]any, error) { return map[string]any{}, nil }
	depsOut.KBSearch = func(map[string]any, string, int) (*kb.SearchResult, error) {
		return &kb.SearchResult{Signature: &kb.SignatureView{SigHash: "x", Kind: "text"}}, nil
	}
	code, out, _ := runCommandForTest(t, depsOut, "kb", "search", "boom")
	if code != cli.ExitOK {
		t.Fatalf("无命中不是失败，实际 %d", code)
	}
	if !strings.Contains(out, "无命中：可 deployfix kb sync 补充，或直接让 Agent 凭现场证据推理") {
		t.Errorf("缺少那句原话：%q", out)
	}
}

// TestKBCaseEmptyIsNotFailure ④ 空案例库 → 一句引导话术 + 退出码 0；有案例 → 表。
func TestKBCaseEmptyIsNotFailure(t *testing.T) {
	depsOut := systemForTest(t)
	depsOut.LoadConfig = func() (map[string]any, error) { return map[string]any{}, nil }
	seenStatus := ""
	depsOut.KBCases = func(_ map[string]any, status string) ([]*kb.FixCase, error) {
		seenStatus = status
		return nil, nil
	}
	code, out, _ := runCommandForTest(t, depsOut, "kb", "case", "--status", "confirmed")
	if code != cli.ExitOK || !strings.Contains(out, "暂无案例。成功修复的会话会自动沉淀为候选案例。") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if seenStatus != "confirmed" {
		t.Errorf("`--status` 没转发：%q", seenStatus)
	}

	depsOut.KBCases = func(map[string]any, string) ([]*kb.FixCase, error) {
		return []*kb.FixCase{{ID: "c1", SigHash: "h1", Status: "candidate", CreatedAt: "2026-01-01"}}, nil
	}
	code, out, _ = runCommandForTest(t, depsOut, "kb", "case")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d", code)
	}
	for _, want := range []string{"修复案例", "c1", "h1", "—", "candidate", "2026-01-01"} {
		if !strings.Contains(out, want) {
			t.Errorf("表格里没有 %q：\n%s", want, out)
		}
	}
}

// ── `service *` ─────────────────────────────────────────────────────────────

func servicePlan() winservice.ServicePlan {
	plan := winservice.ServicePlan{Name: "myapp", Command: "cmd /c run.cmd",
		Mechanism: "startup-folder", Reason: "未提权 → 启动文件夹", Workdir: "C:\\app"}
	plan.Steps = [][]string{{"schtasks", "/query", "/tn", "deployfix-myapp"}}
	plan.Files = pyjson.NewObject()
	plan.Files.Set("C:\\Startup\\deployfix-myapp.cmd", "@echo off\r\n")
	return plan
}

func serviceDeps(t *testing.T) (cli.Deps, *[]string) {
	t.Helper()
	calls := &[]string{}
	depsOut := systemForTest(t)
	depsOut.ServicePlan = func(name string, command string, workdir string,
		prefer string) winservice.ServicePlan {
		*calls = append(*calls, "plan:"+name+":"+command+":"+workdir+":"+prefer)
		return servicePlan()
	}
	depsOut.ServicePlanUninstall = func(name string) winservice.ServicePlan {
		*calls = append(*calls, "uninstall:"+name)
		return servicePlan()
	}
	depsOut.ServiceApply = func(plan winservice.ServicePlan, dryRun bool) winservice.ServiceResult {
		*calls = append(*calls, "apply:dry="+boolText(dryRun))
		return winservice.ServiceResult{Name: plan.Name, Mechanism: plan.Mechanism,
			Ran: [][]string{{"systemctl", "--user", "start", "myapp"}}, DryRun: dryRun}
	}
	depsOut.ServiceDescribe = func() *pyjson.Object {
		return pyjson.NewObjectFrom(
			pyjson.F("platform", "win32"),
			pyjson.F("default_mechanism", "startup-folder"),
			pyjson.F("elevated", nil),
			pyjson.F("reason", "未提权 → 启动文件夹"),
			pyjson.F("user_scope_dir", "C:\\Users\\u\\AppData\\Roaming\\...\\Startup"),
			pyjson.F("tools", pyjson.NewObjectFrom(
				pyjson.F("nssm", false), pyjson.F("schtasks", true))),
		)
	}
	depsOut.ServiceStatus = func(name string) *pyjson.Object {
		return pyjson.NewObjectFrom(pyjson.F("name", name), pyjson.F("checks", pyjson.NewObjectFrom(
			pyjson.F("startup-folder", pyjson.NewObjectFrom(
				pyjson.F("exists", true), pyjson.F("state", "enabled"))),
			pyjson.F("scm", pyjson.NewObjectFrom(pyjson.F("exists", false))),
		)))
	}
	depsOut.Confirm = func(string, bool) (bool, error) { return true, nil }
	return depsOut, calls
}

func boolText(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

// TestServicePlanJSONAndFailure ① `--json` 走保序对象；生成不了计划 → 红字 + 1。
func TestServicePlanJSONAndFailure(t *testing.T) {
	depsOut, calls := serviceDeps(t)
	code, out, _ := runCommandForTest(t, depsOut, "service", "plan", "myapp", "-c", "cmd /c run.cmd",
		"-w", "C:\\app", "-m", "startup-folder", "--json")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	for _, want := range []string{"\"mechanism\": \"startup-folder\"", "\"name\": \"myapp\""} {
		if !strings.Contains(out, want) {
			t.Errorf("JSON 里没有 %q：\n%s", want, out)
		}
	}
	if len(*calls) != 1 || (*calls)[0] != "plan:myapp:cmd /c run.cmd:C:\\app:startup-folder" {
		t.Errorf("四个入参没转发对：%v", *calls)
	}

	depsOut.ServicePlan = func(string, string, string, string) winservice.ServicePlan {
		return winservice.ServicePlan{Name: "myapp", Reason: "服务名不能为空"}
	}
	code, out, _ = runCommandForTest(t, depsOut, "service", "plan", "myapp", "-c", "x")
	if code != cli.ExitBusiness || !strings.Contains(out, "✗ 生成不了计划：服务名不能为空") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

// TestServiceInstallDryRunAndConfirm ② `--dry-run` 只打计划不执行；`--yes` 跳过确认。
func TestServiceInstallDryRunAndConfirm(t *testing.T) {
	depsOut, calls := serviceDeps(t)
	code, out, _ := runCommandForTest(t, depsOut, "service", "install", "myapp", "-c", "cmd",
		"--dry-run")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if !strings.Contains(out, "机制：startup-folder") {
		t.Errorf("没有打出计划：%q", out)
	}
	if len(*calls) != 2 || (*calls)[1] != "apply:dry=true" {
		t.Errorf("`--dry-run` 应当只调一次 apply(dryRun=true)：%v", *calls)
	}

	*calls = nil
	confirmCalled := false
	depsOut.Confirm = func(prompt string, defaultValue bool) (bool, error) {
		confirmCalled = true
		if !strings.Contains(prompt, "按上面的计划执行（不含需要管理员的步骤）？") {
			t.Errorf("确认话术不对：%q", prompt)
		}
		if !defaultValue {
			t.Error("参考实现的 `typer.confirm(..., default=True)` 默认是 Yes")
		}
		return true, nil
	}
	code, out, _ = runCommandForTest(t, depsOut, "service", "install", "myapp", "-c", "cmd")
	if code != cli.ExitOK || !confirmCalled {
		t.Fatalf("没有 --yes 时应当过一道确认：code=%d %q", code, out)
	}
	if len(*calls) != 2 || (*calls)[1] != "apply:dry=false" {
		t.Errorf("确认之后应当真执行：%v", *calls)
	}
}

// TestServiceInstallCancelledIsExitOne ③ 回答"不" → `已取消` + 退出码 1（`--yes` 之外唯一出路）。
func TestServiceInstallCancelledIsExitOne(t *testing.T) {
	depsOut, calls := serviceDeps(t)
	depsOut.Confirm = func(string, bool) (bool, error) { return false, nil }
	code, out, _ := runCommandForTest(t, depsOut, "service", "install", "myapp", "-c", "cmd")
	if code != cli.ExitBusiness || !strings.Contains(out, "已取消") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if len(*calls) != 1 {
		t.Errorf("取消之后**不该**执行：%v", *calls)
	}
}

// TestServiceInstallAbortedGoesToStderr ④ 非交互 stdin（click 的 `Abort`）→ stderr 一行 + 退出码 1。
func TestServiceInstallAbortedGoesToStderr(t *testing.T) {
	depsOut, calls := serviceDeps(t)
	depsOut.Confirm = func(string, bool) (bool, error) { return false, errors.New("Aborted!") }
	code, out, errText := runCommandForTest(t, depsOut, "service", "install", "myapp", "-c", "cmd")
	if code != cli.ExitBusiness {
		t.Fatalf("退出码 %d（期望 1）", code)
	}
	if !strings.Contains(errText, "Aborted!") {
		t.Errorf("Aborted! 应当走 stderr：%q", errText)
	}
	if strings.Contains(out, "已取消") {
		t.Errorf("Abort 不是「已取消」那一档：%q", out)
	}
	if len(*calls) != 1 {
		t.Errorf("Abort 之后不该执行：%v", *calls)
	}
}

// TestServiceUninstallAndStatus ⑤ uninstall 不判 `result.ok`；status 两档（人读 / `--json`）。
func TestServiceUninstallAndStatus(t *testing.T) {
	depsOut, calls := serviceDeps(t)
	depsOut.ServiceApply = func(plan winservice.ServicePlan, _ bool) winservice.ServiceResult {
		// 故意回一个**不 ok** 的结果：参考实现的 uninstall **不判**它。
		return winservice.ServiceResult{Name: plan.Name, Failed: []winservice.Failure{
			{Command: []string{"sc", "delete", "myapp"}, Code: 5, Output: "Access is denied"}}}
	}
	code, out, _ := runCommandForTest(t, depsOut, "service", "uninstall", "myapp", "--yes")
	if code != cli.ExitOK {
		t.Fatalf("uninstall 不该判 result.ok（参考实现就是这样），实际退出码 %d", code)
	}
	if !strings.Contains(out, "Access is denied") {
		t.Errorf("结果那一屏没有打出来：%q", out)
	}
	_ = calls

	code, out, _ = runCommandForTest(t, depsOut, "service", "status", "myapp")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	for _, want := range []string{
		"服务形态（win32）：默认机制 startup-folder｜管理员权限：不适用",
		"  用户级目录：C:\\Users\\u\\AppData\\Roaming\\...\\Startup",
		"  工具：nssm=无、schtasks=有",
		"  startup-folder：在（enabled）",
		"  scm：不在",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("输出里没有 %q：\n%s", want, out)
		}
	}

	code, out, _ = runCommandForTest(t, depsOut, "service", "status", "myapp", "--json")
	if code != cli.ExitOK || !strings.Contains(out, "\"describe\"") ||
		!strings.Contains(out, "\"status\"") {
		t.Fatalf("`--json` 应当是 `{describe, status}` 两键：code=%d %q", code, out)
	}
}

// ── `remote *` ──────────────────────────────────────────────────────────────

func remoteEntry() connections.Entry {
	entry := connections.NewEntry()
	entry.Name, entry.Host, entry.User, entry.Port = "prod", "example.com", "deploy", 22
	entry.Root = "/opt/deployfix"
	return entry
}

func remoteGroupDeps(t *testing.T) (cli.Deps, *[]string) {
	t.Helper()
	calls := &[]string{}
	depsOut := systemForTest(t)
	depsOut.RemoteAdd = func(spec string, opts connections.AddOptions) (connections.Entry, error) {
		*calls = append(*calls, "add:"+spec+":"+opts.Name+":"+opts.Root+":"+opts.Password+
			":tags="+strings.Join(opts.Tags, "|"))
		return remoteEntry(), nil
	}
	depsOut.RemoteGet = func(name string) (connections.Entry, error) {
		if name != "prod" {
			return connections.Entry{}, errors.New("没有这个目标：" + name)
		}
		return remoteEntry(), nil
	}
	depsOut.RemoteRemove = func(name string) (bool, error) {
		*calls = append(*calls, "remove:"+name)
		return name == "prod", nil
	}
	depsOut.RemoteHealth = func(entry connections.Entry,
		timeout int) (connections.HealthResult, error) {
		*calls = append(*calls, "health:"+entry.Name+":"+itoaForTest(timeout))
		if entry.Name == "down" {
			return connections.HealthResult{Name: entry.Name, OK: false, Detail: "连接被拒",
				Advice: "检查 ssh-agent"}, nil
		}
		return connections.HealthResult{Name: entry.Name, OK: true, Detail: "可达",
			Probe: map[string]any{"reachable": true}}, nil
	}
	depsOut.RemoteCheckAll = func(timeout int) ([]connections.HealthResult, error) {
		*calls = append(*calls, "checkall:"+itoaForTest(timeout))
		return []connections.HealthResult{{Name: "prod", OK: true, Detail: "可达"}}, nil
	}
	depsOut.RemoteUpdateProbe = func(name string, probe remote.ProbeResult) error {
		*calls = append(*calls, "update_probe:"+name)
		return nil
	}
	depsOut.RemoteCapabilities = func(includeLocal bool, timeout int,
		names []string) (connections.MergedCapabilities, error) {
		*calls = append(*calls, "capabilities:local="+boolText(includeLocal)+":"+
			itoaForTest(timeout)+":names="+strings.Join(names, "|"))
		merged := connections.NewMergedCapabilities()
		merged.ByRemote["(本机)"] = map[string]any{}
		merged.ByRemote["prod"] = map[string]any{}
		merged.Dimensions["(本机)"] = map[string]string{"container": "yes"}
		merged.Dimensions["prod"] = map[string]string{"container": "no"}
		merged.Errors["edge"] = "连不上"
		return merged, nil
	}
	return depsOut, calls
}

func itoaForTest(value int) string { return strconv.Itoa(value) }

// TestRemoteAddForwardsEveryFlag ① 七个入参逐项转发 + 三行文案（含 `--password` 那句）。
func TestRemoteAddForwardsEveryFlag(t *testing.T) {
	depsOut, calls := remoteGroupDeps(t)
	code, out, _ := runCommandForTest(t, depsOut, "remote", "add", "deploy@example.com:2222",
		"--name", "prod", "--root", "/opt/deployfix", "--python", "python3", "-i", "/k/id",
		"-J", "jump@bastion", "--tag", "prod", "--tag", "cn", "--password")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if len(*calls) != 1 || (*calls)[0] !=
		"add:deploy@example.com:2222:prod:/opt/deployfix:<keychain>:tags=prod|cn" {
		t.Errorf("入参转发不对：%v", *calls)
	}
	for _, want := range []string{
		"✓ 已登记 prod（deploy@example.com:22）（凭据：agent｜远端根 /opt/deployfix）",
		// rich 在 80 列上会把这句折成两行 ⇒ 分段断言（逐字口径按折行前那句判）。
		"密码目标：注册表里只记 keychain 引用；真值请用 ssh-agent",
		"或系统凭据管理器（明文不落盘）",
		"下一步：deployfix remote probe prod（体检）",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("输出里没有 %q：\n%s", want, out)
		}
	}
}

// TestRemoteAddFailureIsLoud ② 登记失败 → `✗ 登记失败：` + 退出码 1。
func TestRemoteAddFailureIsLoud(t *testing.T) {
	depsOut, _ := remoteGroupDeps(t)
	depsOut.RemoteAdd = func(string, connections.AddOptions) (connections.Entry, error) {
		return connections.Entry{}, errors.New("同名目标已存在：prod")
	}
	code, out, _ := runCommandForTest(t, depsOut, "remote", "add", "x", "--name", "prod")
	if code != cli.ExitBusiness || !strings.Contains(out, "✗ 登记失败：同名目标已存在：prod") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

// TestRemoteRemoveTwoFailureShapes ③ 没有这个目标 → 黄字 + 1；登记表错误 → 红字 + 1。
func TestRemoteRemoveTwoFailureShapes(t *testing.T) {
	depsOut, _ := remoteGroupDeps(t)
	code, out, _ := runCommandForTest(t, depsOut, "remote", "remove", "nope")
	if code != cli.ExitBusiness || !strings.Contains(out, "没有这个目标：nope") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	depsOut.RemoteRemove = func(string) (bool, error) {
		return false, errors.New("注册表坏了")
	}
	code, out, _ = runCommandForTest(t, depsOut, "remote", "remove", "prod")
	if code != cli.ExitBusiness || !strings.Contains(out, "✗ 注册表坏了") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

// TestRemoteProbeExitCodeAndWriteBack ④ 单目标：可达 → 写回快照 + 退出码 0；不可达 → 退出码 1。
func TestRemoteProbeExitCodeAndWriteBack(t *testing.T) {
	depsOut, calls := remoteGroupDeps(t)
	code, out, _ := runCommandForTest(t, depsOut, "remote", "probe", "prod", "--timeout", "7")
	if code != cli.ExitOK {
		t.Fatalf("可达时退出码应当 0，实际 %d：%q", code, out)
	}
	if !strings.Contains(out, "可达") {
		t.Errorf("没有打 summary：%q", out)
	}
	joined := strings.Join(*calls, ",")
	if !strings.Contains(joined, "health:prod:7") || !strings.Contains(joined, "update_probe:prod") {
		t.Errorf("可达时应当体检 + 写回快照：%v", *calls)
	}

	depsOut.RemoteGet = func(string) (connections.Entry, error) {
		entry := remoteEntry()
		entry.Name = "down"
		return entry, nil
	}
	code, out, _ = runCommandForTest(t, depsOut, "remote", "probe", "down")
	if code != cli.ExitBusiness {
		t.Fatalf("不可达时退出码应当 1，实际 %d", code)
	}
	if !strings.Contains(out, "    → 检查 ssh-agent") {
		t.Errorf("advice 那一行没打出来：%q", out)
	}
}

// TestRemoteProbeAllAndEmptyList ⑤ 不带名字 → check_all；一个目标都没有 → 那句暗色 + 退出码 0。
func TestRemoteProbeAllAndEmptyList(t *testing.T) {
	depsOut, calls := remoteGroupDeps(t)
	code, _, _ := runCommandForTest(t, depsOut, "remote", "probe")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d", code)
	}
	if !strings.Contains(strings.Join(*calls, ","), "checkall:30") {
		t.Errorf("不带名字应当走 check_all（默认 timeout 30）：%v", *calls)
	}

	*calls = nil
	depsOut.RemoteCheckAll = func(int) ([]connections.HealthResult, error) { return nil, nil }
	code, out, _ := runCommandForTest(t, depsOut, "remote", "probe", "--json")
	if code != cli.ExitOK {
		t.Fatalf("空目标表 `all([])` 也是 True ⇒ 退出码 0，实际 %d", code)
	}
	if !strings.Contains(out, "[]") {
		t.Errorf("`--json` 空表应当是 `[]`：%q", out)
	}
}

// TestRemoteCapabilitiesTableAndNoTarget ⑥ 能力矩阵：维度行 + 每台一列 + errors 逐条；空 → 一句。
func TestRemoteCapabilitiesTableAndNoTarget(t *testing.T) {
	depsOut, calls := remoteGroupDeps(t)
	code, out, _ := runCommandForTest(t, depsOut, "remote", "capabilities", "--name", "prod",
		"--timeout", "9")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if !strings.Contains(strings.Join(*calls, ","), "capabilities:local=true:9:names=prod") {
		t.Errorf("入参没转发对：%v", *calls)
	}
	for _, want := range []string{"能力矩阵（yes/no/unknown）", "维度", "prod", "⚠ edge：连不上"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出里没有 %q：\n%s", want, out)
		}
	}

	*calls = nil
	code, out, _ = runCommandForTest(t, depsOut, "remote", "capabilities", "--no-local")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d", code)
	}
	// `--no-local` 是**取反拼法**：必须转成 `local=false`（否则等于没接这个开关）。
	if !strings.Contains(strings.Join(*calls, ","), "capabilities:local=false:") {
		t.Errorf("`--no-local` 没有转成 local=false：%v", *calls)
	}

	depsOut.RemoteCapabilities = func(bool, int,
		[]string) (connections.MergedCapabilities, error) {
		return connections.NewMergedCapabilities(), nil
	}
	code, out, _ = runCommandForTest(t, depsOut, "remote", "capabilities")
	if code != cli.ExitOK || !strings.Contains(out, "没有可展示的目标（先 `deployfix remote add …`）") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}
