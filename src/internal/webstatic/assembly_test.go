package webstatic_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/engine"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/toolchain"
	"deployfix/src/internal/webstatic"
)

// 装配守卫（每个新包两条，逐项点名）——
// 一个注入点没接上就是**假判据**（缺一个原语 = 那一步悄悄不做，而调用方以为做了），
// 所以这里既钉"全接上"，也钉"少一个必须点名 panic"。
//
// 清单必须与 `webstatic.InjectionPointCount()`（3）逐项对账 —— 对不上就说明漏了一个。

func systemOptions(gateEnv func(string) string) webstatic.SystemOptions {
	if gateEnv == nil {
		gateEnv = func(string) string { return "" }
	}
	return webstatic.SystemOptions{GateEnv: gateEnv}
}

// TestSystemHasEveryInjectionPoint 生产装配逐项非 nil。
func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := webstatic.System(systemOptions(nil))
	checks := []struct {
		name  string
		value any
	}{
		{"GateEnv", system.GateEnv},
		{"Index", system.Index},
		{"Favicon", system.Favicon},
		{"Stat", system.Stat},
	}
	if len(checks) != webstatic.InjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), webstatic.InjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
	// 生产装配的两条缝必须打到**真实现**上（`go:embed` 那一份），不是空壳。
	if dirOK, fileOK := system.Stat(); !dirOK || !fileOK {
		t.Errorf("生产 Stat 说副本不在：dirOK=%v fileOK=%v", dirOK, fileOK)
	}
	data, err := system.Index()
	if err != nil {
		t.Fatalf("生产 Index 读不到嵌入的首页：%v", err)
	}
	if len(data) != webstatic.IndexBytes {
		t.Errorf("嵌入的首页字节数 %d，常量表说 %d", len(data), webstatic.IndexBytes)
	}
}

// TestRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
//
// **值类型装箱进 `any` 之后不等于 nil** —— 所以这里必须在 `Deps` 上直接置 nil 再判，
// 不能走 `any` 中转（中转过的 nil 判不出来，这条守卫会退化成永远绿的摆设）。
func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := webstatic.System(systemOptions(nil))
	drops := []struct {
		name string
		drop func(d *webstatic.Deps)
	}{
		{"GateEnv", func(d *webstatic.Deps) { d.GateEnv = nil }},
		{"Index", func(d *webstatic.Deps) { d.Index = nil }},
		{"Favicon", func(d *webstatic.Deps) { d.Favicon = nil }},
		{"Stat", func(d *webstatic.Deps) { d.Stat = nil }},
	}
	if len(drops) != webstatic.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), webstatic.InjectionPointCount())
	}
	for _, drop := range drops {
		func() {
			broken := base
			drop.drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("drop %s 之后 Require() 没有 panic（= 假判据的入口）", drop.name)
					return
				}
				message := ""
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message, _ = recovered.(string)
				}
				if !strings.Contains(message, drop.name) {
					t.Errorf("drop %s 的 panic 没有点名它：%s", drop.name, message)
				}
			}()
			broken.Require()
		}()
	}
}

// TestSystemPanicsWhenEmbeddedCopyIsMissing 副本不在 = **构建缺陷** ⇒ 装配期当场响亮。
//
// 为什么单独钉一条：这条路径对应的用户可见形状正是本轮要根除的那个"**白屏**"——
// 引擎起来了、`/` 却什么都没有。它绝不许静默通过（§10.4 第 75 条）。
func TestSystemPanicsWhenEmbeddedCopyIsMissing(t *testing.T) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("副本不在时 System 必须 panic")
		}
		message, _ := recovered.(string)
		if err, ok := recovered.(error); ok {
			message = err.Error()
		}
		if !strings.Contains(message, webstatic.IndexFileName) {
			t.Errorf("panic 没有点名缺的那个文件：%s", message)
		}
	}()
	webstatic.System(webstatic.SystemOptions{
		GateEnv: func(string) string { return "" },
		Stat:    func() (bool, bool) { return true, false },
	})
}

