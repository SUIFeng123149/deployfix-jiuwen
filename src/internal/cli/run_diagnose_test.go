package cli_test

// 第十二批 · S2 轨（T 组三条）：`diagnose` / `up` / `resume` 的接线判据。
//
// 这一组钉的是**命令体那一半**（参考实现 `cli/main.py::_run_diagnose` 828–905 行的
// 可打印部分 + 三条命令各自的进门那一段）；会话本体（装配 / 前台跑 / 终局面板 /
// finally 收尾）在 `AgentSessionRun` 钩子里，由两平台 `acceptance/61` 真跑。
//
// 逐条判据（每一档都是"用户看到的形状"）：
//
//	① 顺序即契约：画像表 → `⚠ warning` → `开始诊断/开始部署` → 进会话；
//	② `mission` 决定三件事：部署要求确认 / 形态冲突 / 自检闸门 / 预检表（排障三条都不碰）；
//	③ 失败一律**响亮 + 非 0**（项目接入失败 / 部署方式非法 / 无法识别的部署方式 /
//	   resum 的会话不存在 / 会话目录写闸门关着）；
//	④ `--yes` 只影响两处（部署要求确认不问 + 依赖编排不打那句），**审批策略**由
//	   `web.TerminalPolicy{Auto:…}` 在会话那一层决定。

import (
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/checker"
	"deployfix/src/internal/cli"
	depspkg "deployfix/src/internal/deps"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/selfcheck"
)

// diagnoseDeps 造一套"只记录、不碰机器"的会话三命令钩子。
type diagnoseRecorder struct {
	touched   []string
	runOpts   []cli.AgentSessionRunOptions
	startArgs []string
	profiles  []*models.ProjectProfile
}

func (r *diagnoseRecorder) note(name string) { r.touched = append(r.touched, name) }

func (r *diagnoseRecorder) has(name string) bool {
	for _, item := range r.touched {
		if item == name {
			return true
		}
	}
	return false
}

func diagnoseDeps(t *testing.T, deployMethod string) (cli.Deps, *diagnoseRecorder) {
	t.Helper()
	deps := systemForTest(t)
	rec := &diagnoseRecorder{}
	deps.LoadConfig = func() (map[string]any, error) {
		rec.note("LoadConfig")
		return map[string]any{}, nil
	}
	deps.PrepareProject = func(location string, destDir *string) (*models.ProjectProfile, error) {
		rec.note("PrepareProject")
		profile := models.NewProjectProfile(location)
		profile.Stack = "java"
		profile.DeployMethod = deployMethod
		rec.profiles = append(rec.profiles, &profile)
		return &profile, nil
	}
	deps.CollectEnv = func() *envfingerprint.Fingerprint {
		rec.note("CollectEnv")
		return &envfingerprint.Fingerprint{Runtimes: pyjson.NewObject()}
	}
	deps.AgentSessionStart = func(resumeID string) (agent.SessionBoot, error) {
		rec.note("AgentSessionStart")
		rec.startArgs = append(rec.startArgs, resumeID)
		return agent.SessionBoot{Home: "/tmp/df-s2", ID: "s0123456789",
			Dir: "/tmp/df-s2/sessions/s0123456789"}, nil
	}
	deps.AgentSessionRun = func(opts cli.AgentSessionRunOptions) int {
		rec.note("AgentSessionRun")
		rec.runOpts = append(rec.runOpts, opts)
		return cli.ExitOK
	}
	deps.SelfcheckRun = func(selfcheck.Options) *selfcheck.Report {
		rec.note("SelfcheckRun")
		return &selfcheck.Report{}
	}
	deps.ReadProjectMeta = func(string) *pyjson.Object {
		rec.note("ReadProjectMeta")
		return pyjson.NewObject()
	}
	deps.SelfcheckComposeFacts = func(string) ([]int, []string) {
		rec.note("SelfcheckComposeFacts")
		return nil, nil
	}
	return deps, rec
}

// ── `diagnose`：mission="" ⇒ **不碰** bringup 那四块 ───────────────────────────

