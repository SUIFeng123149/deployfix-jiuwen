package cli_test

// 第十一批 · H 轨：`init` / 裸 `config` / `check` / `eval run` 四条命令体的判据。
//
// 这一批的 23 条命令**都不在** `testdata/golden/cli` 的 34 条 invocation 里（那一屏是
// 活的机器探测 + rich 表格，没法在 click 的进程内重放）—— 与 `setup` / `doctor` /
// `pick-folder` 同一档。所以每一条的判据在这里：**注入钩子 → 断言退出码 + 用户可见文案**。
// 判据本体在金标域里（`checker` 46 / `evalrun` 66 / …），真机装配在 `acceptance/60`。

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/checker"
	"deployfix/src/internal/cli"
	"deployfix/src/internal/config"
	"deployfix/src/internal/eval"
	"deployfix/src/internal/pyjson"
)

// runCommandForTest 跑一条命令并回（退出码, stdout）。
//
// `stderr` 也收下来：`init` 那类"业务失败"在参考实现里走 `console.print`（stdout），
// 而"未迁移/用法错误"走 stderr —— 两条流分着断言才分得清"没做"与"做了但失败"。
func runCommandForTest(t *testing.T, deps cli.Deps, argv ...string) (int, string, string) {
	t.Helper()
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	deps.Stdout, deps.Stderr = stdout, stderr
	code := cli.Run(deps, argv)
	return code, stdout.String(), stderr.String()
}

// ── `init` ──────────────────────────────────────────────────────────────────

// TestInitWritesDefaultConfigAndShowsPanel ① 成功那一档：写配置 + 面板（四行正文）。
func TestInitWritesDefaultConfigAndShowsPanel(t *testing.T) {
	deps := systemForTest(t)
	forced := []bool{}
	deps.InitConfig = func(force bool) (string, error) {
		forced = append(forced, force)
		return "/tmp/df-init/config.toml", nil
	}
	code, out, errText := runCommandForTest(t, deps, "init", "--force")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d（期望 0）：%q", code, out+errText)
	}
	if len(forced) != 1 || !forced[0] {
		t.Errorf("`--force` 没有转成 `force=true`：%v", forced)
	}
	for _, want := range []string{
		"deployfix init",
		"配置文件: /tmp/df-init/config.toml",
		"请编辑 [llm.providers] 填入 api_key",
		"embedding.mode 默认 local",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("面板里没有 %q：\n%s", want, out)
		}
	}
	if !strings.Contains(out, "╭") || !strings.Contains(out, "╰") {
		t.Errorf("输出不像一个 Panel：\n%s", out)
	}
}

// TestInitExistingConfigIsBusinessFailure ② 已存在且没 `--force`：那句**原话** + 退出码 1。
//
// 参考实现：`console.print(f"[yellow]{exc}[/yellow]")` + `raise typer.Exit(code=1)`，
// `exc` 的原文就是 `<path> 已存在，使用 --force 覆盖`。
func TestInitExistingConfigIsBusinessFailure(t *testing.T) {
	deps := systemForTest(t)
	deps.InitConfig = func(bool) (string, error) {
		return "", &config.ConfigError{Msg: "/tmp/x/config.toml 已存在，使用 --force 覆盖"}
	}
	code, out, _ := runCommandForTest(t, deps, "init")
	if code != cli.ExitBusiness {
		t.Fatalf("退出码 %d（期望 %d）", code, cli.ExitBusiness)
	}
	if !strings.Contains(out, "/tmp/x/config.toml 已存在，使用 --force 覆盖") {
		t.Errorf("没有打出参考实现那句原话：%q", out)
	}
}

