package directexec_test

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/deployed"
	"deployfix/src/internal/directexec"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
)

// 本文件是 M6 · N5「无 LLM 的确定性部署档」的 **hermetic 判据**（假 runner，一次子进程都不起、
// 一次网络都不出）。卡上点名的四条判据逐条钉在这里：
//
//	① compose 正向：命令真的来自 `compose.Invocation`（与验证层同一份 argv）；
//	② local 正向：装依赖 →（有 build 才构建）→ 起服务，顺序即契约；
//	③ 失败即停：第 N 步非 0 ⇒ 后面一步都不跑，且**只报事实**（退出码 + 输出尾部 + 指 diagnose）；
//	④ 默认走原路：`[deploy].executor` 缺键 / = agent ⇒ `UseDirect` 为假（默认路径逐字节不变）。
//
// 另加两条守卫（卡上「防分叉」那条）：
//
//	⑤ `directexec` 源码里不许出现命令字面量（出现即「第二份拼装」，停手信号）；
//	⑥ `FormOf` 与 `web.registeredForm` 同一份映射（登记形态不许两套口径）。

// ── 假件 ────────────────────────────────────────────────────────────────────

// recordedCall 是一次执行原语的入参快照（判据读的就是它）。
type recordedCall struct {
	argv    []string
	cwd     string
	env     map[string]string
	timeout int
}

// fakeRun 记录每一次前台执行，并按预设返回结局。
type fakeRun struct {
	calls  []recordedCall
	code   int
	stdout string
	stderr string
	err    error
}

func (f *fakeRun) run(argv []string, cwd string, env map[string]string,
	timeoutSeconds int) (directexec.RunResult, error) {
	f.calls = append(f.calls, recordedCall{argv: argv, cwd: cwd, env: env, timeout: timeoutSeconds})
	if f.err != nil {
		return directexec.RunResult{}, f.err
	}
	return directexec.RunResult{Code: f.code, Stdout: f.stdout, Stderr: f.stderr}, nil
}

// fakeBackground 记录每一次常驻启动。
type fakeBackground struct {
	calls []recordedCall
	err   error
}

func (f *fakeBackground) start(argv []string, cwd string, env map[string]string) error {
	f.calls = append(f.calls, recordedCall{argv: argv, cwd: cwd, env: env})
	return f.err
}

// harness 是四条判据共用的执行面（**零机器接触**）。
type harness struct {
	run         *fakeRun
	background  *fakeBackground
	reports     []string
	approvals   []directexec.ApprovalRequest
	approve     bool
	verifyOK    bool
	verifyErr   error
	registered  bool
	registerErr error
}

func newHarness() *harness {
	return &harness{run: &fakeRun{}, background: &fakeBackground{},
		approve: true, verifyOK: true, registered: true}
}

func (h *harness) deps() directexec.Deps {
	return directexec.Deps{
		Run:           h.run.run,
		RunBackground: h.background.start,
		Approve: func(request directexec.ApprovalRequest) (bool, error) {
			h.approvals = append(h.approvals, request)
			return h.approve, nil
		},
		Analyze: func(argv []string, cwd string) (*directexec.Analysis, error) {
			// 这里只测「执行面有没有把分析接上」：真正的分级由 sandbox 自己那套测试钉。
			return &directexec.Analysis{Tier: 0, Reason: "测试假件"}, nil
		},
		Verify: func(plan *directexec.ExecutionPlan, facts *directexec.Facts) (bool, []string, error) {
			return h.verifyOK, []string{"验证假件"}, h.verifyErr
		},
		Register: func(opts deployed.RegisterOptions) (bool, error) {
			return h.registered, h.registerErr
		},
		Report: func(line string) { h.reports = append(h.reports, line) },
	}
}

// profileOf 造一个最小画像（`prepare_project` 的产物形状）。
func profileOf(method string, root string, stack string) *models.ProjectProfile {
	return &models.ProjectProfile{
		Root: root, Stack: stack, Stacks: []string{stack}, DeployMethod: method,
		LocalSteps: []string{}, HealthTargets: []models.HealthTarget{}, Warnings: []string{},
	}
}

