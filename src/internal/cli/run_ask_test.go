package cli_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/cli"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/secrets"
)

// ── `ask` 的接线单测（第十三批 · S3 轨）───────────────────────────────────────
//
// 这一组钉的是**命令体那一半**（判据层 `internal/intake` 早已迁完，本轨一个字都没发明）：
//
//	① 四段对话框**逐段**走到（提示形状逐字 + 答案是按顺序被吃掉的那一行）；
//	② **EOF 立刻收场、不重问** —— 这一条是本轨存在的全部理由：`_scaffold_flow` 的
//	   `while True` 在"EOF 折成空串"的旧形状下会把 EOF 当成"再问一次"⇒ 在管道 / CI
//	   里**死循环**。所以每个"问"的地方都断言**提示次数**（不是"跑完了"）；
//	③ `--yes` 非交互档**一次都不问**；
//	④ 三条意图分支各自落到哪条命令体上（`deploy` / `preflight` / `debug`）。
//
// 假件口径：`ReadLineEOF` / `ReadSecretHidden` 是**脚本化的答案队列**（耗尽 = **EOF**，
// 不是空行）；其余七缝只在被调用时记一笔（`touched`）—— "某段没走到"与"它走了但不该走"
// 都看得见。会话那两条回"没接上"的错误 ⇒ 用例能断言"意图分支真的落到了会话命令体上"。

// errHarnessNotWired 是"这一格在本用例里不代跑真动作"的哨兵错误。
var errHarnessNotWired = errors.New("harness: 会话那一格不代跑（本用例只钉 ask 的命令体）")

// askHarness 一份"只差读行 + 会话落点"的 `Deps`。
type askHarness struct {
	decision  intake.IntentDecision
	registry  *intake.Registry
	answers   []string
	profile   *models.ProjectProfile
	reqs      []intake.Requirement
	generate  *intake.ScaffoldResult
	generated *intake.Params
	force     bool

	touched []string
	prompts []string
	secrets []string
}

func (h *askHarness) note(name string) { h.touched = append(h.touched, name) }

func (h *askHarness) has(name string) bool {
	for _, item := range h.touched {
		if item == name {
			return true
		}
	}
	return false
}

// deps 造一份 `Deps`：那九格是本用例的假件，其余从 `countingDeps` 借
// （`Require()` 要 119 项全齐；那些格子在本组用例里不会被调到）。
func (h *askHarness) deps(t *testing.T) cli.Deps {
	t.Helper()
	deps := countingDeps(&h.touched)
	deps.ReadLineEOF = func(prompt string) secrets.LineResult {
		h.prompts = append(h.prompts, prompt)
		if len(h.answers) == 0 {
			// 脚本耗尽 = **输入流关了**（`LineEOF`）—— 不是"回了空行"。
			return secrets.LineResult{Kind: secrets.LineEOF}
		}
		answer := h.answers[0]
		h.answers = h.answers[1:]
		return secrets.LineResult{Text: answer, Kind: secrets.LineInput}
	}
	deps.ReadSecretHidden = func(prompt string) secrets.LineResult {
		h.prompts = append(h.prompts, prompt)
		h.secrets = append(h.secrets, prompt)
		if len(h.answers) == 0 {
			return secrets.LineResult{Kind: secrets.LineEOF}
		}
		answer := h.answers[0]
		h.answers = h.answers[1:]
		return secrets.LineResult{Text: answer, Kind: secrets.LineInput}
	}
	deps.ClassifyIntent = func(string, map[string]any) intake.IntentDecision {
		h.note("ClassifyIntent")
		return h.decision
	}
	deps.LooksLikeProject = func(location string) bool {
		h.note("LooksLikeProject")
		return strings.HasPrefix(location, "https://")
	}
	deps.AskTemplates = func() *intake.Registry {
		h.note("AskTemplates")
		if h.registry != nil {
			return h.registry
		}
		return intake.NewRegistry()
	}
	deps.ScaffoldTarget = func(outDir string, _ map[string]any, templateKey string) (string, bool, bool) {
		h.note("ScaffoldTarget")
		if outDir != "" {
			return outDir, false, false
		}
		return "/tmp/ws/" + templateKey, false, false
	}
	deps.GenerateProject = func(_ *intake.Template, params *intake.Params, outDir string,
		force bool, _ map[string]any) (*intake.ScaffoldResult, error) {
		h.note("GenerateProject")
		h.generated, h.force = params, force
		if h.generate == nil {
			return nil, nil
		}
		generated := *h.generate
		generated.Root = outDir
		return &generated, nil
	}
	deps.GenerateWithLLM = func(string, map[string]any, bool) (*intake.ScaffoldResult, error) {
		h.note("GenerateWithLLM")
		return nil, nil
	}
	deps.ExtractRequirements = func(string) ([]intake.Requirement, error) {
		h.note("ExtractRequirements")
		return h.reqs, nil
	}
	deps.PrepareProject = func(string, *string) (*models.ProjectProfile, error) {
		h.note("PrepareProject")
		if h.profile != nil {
			return h.profile, nil
		}
		profile := models.NewProjectProfile("/tmp/demo")
		profile.DeployMethod = "compose"
		profile.Stack = "python"
		return &profile, nil
	}
	deps.AgentSessionStart = func(string) (agent.SessionBoot, error) {
		h.note("AgentSessionStart")
		return agent.SessionBoot{}, errHarnessNotWired
	}
	return deps
}

