package cli_test

// `setup` 命令体的判据（P5 —— `setup_wizard.py` 整模块迁移）。
//
// 为什么它单开一个文件：与 `pick-folder` / `engine serve` 同一档 —— 这一条**在已实现清单里
// 但不在 `testdata/golden/cli` 的用例里**（那一屏是 rich 面板 + 活的机器探测，没法在 click
// 的进程内重放；`testdata/golden/cli` 是既有金标域，本轮不碰）。于是它的判据只能在这里：
// 用**注入的** `SetupRun` / `SetupInteractive` / `SetupPrompt` 钉住
// "交互判定 / flag 转发 / `--json` 键序 / 阻断项退出码 / 渲染形状"。
//
// 判据本体（三步编排、话术、闸门）在金标域 `setupwizard`（96 例）与真机 `acceptance/50`。

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"deployfix/src/internal/cli"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/setupwizard"
)

// setupRecorder 记下一次 `SetupRun` 收到的 options，并回一个可控的结果。
type setupRecorder struct {
	called  bool
	options setupwizard.RunSetupOptions
	result  *setupwizard.SetupResult
	err     error
}

// setupDeps 造一套"注入 SetupRun + 可配 tty"的 deps（其余钩子走 `systemForTest`）。
func setupDeps(t *testing.T, recorder *setupRecorder, tty bool, prompts *[]string) cli.Deps {
	t.Helper()
	deps := systemForTest(t)
	deps.SetupRun = func(options setupwizard.RunSetupOptions) (*setupwizard.SetupResult, error) {
		recorder.called = true
		recorder.options = options
		if recorder.err != nil {
			return nil, recorder.err
		}
		if recorder.result != nil {
			return recorder.result, nil
		}
		return &setupwizard.SetupResult{ConfigPath: "/tmp/df-setup/config.toml"}, nil
	}
	deps.SetupInteractive = func() bool { return tty }
	deps.SetupPrompt = func(prompt string, out io.Writer) string {
		*prompts = append(*prompts, prompt)
		_, _ = io.WriteString(out, prompt)
		return "y"
	}
	return deps
}

func runSetupCommand(t *testing.T, deps cli.Deps, argv ...string) (int, string) {
	t.Helper()
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	deps.Stdout, deps.Stderr = stdout, stderr
	code := cli.Run(deps, argv)
	if stderr.Len() != 0 {
		t.Errorf("stderr 不该有内容（用户可见输出走 stdout）：%q", stderr.String())
	}
	return code, stdout.String()
}

// TestSetupCommandReadOnlyWhenNotTTY ① 非 TTY ⇒ **纯只读** + 如实告诉用户。
//
// 参考实现的原话：「未检测到交互终端：以只读模式运行（不写配置、不装东西）」。
func TestSetupCommandReadOnlyWhenNotTTY(t *testing.T) {
	recorder := &setupRecorder{}
	prompts := []string{}
	deps := setupDeps(t, recorder, false, &prompts)
	code, out := runSetupCommand(t, deps, "setup")
	if code != cli.ExitOK {
		t.Fatalf("只读那一档应当退出码 0，实际 %d：%q", code, out)
	}
	if !recorder.called {
		t.Fatal("命令体没有调 SetupRun（接线断了）")
	}
	if recorder.options.Interactive {
		t.Error("非 TTY 时 interactive 必须是 false（只读）")
	}
	if recorder.options.Ask != nil {
		t.Error("只读那一档不该给 Ask（给了就能写配置 / 装东西）")
	}
	if recorder.options.Say == nil {
		t.Error("人读那一档要给 Say（进度句要看得见）")
	}
	if recorder.options.Config == nil {
		t.Error("必须把 load_config() 的结论交给向导（否则向导会自己再读一份）")
	}
	if !recorder.options.WithSelfcheck {
		t.Error("默认要跑第 3 步自检")
	}
	if !strings.Contains(out, "未检测到交互终端：以只读模式运行（不写配置、不装东西）") {
		t.Errorf("非 TTY 时应当如实告诉用户退化成只读：%q", out)
	}
	if len(prompts) != 0 {
		t.Errorf("只读那一档不该提问：%v", prompts)
	}
}