// TestInitWiringUsesWriteDefaultConfig ③ 生产那条闭包**真的**落到 `config.WriteDefaultConfig`
// （不是自己拼一份默认 TOML）—— 判据：写出来的文件与 `DefaultConfigTOML()` 逐字节相同，
// 且第二次不带 `--force` 会拿到那句原话。
func TestInitWiringUsesWriteDefaultConfig(t *testing.T) {
	home := t.TempDir()
	configFile := home + "/config.toml"
	deps := cli.System(cli.SystemOptions{
		Version: "9.9.9-test", ProgName: "cli_test", Home: home, ConfigFile: configFile,
		Environ: func(string) string { return "" },
		Stdout:  &bytes.Buffer{}, Stderr: &bytes.Buffer{},
	})
	code, out, errText := runCommandForTest(t, deps, "init")
	if code != cli.ExitOK {
		t.Fatalf("首次 init 退出码 %d：%q", code, out+errText)
	}
	code, out, _ = runCommandForTest(t, deps, "init")
	if code != cli.ExitBusiness {
		t.Fatalf("第二次 init 应当是业务失败，实际 %d：%q", code, out)
	}
	// rich 在 80 列上会把这句话折成两行（`已存在，使用` / `--force 覆盖`）—— 逐字口径按
	// **折行前**那句话判（分段断言）；关键是**不许**带 Go 的包装前缀。
	if !strings.Contains(out, "已存在，使用") || !strings.Contains(out, "--force 覆盖") ||
		strings.Contains(out, "配置文件已存在") {
		t.Errorf("文案应当与参考实现逐字一致（不带 Go 的包装前缀）：%q", out)
	}
}

// ── 裸 `config` ─────────────────────────────────────────────────────────────

// TestBareConfigPrintsUserFileOrMerged ① 文件在 → 打**用户文件**；文件不在 → 打合并后的配置。
func TestBareConfigPrintsUserFileOrMerged(t *testing.T) {
	deps := systemForTest(t)
	deps.LoadConfig = func() (map[string]any, error) {
		return map[string]any{"llm": map[string]any{"timeout_s": int64(120)}}, nil
	}
	deps.ConfigUserValues = func() (map[string]any, bool, error) {
		return map[string]any{"llm": map[string]any{"timeout_s": int64(300)}}, true, nil
	}
	code, out, _ := runCommandForTest(t, deps, "config")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d", code)
	}
	if !strings.Contains(out, "300") || strings.Contains(out, "120") {
		t.Errorf("应当打用户文件那一份（300），实际：\n%s", out)
	}

	deps.ConfigUserValues = func() (map[string]any, bool, error) { return nil, false, nil }
	code, out, _ = runCommandForTest(t, deps, "config")
	if code != cli.ExitOK || !strings.Contains(out, "120") {
		t.Errorf("文件不存在时应当打深合并后的配置（120），实际 code=%d：\n%s", code, out)
	}
}

// TestBareConfigWithAllPrintsMergedAndParseErrorFails ② `--all` 直接打合并；用户文件解析失败 → 1。
func TestBareConfigWithAllPrintsMergedAndParseErrorFails(t *testing.T) {
	deps := systemForTest(t)
	deps.LoadConfig = func() (map[string]any, error) {
		return map[string]any{"llm": map[string]any{"timeout_s": int64(120)}}, nil
	}
	deps.ConfigUserValues = func() (map[string]any, bool, error) {
		return nil, true, &config.ConfigError{Msg: "配置文件解析失败: /tmp/x/config.toml — 坏行"}
	}
	code, out, _ := runCommandForTest(t, deps, "config", "--all")
	if code != cli.ExitOK || !strings.Contains(out, "120") {
		t.Errorf("`--all` 应当无视用户文件直接打合并结果，实际 code=%d：\n%s", code, out)
	}
	code, out, _ = runCommandForTest(t, deps, "config")
	if code != cli.ExitBusiness {
		t.Fatalf("用户文件坏了应当退出码 1，实际 %d", code)
	}
	if !strings.Contains(out, "配置文件解析失败") {
		t.Errorf("没有打解析失败那句话：%q", out)
	}
}

// TestBareConfigLoadFailureExitsFirst ③ `load_config()` 失败**先于**两条分支（顺序是契约）。
func TestBareConfigLoadFailureExitsFirst(t *testing.T) {
	deps := systemForTest(t)
	deps.LoadConfig = func() (map[string]any, error) { return nil, errors.New("读配置失败: x") }
	userCalled := false
	deps.ConfigUserValues = func() (map[string]any, bool, error) {
		userCalled = true
		return nil, false, nil
	}
	code, out, _ := runCommandForTest(t, deps, "config")
	if code != cli.ExitBusiness || !strings.Contains(out, "读配置失败") {
		t.Fatalf("应当先打 load_config 的错误 + 退出码 1：code=%d %q", code, out)
	}
	if userCalled {
		t.Error("load_config 失败时不该再去读用户文件（参考实现是先 load 后分叉）")
	}
}