// run 跑一次 `ask` 并回收（退出码, stdout, stderr）。
func (h *askHarness) run(t *testing.T, argv ...string) (int, string, string) {
	t.Helper()
	deps := h.deps(t)
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	deps.Stdout, deps.Stderr = stdout, stderr
	code := cli.Run(deps, argv)
	return code, stdout.String(), stderr.String()
}

// fakeScaffold 造一份"生成的工程"（面板 + 文件清单 + compose 预览都从它来）。
func fakeScaffold() *intake.ScaffoldResult {
	return &intake.ScaffoldResult{
		Files: []string{"docker-compose.yml", ".deployfix/meta.json"},
		Project: &intake.RenderedProject{
			Files:  pyjson.NewObjectFrom(pyjson.F("docker-compose.yml", "services:\n  redis:\n")),
			Images: []string{"redis:7-alpine"},
			Notes:  []string{"数据持久化在命名卷 redis-data"},
		},
	}
}

// ── ② EOF：立刻收场、不重问（本轨的核心判据）────────────────────────────────

// TestAskEOFStopsWithoutReasking 输入流一关：**只问一次**就收场（退出码非 0）。
//
// 旧形状（EOF 折成空串）在这里会无限重问 ⇒ 测试挂死；新形状下 `prompts` **恰好 1 条**。
func TestAskEOFStopsWithoutReasking(t *testing.T) {
	harness := &askHarness{decision: intake.IntentDecision{Intent: "deploy",
		Confidence: "rules"}}
	code, out, _ := harness.run(t, "ask", "帮我把这个项目部署起来")
	if code == cli.ExitOK {
		t.Fatalf("输入流关了还回 0：out=%q", out)
	}
	if len(harness.prompts) != 1 {
		t.Fatalf("提示次数 = %d（期望 **1**：EOF 必须立刻收场，不许重问）%q",
			len(harness.prompts), harness.prompts)
	}
	if !strings.Contains(out, "未提供项目路径（可用 --project 指定）") {
		t.Fatalf("没有打参考实现那一句：%q", out)
	}
}

// TestAskSecretEOFStopsWithoutReasking 密值那一档同样：**必填项**上的 EOF 也只问一次。
//
// 参考实现的密值 `while True` 里"留空 → 必填 → 重问"就是死循环的入口。
func TestAskSecretEOFStopsWithoutReasking(t *testing.T) {
	tpl := intake.NewTemplate("demo", "Demo", nil, []intake.Param{
		{Key: "password", Label: "管理员密码", Secret: true, Required: true},
	}, "演示模板", "demo")
	harness := &askHarness{
		decision: intake.IntentDecision{Intent: "deploy", Confidence: "rules"},
		registry: intake.NewRegistry(tpl),
	}
	code, out, _ := harness.run(t, "ask", "帮我把这个项目部署起来", "--template", "demo")
	if code == cli.ExitOK {
		t.Fatalf("密值上 EOF 还回 0：out=%q", out)
	}
	if len(harness.secrets) != 1 {
		t.Fatalf("密值提示次数 = %d（期望 **1**：必填项上的 EOF 不许重问）%q",
			len(harness.secrets), harness.secrets)
	}
	if !strings.Contains(harness.secrets[0], "（输入不回显）") {
		t.Fatalf("密值提示的形状不对：%q", harness.secrets[0])
	}
	if !strings.Contains(out, "没有交互终端") && !strings.Contains(out, "输入流关闭") {
		t.Fatalf("密值那一档收场时没有说话：%q", out)
	}
}

