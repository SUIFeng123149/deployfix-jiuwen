package engine_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/engine"
)

// TestExplicitPortBusyMessageAlsoNamesTheReservedRange 显式指定端口被占时，报错同样要说清
// 「可能是系统保留」—— 这是最容易误导人的一条：用户按提示换 `--port`，如果新端口也落在
// 排除段里，看到的是同一句「已被占用」，而 `ss`/`netstat` 一个进程都查不到。
//
// 首句（`端口 8988 已被占用（host=…）`）逐字不动，解释只能追加。
func TestExplicitPortBusyMessageAlsoNamesTheReservedRange(t *testing.T) {
	engine.ResetSentinels()
	home := t.TempDir()
	system := engine.System(engine.SystemOptions{
		Version: "0.56.131",
		GateEnv: func(string) string { return "" },
		AppDir:  func() string { return home },
	})
	// 8988 是「默认端口 ⇒ 自动顺延」那一支，走不到显式分支；显式分支要一个**别的**端口。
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

// TestAllPortsBusyMessageNamesTheReservedRange 全被占用时的报错必须**同时**说清两件事：
// 「确实占了」与「也可能是系统保留」—— 后者在 Windows 上是常态（TCP 排除段），
// 而旧文案只给了前一种解释，用户照着 `ss -tlnp | grep 8988` 一个进程都查不到。
//
// 首句（`端口 8988-8998 全部被占用`）**逐字不许动**：`acceptance/33` 与
// `assembly_test.go` 都按它断言「走的是真实分支，不是凭空成功」。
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

// TestPortBusyMessageSaysConfirmedWhenTheSystemRefuses 2026-10-24（v0.56.133）：v0.56.131 只能
// 说「**多半**是系统保留」。现在 `PortDenied` 会把 bind 的错误码当成证据 —— 一旦问出来
// 是系统拒绝的，文案就不该再含糊其辞，而要明说「不是有人占用」。
//
// 判据两半：确认版必须出现「刚刚又绑了一次」「不是有人占用」；两版都必须保留冻结首句
// 与 `--port 19188` 这条出路 —— 用户照着做的那一句永远在。
func TestPortBusyMessageSaysConfirmedWhenTheSystemRefuses(t *testing.T) {
	home := t.TempDir()
	system := engine.System(engine.SystemOptions{
		Version: "0.56.133",
		GateEnv: func(string) string { return "" },
		AppDir:  func() string { return home },
	})
	// 闸门关着 ⇒ PortFree 恒 false（真实分支），再把「问出来是系统拒绝」这一半预置成 true。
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
