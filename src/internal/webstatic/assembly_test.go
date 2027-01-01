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

func systemOptions(gateEnv func(string) string) webstatic.SystemOptions {
	if gateEnv == nil {
		gateEnv = func(string) string { return "" }
	}
	return webstatic.SystemOptions{GateEnv: gateEnv}
}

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
	constants := webstatic.Constants()
	if got := golden.Str(constants, "INDEX_SHA256"); got != webstatic.IndexSHA256 {
		t.Errorf("Constants() 的 INDEX_SHA256=%q 与包常量 %q 不一致", got, webstatic.IndexSHA256)
	}
	if got := golden.Int(constants, "INDEX_BYTES"); got != webstatic.IndexBytes {
		t.Errorf("Constants() 的 INDEX_BYTES=%d 与包常量 %d 不一致", got, webstatic.IndexBytes)
	}
	if want := webstatic.EmbeddedRelDir + "/" + webstatic.IndexFileName; webstatic.SourceRelativePath != want {
		t.Errorf("SourceRelativePath=%q，应当是 %q（界面源 == 本包 go:embed 的那一份）",
			webstatic.SourceRelativePath, want)
	}
	if got := golden.Str(constants, "SOURCE_RELATIVE_PATH"); got != webstatic.SourceRelativePath {
		t.Errorf("Constants() 的 SOURCE_RELATIVE_PATH=%q 与包常量 %q 不一致", got, webstatic.SourceRelativePath)
	}
}

func TestLayerOwnsNoPrimitiveAndDeclaresNoGate(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(golden.Root(), "internal", "webstatic", "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("扫不到包源码：%v（%d 个文件）", err, len(files))
	}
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
