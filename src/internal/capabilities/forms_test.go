package capabilities_test

import (
	"testing"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/pyjson"
)

// 形态探测面的单测（`_forms`）：键序 + 三条最容易写错的判据。
//
// 金标已经把 18 条用例冻住了（`testdata/golden/capabilities/` 的 `forms_cases`），这里补的是
// 金标**看不见**的两件事：字段顺序（`CanonicalString` 会排序，§10.4 第 49 条）与
// "工具链行不是 dict" 那条登记在案的有意差异。

func stubFormsDeps() capabilities.HostDeps {
	return capabilities.HostDeps{
		Which: func(name string) string { return "" },
		FS:    noopFS{},
		Platform: capabilities.PlatformDeps{
			System:        func() string { return "Linux" },
			Machine:       func() string { return "x86_64" },
			Release:       func() string { return "6.8.0" },
			PythonVersion: func() string { return "3.11.9" },
			MacVer:        func() string { return "10.15.7" },
			Win32Ver:      func() []string { return []string{"10", "10.0.19045"} },
		},
		Environ: map[string]string{},
	}
}

// 键序 = 参考实现 dict 字面量的顺序（= 常量 `FORM_KEYS`）：compose / dockerfile / local /
// script / systemd / helm / k8s —— 它原样进 `/api/v1/capabilities` 的 `forms` 字段。
func TestFormsKeepsKeyOrder(t *testing.T) {
	forms := capabilities.Forms(stubFormsDeps(), map[string]any{}, "linux", false,
		map[string]any{"daemon": true}, true, map[string]any{}, map[string]any{})
	compareFieldOrder(t, "forms", fieldKeys(forms),
		[]string{"compose", "dockerfile", "local", "script", "systemd", "helm", "k8s"})
}

// "工具链可用不可用"的判据是 `kind != "none"`：**缺 kind 字段**（`None != "none"`）与
// `null` 都算可用（金标 `forms_toolchain_kind_null_counts_usable` 钉住 `null` 这一条）。
func TestFormsToolchainKindRule(t *testing.T) {
	deps := stubFormsDeps()
	localOf := func(toolchains any) bool {
		forms := capabilities.Forms(deps, map[string]any{}, "linux", false,
			map[string]any{"daemon": false}, false, map[string]any{}, toolchains)
		value, _ := forms.Get("local")
		return value == true
	}
	if !localOf(map[string]any{"maven": map[string]any{}}) {
		t.Fatal("缺 kind 字段的行算可用（None != none），local 应当 true")
	}
	if localOf(map[string]any{"maven": map[string]any{"kind": "none"}}) {
		t.Fatal("全表 kind=none 时 local 必须 false")
	}
	if !localOf(map[string]any{"maven": map[string]any{"kind": "install"}}) {
		t.Fatal("kind=install 是可行动缺口，不该把 local 判成 false")
	}
	if localOf(map[string]any{}) {
		t.Fatal("空工具链表 → any(...) 为假 → local false")
	}
}

// **登记在案的有意差异**：参考实现遍历 `toolchains.values()` 时对非 dict 行直接抛
// AttributeError；Go 侧跳过该行（真装配下 `ToolchainRows` 交出来的每一行都是保序对象）。
func TestFormsSkipsNonTableToolchainRows(t *testing.T) {
	deps := stubFormsDeps()
	forms := capabilities.Forms(deps, map[string]any{}, "linux", false,
		map[string]any{"daemon": false}, false, map[string]any{},
		map[string]any{"maven": "oops", "gradle": map[string]any{"kind": "none"}})
	value, _ := forms.Get("local")
	if value != false {
		t.Fatalf("非表行应当被跳过（登记在案），剩下 gradle=none → local false，得到 %v", value)
	}
}

// 形态的其余判据（金标已覆盖，这里留一条"全就绪"的冒烟断言，便于读代码时确认语义）。
func TestFormsAllReady(t *testing.T) {
	forms := capabilities.Forms(stubFormsDeps(), map[string]any{}, "linux", false,
		map[string]any{"daemon": true}, true, map[string]any{"systemd": true},
		map[string]any{"maven": map[string]any{"kind": "host"}})
	got := pyjson.CanonicalString(forms)
	want := `{"compose":true,"dockerfile":true,"helm":false,"k8s":false,"local":true,` +
		`"script":true,"systemd":true}`
	if got != want {
		t.Fatalf("全就绪形态不对：\n  got  %s\n  want %s", got, want)
	}
}

// TestFormsWindowsNativeIsPlatformLocal 原生 Windows 也算 platformLocal（P1，审查 §7.1）。
//
// 判据两半（缺一不可）：
//
//	· 原生 Windows（is_wsl=false）且工具链可用 ⇒ local 真、script 真；
//	· 同样的 Windows 但 is_wsl=true ⇒ 仍按 WSL 口径（本来就是真，不能因为这次改动变出第二套）。
func TestFormsWindowsNativeIsPlatformLocal(t *testing.T) {
	deps := stubFormsDeps()
	toolchains := map[string]any{"maven": map[string]any{"kind": "host"}}
	formsOf := func(isWSL bool) (local, script bool) {
		forms := capabilities.Forms(deps, map[string]any{}, "windows", isWSL,
			map[string]any{"daemon": false}, false, map[string]any{"windows_scm": true}, toolchains)
		localValue, _ := forms.Get("local")
		scriptValue, _ := forms.Get("script")
		localBool, _ := localValue.(bool)
		scriptBool, _ := scriptValue.(bool)
		return localBool, scriptBool
	}
	if local, script := formsOf(false); !local || !script {
		t.Fatalf("原生 Windows + 工具链可用：local/script 都应为 true，得到 local=%v script=%v", local, script)
	}
	if local, script := formsOf(true); !local || !script {
		t.Fatalf("Windows+WSL：local/script 都应为 true，得到 local=%v script=%v", local, script)
	}
	// 反证另一半：工具链全不可用时 local 仍假（platformLocal 不是唯一条件）。
	noneToolchains := map[string]any{"maven": map[string]any{"kind": "none"}}
	forms := capabilities.Forms(deps, map[string]any{}, "windows", false,
		map[string]any{"daemon": false}, false, map[string]any{}, noneToolchains)
	if value, _ := forms.Get("local"); value != false {
		t.Fatalf("工具链全不可用时 local 必须 false，得到 %v", value)
	}
	if value, _ := forms.Get("script"); value != true {
		t.Fatalf("script 与工具链无关，原生 Windows 应 true，得到 %v", value)
	}
}