// intakeDeps 是本档用的 intake 装配（真 FS 只读，闸门全关）。
func intakeDeps() intake.Deps {
	return intake.System(intake.SystemOptions{Config: map[string]any{}})
}

func reported(h *harness) string { return strings.Join(h.reports, "\n") }

// ── ④ 默认走原路（最先测：它就是「默认逐字节不变」那一句）──────────────────────

func TestDefaultExecutorIsAgent(t *testing.T) {
	// 缺键 ⇒ agent。`[deploy].mode` 旁边**没有** executor 键时一个字都不该变。
	useDirect, source, err := directexec.UseDirect(map[string]any{
		"deploy": map[string]any{"mode": "auto"},
	}, nil)
	if err != nil {
		t.Fatalf("缺键不该报错：%v", err)
	}
	if useDirect {
		t.Fatal("缺 [deploy].executor 时必须是 agent（默认路径逐字节不变）")
	}
	if !strings.Contains(source, "默认") {
		t.Fatalf("来源该说清是默认值，实际 %q", source)
	}

	// 显式 agent 与缺键同档。
	useDirect, _, err = directexec.UseDirect(map[string]any{
		"deploy": map[string]any{"mode": "auto", "executor": "agent"},
	}, nil)
	if err != nil || useDirect {
		t.Fatalf("executor=agent 必须走 agent 路径（err=%v, direct=%v）", err, useDirect)
	}

	// 显式 direct。
	useDirect, _, err = directexec.UseDirect(map[string]any{
		"deploy": map[string]any{"executor": "direct"},
	}, nil)
	if err != nil || !useDirect {
		t.Fatalf("executor=direct 必须走 direct（err=%v, direct=%v）", err, useDirect)
	}
}

func TestEnvOverridesConfigAndBadValueIsLoud(t *testing.T) {
	config := map[string]any{"deploy": map[string]any{"executor": "agent"}}
	useDirect, source, err := directexec.UseDirect(config, func(name string) string {
		if name == directexec.EnvExecutor {
			return "direct"
		}
		return ""
	})
	if err != nil {
		t.Fatalf("环境变量覆盖不该报错：%v", err)
	}
	if !useDirect {
		t.Fatal("DEPLOYFIX_EXECUTOR=direct 必须覆盖配置里的 agent")
	}
	if !strings.Contains(source, directexec.EnvExecutor) {
		t.Fatalf("来源该点名环境变量，实际 %q", source)
	}

	// 认不出的值 ⇒ **响亮报错 + 不 direct**（绝不静默进另一条执行路径）。
	useDirect, _, err = directexec.UseDirect(map[string]any{
		"deploy": map[string]any{"executor": "direkt"},
	}, nil)
	if err == nil {
		t.Fatal("拼错的 executor 必须报错（静默回落 agent = 用户以为自己没花 token）")
	}
	if useDirect {
		t.Fatal("拼错时不许走 direct")
	}
	if !strings.Contains(err.Error(), "direkt") {
		t.Fatalf("报错该带原值，实际 %q", err.Error())
	}
}

// ── ① compose 正向：命令来自 compose.Invocation ─────────────────────────────

