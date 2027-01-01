package capabilities

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/pyjson"
)

// closedGates 闸门全关（生产默认）。
func closedGates(string) string { return "" }

// openGates 闸门全开（只用于证明"闸门不是写死的"；接缝都换成假件，绝不真探）。
func openGates(string) string { return "1" }

func gateDeps(gates func(string) string) BuildDeps {
	return System(SystemOptions{
		Version: "0.0.0-test",
		Home:    "/opt/deployfix-test",
		GateEnv: gates,
		Environ: func() map[string]string { return map[string]string{} },
		State:   NewBuildState(),
	})
}

func textField(t *testing.T, obj *pyjson.Object, key string) string {
	t.Helper()
	value, ok := obj.Get(key)
	if !ok {
		t.Fatalf("对象里少了 %q", key)
	}
	text, _ := value.(string)
	return text
}

func orderedKeys(obj *pyjson.Object) []string {
	out := []string{}
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	return out
}

func TestGatedRunnerNeverSpawnsWhenGateClosed(t *testing.T) {
	sentinel := filepath.Join(t.TempDir(), "spawned")
	code, out, err := gateDeps(closedGates).Runner([]string{"/bin/sh", "-c", "touch " + sentinel}, 8)
	if err != nil {
		t.Fatalf("闸门关着时 runner 不该返回 error（error 会被折成 rc 1 = down = 假结论）：%v", err)
	}
	if code != 127 || out != "" {
		t.Fatalf("闸门关着时 runner 应当回 (127, \"\") = absent，实际 (%d, %q)", code, out)
	}
	if _, statErr := os.Stat(sentinel); statErr == nil {
		t.Fatal("闸门关着却真的起了子进程（这台机器经不起真跑容器探测）")
	}
}

// 闸门开着时 runner 走真实探测原语（接缝被调用即证明闸门不是写死的关着）。
func TestGatedRunnerUsesProbeWhenGateOpen(t *testing.T) {
	calls := 0
	original := runProbeCommand
	runProbeCommand = func(argv []string, timeout int) (int, string, error) {
		calls++
		return 0, "fake", nil
	}
	defer func() { runProbeCommand = original }()

	code, out, err := gateDeps(openGates).Runner([]string{"docker", "info"}, 8)
	if calls != 1 || err != nil || code != 0 || out != "fake" {
		t.Fatalf("闸门开着时应当走探测原语：calls=%d code=%d out=%q err=%v", calls, code, out, err)
	}
}

func TestGatedProbeOllamaNeverConnectsWhenGateClosed(t *testing.T) {
	calls := 0
	original := probeOllamaHTTP
	probeOllamaHTTP = func(string, float64) bool {
		calls++
		return true
	}
	defer func() { probeOllamaHTTP = original }()

	if gateDeps(closedGates).LLM.ProbeOllama("http://127.0.0.1:1/v1", 1.0) {
		t.Fatal("闸门关着时不该报到任何东西（如实 false = 未探测）")
	}
	if calls != 0 {
		t.Fatalf("闸门关着却真的发了 HTTP 请求（%d 次）", calls)
	}
}

// 闸门开着时才真探（同样用假件）。
func TestGatedProbeOllamaUsesHTTPWhenGateOpen(t *testing.T) {
	calls := 0
	original := probeOllamaHTTP
	probeOllamaHTTP = func(string, float64) bool {
		calls++
		return true
	}
	defer func() { probeOllamaHTTP = original }()

	if !gateDeps(openGates).LLM.ProbeOllama("http://127.0.0.1:1/v1", 1.0) {
		t.Fatal("闸门开着时应当走 HTTP 探测原语")
	}
	if calls != 1 {
		t.Fatalf("闸门开着时应当恰好探一次，实际 %d", calls)
	}
}

func TestGatedContainerEnvNeverProbesWhenGateClosed(t *testing.T) {
	calls := 0
	original := containerEnvProbe
	containerEnvProbe = func() *containerenv.Env {
		calls++
		return &containerenv.Env{State: containerenv.Ready, Platform: "linux"}
	}
	defer func() { containerEnvProbe = original }()

	obj, ok := gateDeps(closedGates).ContainerEnv().(*pyjson.Object)
	if !ok {
		t.Fatalf("ContainerEnv 应当回保序对象，实际 %T", gateDeps(closedGates).ContainerEnv())
	}
	if got := textField(t, obj, "state"); got != containerenv.Unknown {
		t.Fatalf("闸门关着时 state 应当是 %q（未探明），实际 %q", containerenv.Unknown, got)
	}
	if got := textField(t, obj, "detail"); !strings.Contains(got, EnvAllowContainer) {
		t.Fatalf("detail 应当点名闸门 %s，实际 %q", EnvAllowContainer, got)
	}
	if ready, _ := obj.Get("ready"); ready != false {
		t.Fatalf("闸门关着时 ready 应当是 false，实际 %v", ready)
	}
	if calls != 0 {
		t.Fatalf("闸门关着却真的跑了容器环境探测（%d 次）", calls)
	}
}

