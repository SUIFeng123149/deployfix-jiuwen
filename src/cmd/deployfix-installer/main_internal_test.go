package main

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"

	"deployfix/src/internal/install"
	"deployfix/src/internal/ui"
)

// 五个新入口的共同契约：**闸门必须真的在起作用**（它们都是有意的"裸入口"：
// 不补缺省），而且**安全降级链真的接上了**（`ui.SafeWriter` 是唯一的出口）。
//
// 这里只钉本入口自己的那一行接线，不重复 `internal/install` 的命令体判据
// （那部分在 `internal/install/main_internal_test.go`）。

// 闸门全关时 `install` 必须响亮回错，rc≠0 —— 若哪天有人在入口里偷偷补了缺省，
// 这条会红（那正是"产品通路 vs 自动化通路"的分界）。
func TestInstallerEntryDoesNotOpenGates(t *testing.T) {
	deps := install.System(install.SystemOptions{GateEnv: func(string) string { return "" }})
	buffer := &bytes.Buffer{}
	code := install.RunEngineMain(deps,
		[]string{"install", "--bundle", t.TempDir(), "--root", t.TempDir()}, buffer)
	if code == 0 {
		t.Fatalf("闸门关着竟然装成功了：%q", buffer.String())
	}
	text := buffer.String()
	if !strings.Contains(text, "闸门未开") {
		t.Errorf("没有点名闸门：%q", text)
	}
}

// `ui.SafeWriter` 传进去之后，`✓` 这类符号在**目标编码打不出来**时
// 要被降级（走 `SymbolFallback` 的 ASCII 替代），而不是原样丢出去 ——
// 这是新入口唯一自己做的一层接线（其余都是转发给包内命令体）。
//
// 假件是一台"只认 ASCII"的终端（比真 GBK 更严）：`CanEncode` 对任何含非 ASCII
// 字符的串回 false。于是 `✓` 走符号表换成 `OK`，其余非 ASCII 逐码点降级成 `?`
// （与 `internal/ui` 自己那条三档降级链同一口径，这里只钉"入口把它接上了"）。
func TestSafeWriterDegradesSymbols(t *testing.T) {
	deps := ui.System(ui.SystemOptions{Stdout: &bytes.Buffer{}})
	asciiOnly := deps
	asciiOnly.TargetEncoding = func(string) string { return "ascii" }
	asciiOnly.CanEncode = func(text string, _ string) bool {
		for _, r := range text {
			if r > 0x7F {
				return false
			}
		}
		return true
	}
	buffer := &bytes.Buffer{}
	writer := ui.SafeWriter(asciiOnly, buffer)
	if _, err := writer.Write([]byte("✓ 发布 0.56.85\n")); err != nil {
		t.Fatalf("写入失败：%v", err)
	}
	text := buffer.String()
	if strings.Contains(text, "✓") {
		t.Errorf("符号没被降级：%q", text)
	}
	if !strings.HasPrefix(text, "OK ") {
		t.Errorf("符号没有换成 SymbolFallback 里的 ASCII 替代：%q", text)
	}
	if !strings.Contains(text, "0.56.85") {
		t.Errorf("ASCII 正文被改坏了：%q", text)
	}
}

// 同一段文字在 **UTF-8** 目标下必须**逐字节不变**（降级只在目标编码表示不了时发生）。
func TestSafeWriterPassesUTF8Through(t *testing.T) {
	deps := ui.System(ui.SystemOptions{Stdout: &bytes.Buffer{}})
	asUTF8 := deps
	asUTF8.TargetEncoding = func(string) string { return "utf-8" }
	asUTF8.CanEncode = func(text string, _ string) bool { return utf8.ValidString(text) }
	buffer := &bytes.Buffer{}
	writer := ui.SafeWriter(asUTF8, buffer)
	const line = "✓ 发布 0.56.85 ｜ 完成\n"
	if _, err := writer.Write([]byte(line)); err != nil {
		t.Fatalf("写入失败：%v", err)
	}
	if buffer.String() != line {
		t.Errorf("UTF-8 下被改动：%q → %q", line, buffer.String())
	}
}