func TestDiagnosePrintsProfileThenRunsSession(t *testing.T) {
	deps, rec := diagnoseDeps(t, "compose")
	code, out, errText := runCommandForTest(t, deps, "diagnose", "/tmp/proj")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d（期望 0）：%q / %q", code, out, errText)
	}
	// ① 画像表（标题里的根目录就是 `prepare_project` 认下来的那个）。
	if !strings.Contains(out, "项目画像 — /tmp/proj") {
		t.Errorf("没有打项目画像表：%q", out)
	}
	if !strings.Contains(out, "开始诊断（Agent 循环）：") {
		t.Errorf("没有打那句「开始诊断」：%q", out)
	}
	// ② mission=""：预检表 / 自检闸门 / 部署要求确认**一个都不许碰**。
	if strings.Contains(out, "部署预检 — ") {
		t.Error("排障档不该打部署预检表")
	}
	if rec.has("SelfcheckRun") {
		t.Error("排障档不该跑部署前自检闸门")
	}
	if rec.has("DeployOptionsNormalize") || rec.has("DeployOptionsSuggest") {
		t.Error("排障档不该走部署要求确认")
	}
	// ③ 进会话的那一份输入：Mission=""、DeployMode 已 normalize、DeployOptions 为 nil、
	//    ResumeOf 为 nil、Yes=false。
	if len(rec.runOpts) != 1 {
		t.Fatalf("AgentSessionRun 调用次数 %d（期望 1）", len(rec.runOpts))
	}
	got := rec.runOpts[0]
	if got.Mission != "" || got.DeployMode != "auto" || got.DeployOptions != nil ||
		got.ResumeOf != nil || got.Yes {
		t.Errorf("交给会话的输入不对：%+v", got)
	}
	if got.Location != "/tmp/proj" || got.Boot.ID != "s0123456789" {
		t.Errorf("location / boot 没转发对：%+v", got)
	}
	if len(rec.startArgs) != 1 || rec.startArgs[0] != "" {
		t.Errorf("非续诊时 StartSession 的 resumeID 必须是空串：%v", rec.startArgs)
	}
}

func TestDiagnoseUnknownDeployMethodIsLoudAndNonZero(t *testing.T) {
	deps, rec := diagnoseDeps(t, "unknown")
	code, out, _ := runCommandForTest(t, deps, "diagnose", "/tmp/proj")
	if code != cli.ExitBusiness {
		t.Fatalf("退出码 %d（期望 1）", code)
	}
	if !strings.Contains(out, "无法识别的部署方式") {
		t.Errorf("没有那句红字：%q", out)
	}
	if rec.has("AgentSessionStart") || rec.has("AgentSessionRun") {
		t.Error("识别不出部署方式时**不许**起会话")
	}
}

func TestDiagnoseInvalidDeployModeStopsBeforeProject(t *testing.T) {
	deps, rec := diagnoseDeps(t, "compose")
	deps.LoadConfig = func() (map[string]any, error) {
		rec.note("LoadConfig")
		return map[string]any{"deploy": map[string]any{"mode": "nope"}}, nil
	}
	code, out, _ := runCommandForTest(t, deps, "diagnose", "/tmp/proj")
	if code != cli.ExitBusiness || !strings.Contains(out, "部署方式只能是") {
		t.Fatalf("非法 deploy.mode：code=%d out=%q", code, out)
	}
	if rec.has("PrepareProject") {
		t.Error("部署方式非法时不该去接项目")
	}
}

func TestDiagnosePrepareProjectFailureIsLoud(t *testing.T) {
	deps, rec := diagnoseDeps(t, "compose")
	deps.PrepareProject = func(string, *string) (*models.ProjectProfile, error) {
		rec.note("PrepareProject")
		return nil, errors.New("不是目录")
	}
	code, out, _ := runCommandForTest(t, deps, "diagnose", "/tmp/nope")
	if code != cli.ExitBusiness || !strings.Contains(out, "项目接入失败: 不是目录") {
		t.Fatalf("项目接入失败：code=%d out=%q", code, out)
	}
	if rec.has("AgentSessionStart") {
		t.Error("接入失败时不该起会话")
	}
}

func TestDiagnoseLocalDepsOrchestration(t *testing.T) {
	deps, rec := diagnoseDeps(t, "local")
	deps.DepsDetect = func(string, string, string) ([]depspkg.Dependency, error) {
		rec.note("DepsDetect")
		return nil, nil
	}
	code, out, _ := runCommandForTest(t, deps, "diagnose", "/tmp/proj")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if !rec.has("DepsDetect") {
		t.Error("local 形态必须走依赖编排")
	}
}

// ── `resume`：先读会话记录，再续诊 ───────────────────────────────────────────

func TestResumeMissingSessionIsLoud(t *testing.T) {
	deps, rec := diagnoseDeps(t, "compose")
	deps.SessionGet = func(string) (*pyjson.Object, error) {
		rec.note("SessionGet")
		return nil, nil
	}
	code, out, _ := runCommandForTest(t, deps, "resume", "sMISSING")
	if code != cli.ExitBusiness || !strings.Contains(out, "会话不存在: sMISSING") {
		t.Fatalf("会话不存在：code=%d out=%q", code, out)
	}
	if rec.has("AgentSessionStart") || rec.has("AgentSessionRun") {
		t.Error("会话不存在时不该起会话")
	}
}