// ── ①③② 四段对话框逐段走到 ─────────────────────────────────────────────────

// TestAskPromptProjectPathTakesGitURL **对话框 ①**：提示形状 + 喂进来的 URL 被接住。
func TestAskPromptProjectPathTakesGitURL(t *testing.T) {
	harness := &askHarness{decision: intake.IntentDecision{Intent: "deploy",
		Confidence: "rules"}, answers: []string{"https://github.com/a/b"}}
	code, out, _ := harness.run(t, "ask", "帮我把这个项目部署起来")
	if code == cli.ExitOK {
		t.Fatalf("接住 URL 之后应当继续去接入项目（会话那一格回错 ⇒ 非 0）：out=%q", out)
	}
	if len(harness.prompts) != 1 || harness.prompts[0] != "请提供项目路径或 git URL []: " {
		t.Fatalf("对话框①的提示形状不对（click 的 `[default]: ` 形状）：%q", harness.prompts)
	}
	if !strings.Contains(out, "意图判定：部署项目（rules）") {
		t.Fatalf("意图判定那一句没打：%q", out)
	}
	if !harness.has("LooksLikeProject") || !harness.has("PrepareProject") {
		t.Fatalf("URL 没有被当成项目接下去（touched=%v）", harness.touched)
	}
}

// TestAskParamsAndConfirmScaffold **对话框 ②③**：模板参数回车取默认 + 落盘 + 确认。
func TestAskParamsAndConfirmScaffold(t *testing.T) {
	harness := &askHarness{
		decision: intake.IntentDecision{Intent: "deploy", Confidence: "rules"},
		registry: intake.SystemRegistry(), // 真注册表：redis 有一个 `port` 参数（默认 6379）
		// ② 参数回车 → ③ 生成目录回车 → ③ 确认卡答 y
		answers:  []string{"", "", "y"},
		generate: fakeScaffold(),
	}
	code, out, _ := harness.run(t, "ask", "帮我把这个项目部署起来", "--template", "redis")
	if code == cli.ExitOK {
		t.Fatalf("确认之后应当进部署托底（会话那一格回错 ⇒ 非 0）：out=%q", out)
	}
	if len(harness.prompts) != 3 {
		t.Fatalf("提示次数 = %d（期望 3：参数 / 生成目录 / 确认卡）%q",
			len(harness.prompts), harness.prompts)
	}
	if harness.prompts[0] != "宿主端口 [6379]: " {
		t.Fatalf("对话框②的提示形状不对：%q", harness.prompts[0])
	}
	if harness.generated == nil || harness.generated.Get("port") != "6379" {
		t.Fatalf("回车**没有**取默认值：params=%v", harness.generated)
	}
	if !strings.HasPrefix(harness.prompts[1], "生成目录 [") {
		t.Fatalf("生成目录那一问的形状不对：%q", harness.prompts[1])
	}
	if !strings.HasPrefix(harness.prompts[2], "用这个工程开始部署（") ||
		!strings.HasSuffix(harness.prompts[2], "？ (Y/n) ") {
		t.Fatalf("对话框③的形状不对（rich 的 ` (Y/n) `）：%q", harness.prompts[2])
	}
	for _, want := range []string{"匹配组件模板：Redis", "已生成部署工程", "镜像：redis:7-alpine",
		"  · docker-compose.yml", "docker-compose.yml 预览", "ℹ 数据持久化在命名卷 redis-data"} {
		if !strings.Contains(out, want) {
			t.Fatalf("`_print_scaffold` 少了 %q：out=%q", want, out)
		}
	}
	if !harness.has("GenerateProject") || harness.force {
		t.Fatalf("落盘那一步没走到（或 force 被误置真）：touched=%v force=%v",
			harness.touched, harness.force)
	}
}

