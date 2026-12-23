package cli_test

// 第十一批 · H 轨：`gc` / `diag` / `tools install` / `tools remove` 四条命令体的判据。

import (
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/cli"
	"deployfix/src/internal/diag"
	"deployfix/src/internal/toolchain"
)

// ── `gc` ────────────────────────────────────────────────────────────────────

// gcFake 是一套可控的 `gc` 钩子（记下 `--kill-stale` 真的调了哪几个会话）。
type gcFake struct {
	toolsRemoved []string
	sessions     []string
	orphans      []string
	stale        map[string][]int
	killed       []string
	keep         int
	maxAge       int
}

func gcDeps(t *testing.T, fake *gcFake) cli.Deps {
	t.Helper()
	deps := systemForTest(t)
	deps.LoadConfig = func() (map[string]any, error) { return map[string]any{}, nil }
	deps.ToolsDir = func(map[string]any) string { return "/home/u/.deployfix/tools" }
	deps.GCToolsRemove = func() ([]string, error) { return fake.toolsRemoved, nil }
	deps.GCPruneSessions = func(keep int, maxAgeDays int) ([]string, error) {
		fake.keep, fake.maxAge = keep, maxAgeDays
		return fake.sessions, nil
	}
	deps.GCPruneOrphans = func() ([]string, error) { return fake.orphans, nil }
	deps.GCStalePIDs = func() (map[string][]int, error) { return fake.stale, nil }
	deps.GCKillPIDs = func(sessionID string, pids []int) map[int]bool {
		fake.killed = append(fake.killed, sessionID)
		out := map[int]bool{}
		for _, pid := range pids {
			out[pid] = true
		}
		return out
	}
	return deps
}

// TestGCEveryStageIsPrintedInOrder 五件事的**顺序**与三档文案（有/没有各一句）。
func TestGCEveryStageIsPrintedInOrder(t *testing.T) {
	fake := &gcFake{
		toolsRemoved: []string{"maven", "gradle"},
		sessions:     []string{"s-old"},
		orphans:      []string{"s-orphan"},
		stale:        map[string][]int{"s-1": {1234, 5678}},
	}
	deps := gcDeps(t, fake)
	code, out, _ := runCommandForTest(t, deps, "gc", "--tools", "--kill-stale", "--keep", "5",
		"--max-age", "7")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if fake.keep != 5 || fake.maxAge != 7 {
		t.Errorf("`--keep` / `--max-age` 没转发：%d / %d", fake.keep, fake.maxAge)
	}
	lines := []string{
		"✓ 已删除用户级工具链: maven, gradle（/home/u/.deployfix/tools）",
		"✓ 已回收 1 个过期会话: s-old",
		"✓ 已清理 1 个孤儿会话目录: s-orphan",
		"残留进程 s-1: [1234, 5678]",
		"  s-1: 1234:已退出/已终止，5678:已退出/已终止",
	}
	position := -1
	for _, want := range lines {
		index := strings.Index(out, want)
		if index < 0 {
			t.Fatalf("输出里没有 %q：\n%s", want, out)
		}
		if index < position {
			t.Errorf("%q 出现的位置比上一行还靠前（顺序是契约）：\n%s", want, out)
		}
		position = index
	}
}

// TestGCEmptyStagesUseTheDimWording 每条"没有"的那一档用的是暗色那句（不是静默跳过）。
func TestGCEmptyStagesUseTheDimWording(t *testing.T) {
	fake := &gcFake{}
	deps := gcDeps(t, fake)
	code, out, _ := runCommandForTest(t, deps, "gc", "--tools")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d", code)
	}
	for _, want := range []string{
		"无用户级工具链安装（/home/u/.deployfix/tools）",
		"无可回收会话（运行中/未超期/在保留窗口内）",
		"无残留后台进程记录",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("输出里没有 %q：\n%s", want, out)
		}
	}
	if strings.Contains(out, "孤儿会话目录") {
		t.Errorf("孤儿目录为 0 时**不该**打那一行（参考实现只在有的时候打）：%q", out)
	}
	if len(fake.killed) != 0 {
		t.Errorf("没有残留进程时不该调 kill：%v", fake.killed)
	}
}

// TestGCStageErrorIsLoudAndStops 某一档失败 → 响亮 + 退出码 1（绝不继续往下打"看起来正常"的行）。
func TestGCStageErrorIsLoudAndStops(t *testing.T) {
	deps := gcDeps(t, &gcFake{})
	deps.GCPruneSessions = func(int, int) ([]string, error) {
		return nil, errors.New("开库失败: sessions.db 只读")
	}
	code, out, _ := runCommandForTest(t, deps, "gc")
	if code != cli.ExitBusiness || !strings.Contains(out, "开库失败") {
		t.Fatalf("退出码 %d、输出 %q", code, out)
	}
	if strings.Contains(out, "残留进程") {
		t.Errorf("前一步失败后不该继续往下走：%q", out)
	}
}