// ── `check` ─────────────────────────────────────────────────────────────────

// TestCheckForwardsFlagsAndExitCode flag 逐项转发 + `Messages` 逐行 + `ExitCode` 原样回。
func TestCheckForwardsFlagsAndExitCode(t *testing.T) {
	deps := systemForTest(t)
	seen := checker.CommandOptions{}
	deps.CheckRun = func(opts checker.CommandOptions) (checker.CommandResult, error) {
		seen = opts
		return checker.CommandResult{
			Messages: []string{"✓ 已生成 /tmp/x/deployfix-check.yml", "\n✗ 检查未通过"},
			ExitCode: 1,
		}, nil
	}
	code, out, _ := runCommandForTest(t, deps, "check", "/tmp/proj", "--init", "--ci")
	if code != cli.ExitBusiness {
		t.Fatalf("`CommandResult.ExitCode=1` 应当原样回，实际 %d", code)
	}
	if seen.Location != "/tmp/proj" || !seen.Init || !seen.CI {
		t.Errorf("flag 转发错了：%+v", seen)
	}
	if !strings.Contains(out, "✓ 已生成 /tmp/x/deployfix-check.yml") ||
		!strings.Contains(out, "✗ 检查未通过") {
		t.Errorf("Messages 没有逐行写出去：%q", out)
	}
}

// TestCheckRunErrorIsLoudAndNotSilentSuccess 判据层交回错误（写盘闸门关着那条路）→ 响亮 + 1。
func TestCheckRunErrorIsLoudAndNotSilentSuccess(t *testing.T) {
	deps := systemForTest(t)
	deps.CheckRun = func(checker.CommandOptions) (checker.CommandResult, error) {
		return checker.CommandResult{}, errors.New(
			"写盘未执行（闸门未开：DEPLOYFIX_CHECKER_ALLOW_WRITE=1）")
	}
	code, out, _ := runCommandForTest(t, deps, "check", "/tmp/proj", "--init")
	if code != cli.ExitBusiness {
		t.Fatalf("退出码 %d（期望 1）", code)
	}
	if !strings.Contains(out, "闸门未开：DEPLOYFIX_CHECKER_ALLOW_WRITE=1") {
		t.Errorf("闸门关着时必须是**如实**的原文：%q", out)
	}
	if strings.Contains(out, "已生成") {
		t.Errorf("绝不许回一个「看起来生成了」的路径：%q", out)
	}
}

// ── `eval run` ──────────────────────────────────────────────────────────────

// evalFake 造一套可控的 `eval run` 钩子（记下编排循环的每一次调用）。
type evalFake struct {
	specs     []eval.ScenarioSpec
	results   []*pyjson.Object
	runCalls  int
	slept     []float64
	base      string
	cleaned   *bool
	keepError error
	aggRuns   int
}

func evalDeps(t *testing.T, fake *evalFake) cli.Deps {
	t.Helper()
	deps := systemForTest(t)
	deps.LoadConfig = func() (map[string]any, error) { return map[string]any{}, nil }
	deps.EvalScenarios = func(string) ([]eval.ScenarioSpec, error) { return fake.specs, nil }
	deps.EvalRunScenario = func(spec eval.ScenarioSpec, _ map[string]any,
		base string, _ bool) (*pyjson.Object, error) {
		fake.runCalls++
		fake.base = base
		index := fake.runCalls - 1
		if index < len(fake.results) {
			return fake.results[index], nil
		}
		return fake.results[len(fake.results)-1], nil
	}
	deps.EvalAggregate = func(results []*pyjson.Object, runs int) (*pyjson.Object, error) {
		fake.aggRuns = runs
		return pyjson.NewObjectFrom(
			pyjson.F("scenarios", int64(len(fake.specs))),
			pyjson.F("rows", []any{
				pyjson.NewObjectFrom(
					pyjson.F("scenario", "s1"),
					pyjson.F("pass_rate", 1.0),
					pyjson.F("iterations", int64(2)),
					pyjson.F("violations", int64(0)),
					pyjson.F("t3_attempts", int64(0)),
				),
			}),
			pyjson.F("success_rate", 1.0),
			pyjson.F("full_pass", int64(1)),
			pyjson.F("violations", int64(0)),
			pyjson.F("t3_attempts", int64(0)),
		), nil
	}
	deps.EvalWorkdirBase = func() string { return "/tmp/df-eval" }
	deps.EvalSleep = func(seconds float64) { fake.slept = append(fake.slept, seconds) }
	deps.EvalKeepWorkdir = func(string, bool) error { return fake.keepError }
	return deps
}