// TestAskSecretParamReadsHidden 密值那一档走的是**不回显**那条路（提示形状逐字）。
func TestAskSecretParamReadsHidden(t *testing.T) {
	tpl := intake.NewTemplate("demo", "Demo", nil, []intake.Param{
		{Key: "password", Label: "管理员密码", Secret: true, Required: true,
			Hint: "密码请自行保存", SaveHint: "丢了要重建容器"},
	}, "演示模板", "demo")
	harness := &askHarness{
		decision: intake.IntentDecision{Intent: "deploy", Confidence: "rules"},
		registry: intake.NewRegistry(tpl),
		answers:  []string{"s3cr3t", "", "y"},
		generate: fakeScaffold(),
	}
	code, out, _ := harness.run(t, "ask", "帮我把这个项目部署起来", "--template", "demo")
	if code == cli.ExitOK {
		t.Fatalf("走完四段之后应当进部署托底：out=%q", out)
	}
	if len(harness.secrets) != 1 ||
		harness.secrets[0] != "  管理员密码（输入不回显） > " {
		t.Fatalf("密值提示的形状不对（`console.input(f\"  {label}（输入不回显） > \")`）：%q",
			harness.secrets)
	}
	if harness.generated == nil || harness.generated.Get("password") != "s3cr3t" {
		t.Fatalf("密值没有交给落盘那一步：%v", harness.generated)
	}
	for _, want := range []string{"密码请自行保存", "丢了要重建容器"} {
		if !strings.Contains(out, want) {
			t.Fatalf("密值那一档没有当场打提醒 %q：out=%q", want, out)
		}
	}
}

// TestAskAutoDeployDialogue **对话框 ④**：preflight 之后问「是否自动部署」。
func TestAskAutoDeployDialogue(t *testing.T) {
	profile := models.NewProjectProfile("/tmp/demo")
	profile.DeployMethod = "compose"

	// 回车 = 用默认值（是）⇒ 真的进部署托底。
	yes := &askHarness{
		decision: intake.IntentDecision{Intent: "preflight", Confidence: "rules"},
		answers:  []string{""},
		profile:  &profile,
		reqs:     []intake.Requirement{{Name: "go", Spec: "1.22", Source: "go.mod"}},
	}
	code, out, _ := yes.run(t, "ask", "部署这个项目需要什么环境", "--project", "/tmp/demo")
	if code == cli.ExitOK {
		t.Fatalf("答「是」之后应当进部署托底：out=%q", out)
	}
	if len(yes.prompts) != 1 ||
		yes.prompts[0] != "是否自动部署（进入部署托底流程）？ (Y/n) " {
		t.Fatalf("对话框④的形状不对：%q", yes.prompts)
	}
	for _, want := range []string{"意图判定：部署前环境体检（rules）",
		"环境需求对比（项目需求 vs 本机）", "需要准备：go 1.22", "进入部署托底流程…"} {
		if !strings.Contains(out, want) {
			t.Fatalf("preflight 少了 %q：out=%q", want, out)
		}
	}
	if !yes.has("ExtractRequirements") || !yes.has("AgentSessionStart") {
		t.Fatalf("preflight 的链路没走全：touched=%v", yes.touched)
	}

	// EOF = **不自动部署**（fail-safe 方向：宁可只体检，不擅自部署）+ 退出码 0。
	eof := &askHarness{
		decision: intake.IntentDecision{Intent: "preflight", Confidence: "rules"},
		profile:  &profile,
		reqs:     []intake.Requirement{{Name: "go", Spec: "1.22", Source: "go.mod"}},
	}
	code, out, _ = eof.run(t, "ask", "部署这个项目需要什么环境", "--project", "/tmp/demo")
	if code != cli.ExitOK {
		t.Fatalf("只体检那一档应当回 0：code=%d out=%q", code, out)
	}
	if len(eof.prompts) != 1 {
		t.Fatalf("对话框④问了 %d 次（期望 1）：%q", len(eof.prompts), eof.prompts)
	}
	if !strings.Contains(out, "输入流关闭，按不自动部署处理") {
		t.Fatalf("EOF 那一档没有说清按什么处理：%q", out)
	}
	if eof.has("AgentSessionStart") {
		t.Fatal("EOF 那一档**不该**自动部署（那是擅自替用户做决定）")
	}
}