// 闸门开着时容器环境走真探测原语（假件）。
func TestGatedContainerEnvUsesProbeWhenGateOpen(t *testing.T) {
	calls := 0
	original := containerEnvProbe
	containerEnvProbe = func() *containerenv.Env {
		calls++
		return &containerenv.Env{State: containerenv.Ready, Platform: "linux", Headline: "ready"}
	}
	defer func() { containerEnvProbe = original }()

	obj, ok := gateDeps(openGates).ContainerEnv().(*pyjson.Object)
	if !ok {
		t.Fatal("ContainerEnv 应当回保序对象")
	}
	if got := textField(t, obj, "state"); got != containerenv.Ready {
		t.Fatalf("闸门开着时应当用探测结果，实际 state=%q", got)
	}
	if calls != 1 {
		t.Fatalf("闸门开着时应当恰好探一次，实际 %d", calls)
	}
}

func TestUnprobedContainerEnvKeepsToDictShape(t *testing.T) {
	want := (&containerenv.Env{State: containerenv.Unknown}).ToDict()
	got := UnprobedContainerEnv()
	wantKeys, gotKeys := orderedKeys(want), orderedKeys(got)
	if strings.Join(wantKeys, ",") != strings.Join(gotKeys, ",") {
		t.Fatalf("键序/键集不一致：\n  ToDict : %v\n  未探测 : %v", wantKeys, gotKeys)
	}
	if len(gotKeys) != 17 {
		t.Fatalf("containerenv.Env 有 17 个字段（16 + ready），实际 %d —— 上面那条形状对比要跟着改",
			len(gotKeys))
	}
}

func TestGateOnTruthTable(t *testing.T) {
	cases := map[string]bool{
		"1": true, "true": true, "TRUE": true, "Yes": true, "on": true, " on ": true,
		"": false, "0": false, "false": false, "no": false, "off": false, "2": false, "y": false,
	}
	for raw, want := range cases {
		getenv := func(string) string { return raw }
		if got := gateenv.On(getenv, EnvAllowContainer); got != want {
			t.Errorf("gateenv.On(%q) = %v，期望 %v", raw, got, want)
		}
	}
	if !GateClosedContainer(closedGates) || GateClosedContainer(openGates) {
		t.Error("GateClosedContainer 与 gateOn 的口径应当一致（真机验收会读它说明结论来源）")
	}
	if !GateClosedLocalHTTP(closedGates) || GateClosedLocalHTTP(openGates) {
		t.Error("GateClosedLocalHTTP 与 gateOn 的口径应当一致")
	}
}

func TestFirstLineMatchesPythonStripSemantics(t *testing.T) {
	cases := map[string]string{
		"":                                "",
		"   \n\n  ":                       "",
		"  hello world  \nnext":           "hello world",
		"\n\nDocker version 27.3.1\nmore": "Docker version 27.3.1",
		"only":                            "only",
		"a\r\nb":                          "a",
	}
	for raw, want := range cases {
		if got := firstLine(raw); got != want {
			t.Errorf("firstLine(%q) = %q，期望 %q", raw, got, want)
		}
	}
}

// `_now_iso` 的形状：UTC、秒精度、字面 `Z`（20 个字符）。
func TestFormatISOUTC(t *testing.T) {
	got := FormatISOUTC(time.Date(2026, 1, 2, 3, 4, 5, 999999999, time.UTC))
	if got != "2026-01-02T03:04:05Z" {
		t.Fatalf("FormatISOUTC = %q，期望 2026-01-02T03:04:05Z", got)
	}
}

func TestPlatformPrimitivesAreWired(t *testing.T) {
	platform := productionPlatform()
	if strings.TrimSpace(platform.System()) == "" {
		t.Error("platform.system 不该是空串")
	}
	if strings.TrimSpace(platform.Machine()) == "" {
		t.Error("platform.machine 不该是空串")
	}
	if platform.PythonVersion() != "" {
		t.Error("Go 引擎没有解释器：python_version 应当如实空串（登记在案的有意差异）")
	}
	if release := platform.Release(); release != "" && !strings.ContainsAny(release, "0123456789") {
		t.Errorf("platform.release 若非空应当含数字，实际 %q", release)
	}
}
