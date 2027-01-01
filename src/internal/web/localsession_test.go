package web_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/events"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/ui"
	"deployfix/src/internal/web"
)

// recordingPrinter 收 `ui.SafeConsole` 的载荷（宿主 Console 的替身；与 `acceptance/54` 同形）。
type recordingPrinter struct {
	markup  []string
	panels  []ui.Panel
	inputs  []string
	answers []string
	eof     bool
}

func (p *recordingPrinter) Print(markup string) error {
	p.markup = append(p.markup, markup)
	return nil
}

func (p *recordingPrinter) PrintNoMarkup(text string) error {
	p.markup = append(p.markup, text)
	return nil
}

func (p *recordingPrinter) PrintPanel(panel ui.Panel) error {
	p.panels = append(p.panels, panel)
	return nil
}

func (p *recordingPrinter) PrintJSON(string) error { return nil }

func (p *recordingPrinter) Input(prompt string) (string, error) {
	p.inputs = append(p.inputs, prompt)
	if p.eof || len(p.answers) == 0 {
		return "", ui.ErrEOF
	}
	answer := p.answers[0]
	p.answers = p.answers[1:]
	return answer, nil
}

// lines 把收下来的 markup 拼成一个可搜的字符串（面板正文也算）。
func (p *recordingPrinter) lines() string {
	parts := append([]string{}, p.markup...)
	for _, panel := range p.panels {
		parts = append(parts, panel.Body)
	}
	return strings.Join(parts, "\n")
}

func testConsole(printer *recordingPrinter) *ui.SafeConsole {
	return ui.MakeConsole(ui.System(ui.SystemOptions{Stdout: os.Stdout}), printer)
}

// noopPolicy 是一个"什么都不问、什么都不放行"的本地策略（结构判据用的最小件）。
func noopPolicy() web.LocalPolicy {
	return web.LocalPolicy{
		Approver: func(tools.ApprovalRequest) (bool, error) { return false, nil },
		Budget:   func(*pyjson.Object) (string, error) { return "continue", nil },
	}
}

func localOptions(t *testing.T) web.LocalSessionOptions {
	t.Helper()
	home := t.TempDir()
	return web.LocalSessionOptions{
		System: web.SystemOptions{
			Version:    "0.0.0-test",
			Home:       home,
			ConfigFile: filepath.Join(home, "config.toml"),
			GateEnv:    func(string) string { return "" },
		},
		SessionID: "s0123456789",
		Location:  filepath.Join(home, "project"),
		Mission:   "",
		Policy:    noopPolicy(),
		OnEvent:   func(string, *pyjson.Object) {},
	}
}

func TestLocalSessionSmoke(t *testing.T) {
	if err := web.LocalSessionSmoke(); err != nil {
		t.Fatalf("LocalSessionSmoke 失败：%v", err)
	}
	if web.LocalSessionInjectionPointCount != 4 {
		t.Errorf("本地会话注入点个数应当是 4，实际 %d（改了要同步单测、验收、注释三处）",
			web.LocalSessionInjectionPointCount)
	}
	if got := len(web.LocalSessionInjectionPoints()); got != web.LocalSessionInjectionPointCount {
		t.Errorf("清单 %d 条、包自报 %d 个", got, web.LocalSessionInjectionPointCount)
	}
}

func TestLocalSessionInjectionPointDropIsReal(t *testing.T) {
	points := web.LocalSessionInjectionPoints()
	if len(points) == 0 {
		t.Fatal("注入点清单是空的")
	}
	for _, point := range points {
		if point.Missing == nil || point.Drop == nil {
			t.Fatalf("注入点 %s 的 Missing/Drop 是 nil", point.Name)
		}
		opts := localOptions(t)
		if point.Missing(opts) {
			t.Errorf("注入点 %s 在完整装配下被判成缺失（判据写错了字段？）", point.Name)
		}
		point.Drop(&opts)
		if !point.Missing(opts) {
			t.Errorf("注入点 %s 的 Drop **没有真的把它清空** —— 反证会假绿", point.Name)
		}
	}
}

