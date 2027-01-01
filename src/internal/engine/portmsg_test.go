package engine_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/engine"
)

func TestExplicitPortBusyMessageAlsoNamesTheReservedRange(t *testing.T) {
	engine.ResetSentinels()
	home := t.TempDir()
	system := engine.System(engine.SystemOptions{
		Version: "0.56.131",
		GateEnv: func(string) string { return "" },
		AppDir:  func() string { return home },
	})
	port, err := system.PickPort("127.0.0.1", 19188, map[string]any{"home": home})
	if err == nil {
		t.Fatalf("显式端口闸门关着时不该放行（选到了 %d）", port)
	}
	message := err.Error()
	for _, want := range []string{
		"端口 19188 已被占用（host=127.0.0.1）",
		"系统把这段端口保留起来了",
		"netsh interface ipv4 show excludedportrange",
		"--port 19188",
	} {
		if !strings.Contains(message, want) {
			t.Errorf("报错里缺 %q：\n%s", want, message)
		}
	}
	if strings.Contains(message, "%!") {
		t.Errorf("模板参数对不上（出现了 fmt 的 %%! 记号）：%s", message)
	}
}

func TestAllPortsBusyMessageNamesTheReservedRange(t *testing.T) {
	engine.ResetSentinels()
	home := t.TempDir()
	system := engine.System(engine.SystemOptions{
		Version: "0.56.122",
		GateEnv: func(string) string { return "" },
		AppDir:  func() string { return home },
	})
	port, err := system.PickPort("127.0.0.1", 0, map[string]any{"home": home})
	if err == nil {
		t.Fatalf("端口闸门关着时不该选出端口（选到了 %d）", port)
	}
	message := err.Error()
	for _, want := range []string{
		"8988-8998 全部被占用",
		"系统把这段端口保留起来了",
		"netsh interface ipv4 show excludedportrange",
		"--port 19188",
	} {
		if !strings.Contains(message, want) {
			t.Errorf("报错里缺 %q：\n%s", want, message)
		}
	}
	if strings.Contains(message, "%!") {
		t.Errorf("模板参数对不上（出现了 fmt 的 %%! 记号）：%s", message)
	}
}

func TestPortBusyMessageSaysConfirmedWhenTheSystemRefuses(t *testing.T) {
	home := t.TempDir()
	system := engine.System(engine.SystemOptions{
		Version: "0.56.133",
		GateEnv: func(string) string { return "" },
		AppDir:  func() string { return home },
	})
	system.PortDenied = func(string, int) bool { return true }
	port, err := system.PickPort("127.0.0.1", 19188, map[string]any{"home": home})
	if err == nil {
		t.Fatalf("显式端口闸门关着时不该放行（选到了 %d）", port)
	}
	message := err.Error()
	for _, want := range []string{
		"端口 19188 已被占用（host=127.0.0.1）",
		"刚刚又绑了一次",
		"不是有人占用",
		"netsh interface ipv4 show excludedportrange",
		"--port 19188",
	} {
		if !strings.Contains(message, want) {
			t.Errorf("确认版报错里缺 %q：\n%s", want, message)
		}
	}
	if strings.Contains(message, "多半是系统把这段端口保留起来了") {
		t.Errorf("已经问出来是系统拒绝的，就别再说「多半」：\n%s", message)
	}
	if strings.Contains(message, "%!") {
		t.Errorf("模板参数对不上（出现了 fmt 的 %%! 记号）：%s", message)
	}
}

// TestAllPortsBusyMessageSaysConfirmedWhenTheSystemRefuses 同上，全被占用那一支。
func TestAllPortsBusyMessageSaysConfirmedWhenTheSystemRefuses(t *testing.T) {
	home := t.TempDir()
	system := engine.System(engine.SystemOptions{
		Version: "0.56.133",
		GateEnv: func(string) string { return "" },
		AppDir:  func() string { return home },
	})
	system.PortDenied = func(string, int) bool { return true }
	port, err := system.PickPort("127.0.0.1", 0, map[string]any{"home": home})
	if err == nil {
		t.Fatalf("端口闸门关着时不该选出端口（选到了 %d）", port)
	}
	message := err.Error()
	for _, want := range []string{
		"8988-8998 全部被占用",
		"刚刚又绑了一次",
		"不是有人占用",
		"--port 19188",
	} {
		if !strings.Contains(message, want) {
			t.Errorf("确认版报错里缺 %q：\n%s", want, message)
		}
	}
}