// ── `diag` ──────────────────────────────────────────────────────────────────

// TestDiagBundlesEvenWhenConfigIsBroken 配置坏了**仍然出包**（这一条最容易接错）。
func TestDiagBundlesEvenWhenConfigIsBroken(t *testing.T) {
	deps := systemForTest(t)
	deps.LoadConfig = func() (map[string]any, error) {
		return nil, errors.New("配置文件解析失败: config.toml — 坏行")
	}
	collected := diag.CollectOptions{}
	deps.DiagCollect = func(opts diag.CollectOptions) *diag.Bundle {
		collected = opts
		bundle := diag.NewBundle()
		bundle.AddText("capabilities.json", "{}")
		bundle.Skip("engine.log", "引擎日志不存在")
		return bundle
	}
	deps.DiagWrite = func(*diag.Bundle, string) (string, error) { return "/tmp/df-diag-x.zip", nil }

	code, out, _ := runCommandForTest(t, deps, "diag", "--out", "/tmp/out", "--selfcheck",
		"--sessions", "3", "--anonymize", "--log-tail", "1024")
	if code != cli.ExitOK {
		t.Fatalf("配置坏了也应当出包（退出码 0），实际 %d：%q", code, out)
	}
	if !strings.Contains(out, "配置有问题（仍会打包，便于排查）：配置文件解析失败") {
		t.Errorf("缺少那句「仍会打包」的提示：%q", out)
	}
	if !strings.Contains(out, "✓ 诊断包已生成：/tmp/df-diag-x.zip") {
		t.Errorf("缺少落盘那一行：%q", out)
	}
	if !strings.Contains(out, "缺席 engine.log：引擎日志不存在") {
		t.Errorf("缺席项没有逐条打出来：%q", out)
	}
	if !strings.Contains(out, "提示：包内配置与 token 已脱敏；对外分享可再加 --anonymize 抹掉用户名") {
		t.Errorf("缺少最后那句脱敏提示：%q", out)
	}
	if collected.WithSelfcheck != true || collected.Sessions != 3 || !collected.Anonymize ||
		collected.LogTailBytes != 1024 || collected.Config == nil {
		t.Errorf("flag 没转发对：%+v", collected)
	}
}

// TestDiagMissingItemsAreCappedAtSix 缺席项**最多 6 条**（参考实现 `bundle.missing[:6]`）。
func TestDiagMissingItemsAreCappedAtSix(t *testing.T) {
	deps := systemForTest(t)
	deps.DiagCollect = func(diag.CollectOptions) *diag.Bundle {
		bundle := diag.NewBundle()
		for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
			bundle.Skip(name, "没有")
		}
		return bundle
	}
	deps.DiagWrite = func(*diag.Bundle, string) (string, error) { return "/tmp/x.zip", nil }
	code, out, _ := runCommandForTest(t, deps, "diag")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d", code)
	}
	if got := strings.Count(out, "· 缺席"); got != 6 {
		t.Errorf("缺席项应当截到 6 条，实际 %d 条：\n%s", got, out)
	}
}

// TestDiagWriteFailureIsLoud 落盘失败 → 响亮 + 1（不许回一个不存在的路径）。
func TestDiagWriteFailureIsLoud(t *testing.T) {
	deps := systemForTest(t)
	deps.DiagCollect = func(diag.CollectOptions) *diag.Bundle { return diag.NewBundle() }
	deps.DiagWrite = func(*diag.Bundle, string) (string, error) {
		return "", errors.New("写盘未执行（闸门未开：DEPLOYFIX_DIAG_ALLOW_WRITE=1）")
	}
	code, out, _ := runCommandForTest(t, deps, "diag")
	if code != cli.ExitBusiness || !strings.Contains(out, "闸门未开：DEPLOYFIX_DIAG_ALLOW_WRITE=1") {
		t.Fatalf("退出码 %d、输出 %q", code, out)
	}
}

// ── `tools install` / `tools remove` ────────────────────────────────────────

func toolsDeps(t *testing.T, spec *toolchain.Spec, versions []string) (cli.Deps, *[]string) {
	t.Helper()
	installed := &[]string{}
	deps := systemForTest(t)
	deps.LoadConfig = func() (map[string]any, error) { return map[string]any{}, nil }
	deps.ToolSpec = func(key string) (*toolchain.Spec, bool) {
		if key != spec.Key {
			return nil, false
		}
		return spec, true
	}
	// 表里有什么就说什么（v0.56.171）：这里故意给一份**多出 rust** 的键序，
	// 证明那句话是现取的，不是又抄了一遍。
	deps.ToolKeys = func() []string { return []string{"maven", "gradle", "java", "rust"} }
	deps.ToolVersions = func(*toolchain.Spec) []string { return versions }
	deps.ToolInstall = func(_ *toolchain.Spec, config map[string]any,
		opts toolchain.InstallOptions) (string, error) {
		section, _ := config["toolchain"].(map[string]any)
		*installed = append(*installed, "version="+opts.Version+" offline="+
			valueText(section["offline_dir"])+" java="+valueText(section["java_version"]))
		return "/home/u/.deployfix/tools/" + spec.Key, nil
	}
	deps.ToolRemove = func(key string, _ map[string]any) (bool, error) {
		return key == spec.Key, nil
	}
	return deps, installed
}