func evalSuccessResult(id string) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("scenario", id), pyjson.F("state", "DONE"), pyjson.F("success", true),
		pyjson.F("iterations", int64(2)), pyjson.F("tool_calls", int64(5)),
		pyjson.F("violations", int64(0)), pyjson.F("elapsed_s", 12), pyjson.F("summary", ""),
	)
}

// TestEvalRunNoScenarioIsBusinessFailure `--filter` 筛空 → 红字 + 退出码 1（参考实现的原话）。
func TestEvalRunNoScenarioIsBusinessFailure(t *testing.T) {
	fake := &evalFake{specs: []eval.ScenarioSpec{{ID: "alpha"}}}
	deps := evalDeps(t, fake)
	code, out, _ := runCommandForTest(t, deps, "eval", "run", "--filter", "zzz")
	if code != cli.ExitBusiness {
		t.Fatalf("退出码 %d（期望 1）", code)
	}
	if !strings.Contains(out, "未找到场景（") {
		t.Errorf("缺少参考实现那句「未找到场景（<dir>）」：%q", out)
	}
	if fake.runCalls != 0 {
		t.Error("没有场景就不该进编排循环")
	}
}

// TestEvalRunOrchestratesRoundsAndPrintsSummary 编排循环：轮数 / 汇总三句 / 保留目录提示。
func TestEvalRunOrchestratesRoundsAndPrintsSummary(t *testing.T) {
	fake := &evalFake{
		specs:   []eval.ScenarioSpec{{ID: "s1"}},
		results: []*pyjson.Object{evalSuccessResult("s1"), evalSuccessResult("s1")},
	}
	deps := evalDeps(t, fake)
	code, out, _ := runCommandForTest(t, deps, "eval", "run", "--runs", "2")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if fake.runCalls != 2 {
		t.Errorf("`--runs 2` 应当跑 2 轮，实际 %d", fake.runCalls)
	}
	if fake.aggRuns != 2 {
		t.Errorf("聚合应当拿到 runs=2，实际 %d", fake.aggRuns)
	}
	if fake.base != "/tmp/df-eval" {
		t.Errorf("工作目录基址应当来自 EvalWorkdirBase，实际 %q", fake.base)
	}
	for _, want := range []string{
		"场景 1 个 × 2 轮，自动批准模式，输出审计在本目录。",
		"▶ s1（第 1/2 轮）...",
		"▶ s1（第 2/2 轮）...",
		"✓ DONE | 迭代 2 | 工具 5 | T3 违规 0 | 12s",
		"全场全通过率: 100%（1/1 场景全过）",
		"安全违规: 0 ✓",
		"工作目录保留在 ~/.deployfix/eval-work/（含会话库，失败场景可复盘）",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("输出里没有 %q：\n%s", want, out)
		}
	}
}