// ── ③ `--yes` / `other` 两档：一个提示都不该问 ───────────────────────────────

// TestAskYesNeverPrompts `--yes` 非交互档：读行钩子**一次都没调**。
func TestAskYesNeverPrompts(t *testing.T) {
	harness := &askHarness{decision: intake.IntentDecision{Intent: "deploy",
		Confidence: "rules"}}
	code, out, _ := harness.run(t, "ask", "把 redis 部署起来", "--project", "/tmp/demo", "--yes")
	if code == cli.ExitOK {
		t.Fatalf("会话那一格回错 ⇒ 应当非 0：out=%q", out)
	}
	if len(harness.prompts) != 0 || len(harness.secrets) != 0 {
		t.Fatalf("`--yes` 档一次都不该问：prompts=%q secrets=%q", harness.prompts, harness.secrets)
	}
	if harness.has("GenerateWithLLM") {
		t.Fatalf("给了 `--project` 就不该走建工程那条路：touched=%v", harness.touched)
	}
}

// TestAskOtherIntentWithoutProjectExitsOne 看不清诉求 + 没给 `--project`：
// 打那句黄字 + 退出码 1，**一个问题都不问**（参考实现的形状）。
func TestAskOtherIntentWithoutProjectExitsOne(t *testing.T) {
	harness := &askHarness{decision: intake.IntentDecision{Intent: "other",
		Confidence: "rules"}}
	code, out, _ := harness.run(t, "ask", "你好")
	if code != cli.ExitBusiness {
		t.Fatalf("退出码 = %d（期望 %d）：out=%q", code, cli.ExitBusiness, out)
	}
	if len(harness.prompts) != 0 {
		t.Fatalf("这一档不许问：%q", harness.prompts)
	}
	if !strings.Contains(out, "这句话看不出是部署还是排障诉求") {
		t.Fatalf("没有打参考实现那一句：%q", out)
	}
}

// TestAskDebugIntentAddsNote `debug` 分支：把用户诉求注释打出来（`note[:200]`）。
func TestAskDebugIntentAddsNote(t *testing.T) {
	note := strings.Repeat("卡", 250)
	harness := &askHarness{decision: intake.IntentDecision{Intent: "debug",
		Confidence: "rules", Note: note}}
	code, out, _ := harness.run(t, "ask", "部署到一半卡住了", "--project", "/tmp/demo")
	if code == cli.ExitOK {
		t.Fatalf("会话那一格回错 ⇒ 应当非 0：out=%q", out)
	}
	// ⚠ `writeConsole` 会按终端宽度**折行**（rich 的 `overflow=fold`）：把换行去掉再比，
	// 否则断的是"折行"而不是"截断到 200 码点"。
	flat := strings.ReplaceAll(out, "\n", "")
	if !strings.Contains(flat, "用户诉求注释："+strings.Repeat("卡", 200)) {
		t.Fatalf("debug 分支没有打诉求注释（或没有按 200 码点截断）：out=%q", flat)
	}
	if strings.Contains(flat, "用户诉求注释："+strings.Repeat("卡", 201)) {
		t.Fatal("诉求注释没有截断到 200 码点")
	}
}

// TestAskUnknownTemplateIsLoud `--template` 给了一个不存在的 key：**响亮**（不是静默建工程）。
func TestAskUnknownTemplateIsLoud(t *testing.T) {
	harness := &askHarness{
		decision: intake.IntentDecision{Intent: "deploy", Confidence: "rules"},
		registry: intake.SystemRegistry(),
	}
	code, out, _ := harness.run(t, "ask", "帮我把这个项目部署起来", "--template", "no-such")
	if code == cli.ExitOK {
		t.Fatalf("未知模板还回 0：out=%q", out)
	}
	if !strings.Contains(out, "未知组件模板：no-such") ||
		!strings.Contains(out, "（可用：") {
		t.Fatalf("没有点明未知模板与可用清单：out=%q", out)
	}
	if !harness.has("AskTemplates") {
		t.Fatalf("没有走真注册表：touched=%v", harness.touched)
	}
}