func TestLocalSessionInjectionPointNamesMatchStructFields(t *testing.T) {
	typ := reflect.TypeOf(web.LocalSessionOptions{})
	for _, point := range web.LocalSessionInjectionPoints() {
		parts := strings.Split(point.Name, ".")
		if len(parts) == 1 {
			if _, ok := typ.FieldByName(parts[0]); !ok {
				t.Errorf("注入点 %q 不是 LocalSessionOptions 的字段名", point.Name)
			}
			continue
		}
		if len(parts) != 2 {
			t.Errorf("注入点 %q 不是「字段」或「字段.子字段」的形状", point.Name)
			continue
		}
		outer, ok := typ.FieldByName(parts[0])
		if !ok {
			t.Errorf("注入点 %q 的外层字段不存在", point.Name)
			continue
		}
		if _, ok := outer.Type.FieldByName(parts[1]); !ok {
			t.Errorf("注入点 %q 的内层字段不存在（%s 里没有 %s）", point.Name, parts[0], parts[1])
		}
	}
	policyNames := map[string]bool{}
	for _, point := range web.LocalSessionInjectionPoints() {
		policyNames[strings.TrimPrefix(point.Name, "Policy.")] = true
	}
	for _, name := range []string{"Approver", "Budget"} {
		if !policyNames[name] {
			t.Errorf("`LocalPolicy.%s` 是必填格，却没进注入点清单", name)
		}
	}
	if policyNames["Notice"] {
		t.Error("`LocalPolicy.Notice` 是**可选**的（缺了退回 stderr）—— 它不该进\"必填\"清单")
	}
}

func TestLocalSessionRequireNamesEachMissingPoint(t *testing.T) {
	for _, point := range web.LocalSessionInjectionPoints() {
		t.Run(point.Name, func(t *testing.T) {
			opts := localOptions(t)
			point.Drop(&opts)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Fatalf("缺 %s 时 `Require()` 应当 panic（否则那一格悄悄缺了也没人知道）", point.Name)
				}
				text, _ := recovered.(string)
				if !strings.Contains(text, point.Name) {
					t.Errorf("panic 文案没有点名 %q：%v", point.Name, recovered)
				}
			}()
			_ = opts.Require()
		})
	}
}

func TestLocalSessionRequireListsAllMissing(t *testing.T) {
	opts := localOptions(t)
	for _, point := range web.LocalSessionInjectionPoints() {
		point.Drop(&opts)
	}
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("全缺时应当 panic")
		}
		text, _ := recovered.(string)
		for _, point := range web.LocalSessionInjectionPoints() {
			if !strings.Contains(text, point.Name) {
				t.Errorf("panic 文案漏了 %q：%s", point.Name, text)
			}
		}
	}()
	_ = opts.Require()
}

func TestZeroLocalPolicyRefusesEverything(t *testing.T) {
	notices := []string{}
	policy := web.LocalPolicy{Notice: func(text string) { notices = append(notices, text) }}
	if policy.Approve(tools.ApprovalRequest{Kind: "command", Tier: 1, Command: "ls"}) {
		t.Error("零值策略必须**拒绝**一切（缺审批器 = 绝不放行）")
	}
	if len(notices) == 0 || !strings.Contains(notices[0], "按**拒绝**处理") {
		t.Errorf("零值策略拒绝时必须留痕（不许静默），实际：%v", notices)
	}
	if got := policy.BudgetChoice(pyjson.NewObject()); got != "continue" {
		t.Errorf("零值策略的预算出口应当回 continue（软闸门），实际 %q", got)
	}
}

func TestApproverErrorIsRefusal(t *testing.T) {
	notices := []string{}
	policy := web.LocalPolicy{
		Approver: func(tools.ApprovalRequest) (bool, error) { return true, os.ErrPermission },
		Budget:   func(*pyjson.Object) (string, error) { return "stop", nil },
		Notice:   func(text string) { notices = append(notices, text) },
	}
	if policy.Approve(tools.ApprovalRequest{Kind: "command", Command: "rm -rf /"}) {
		t.Error("审批器回 error 时**必须拒绝**（绝不许把\"没做成\"折成放行）")
	}
	if len(notices) == 0 || !strings.Contains(notices[0], "按**拒绝**处理") {
		t.Errorf("出错必须留痕，实际：%v", notices)
	}
}

func TestBudgetErrorIsContinue(t *testing.T) {
	policy := web.LocalPolicy{
		Approver: func(tools.ApprovalRequest) (bool, error) { return false, nil },
		Budget:   func(*pyjson.Object) (string, error) { return "", os.ErrPermission },
		Notice:   func(string) {},
	}
	if got := policy.BudgetChoice(pyjson.NewObject()); got != "continue" {
		t.Errorf("预算回调出错应当折成 continue（参考实现的默认值就是它），实际 %q", got)
	}
	// 非法取值同样折成 continue（`agent.askBudget` 认的只有三个字面量）。
	policy.Budget = func(*pyjson.Object) (string, error) { return "whatever", nil }
	if got := policy.BudgetChoice(pyjson.NewObject()); got != "continue" {
		t.Errorf("非法预算取值应当折成 continue，实际 %q", got)
	}
}