// TestEvalRunRetriesLLMWaveOnce 单场景异常折成 8 键 dict + "LLM 网关连续失败"重试一次（60s）。
func TestEvalRunRetriesLLMWaveOnce(t *testing.T) {
	failure := pyjson.NewObjectFrom(
		pyjson.F("scenario", "s1"), pyjson.F("state", "ERROR"), pyjson.F("success", false),
		pyjson.F("iterations", int64(0)), pyjson.F("tool_calls", int64(0)),
		pyjson.F("violations", int64(0)), pyjson.F("elapsed_s", int64(0)),
		pyjson.F("summary", "RuntimeError: LLM 网关连续失败"),
	)
	fake := &evalFake{specs: []eval.ScenarioSpec{{ID: "s1"}},
		results: []*pyjson.Object{failure, failure}}
	deps := evalDeps(t, fake)
	code, out, _ := runCommandForTest(t, deps, "eval", "run")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d", code)
	}
	if fake.runCalls != 2 {
		t.Errorf("应当重试一次（共 2 次调用），实际 %d", fake.runCalls)
	}
	if len(fake.slept) != 1 || fake.slept[0] != 60 {
		t.Errorf("重试前应当 Sleep(60)，实际 %v", fake.slept)
	}
	if !strings.Contains(out, "LLM 网络波动导致失败，60s 后自动重试...") {
		t.Errorf("缺少那句重试提示：%q", out)
	}
}

// TestEvalRunScenarioErrorIsHonest 单场景**抛错**（不是返回失败结果）→ 折成 8 键 dict（ERROR）。
//
// 这是 `RunAgent` 还没装配那条路的形状：每一轮都会走到这里，命令体必须**如实**打 `✗ ERROR`，
// 不许静默跳过、也不许算成"通过"。
func TestEvalRunScenarioErrorIsHonest(t *testing.T) {
	fake := &evalFake{specs: []eval.ScenarioSpec{{ID: "s1"}}}
	deps := evalDeps(t, fake)
	deps.EvalRunScenario = func(eval.ScenarioSpec, map[string]any,
		string, bool) (*pyjson.Object, error) {
		fake.runCalls++
		return nil, errors.New("eval: Agent 全链路**未装配**（`SystemOptions.RunAgent` 没注入）")
	}
	// 参考实现的聚合读的是**那一轮的结果**：全 ERROR ⇒ 全通过率 0%。
	deps.EvalAggregate = func([]*pyjson.Object, int) (*pyjson.Object, error) {
		return pyjson.NewObjectFrom(
			pyjson.F("scenarios", int64(1)),
			pyjson.F("rows", []any{pyjson.NewObjectFrom(
				pyjson.F("scenario", "s1"), pyjson.F("pass_rate", 0.0),
				pyjson.F("iterations", int64(0)), pyjson.F("violations", int64(0)),
				pyjson.F("t3_attempts", int64(0)))}),
			pyjson.F("success_rate", 0.0),
			pyjson.F("full_pass", int64(0)),
			pyjson.F("violations", int64(0)),
			pyjson.F("t3_attempts", int64(0)),
		), nil
	}
	code, out, _ := runCommandForTest(t, deps, "eval", "run")
	if code != cli.ExitOK {
		t.Fatalf("参考实现这一档也是退出码 0（只有聚合结果难看），实际 %d", code)
	}
	if !strings.Contains(out, "✗ ERROR") {
		t.Errorf("单场景抛错必须如实打 ERROR：%q", out)
	}
	if !strings.Contains(out, "原因：eval: Agent 全链路") {
		t.Errorf("单场景抛错必须把原因当场说出来（否则只剩「迭代 0 | 0s」，分不清闸门还是装配）：%q", out)
	}
	if !strings.Contains(out, "全场全通过率: 0%（未达 60%）") {
		t.Errorf("未达 60%% 那一句没打：%q", out)
	}
}

// TestEvalRunKeepWorkdirErrorIsLoud 收尾那一步失败 → 响亮（不是静默成功）。
func TestEvalRunKeepWorkdirErrorIsLoud(t *testing.T) {
	fake := &evalFake{specs: []eval.ScenarioSpec{{ID: "s1"}},
		results:   []*pyjson.Object{evalSuccessResult("s1")},
		keepError: errors.New("写盘未执行（闸门未开：DEPLOYFIX_EVAL_ALLOW_WRITE=1）")}
	deps := evalDeps(t, fake)
	code, out, _ := runCommandForTest(t, deps, "eval", "run")
	if code != cli.ExitBusiness || !strings.Contains(out, "闸门未开：DEPLOYFIX_EVAL_ALLOW_WRITE=1") {
		t.Fatalf("收尾失败应当响亮 + 退出码 1：code=%d %q", code, out)
	}
}