// TestSetupCommandInteractiveUsesPrompt ② TTY + 没有 --yes/--json ⇒ 交互档（Ask 接上）。
func TestSetupCommandInteractiveUsesPrompt(t *testing.T) {
	recorder := &setupRecorder{}
	prompts := []string{}
	deps := setupDeps(t, recorder, true, &prompts)
	// 提问发生在**向导运行期间**（`llm_step` / `container_step` 里）—— 这里照那个时序走，
	// 才能判"提示原文落在输出流上"。
	answer := ""
	deps.SetupRun = func(options setupwizard.RunSetupOptions) (*setupwizard.SetupResult, error) {
		recorder.called = true
		recorder.options = options
		if options.Ask != nil {
			answer = options.Ask("粘贴 API key: ")
		}
		return &setupwizard.SetupResult{ConfigPath: "/tmp/df-setup/config.toml"}, nil
	}
	code, out := runSetupCommand(t, deps, "setup")
	if code != cli.ExitOK {
		t.Fatalf("退出码应当 0，实际 %d：%q", code, out)
	}
	if !recorder.options.Interactive {
		t.Fatal("TTY + 无 flag 时 interactive 必须是 true")
	}
	if recorder.options.Ask == nil {
		t.Fatal("交互档必须给 Ask")
	}
	if strings.Contains(out, "未检测到交互终端") {
		t.Errorf("TTY 下不该打印那句只读提示：%q", out)
	}
	if answer != "y" {
		t.Errorf("Ask 的返回值应当来自 SetupPrompt：%q", answer)
	}
	if len(prompts) != 1 || prompts[0] != "粘贴 API key: " {
		t.Errorf("提示应当逐字转给 SetupPrompt：%v", prompts)
	}
	// 提问落在 **stdout**（参考实现 `typer.prompt` 就是写 stdout）。
	if !strings.Contains(out, "粘贴 API key: ") {
		t.Errorf("提示原文应当落在输出流上：%q", out)
	}
}

// TestSetupCommandYesForcesReadOnly ③ `--yes` ⇒ 即使 TTY 也只读（客户端首启 / CI 用）。
func TestSetupCommandYesForcesReadOnly(t *testing.T) {
	for _, argv := range [][]string{{"setup", "--yes"}, {"setup", "-y"}} {
		recorder := &setupRecorder{}
		prompts := []string{}
		deps := setupDeps(t, recorder, true, &prompts)
		code, out := runSetupCommand(t, deps, argv...)
		if code != cli.ExitOK {
			t.Fatalf("%v 退出码应当 0，实际 %d：%q", argv, code, out)
		}
		if recorder.options.Interactive {
			t.Errorf("%v：`--yes` 是纯只读模式，interactive 必须 false", argv)
		}
		if recorder.options.Ask != nil {
			t.Errorf("%v：只读模式不该给 Ask", argv)
		}
		if strings.Contains(out, "未检测到交互终端") {
			t.Errorf("%v：显式 --yes 不该打印那句「没有终端」的提示（用户已经明确说了）：%q", argv, out)
		}
	}
}

