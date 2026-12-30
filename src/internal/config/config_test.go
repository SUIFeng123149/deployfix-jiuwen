package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/config"
)

// 文件级语义（金标只覆盖文本级操作）：幂等、备份只留最早一份、缺文件自动生成、深合并。
func TestEnsureUserConfigIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")

	if _, err := config.EnsureUserConfig(path); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != config.DefaultConfigTOML() {
		t.Fatal("首次生成的内容不是默认模板")
	}

	// 用户改了它 → 再 ensure 必须**一字不动**
	edited := strings.Replace(string(first), "timeout_s = 240", "timeout_s = 999", 1)
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := config.EnsureUserConfig(path); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(path)
	if string(again) != edited {
		t.Fatal("ensure 覆盖了已有配置（必须幂等）")
	}
}

func TestWriteDefaultConfigRespectsForce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if _, err := config.WriteDefaultConfig(path, false); err != nil {
		t.Fatal(err)
	}
	if _, err := config.WriteDefaultConfig(path, false); err == nil {
		t.Fatal("已存在且未 force 时必须报错")
	} else if !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("报错文案不对：%v", err)
	}
	if err := os.WriteFile(path, []byte("[llm]\ntimeout_s = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := config.WriteDefaultConfig(path, true); err != nil {
		t.Fatalf("force 必须能覆盖：%v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != config.DefaultConfigTOML() {
		t.Fatal("force 之后不是默认模板")
	}
}

func TestLoadConfigDeepMergesUserOverDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[agent]\nlog_tail_lines = 111\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	agent, _ := cfg["agent"].(map[string]any)
	if got := agent["log_tail_lines"]; got != int64(111) {
		t.Fatalf("用户值没生效：%v（%T）", got, got)
	}
	// 同段里没写的键仍来自默认值（深合并到同一段）
	if got := agent["budget_tokens"]; got != int64(0) {
		t.Fatalf("同段默认值丢了：budget_tokens=%v", got)
	}
	if got := agent["stream_llm"]; got != false {
		t.Fatalf("同段默认值丢了：stream_llm=%v", got)
	}
	// 顶层其它段也在
	if _, ok := cfg["approval"]; !ok {
		t.Fatal("其它默认段丢了")
	}
	// llm.providers（数组表）也在
	llm, _ := cfg["llm"].(map[string]any)
	if _, ok := llm["providers"]; !ok {
		t.Fatal("llm.providers 丢了（数组表没解析出来）")
	}
}

func TestRemovedLimitsAreIgnoredWhenParsingConfig(t *testing.T) {
	parsed, err := config.ParseTOML("[agent]\nmax_iterations = 30\n\n[approval]\ntimeout_s = 300\n", "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, present := parsed["agent"].(map[string]any)["max_iterations"]; present {
		t.Error("ParseTOML 不应保留旧轮次上限")
	}
	if _, present := parsed["approval"].(map[string]any)["timeout_s"]; present {
		t.Error("ParseTOML 不应保留旧审批超时")
	}
}

func TestLegacyRoundLimitsAreIgnored(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	legacy := "[agent]\nmax_iterations = 30\ncontinuation_rounds = 30\nmax_continuations = 3\n\n[approval]\ntimeout_s = 300\n"
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	section, _ := cfg["agent"].(map[string]any)
	for _, key := range []string{"max_iterations", "continuation_rounds", "max_continuations"} {
		if _, present := section[key]; present {
			t.Errorf("旧轮次限制不应进入配置：%s", key)
		}
	}
	approval, _ := cfg["approval"].(map[string]any)
	if _, present := approval["timeout_s"]; present {
		t.Error("旧审批超时不应进入配置：approval.timeout_s")
	}
	if got := section["log_tail_lines"]; got != int64(30) {
		t.Errorf("其他默认项应保留，log_tail_lines=%v", got)
	}
}

func TestLoadConfigMissingFileIsPureDefaults(t *testing.T) {
	cfg, err := config.LoadConfig(filepath.Join(t.TempDir(), "nope.toml"))
	if err != nil {
		t.Fatal(err)
	}
	agent, _ := cfg["agent"].(map[string]any)
	if got := agent["log_tail_lines"]; got != int64(30) {
		t.Fatalf("缺文件应当回默认值，拿到 log_tail_lines=%v", got)
	}
}

func TestLoadConfigBadTOMLRaisesConfigError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[llm\ntimeout_s = "), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := config.LoadConfig(path); err == nil {
		t.Fatal("坏 TOML 必须报错")
	} else if _, ok := err.(*config.ConfigError); !ok {
		t.Fatalf("错误类型应为 *config.ConfigError，拿到 %T", err)
	}
}

func TestSetConfigValueCreatesMissingFileAndBacksUpOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")

	// 文件不存在 → 先按默认模板生成，再改（v0.56.16 的行为）
	ok, err := config.SetConfigValue("llm", "timeout_s", 300, path)
	if err != nil || !ok {
		t.Fatalf("改配置失败：ok=%v err=%v", ok, err)
	}
	first, _ := os.ReadFile(path)
	if !strings.Contains(string(first), "timeout_s = 300") {
		t.Fatal("值没写进去")
	}
	backup := path + ".bak"
	backupOne, err := os.ReadFile(backup)
	if err != nil {
		t.Fatal("应当生成 .bak")
	}

	// 第二次改：.bak 必须还是**第一版**（只留最早那份）
	if _, err := config.SetConfigValue("llm", "timeout_s", 400, path); err != nil {
		t.Fatal(err)
	}
	backupTwo, _ := os.ReadFile(backup)
	if string(backupOne) != string(backupTwo) {
		t.Fatal(".bak 被覆盖了（必须只留最早一份）")
	}
	after, _ := os.ReadFile(path)
	if !strings.Contains(string(after), "timeout_s = 400") {
		t.Fatal("第二次改没生效")
	}
	// 幂等：同值再写不算改动、不再备份
	changed, err := config.SetConfigValue("llm", "timeout_s", 400, path)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Fatal("同值写入应报告无改动")
	}
}