func TestComposePlanUsesInvocationArgv(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "compose.yaml")
	if err := os.WriteFile(file, []byte("services:\n  web:\n    image: nginx\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	profile := profileOf("compose", root, "node")
	profile.ComposeFile = &file

	plan, err := directexec.Plan(profile, directexec.Options{Intake: intakeDeps()})
	if err != nil {
		t.Fatalf("compose 画像该能出计划：%v", err)
	}
	if len(plan.Steps) != 1 {
		t.Fatalf("compose 只有一步（up -d），实际 %d 步", len(plan.Steps))
	}
	step := plan.Steps[0]
	joined := strings.Join(step.Argv, " ")
	if !strings.HasSuffix(joined, " up -d") {
		t.Fatalf("compose 那一步必须以 up -d 结尾：%q", joined)
	}
	if !strings.Contains(joined, "-f "+file) {
		t.Fatalf("compose 那一步必须带 -f 主文件（compose.Invocation 给的）：%q", joined)
	}
	if step.Dir != root {
		t.Fatalf("compose 那一步的 cwd 必须是项目根：%q", step.Dir)
	}
	if step.Background {
		t.Fatal("compose up -d 是短命命令，不是常驻服务")
	}
}

func TestComposePlanRejectsMissingComposeFile(t *testing.T) {
	profile := profileOf("compose", t.TempDir(), "node")
	if _, err := directexec.Plan(profile, directexec.Options{Intake: intakeDeps()}); err == nil {
		t.Fatal("没有主 compose 文件时不许编一条命令出来")
	}
}

// ── ② local 正向：顺序即契约 ─────────────────────────────────────────────────

func TestLocalPlanOrdersInstallBuildThenServe(t *testing.T) {
	root := t.TempDir()
	// package.json 同时声明 build 与 dev ⇒ 三步：装依赖 → 构建 → 起服务（常驻）。
	pkg := "{\"scripts\": {\"build\": \"vite build\", \"dev\": \"vite\"}}"
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(pkg), 0o644); err != nil {
		t.Fatal(err)
	}
	profile := profileOf("local", root, "node")
	profile.LocalHint = "node"
	port := 8080
	profile.HealthTargets = []models.HealthTarget{{Port: &port, Origin: "ports"}}

	plan, err := directexec.Plan(profile, directexec.Options{Intake: intakeDeps(), Port: 8080})
	if err != nil {
		t.Fatalf("node local 画像该能出计划：%v", err)
	}
	if len(plan.Steps) != 3 {
		t.Fatalf("有 build 与 dev 脚本时该是 3 步，实际 %d 步：%+v", len(plan.Steps), plan.Steps)
	}
	if strings.Join(plan.Steps[0].Argv, " ") != "npm install" {
		t.Fatalf("第一步该是装依赖，实际 %v", plan.Steps[0].Argv)
	}
	if strings.Join(plan.Steps[1].Argv, " ") != "npm run build" {
		t.Fatalf("第二步该是构建（package.json 有 build 脚本），实际 %v", plan.Steps[1].Argv)
	}
	last := plan.Steps[2]
	if !last.Background {
		t.Fatal("最后一步（起服务）必须是常驻")
	}
	if strings.Join(last.Argv, " ") != "npm run dev" {
		t.Fatalf("起服务该用 dev 脚本，实际 %v", last.Argv)
	}
	if last.Dir != root {
		t.Fatalf("每一步的 cwd 都该是项目根：%q", last.Dir)
	}
}

func TestLocalPlanRefusesWhenNoObservableTarget(t *testing.T) {
	root := t.TempDir()
	pkg := "{\"scripts\": {\"dev\": \"vite\"}}"
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(pkg), 0o644); err != nil {
		t.Fatal(err)
	}
	profile := profileOf("local", root, "node")
	profile.LocalHint = "node"
	if _, err := directexec.Plan(profile, directexec.Options{Intake: intakeDeps()}); err == nil {
		t.Fatal("没有任何端口目标时必须如实拒绝（验证会落到「什么都没启动」）")
	}
}

func TestUnsupportedFormIsLoud(t *testing.T) {
	for _, method := range []string{"k8s", "helm", "systemd", "dockerfile", "unknown"} {
		profile := profileOf(method, t.TempDir(), "node")
		_, err := directexec.Plan(profile, directexec.Options{Intake: intakeDeps()})
		if err == nil {
			t.Fatalf("%s 不在 compose/local/script 三档里，必须拒绝", method)
		}
		var unsupported *directexec.UnsupportedError
		if !errors.As(err, &unsupported) {
			t.Fatalf("%s 的拒绝必须是 *UnsupportedError（调用方据此给「用 agent 档」的建议），实际 %T",
				method, err)
		}
		if unsupported.Form != method {
			t.Fatalf("错误该带形态名：%q", unsupported.Form)
		}
	}
}

// ── ③ 失败即停 + 只报事实 ────────────────────────────────────────────────────