// TestEmbeddedIndexMatchesConstants 首页副本的 sha256 / 字节数必须与常量表一致。
//
// **这是"副本被改了一个字节必须变红"的那一条**：常量表写死在 `constants.go`，
// 副本在 `static/index.html` —— 两侧任一改动都对不上（§10.4 第 47 条同族：
// 运行时算出来的摘要永远自洽，只有写死的那一份才拦得住漂移）。
func TestEmbeddedIndexMatchesConstants(t *testing.T) {
	system := webstatic.System(systemOptions(nil))
	data, err := system.Index()
	if err != nil {
		t.Fatalf("读嵌入的首页失败：%v", err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != webstatic.IndexSHA256 {
		t.Errorf("嵌入副本的 sha256 与常量表不一致：\n  copy: %s\n  表 : %s", got, webstatic.IndexSHA256)
	}
	if len(data) != webstatic.IndexBytes {
		t.Errorf("嵌入副本的字节数 %d ≠ 常量表 %d", len(data), webstatic.IndexBytes)
	}
	// 常量表本身也必须与 `expected.json` 的 `constants` 用例对得上（那一条由金标重放验，
	// 这里只把"两个数"独立地再算一遍，让失败信息能指向"是副本漂了还是表漂了"）。
	constants := webstatic.Constants()
	if got := golden.Str(constants, "INDEX_SHA256"); got != webstatic.IndexSHA256 {
		t.Errorf("Constants() 的 INDEX_SHA256=%q 与包常量 %q 不一致", got, webstatic.IndexSHA256)
	}
	if got := golden.Int(constants, "INDEX_BYTES"); got != webstatic.IndexBytes {
		t.Errorf("Constants() 的 INDEX_BYTES=%d 与包常量 %d 不一致", got, webstatic.IndexBytes)
	}
	// v0.56.56 换锚之后，"源"不再是一句声明，而是一条**结构不变式**：
	// `SourceRelativePath` 必须恰好等于"嵌入目录 + 首页文件名"（= 我们真正 serve 的那一份）。
	// 断言它的意义：① 挡住"换锚只改了一半"（例如只改常量表没改这里）；② 让
	// `regen.py` 能**从这一份**读页面字节（它拿的就是这个常量）。
	if want := webstatic.EmbeddedRelDir + "/" + webstatic.IndexFileName; webstatic.SourceRelativePath != want {
		t.Errorf("SourceRelativePath=%q，应当是 %q（界面源 == 本包 go:embed 的那一份）",
			webstatic.SourceRelativePath, want)
	}
	if got := golden.Str(constants, "SOURCE_RELATIVE_PATH"); got != webstatic.SourceRelativePath {
		t.Errorf("Constants() 的 SOURCE_RELATIVE_PATH=%q 与包常量 %q 不一致", got, webstatic.SourceRelativePath)
	}
}

// ── 原语 / 闸门：本层一个都没有（§10.4 第 176 / 193 条）─────────────────────

// TestLayerOwnsNoPrimitiveAndDeclaresNoGate 本层没有危险原语 ⇒ 结构上不许碰机器、不许造闸门。
//
// 判据（源码级，可复算）：
//
//   - 包内**一个非测试源文件都不许 import** `os` / `os/exec` / `net` / `syscall` /
//     `path/filepath` / `io/ioutil` / `database/sql`（连 `os` 都不 import ⇒ 读盘 / 读环境 /
//     写盘在结构上不可能）；
//   - 任何一行 `DEPLOYFIX_` **只许出现在注释里**（造闸门的手法是加一个字符串常量，
//     只要它出现在非注释行上，这条守卫立刻红）；
//   - `time.Now(` 一次都不许出现（零值 `time.Time{}` 不是读时钟）。
func TestLayerOwnsNoPrimitiveAndDeclaresNoGate(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(golden.Root(), "internal", "webstatic", "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("扫不到包源码：%v（%d 个文件）", err, len(files))
	}
	// 允许 import 的只有：bytes / embed / fmt / io/fs / net/http / strings / time / pyjson。
	// 下面这两张表扫的是**非注释行**（整个文件扫会被正经的注释误伤）。
	forbiddenImports := []string{`"os"`, `"os/exec"`, `"net"`, `"syscall"`,
		`"path/filepath"`, `"io/ioutil"`, `"database/sql"`}
	forbiddenTokens := []string{"os.", "ioutil.", "filepath.", "exec.", "net.", "syscall.",
		"time.Now(", "time.Sleep(", "DEPLOYFIX_"}
	scanned := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("读 %s：%v", path, err)
		}
		scanned++
		for number, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			for _, token := range append(append([]string{}, forbiddenImports...),
				forbiddenTokens...) {
				if strings.Contains(line, token) {
					t.Errorf("%s:%d 出现了 %q（本层没有危险原语 ⇒ 不许碰机器、不许造闸门）：%s",
						filepath.Base(path), number+1, token, strings.TrimSpace(line))
				}
			}
		}
	}
	if scanned < 2 {
		t.Fatalf("只扫到 %d 个非测试源文件（包形状变了？）", scanned)
	}
}

// TestGateEnvIsForwardedNotInvented 闸门读取只**转发**，本层不判、不伪造开值。
//
// 本层**不新增**闸门（没有原语可挂），所以这里只钉两件事：
// ① 转发入口缺了/关着不会把装配搞坏；② 全空环境下读到的一定是空串（不许自己回 "1"）。
// "关着时零落痕"这条判据属于**各有原语的层**（`internal/engine` / `internal/intake` …），
// 不在本层重复一遍（§10.4 第 176 条：按**层**数原语）。
func TestGateEnvIsForwardedNotInvented(t *testing.T) {
	env := map[string]string{engine.EnvAllowNetwork: "1"}
	deps := webstatic.System(systemOptions(func(key string) string { return env[key] }))
	for _, name := range []string{
		engine.EnvAllowSubprocess,
		engine.EnvAllowNetwork,
		engine.EnvAllowWrite,
		capabilities.EnvAllowContainer,
		capabilities.EnvAllowLocalHTTP,
		toolchain.EnvAllowProbe,
		intake.EnvAllowSubprocess,
	} {
		if !strings.HasPrefix(name, "DEPLOYFIX_") || !strings.Contains(name, "_ALLOW_") {
			t.Errorf("闸门名不属于家族（DEPLOYFIX_*_ALLOW_*）：%q", name)
		}
		want := env[name]
		if got := deps.GateEnv(name); got != want {
			t.Errorf("GateEnv(%q) 没有原样转发：got %q want %q", name, got, want)
		}
		if strings.Contains(name, "WEBSTATIC") {
			t.Errorf("本层不许有自己的闸门：%q", name)
		}
	}
}