func TestResumeSeedsSessionWithPreviousRecord(t *testing.T) {
	deps, rec := diagnoseDeps(t, "compose")
	deps.SessionGet = func(string) (*pyjson.Object, error) {
		rec.note("SessionGet")
		return pyjson.NewObjectFrom(pyjson.F("id", "sOLD"),
			pyjson.F("state", "ESCALATE"), pyjson.F("project_root", "/tmp/other")), nil
	}
	deps.AgentSessionStart = func(resumeID string) (agent.SessionBoot, error) {
		rec.note("AgentSessionStart")
		rec.startArgs = append(rec.startArgs, resumeID)
		return agent.SessionBoot{Home: "/tmp/df-s2", ID: "sNEW",
			ResumeOf: pyjson.NewObjectFrom(pyjson.F("id", resumeID))}, nil
	}
	code, out, _ := runCommandForTest(t, deps, "resume", "sOLD")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if !strings.Contains(out, "续诊自 sOLD（ESCALATE）—— 项目: /tmp/other") {
		t.Errorf("续诊开头那一行不对：%q", out)
	}
	if !strings.Contains(out, "项目画像 — /tmp/other") {
		t.Errorf("续诊的 location 必须是上一会话的 project_root：%q", out)
	}
	if len(rec.startArgs) != 1 || rec.startArgs[0] != "sOLD" {
		t.Errorf("StartSession 必须收到上一会话 id：%v", rec.startArgs)
	}
	if len(rec.runOpts) != 1 || rec.runOpts[0].ResumeOf == nil {
		t.Errorf("续诊种子没有交给会话层：%+v", rec.runOpts)
	}
}

// ── `up`：mission="bringup" ⇒ bringup 那四块都要走 ───────────────────────────

func upDeps(t *testing.T) (cli.Deps, *diagnoseRecorder) {
	t.Helper()
	deps, rec := diagnoseDeps(t, "compose")
	// **非交互**那一档（管道 / CI / 无人值守）：部署要求没给参数时**不发明要求**。
	// 交互那一档（真 TTY 下问"部署到哪个目录"）由 `internal/setupwizard` 的 `IsTTY` 决定，
	// 单测里钉死为假 —— 否则 `go test` 的 stdin 形态会让这一档飘。
	deps.SetupInteractive = func() bool { return false }
	deps.DeployOptionsNormalize = func(raw *pyjson.Object) (*pyjson.Object, error) {
		rec.note("DeployOptionsNormalize")
		dir, _ := raw.Get("deploy_dir")
		rawPort, _ := raw.Get("port")
		// **与生产同一口径**：端口归一成整数或 nil（`intake.ParsePort`）。
		port, err := intake.ParsePort(rawPort)
		if err != nil {
			return nil, err
		}
		var portValue any
		if port != nil {
			portValue = *port
		}
		return pyjson.NewObjectFrom(pyjson.F("deploy_dir", dir),
			pyjson.F("port", portValue)), nil
	}
	deps.DeployOptionsSuggest = func(string) *pyjson.Object {
		rec.note("DeployOptionsSuggest")
		return pyjson.NewObjectFrom(pyjson.F("deploy_dir", "/tmp/suggest"), pyjson.F("port", nil))
	}
	deps.DeployOptionsPortInUse = func(int) bool {
		rec.note("DeployOptionsPortInUse")
		return true
	}
	deps.DeployReuse = func(*pyjson.Object, string) string {
		rec.note("DeployReuse")
		return "上次的构建产物还在（可复用）"
	}
	// v0.56.158：收尾体检。默认**什么都不说**（空 CommandResult）——
	// 这一组钉的是部署那半段；体检本身由 run_up_check_internal_test.go 专门钉。
	// 真去 intake 一遍 /tmp/proj 是打桩禁忌：那个目录不存在，也违反「只记录、不碰机器」。
	deps.CheckRun = func(checker.CommandOptions) (checker.CommandResult, error) {
		rec.note("CheckRun")
		return checker.CommandResult{}, nil
	}
	return deps, rec
}

