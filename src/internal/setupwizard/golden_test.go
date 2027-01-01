package setupwizard_test

import (
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/setupwizard"
)

func TestGoldenSetupwizard(t *testing.T) {
	const wantCases = 97 // 与 cases.json 对账（少一条 = 用例被静默丢掉）

	cases, expected, err := golden.Load("setupwizard")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	allowed, err := golden.LoadAllowed("setupwizard")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	seen := 0
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		got := runSetupWizardCase(t, c)
		if reason, overridden := allowed[id]; overridden {
			if reason.GoResult == "error" && got != nil {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错", id, reason.Reason)
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenSetup(wantCanon, 1500), shortenSetup(gotCanon, 1500))
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

func shortenSetup(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

// ── `<LIVE_HOME>` / `<REAL_HOME>` / 参考侧假 home 的 Go 侧对位 ─────────────────

func replaceSetupHome(text string) string {
	return strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>",
		"/home/tester", "<HOME>").Replace(text)
}

func goldenConfigFile(c *pyjson.Object) string {
	path := golden.Str(c, "config_file")
	if path == "" {
		path = "/home/tester/.config/deployfix/config.toml"
	}
	return replaceSetupHome(path)
}

func runSetupWizardCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	calls := []any{}
	deps := depsForGolden(c, &calls)
	switch fn := golden.Str(c, "fn"); fn {
	case "os_key":
		return goldenRow(&calls, setupwizard.OSKey(systemOf(c)))

	case "backend_spec":
		return goldenRow(&calls, setupwizard.BackendSpec(golden.Str(c, "backend")))

	case "backend_row":
		return goldenRow(&calls, setupwizard.BackendRow(capsOf(c), golden.Str(c, "backend")))

	case "provisioning_plan":
		plan := setupwizard.ProvisioningPlan(deps, golden.Str(c, "backend"), capsOf(c),
			systemOf(c))
		if plan == nil {
			return goldenRow(&calls, nil)
		}
		return goldenRow(&calls, plan.ToObject())

	case "start_plan":
		out := setupwizard.StartPlan(deps, golden.Str(c, "backend"), capsOf(c), systemOf(c))
		if out == nil {
			return goldenRow(&calls, nil)
		}
		return goldenRow(&calls, stringsToAny(out))

	case "llm_step":
		result := setupwizard.LLMStep(deps, capsOf(c), setupwizard.LLMStepOptions{
			Interactive: golden.Bool(c, "interactive"),
			Ask:         askOf(c, &calls),
			Say:         sayOf(&calls),
		})
		return goldenRow(&calls, result.ToObject())

	case "container_step":
		result, err := setupwizard.ContainerStep(deps, capsOf(c), setupwizard.ContainerStepOptions{
			Interactive: golden.Bool(c, "interactive"),
			Ask:         askOf(c, &calls),
			Say:         sayOf(&calls),
			StepRunner:  stepRunnerOf(c, &calls),
			Provisioner: provisionerOf(c, &calls),
			System:      systemOf(c),
		})
		if err != nil {
			return goldenRow(&calls, pyjson.NewObjectFrom(pyjson.F("error", "<EXC>")))
		}
		return goldenRow(&calls, result.ToObject())

	case "selfcheck_step":
		result := setupwizard.SelfcheckStep(deps, configOf(c), setupwizard.SelfcheckStepOptions{
			Say:    sayOf(&calls),
			Fix:    fixOf(c),
			Runner: golden.Value(c, "runner"), // 死形参：给了也不改变任何东西
		})
		return goldenRow(&calls, result.ToObject())

	case "run_setup":
		runDeps := deps
		runDeps.LookPath = silentLookPathOf(c)
		result, err := setupwizard.RunSetup(runDeps, setupwizard.RunSetupOptions{
			Config:        configOf(c),
			Interactive:   golden.Bool(c, "interactive"),
			Say:           sayOf(&calls),
			Ask:           askOf(c, &calls),
			WithSelfcheck: withSelfcheckOf(c),
			System:        systemOf(c),
		})
		if err != nil {
			return goldenRow(&calls, pyjson.NewObjectFrom(pyjson.F("error", "<EXC>")))
		}
		return goldenRow(&calls, result.ToObject())

	case "run_provision":
		ok, message := setupwizard.RunProvision(deps, golden.Str(c, "backend"),
			golden.Value(c, "command"), setupwizard.RunProvisionOptions{
				Runner:  provisionRunnerOf(c, &calls),
				Timeout: int(golden.Int(c, "timeout")),
			})
		return goldenRow(&calls, []any{ok, message})

	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil
	}
}

// goldenRow 是每一条用例的形状：`{"result": …, "calls": […]}`（与 regen 侧同款）。
func goldenRow(calls *[]any, result any) any {
	return pyjson.NewObjectFrom(
		pyjson.F("result", result),
		pyjson.F("calls", *calls))
}

// record 是 `calls` 记账宏：一条调用 = `{op: 参数}`（一个参数）或 `{op: [参数, …]}`（多个）。
func record(calls *[]any, op string, payload ...any) {
	switch len(payload) {
	case 0:
		*calls = append(*calls, pyjson.NewObjectFrom(pyjson.F(op, true)))
	case 1:
		*calls = append(*calls, pyjson.NewObjectFrom(pyjson.F(op, payload[0])))
	default:
		*calls = append(*calls, pyjson.NewObjectFrom(pyjson.F(op, payload)))
	}
}

// ── 注入面（与 regen.py 的假件一一对应）──────────────────────────────────────

func depsForGolden(c *pyjson.Object, calls *[]any) setupwizard.Deps {
	return setupwizard.Deps{
		IsTTY: func() bool { return false },
		LoadConfig: func() (map[string]any, error) {
			record(calls, "load_config", true)
			return mapOfObject(golden.Obj(golden.Value(c, "load_config"))), nil
		},
		ConfigPath: func() string { return goldenConfigFile(c) },
		BuildCaps: func(map[string]any) *pyjson.Object {
			record(calls, "build_caps", true)
			return capsOf(c)
		},
		LookPath: whichFake(c, calls),
		IsFile: func(path string) bool {
			record(calls, "isfile", path)
			return probeIsFile(c)
		},
		DesktopPath: func() (string, error) {
			record(calls, "probe", true)
			if probeRaise(c) {
				return "", errors.New("容器环境探测失败")
			}
			return probePath(c), nil
		},
		SetLLMAPIKey: setKeyFake(c, calls),
		RunSelfcheck: selfcheckFake(c, calls),
		Run:          runTextFake(c, calls),
		Prompt:       func(string, io.Writer) string { return "" },
		GateEnv:      func(string) string { return "" },
	}
}

func whichFake(c *pyjson.Object, calls *[]any) func(string) (string, bool) {
	found := map[string]bool{}
	for _, name := range golden.StrList(c, "which") {
		found[name] = true
	}
	return func(name string) (string, bool) {
		record(calls, "which", name)
		if found[name] {
			return "/fake/bin/" + name, true
		}
		return "", false
	}
}

func probeSpec(c *pyjson.Object) *pyjson.Object {
	return golden.Obj(golden.Value(c, "probe"))
}

func silentLookPathOf(c *pyjson.Object) func(string) (string, bool) {
	found := map[string]bool{}
	for _, name := range golden.StrList(c, "which") {
		found[name] = true
	}
	return func(name string) (string, bool) {
		if found[name] {
			return "/fake/bin/" + name, true
		}
		return "", false
	}
}

func probeRaise(c *pyjson.Object) bool {
	return golden.Bool(probeSpec(c), "raise")
}

func probePath(c *pyjson.Object) string {
	return golden.Str(probeSpec(c), "desktop_path")
}

func probeIsFile(c *pyjson.Object) bool {
	if spec := probeSpec(c); spec != nil && golden.Has(spec, "isfile") {
		return golden.Bool(spec, "isfile")
	}
	return true
}

func setKeyFake(c *pyjson.Object, calls *[]any) func(string) (string, error) {
	return func(key string) (string, error) {
		record(calls, "set_key", key)
		if message := golden.Str(c, "set_key_raises"); message != "" {
			return "", errors.New(message)
		}
		return goldenConfigFile(c), nil
	}
}

func selfcheckFake(c *pyjson.Object, calls *[]any) func(map[string]any, bool, func(string)) *selfcheck.Report {
	spec := golden.Obj(golden.Value(c, "report"))
	report := &selfcheck.Report{}
	progress := ""
	if spec != nil {
		for _, raw := range golden.Arr(spec, "checks") {
			item := golden.Obj(raw)
			report.Add(selfcheck.Check{
				Key:    golden.Str(item, "key"),
				Title:  golden.Str(item, "title"),
				Status: golden.Str(item, "status"),
				Detail: golden.Str(item, "detail"),
				Fix:    golden.Str(item, "fix"),
				Fixed:  golden.Bool(item, "fixed"),
				Manual: golden.Bool(item, "manual"),
			})
		}
		progress = golden.Str(spec, "progress")
	}
	return func(config map[string]any, autoFix bool, say func(string)) *selfcheck.Report {
		record(calls, "selfcheck", pyjson.NewObjectFrom(
			pyjson.F("project_root", nil),
			pyjson.F("auto_fix", autoFix),
			pyjson.F("has_config", config != nil)))
		if say != nil && progress != "" {
			say(progress)
		}
		return report
	}
}

func runTextFake(c *pyjson.Object, calls *[]any) func([]string, int) (*proc.Result, error) {
	spec := golden.Obj(golden.Value(c, "proc"))
	return func(argv []string, timeoutSeconds int) (*proc.Result, error) {
		record(calls, "run_text", stringsToAny(argv), timeoutSeconds)
		if spec != nil {
			if message := golden.Str(spec, "raise"); message != "" {
				return nil, errors.New(message)
			}
		}
		return &proc.Result{
			Args:       argv,
			Stdout:     golden.Str(spec, "stdout"),
			Stderr:     golden.Str(spec, "stderr"),
			ReturnCode: int(golden.Int(spec, "rc")),
		}, nil
	}
}

// stepRunnerOf 是 `container_step` 的 `runner` 形参（记 `[argv, 60]`；`raise` 档回 error）。
func stepRunnerOf(c *pyjson.Object, calls *[]any) func([]string, int) error {
	if !golden.Has(c, "runner") || golden.Value(c, "runner") == nil {
		return nil
	}
	spec := golden.Obj(golden.Value(c, "runner"))
	return func(argv []string, timeoutSeconds int) error {
		record(calls, "runner", stringsToAny(argv), timeoutSeconds)
		if spec != nil {
			if message := golden.Str(spec, "raise"); message != "" {
				return errors.New(message)
			}
		}
		return nil
	}
}

func provisionerOf(c *pyjson.Object, calls *[]any) setupwizard.Provisioner {
	if !golden.Has(c, "provisioner") || golden.Value(c, "provisioner") == nil {
		return nil
	}
	spec := golden.Obj(golden.Value(c, "provisioner"))
	return func(backend string) (bool, string, error) {
		record(calls, "provisioner", backend)
		if spec != nil {
			if message := golden.Str(spec, "raise"); message != "" {
				return false, "", errors.New(message)
			}
		}
		return golden.Bool(spec, "ok"), golden.Str(spec, "message"), nil
	}
}

func provisionRunnerOf(c *pyjson.Object, calls *[]any) setupwizard.ProvisionRunner {
	if !golden.Has(c, "runner") || golden.Value(c, "runner") == nil {
		return nil
	}
	spec := golden.Obj(golden.Value(c, "runner"))
	return func(argv []string) (int, string, error) {
		record(calls, "runner", stringsToAny(argv))
		if spec != nil {
			if message := golden.Str(spec, "raise"); message != "" {
				return 0, "", errors.New(message)
			}
		}
		return int(golden.Int(spec, "rc")),
			golden.Str(spec, "stdout") + golden.Str(spec, "stderr"), nil
	}
}

func systemOf(c *pyjson.Object) string {
	if text, ok := golden.Value(c, "system").(string); ok {
		return text
	}
	return ""
}

func capsOf(c *pyjson.Object) *pyjson.Object {
	return golden.Obj(golden.Value(c, "caps"))
}

func configOf(c *pyjson.Object) map[string]any {
	return mapOfObject(golden.Obj(golden.Value(c, "config")))
}

func mapOfObject(obj *pyjson.Object) map[string]any {
	if obj == nil {
		return nil
	}
	out := make(map[string]any, obj.Len())
	for _, field := range obj.Fields() {
		out[field.Key] = field.Value
	}
	return out
}

func askOf(c *pyjson.Object, calls *[]any) func(string) string {
	value := golden.Value(c, "ask")
	if value == nil {
		return nil
	}
	answer := golden.Str(c, "ask")
	return func(prompt string) string {
		record(calls, "ask", prompt)
		return answer
	}
}

func sayOf(calls *[]any) func(string) {
	return func(message string) { record(calls, "say", message) }
}

func fixOf(c *pyjson.Object) bool {
	if !golden.Has(c, "fix") {
		return true
	}
	return golden.Bool(c, "fix")
}

func withSelfcheckOf(c *pyjson.Object) bool {
	if !golden.Has(c, "with_selfcheck") {
		return true
	}
	return golden.Bool(c, "with_selfcheck")
}

func stringsToAny(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}