func TestLocalPolicyRequireNamesMissing(t *testing.T) {
	cases := []struct {
		name   string
		policy web.LocalPolicy
		want   string
	}{
		{"缺 Approver", web.LocalPolicy{Budget: noopPolicy().Budget}, "Approver"},
		{"缺 Budget", web.LocalPolicy{Approver: noopPolicy().Approver}, "Budget"},
	}
	for _, row := range cases {
		t.Run(row.name, func(t *testing.T) {
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Fatalf("%s 应当 panic", row.name)
				}
				if text, _ := recovered.(string); !strings.Contains(text, row.want) {
					t.Errorf("panic 文案没有点名 %q：%v", row.want, recovered)
				}
			}()
			_ = row.policy.Require()
		})
	}
}

func TestTerminalPolicyAutoNeverApprovesDanger(t *testing.T) {
	printer := &recordingPrinter{}
	policy := web.TerminalPolicy(web.TerminalPolicyOptions{
		Console: testConsole(printer), Auto: true})

	danger := tools.ApprovalRequest{Kind: "command", Tier: 3, Danger: true,
		Command: "rm -rf /var/lib/docker"}
	if policy.Approve(danger) {
		t.Fatal("`--yes` **绝不许**自动放行 T3 危险操作（D10 的二道闸）")
	}
	if !strings.Contains(printer.lines(), "--yes 不自动放行危险操作（T3）") {
		t.Errorf("拒绝 T3 时必须明示（参考实现那句原话），实际输出：%s", printer.lines())
	}

	// 非危险档照常放行（否则 `--yes` 就没用了）。
	if !policy.Approve(tools.ApprovalRequest{Kind: "command", Tier: 1,
		Command: "cat README.md"}) {
		t.Error("`--yes` 对非危险审批应当放行")
	}
}

func TestTerminalPolicyInteractiveNeedsDangerWord(t *testing.T) {
	printer := &recordingPrinter{answers: []string{"y", "danger"}}
	policy := web.TerminalPolicy(web.TerminalPolicyOptions{
		Console: testConsole(printer), Auto: false,
		Ask: func(prompt string, choices []string, def string) (string, error) {
			return printer.Input(prompt)
		},
	})
	danger := tools.ApprovalRequest{Kind: "command", Tier: 3, Danger: true, Command: "dropdb prod"}
	if !policy.Approve(danger) {
		t.Fatal("输入了 `danger` 魔法词时应当放行")
	}
	if !strings.Contains(printer.lines(), "危险命令必须输入完整单词 danger 才可放行") {
		t.Errorf("输 `y` 时应当打那句原话并重问，实际：%s", printer.lines())
	}
}

func TestTerminalPolicyInteractiveEOFIsRefusal(t *testing.T) {
	printer := &recordingPrinter{eof: true}
	policy := web.TerminalPolicy(web.TerminalPolicyOptions{
		Console: testConsole(printer), Auto: false,
		Ask: func(prompt string, choices []string, def string) (string, error) {
			return printer.Input(prompt)
		},
	})
	if policy.Approve(tools.ApprovalRequest{Kind: "command", Tier: 2, Command: "systemctl stop nginx"}) {
		t.Fatal("输入流关闭时必须按拒绝处理")
	}
	if !strings.Contains(printer.lines(), "输入流已关闭，按拒绝处理") {
		t.Errorf("拒绝时要打那句原话，实际：%s", printer.lines())
	}
	// `Ask` 为 nil（headless 最省事的那一档）走 `ui.InteractiveApprover` 的默认实现 = 一律 EOF。
	bare := web.TerminalPolicy(web.TerminalPolicyOptions{Console: testConsole(&recordingPrinter{})})
	if bare.Approve(tools.ApprovalRequest{Kind: "command", Tier: 2, Command: "x"}) {
		t.Error("Ask 为 nil 时同样必须拒绝（默认实现 = 一律 EOF）")
	}
}

// TestTerminalPolicyWithoutConsolePanics：没控制台 = 装配错误（用户看不见的审批 = 没问过）。
func TestTerminalPolicyWithoutConsolePanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("TerminalPolicy 缺 Console 应当 panic 点名")
		}
	}()
	web.TerminalPolicy(web.TerminalPolicyOptions{Auto: true})
}

// TestRenderersConsumerFiltersByType：一个事件只被它自己的渲染器消费；错误不吞。
func TestRenderersConsumerFiltersByType(t *testing.T) {
	console := testConsole(&recordingPrinter{})
	renderers := ui.MakeRenderers(console)
	errs := []error{}
	consumer := web.RenderersConsumer(renderers, func(err error) { errs = append(errs, err) })

	consumer("state_changed", pyjson.NewObjectFrom(pyjson.F("state", "DIAGNOSE")))
	consumer("project_ready", pyjson.NewObjectFrom(pyjson.F("stack", "compose")))
	if len(errs) != 0 {
		t.Errorf("不该有渲染错误：%v", errs)
	}
	if got := console.Inner().(*recordingPrinter).lines(); !strings.Contains(got, "状态 →") {
		t.Errorf("state_changed 应当被渲染出来，实际：%q", got)
	}
}