func TestRunStopsAtFirstFailureAndReportsOnlyFacts(t *testing.T) {
	h := newHarness()
	h.run.code = 1
	h.run.stderr = "Something went wrong: port 8080 already allocated"

	plan := &directexec.ExecutionPlan{
		Profile: profileOf("local", "/proj", "node"),
		Steps: []intake.ExecStep{
			{Argv: []string{"npm", "ci"}, Dir: "/proj", Note: "装依赖"},
			{Argv: []string{"npm", "run", "build"}, Dir: "/proj", Note: "构建"},
			{Argv: []string{"npm", "run", "dev"}, Dir: "/proj", Note: "起服务", Background: true},
		},
	}
	outcome := directexec.Run(h.deps(), plan)
	if outcome.OK() {
		t.Fatal("第一步就非 0，整趟不许报成功")
	}
	if outcome.Facts.FailedAt != 0 {
		t.Fatalf("失败点是第 0 步，实际 %d", outcome.Facts.FailedAt)
	}
	if len(outcome.Facts.Results) != 1 {
		t.Fatalf("失败即停：只该有 1 条事实，实际 %d", len(outcome.Facts.Results))
	}
	if len(h.run.calls) != 1 {
		t.Fatalf("失败即停：只该跑 1 条命令，实际 %d", len(h.run.calls))
	}
	if len(h.background.calls) != 0 {
		t.Fatal("失败即停：常驻服务一步都不许启动")
	}

	text := reported(h)
	for _, want := range []string{"退出码：1", "port 8080 already allocated", "deployfix diagnose"} {
		if !strings.Contains(text, want) {
			t.Fatalf("报告里缺事实 %q：\n%s", want, text)
		}
	}
	// **只报事实**：不许出现排障措辞（本档边界）。
	for _, forbidden := range []string{"可能是", "建议修改", "我帮你", "让我"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("确定性档不许排障，报告里出现了 %q：\n%s", forbidden, text)
		}
	}
}

func TestRunStopsWhenApprovalIsRefused(t *testing.T) {
	h := newHarness()
	h.approve = false
	plan := &directexec.ExecutionPlan{
		Profile: profileOf("compose", "/proj", "node"),
		Steps: []intake.ExecStep{
			{Argv: []string{"docker", "compose", "up", "-d"}, Dir: "/proj", Note: "起容器"},
		},
	}
	outcome := directexec.Run(h.deps(), plan)
	if !outcome.Facts.Failed() {
		t.Fatal("审批被拒时必须停下来，不许跑")
	}
	if len(h.run.calls) != 0 {
		t.Fatal("审批被拒时一条命令都不许执行")
	}
	if len(h.approvals) != 1 {
		t.Fatalf("该问一次审批，实际 %d 次", len(h.approvals))
	}
	if !strings.Contains(reported(h), "没有批准") {
		t.Fatalf("报告该说清是「没批准」：\n%s", reported(h))
	}
}

// ── 收尾：验证 + 登记（与 Agent 路径同一套）──────────────────────────────────

func TestSuccessfulRunVerifiesThenRegisters(t *testing.T) {
	h := newHarness()
	plan := &directexec.ExecutionPlan{
		Profile: profileOf("compose", "/proj", "node"),
		Steps: []intake.ExecStep{
			{Argv: []string{"docker", "compose", "up", "-d"}, Dir: "/proj", Note: "起容器"},
		},
	}
	outcome := directexec.Run(h.deps(), plan)
	if !outcome.OK() {
		t.Fatalf("全绿的一趟该报 OK：verify=%v register=%v facts=%+v",
			outcome.Verified, outcome.Registered, outcome.Facts)
	}
}

func TestVerifyFailureBlocksRegistration(t *testing.T) {
	h := newHarness()
	h.verifyOK = false
	plan := &directexec.ExecutionPlan{
		Profile: profileOf("compose", "/proj", "node"),
		Steps: []intake.ExecStep{
			{Argv: []string{"docker", "compose", "up", "-d"}, Dir: "/proj", Note: "起容器"},
		},
	}
	outcome := directexec.Run(h.deps(), plan)
	if outcome.OK() {
		t.Fatal("验证没过不许报成功")
	}
	if outcome.Registered {
		t.Fatal("验证没过不许登记（登记 = 告诉用户「部署好了」）")
	}
}