// TestSetupCommandJSONOutput ④ `--json`：**键序是契约**（`steps` / `config_path` /
// `blocked` / `next`），退出码恒 0，且**不提问、不打进度**（客户端壳读它）。
func TestSetupCommandJSONOutput(t *testing.T) {
	recorder := &setupRecorder{
		result: &setupwizard.SetupResult{
			ConfigPath: "/tmp/df-setup/config.toml",
			Steps: []setupwizard.StepResult{
				{Key: "llm", Status: "block", Title: "LLM", Detail: "未配置任何可用的 LLM",
					Actions: []string{"config:llm.api_key", "help:https://example.invalid/x"}},
				{Key: "container", Status: "ok", Title: "容器后端", Detail: "docker 27.0.3"},
				{Key: "selfcheck", Status: "ok", Title: "部署前自检", Detail: "1 通过 / 0 警告 / 0 阻断"},
			},
		},
	}
	prompts := []string{}
	deps := setupDeps(t, recorder, true, &prompts)
	code, out := runSetupCommand(t, deps, "setup", "--json")
	if code != cli.ExitOK {
		t.Fatalf("`--json` 应当退出码 0（客户端壳要能解析），实际 %d：%q", code, out)
	}
	if recorder.options.Interactive || recorder.options.Ask != nil || recorder.options.Say != nil {
		t.Error("`--json` 那一档不该交互 / 不该打进度（机器可读输出）")
	}
	if len(prompts) != 0 {
		t.Errorf("`--json` 不该提问：%v", prompts)
	}
	decoded, err := pyjson.DecodeObject([]byte(out))
	if err != nil {
		t.Fatalf("`--json` 的输出必须是一份 JSON：%v\n%q", err, out)
	}
	keys := []string{}
	for _, field := range decoded.Fields() {
		keys = append(keys, field.Key)
	}
	want := []string{"steps", "config_path", "blocked", "next"}
	if strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Errorf("键序是契约：%v ≠ %v", keys, want)
	}
	blocked, _ := decoded.Get("blocked")
	if blocked != true {
		t.Errorf("有 block 步时 blocked 必须是 true：%v", blocked)
	}
	next, _ := decoded.Get("next")
	actions, _ := next.([]any)
	if len(actions) != 2 || actions[0] != "config:llm.api_key" {
		t.Errorf("`next` 应当是各步 actions 按步序摊平（截断 6 条）：%v", next)
	}
}

// TestSetupCommandBlockedExitsOne ⑤ 有阻断项 ⇒ 退出码 **1**（业务失败，与"未迁移"的 3 分开）。
func TestSetupCommandBlockedExitsOne(t *testing.T) {
	recorder := &setupRecorder{
		result: &setupwizard.SetupResult{
			ConfigPath: "/tmp/df-setup/config.toml",
			Steps: []setupwizard.StepResult{
				{Key: "llm", Status: "block", Title: "LLM", Detail: "未配置任何可用的 LLM",
					Actions: []string{"config:llm.api_key"}},
			},
		},
	}
	deps := setupDeps(t, recorder, false, &[]string{})
	code, out := runSetupCommand(t, deps, "setup")
	if code != cli.ExitBusiness {
		t.Fatalf("有阻断项时应当退出码 %d（业务失败），实际 %d：%q", cli.ExitBusiness, code, out)
	}
	if !strings.Contains(out, "存在阻断项：按上面的动作补齐后重跑 deployfix setup") {
		t.Errorf("阻断那一档的话术不对：%q", out)
	}
	if !strings.Contains(out, "✖") || !strings.Contains(out, "1. LLM — 未配置任何可用的 LLM") {
		t.Errorf("每步一行（图标 + `N. 标题 — 结论`）的形状不对：%q", out)
	}
	if !strings.Contains(out, "      → config:llm.api_key") {
		t.Errorf("每条动作一行的形状不对：%q", out)
	}
	if strings.Contains(out, "可以开始用了") {
		t.Errorf("有阻断项时不该说「可以开始用了」：%q", out)
	}
}

// TestSetupCommandReadyShape ⑥ 全 ok ⇒ 退出码 0 + 面板 + "可以开始用了"那句。
func TestSetupCommandReadyShape(t *testing.T) {
	recorder := &setupRecorder{
		result: &setupwizard.SetupResult{
			ConfigPath: "/tmp/df-setup/config.toml",
			Steps: []setupwizard.StepResult{
				{Key: "llm", Status: "ok", Title: "LLM", Detail: "已配置在线 provider：deepseek/x"},
				{Key: "container", Status: "warn", Title: "容器后端", Detail: "podman 已安装但守护进程不可达",
					Actions: []string{"start:podman"}},
			},
		},
	}
	deps := setupDeps(t, recorder, false, &[]string{})
	code, out := runSetupCommand(t, deps, "setup")
	if code != cli.ExitOK {
		t.Fatalf("无阻断项时退出码应当 0，实际 %d：%q", code, out)
	}
	if !strings.Contains(out, "妙手（DeployFix）开箱向导") {
		t.Errorf("面板标题不对：%q", out)
	}
	if !strings.Contains(out, "v9.9.9-test｜/tmp/df-setup/config.toml") {
		t.Errorf("面板副标题（`v<版本>｜<config_path>`）不对：%q", out)
	}
	if !strings.Contains(out, "✔ 1. LLM — 已配置在线 provider：deepseek/x") {
		t.Errorf("ok 那一档的图标/文案不对：%q", out)
	}
	if !strings.Contains(out, "⚠ 2. 容器后端 — podman 已安装但守护进程不可达") {
		t.Errorf("warn 那一档的图标/文案不对：%q", out)
	}
	if !strings.Contains(out, "\n✓ 可以开始用了：deployfix ask \"把 /path/to/project 部署起来\"") {
		t.Errorf("收尾那句不对：%q", out)
	}
}