func TestRenderersConsumerReportsErrors(t *testing.T) {
	boom := os.ErrInvalid
	errs := []error{}
	consumer := web.RenderersConsumer(map[string]func(events.Event) error{
		"bad": func(events.Event) error { return boom },
	}, func(err error) { errs = append(errs, err) })
	consumer("bad", pyjson.NewObject())
	if len(errs) != 1 || errs[0] != boom {
		t.Errorf("渲染错误必须原样交回 onError，实际：%v", errs)
	}
}

func TestNewLocalSessionTouchesNoPrimitive(t *testing.T) {
	agent.ResetSentinels()
	selfcheck.ResetSentinels()
	envfingerprint.ResetExternalCalls()

	opts := localOptions(t)
	if err := os.MkdirAll(opts.Location, 0o755); err != nil {
		t.Fatalf("建临时项目目录失败：%v", err)
	}
	session, err := web.NewLocalSession(opts)
	if err != nil {
		t.Fatalf("NewLocalSession 失败：%v", err)
	}
	if session == nil {
		t.Fatal("NewLocalSession 返回了 nil 会话")
	}

	if external, network, writes := selfcheck.ExternalCalls(), selfcheck.NetworkCalls(),
		selfcheck.WriteCalls(); external != 0 || network != 0 || writes != 0 {
		t.Errorf("装配时自检原语被碰了：external=%d network=%d write=%d", external, network, writes)
	}
	if envfingerprint.ExternalCalls() != 0 {
		t.Errorf("装配时环境指纹原语被碰了：%d", envfingerprint.ExternalCalls())
	}
	if agent.ExternalCalls() != 0 || agent.NetworkCalls() != 0 || agent.WriteCalls() != 0 {
		t.Errorf("装配时 Agent 原语被碰了：%d/%d/%d",
			agent.ExternalCalls(), agent.NetworkCalls(), agent.WriteCalls())
	}
	// 装配期也不许把会话目录建出来（目录归 `agent.StartSession` 管，它挂写闸门）。
	if _, statErr := os.Stat(filepath.Join(opts.System.Home, "sessions")); statErr == nil {
		t.Error("装配期不该建出 `<home>/sessions`（目录由 `agent.StartSession` 按闸门建）")
	}
}

func TestLocalSessionDirMatchesAgentAndWorkers(t *testing.T) {
	home := t.TempDir()
	id := "s0123456789"
	opts := localOptions(t)
	opts.System.Home = home
	opts.SessionID = id
	session, err := web.NewLocalSession(opts)
	if err != nil {
		t.Fatalf("NewLocalSession 失败：%v", err)
	}
	want := agent.SessionDirOf(home, id)
	if got := session.SessionDir(); got != want {
		t.Errorf("LiveSession.SessionDir() = %q，agent.SessionDirOf = %q（两处语义必须同形）", got, want)
	}
	if got := web.NewWorkers(home).SessionDir(id); got != want {
		t.Errorf("Workers.SessionDir() = %q，agent.SessionDirOf = %q（两处语义必须同形）", got, want)
	}
	if got := web.LocalSessionDirOf(home, id); got != want {
		t.Errorf("web.LocalSessionDirOf() = %q，agent.SessionDirOf = %q", got, want)
	}
	if session.Report() != nil {
		t.Error("还没跑的会话不该有终局报告")
	}
	if session.Home != home {
		t.Errorf("LiveSession.Home 应当是 %q，实际 %q（SessionDir 靠它算）", home, session.Home)
	}
}

func TestBuildKeepsWebBackfillEnabledButLocalDefaultsOff(t *testing.T) {
	system := buildTestSystem(t, nil)
	if !system.RunnerOptions.BackfillEnabled {
		t.Error("Web 装配（`Build`）必须把 `BackfillEnabled` 置真 —— " +
			"参考实现 `web/app.py::_run` 做 `_backfill_deployed`")
	}
	opts := localOptions(t)
	if opts.Backfill {
		t.Error("本地会话的 `Backfill` 默认必须是 false —— 参考实现里 CLI 的 `_run_diagnose` **不做**回填")
	}
}

func TestSpawnLocalSessionNeedsSessionID(t *testing.T) {
	opts := localOptions(t)
	opts.SessionID = ""
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("缺 SessionID 应当 panic")
		}
		text, _ := recovered.(string)
		if !strings.Contains(text, "SessionID") {
			t.Errorf("panic 文案没有点名 SessionID：%v", recovered)
		}
	}()
	_, _ = web.NewLocalSession(opts)
}