// ── ⑤ 防分叉守卫：本包源码里不许出现「第二份拼装」 ─────────────────────────

// commandAssemblyFindings 扫描一段 Go 源码，返回"自己拼命令"的痕迹（空 = 干净）。
//
// 判据是**结构**而不是关键词：卡上的停手条件是"directexec 里出现自己拼的 docker compose /
// 启动命令"，而"拼命令"在 Go 里必然落成 **argv 字符串字面量切片**（`[]string{"docker", ...}`）。
// 只查关键词会误伤形态名（`case "compose":` 是 deploy_method 的取值，不是命令）。
func commandAssemblyFindings(source string) []string {
	findings := []string{}
	for index, line := range strings.Split(source, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "//") {
			continue // 注释里写反例（比如包注释里那句"不许出现 append(…, \"up\", \"-d\")"）不算
		}
		// ① argv 字符串字面量切片 = 在代码里写死命令。
		if strings.Contains(line, "[]string{\"") {
			findings = append(findings, "第 "+strconv.Itoa(index+1)+" 行写死了 argv 字面量："+trimmed)
		}
		// ② 直接把命令追加进切片（`append(argv, "up", "-d")` 那种拼装）。
		if strings.Contains(line, "append(") && strings.Count(line, "\"") >= 4 {
			findings = append(findings, "第 "+strconv.Itoa(index+1)+" 行在 append 里拼命令："+trimmed)
		}
	}
	return findings
}

func TestDirectExecPackageAssemblesNoCommands(t *testing.T) {
	// ① **正控**：守卫本身必须能抓到反例（否则"全绿"只说明它什么都没查）。
	bad := "plan := &ExecutionPlan{Steps: []intake.ExecStep{{Argv: []string{\"docker\", \"compose\", \"up\", \"-d\"}}}}"
	if len(commandAssemblyFindings(bad)) == 0 {
		t.Fatal("守卫抓不到「写死 argv」这个反例 —— 这条判据是假的（挖空不会红）")
	}

	// ② 真源码：一个痕迹都不许有（所有 argv 都来自 intake.DeriveExecSteps）。
	source := readPackageSource(t)
	if findings := commandAssemblyFindings(source); len(findings) > 0 {
		t.Fatalf("directexec 里出现了自己拼的命令（卡上点名的停手信号）：\n  %s\n"+
			"改法：去 intake / compose 里加函数，别在这里拼", strings.Join(findings, "\n  "))
	}

	// ③ 正向接线：计划里的步骤**必须**来自 intake 那唯一一份推导（不是本包攒的）。
	if !strings.Contains(source, "DeriveExecSteps(") {
		t.Fatal("directexec 没有调用 intake.DeriveExecSteps —— 那 argv 是哪来的？")
	}
}

// readPackageSource 读本包全部**生产** .go 文件（测试文件除外）。
func readPackageSource(t *testing.T) string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("读包目录失败：%v", err)
	}
	var builder strings.Builder
	checked := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, readErr := os.ReadFile(name)
		if readErr != nil {
			t.Fatalf("读 %s 失败：%v", name, readErr)
		}
		builder.Write(data)
		builder.WriteString("\n")
		checked++
	}
	if checked < 3 {
		t.Fatalf("只读到 %d 个生产文件（路径推算错了？这条守卫会假绿）", checked)
	}
	return builder.String()
}

// ── ⑥ 登记形态：与 web 的 registeredForm 同一份映射 ─────────────────────────

func TestFormOfMatchesWebRegisteredForm(t *testing.T) {
	// 两处各写一份映射（web 是包内的 registeredForm，本档不 import web），
	// 所以用一张**显式表**钉住它们必须一致：改一处不改另一处，这里当场红。
	cases := map[string]string{
		"compose": "compose", "dockerfile": "dockerfile", "helm": "helm",
		"k8s": "k8s", "systemd": "systemd", "local": "local",
		"script": "local", "unknown": "local",
	}
	for method, want := range cases {
		if got := directexec.FormOf(method); got != want {
			t.Fatalf("FormOf(%q) = %q，期望 %q（必须与 web.registeredForm 一致）", method, got, want)
		}
	}
}