// TestSetupCommandFlagsAreForwarded ⑦ `--no-selfcheck` / `--backend` 逐字转给向导。
func TestSetupCommandFlagsAreForwarded(t *testing.T) {
	recorder := &setupRecorder{}
	deps := setupDeps(t, recorder, false, &[]string{})
	if code, out := runSetupCommand(t, deps, "setup", "--no-selfcheck", "--backend", "podman"); code != cli.ExitOK {
		t.Fatalf("退出码应当 0，实际 %d：%q", code, out)
	}
	if recorder.options.WithSelfcheck {
		t.Error("`--no-selfcheck` 必须让 WithSelfcheck=false")
	}
	if recorder.options.BackendOverride != "podman" {
		t.Errorf("`--backend` 必须逐字转下去，实际 %q", recorder.options.BackendOverride)
	}
	recorder = &setupRecorder{}
	deps = setupDeps(t, recorder, false, &[]string{})
	_, _ = runSetupCommand(t, deps, "setup")
	if !recorder.options.WithSelfcheck {
		t.Error("不给 `--no-selfcheck` 时 WithSelfcheck 必须是 true")
	}
	if recorder.options.BackendOverride != "" {
		t.Errorf("不给 `--backend` 时应当是空串（`backend_override or backend_key` 的假值语义）：%q",
			recorder.options.BackendOverride)
	}
}

// TestSetupCommandErrorsExitOne ⑧ 两条 error 来源（读配置失败 / provisioner 冒出）都走
// "业务失败"退出码 1，且文案落在 stdout。
func TestSetupCommandErrorsExitOne(t *testing.T) {
	deps := systemForTest(t)
	deps.LoadConfig = func() (map[string]any, error) {
		return nil, errors.New("配置解析失败：bad toml")
	}
	code, out := runSetupCommand(t, deps, "setup")
	if code != cli.ExitBusiness || !strings.Contains(out, "配置解析失败：bad toml") {
		t.Errorf("读配置失败应当退出码 %d 并把原因打出来，实际 %d / %q", cli.ExitBusiness, code, out)
	}

	recorder := &setupRecorder{err: errors.New("装不上：apt 报错")}
	deps = setupDeps(t, recorder, true, &[]string{})
	code, out = runSetupCommand(t, deps, "setup")
	if code != cli.ExitBusiness || !strings.Contains(out, "装不上：apt 报错") {
		t.Errorf("向导冒出的 error 应当退出码 %d 并把原因打出来，实际 %d / %q",
			cli.ExitBusiness, code, out)
	}
}

// TestSetupWithoutHooksPanicsByName ⑨ 没有装配好的三条钩子时必须**点名 panic**，
// 不许静默回一个"看起来成功"的退出码（本层的装配纪律）。
func TestSetupWithoutHooksPanicsByName(t *testing.T) {
	for _, drop := range []struct {
		name   string
		mutate func(d *cli.Deps)
	}{
		{"SetupRun", func(d *cli.Deps) { d.SetupRun = nil }},
		{"SetupInteractive", func(d *cli.Deps) { d.SetupInteractive = nil }},
		{"SetupPrompt", func(d *cli.Deps) { d.SetupPrompt = nil }},
	} {
		func() {
			deps := systemForTest(t)
			drop.mutate(&deps)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("缺 %s 时应当 panic（不许静默兜底）", drop.name)
					return
				}
				message := ""
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message, _ = recovered.(string)
				}
				if !strings.Contains(message, drop.name) {
					t.Errorf("panic 文案没有点名 %s：%s", drop.name, message)
				}
			}()
			_ = cli.Run(deps, []string{"setup"})
		}()
	}
}
