package main

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"

	"deployfix/src/internal/install"
	"deployfix/src/internal/ui"
)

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
