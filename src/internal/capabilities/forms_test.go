package capabilities_test

import (
	"testing"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/pyjson"
)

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

func TestFormsKeepsKeyOrder(t *testing.T) {
	forms := capabilities.Forms(stubFormsDeps(), map[string]any{}, "linux", false,
		map[string]any{"daemon": true}, true, map[string]any{}, map[string]any{})
	compareFieldOrder(t, "forms", fieldKeys(forms),
		[]string{"compose", "dockerfile", "local", "script", "systemd", "helm", "k8s"})
}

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