func TestUpRunsBringupBlocksAndPrintsPreflight(t *testing.T) {
	deps, rec := upDeps(t)
	code, out, _ := runCommandForTest(t, deps, "up", "/tmp/proj",
		"--deploy-dir", "/tmp/target", "--port", "8080")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	for _, want := range []string{
		"部署要求：", "复用提示：上次的构建产物还在（可复用）",
		"项目画像 — /tmp/proj", "部署预检 — /tmp/proj",
		"开始部署（Agent 循环）：目标 = 成功部署并运行",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("缺少 %q：%q", want, out)
		}
	}
	// 端口占用那一条（`⚠ <port_conflict 原文>`）—— 判据是"**探过**" + 输出里有那一档。
	if !rec.has("DeployOptionsPortInUse") {
		t.Error("给了 --port 就该做一次端口占用探测")
	}
	if !strings.Contains(out, "8080") {
		t.Errorf("端口占用提示里应当出现那个端口号：%q", out)
	}
	// 自检闸门走了，而且**没有**阻断 ⇒ 继续进会话。
	if !rec.has("SelfcheckRun") {
		t.Error("bringup 必须走部署前自检闸门")
	}
	if len(rec.runOpts) != 1 {
		t.Fatalf("AgentSessionRun 调用次数 %d", len(rec.runOpts))
	}
	got := rec.runOpts[0]
	if got.Mission != "bringup" || got.DeployOptions == nil {
		t.Errorf("bringup 的会话输入不对：%+v", got)
	}
	if value, present := got.DeployOptions.Get("deploy_dir"); !present || value != "/tmp/target" {
		t.Errorf("部署要求没转发对：%v", got.DeployOptions)
	}
}

func TestUpSelfcheckBlockStopsBeforeSession(t *testing.T) {
	deps, rec := upDeps(t)
	deps.SelfcheckRun = func(selfcheck.Options) *selfcheck.Report {
		rec.note("SelfcheckRun")
		report := &selfcheck.Report{}
		report.Checks = append(report.Checks, selfcheck.Check{
			Title: "docker 守护进程", Status: selfcheck.BLOCK, Detail: "没起",
			Manual: true, Fix: "启动 Docker Desktop",
		})
		return report
	}
	code, out, _ := runCommandForTest(t, deps, "up", "/tmp/proj")
	if code != cli.ExitBusiness {
		t.Fatalf("退出码 %d（期望 1）", code)
	}
	if !strings.Contains(out, "已中止，未进入部署循环") {
		t.Errorf("没有那句中止提示：%q", out)
	}
	if rec.has("AgentSessionStart") || rec.has("AgentSessionRun") {
		t.Error("自检阻断时**不许**进会话")
	}
}

func TestUpDeployModeConflictStops(t *testing.T) {
	deps, rec := upDeps(t)
	// 项目是 compose 形态，而用户要求"本地部署" ⇒ 明说冲突并停下（不偷偷换形态）。
	code, out, _ := runCommandForTest(t, deps, "up", "/tmp/proj", "--deploy-mode", "local")
	if code != cli.ExitBusiness {
		t.Fatalf("退出码 %d（期望 1）：%q", code, out)
	}
	if !strings.Contains(out, "而你选了「本地部署」") ||
		!strings.Contains(out, "改法：deployfix config set deploy.mode=auto") {
		t.Errorf("形态冲突那一档不对：%q", out)
	}
	if rec.has("AgentSessionStart") {
		t.Error("形态冲突时不该起会话")
	}
}

func TestUpDeployModeTextWhenNotAuto(t *testing.T) {
	deps, _ := upDeps(t)
	code, out, _ := runCommandForTest(t, deps, "up", "/tmp/proj", "--deploy-mode", "container")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if !strings.Contains(out, "部署方式：容器化部署（Docker/compose）") {
		t.Errorf("mode != auto 要打那一行中文说明：%q", out)
	}
}

// ── 会话起不来（写闸门关着）必须**原样**响亮 ─────────────────────────────────

func TestDiagnoseSessionWriteGateIsPrintedVerbatim(t *testing.T) {
	deps, rec := diagnoseDeps(t, "compose")
	deps.AgentSessionStart = func(string) (agent.SessionBoot, error) {
		rec.note("AgentSessionStart")
		return agent.SessionBoot{}, agent.ErrWriteGateClosed
	}
	code, out, _ := runCommandForTest(t, deps, "diagnose", "/tmp/proj")
	if code != cli.ExitBusiness {
		t.Fatalf("退出码 %d（期望 1）", code)
	}
	if !strings.Contains(out, "未执行（闸门未开：DEPLOYFIX_AGENT_ALLOW_WRITE=1）") {
		t.Errorf("闸门原文没有原样打出来（不许折成别的形状）：%q", out)
	}
	if rec.has("AgentSessionRun") {
		t.Error("会话目录没建成时**不许**跑会话")
	}
}

// ── `--yes` 只影响"问答"，不影响"要不要跑" ──────────────────────────────────

func TestDiagnoseYesIsForwardedToPolicy(t *testing.T) {
	deps, rec := diagnoseDeps(t, "compose")
	code, _, _ := runCommandForTest(t, deps, "diagnose", "/tmp/proj", "--yes")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d", code)
	}
	if len(rec.runOpts) != 1 || !rec.runOpts[0].Yes {
		t.Errorf("`--yes` 没有转发给会话层（那会走交互审批）：%+v", rec.runOpts)
	}
}