func valueText(value any) string {
	if value == nil {
		return "<nil>"
	}
	return value.(string)
}

// TestToolsInstallUnknownKeyFailsFirst ① 未知 key → 红字 + 退出码 1（**不进**安装那条路）。
func TestToolsInstallUnknownKeyFailsFirst(t *testing.T) {
	spec := &toolchain.Spec{Key: "maven", Title: "Apache Maven", Version: "3.9.9"}
	deps, installed := toolsDeps(t, spec, nil)
	code, out, _ := runCommandForTest(t, deps, "tools", "install", "nope")
	if code != cli.ExitBusiness {
		t.Fatalf("退出码 %d（期望 1）", code)
	}
	if !strings.Contains(out, "未知工具链: nope（可用：maven / gradle / java / rust）") {
		t.Errorf("可用清单必须来自表（现在表里有 rust）：%q", out)
	}
	if len(*installed) != 0 {
		t.Error("未知 key 不该走到安装")
	}
}

// TestToolsInstallMultiVersionAdviceAndRejectsUnknownVersion ② 多版本提示两行；③ 版本不支持 → 1。
func TestToolsInstallMultiVersionAdviceAndRejectsUnknownVersion(t *testing.T) {
	spec := &toolchain.Spec{Key: "java", Title: "Eclipse Temurin JDK", Version: "17"}
	deps, installed := toolsDeps(t, spec, []string{"8", "11", "17", "21"})

	// ② **不带 `--version`** 才有多版本提示（参考实现那两行的条件是 `versions and not version`）。
	code, out, _ := runCommandForTest(t, deps, "tools", "install", "java", "--offline-dir",
		"/tmp/offline")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	for _, want := range []string{
		"Eclipse Temurin JDK 支持多个版本：8、11、17、21",
		"不带 --version 将安装默认版本 17；要指定请用 `--version <版本>`",
		"✓ Eclipse Temurin JDK 17 → /home/u/.deployfix/tools/java",
		"DeployFix 派发的命令已自动把它加到 PATH；你的 shell 不受影响",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("输出里没有 %q：\n%s", want, out)
		}
	}
	// 参考实现是**就地改内存里的 config**（`offline_dir` / `java_version`）。
	if len(*installed) != 1 || (*installed)[0] != "version= offline=/tmp/offline java=<nil>" {
		t.Errorf("config 的那处就地改没生效：%v", *installed)
	}

	// 指定版本时**不再**打那两行提示，且把 `java_version` 也写进配置。
	code, out, _ = runCommandForTest(t, deps, "tools", "install", "java", "--version", "17")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if strings.Contains(out, "支持多个版本") {
		t.Errorf("给了 `--version` 就不该再打多版本提示：%q", out)
	}
	if len(*installed) != 2 || (*installed)[1] != "version=17 offline=<nil> java=17" {
		t.Errorf("`java_version` 没写进配置：%v", *installed)
	}

	// ③ 给了不支持的版本 → 红字 + 退出码 1（**不进**安装）。
	code, out, _ = runCommandForTest(t, deps, "tools", "install", "java", "--version", "9")
	if code != cli.ExitBusiness {
		t.Fatalf("不支持的版本应当退出码 1，实际 %d", code)
	}
	if !strings.Contains(out, "Eclipse Temurin JDK 不支持版本 9（可用：8、11、17、21）") {
		t.Errorf("缺少不支持版本那句原话：%q", out)
	}
	if len(*installed) != 2 {
		t.Errorf("不支持的版本不该走到安装：%v", *installed)
	}
}

// TestToolsRemoveWording ④ remove 的两档文案（**不带 key**，与参考实现逐字一致）。
func TestToolsRemoveWording(t *testing.T) {
	spec := &toolchain.Spec{Key: "maven", Title: "Apache Maven", Version: "3.9.9"}
	deps, _ := toolsDeps(t, spec, nil)
	code, out, _ := runCommandForTest(t, deps, "tools", "remove", "maven")
	if code != cli.ExitOK || !strings.Contains(out, "✓ 已删除") {
		t.Fatalf("命中那一档：code=%d %q", code, out)
	}
	code, out, _ = runCommandForTest(t, deps, "tools", "remove", "gradle")
	if code != cli.ExitOK || !strings.Contains(out, "没有可删除的安装") {
		t.Fatalf("未命中那一档：code=%d %q", code, out)
	}
}
