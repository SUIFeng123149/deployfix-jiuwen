package rollback_test

// M3 · D2 判据（装配层）：「未确认 ⇒ 不执行」在**真装配**上也成立，
// 以及「确认档真的会把事实收集起来交给判据层」。
//
// 为什么这一层还要一条判据：`agent` 那一层钉的是「给了 Confirm=false 就不跑」，
// 而这里钉的是 **生产装配传的到底是 true 还是 false** —— 接错一格，用户点了界面上的
// 「确认」也不会真下线资源（或者更糟：CLI 那条路悄悄变成了确认档）。
//
// 反证：把 `PerformConfirmed` 改成 `perform(..., false)` ⇒ 第一条用例红。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/rollback"
)

// confirmedFixture 造一个 systemd 形态的现场：工程里有一个 .service 单元，
// 会话里备份过一个文件。
func confirmedFixture(t *testing.T) (projectRoot string, sessionDir string) {
	t.Helper()
	projectRoot, sessionDir, _, _ = prepare(t)
	unit := filepath.Join(projectRoot, "deploy", "web.service")
	if err := os.MkdirAll(filepath.Dir(unit), 0o777); err != nil {
		t.Fatalf("建 deploy 目录失败：%v", err)
	}
	if err := os.WriteFile(unit, []byte("[Unit]\nDescription=web\n"), 0o644); err != nil {
		t.Fatalf("写单元文件失败：%v", err)
	}
	return projectRoot, sessionDir
}

// 未确认档（`Perform`）在 systemd 形态下**只给指引**：过程行里不出现要执行的命令。
func TestPerformStaysGuidanceOnlyForSystemd(t *testing.T) {
	projectRoot, sessionDir := confirmedFixture(t)
	lines, err := rollback.Perform(rollback.Options{Environ: gateEnv(true)},
		sessionDir, projectRoot, "systemd")
	if err != nil {
		t.Fatalf("Perform 出错：%v", err)
	}
	joined := strings.Join(lines, "\n")
	// ⚠ 判据看的是"有没有真跑"，不是"字符串里有没有 systemctl" —— 旧指引本身就写着
	// `systemctl stop <unit>`（那是给用户看的命令形状）。所以看的是过程行的**前缀**：
	// 真跑过才会有 "✓ " / "✗ " 开头的那一行。
	for _, line := range lines {
		if strings.HasPrefix(line, "✓ ") || strings.HasPrefix(line, "✗ ") {
			t.Fatalf("未确认档只给指引，不许真跑命令，实际有执行行：%q", line)
		}
	}
	if !strings.Contains(joined, "未自动下线") {
		t.Errorf("未确认档必须仍然是那句旧指引：\n%s", joined)
	}
}

// 确认档（`PerformConfirmed`）会**收集事实**并真的尝试下线 —— 本机没有那个单元，
// 所以结论是"失败"，但过程行里必须出现 `systemctl --user stop web.service`。
//
// ⚠ 这条用例**真起了一次子进程**（systemctl），所以在没有 systemctl 的机器上它返回 -1
// （找不到命令）—— 那同样会进"失败"那一行，判据照样成立（我们看的是**命令出现过**）。
func TestPerformConfirmedRunsTheOfflineCommands(t *testing.T) {
	projectRoot, sessionDir := confirmedFixture(t)
	lines, err := rollback.PerformConfirmed(rollback.Options{Environ: gateEnv(true)},
		sessionDir, projectRoot, "systemd")
	if err != nil {
		t.Fatalf("PerformConfirmed 出错：%v", err)
	}
	joined := strings.Join(lines, "\n")
	// 单元名是 `intake.FindSystemdUnits` 给的**词干**（`web.service` → `web`）；
	// systemd 自己会把 `web` 解析成 `web.service`，所以这里按词干断言。
	if !strings.Contains(joined, "systemctl --user stop web") {
		t.Fatalf("确认档必须把这次真跑的命令写进过程行（用户要能核对）：\n%s", joined)
	}
	executed := false
	for _, line := range lines {
		if strings.HasPrefix(line, "✓ ") || strings.HasPrefix(line, "✗ ") {
			executed = true
		}
	}
	if !executed {
		t.Fatalf("确认档必须真的执行过（有 ✓ / ✗ 行），否则「未确认不执行」就是假绿：\n%s", joined)
	}
}

// 确认档 + k8s：清单从工程里**静态**发现（零子进程），命令进过程行。
func TestPerformConfirmedFindsK8sManifests(t *testing.T) {
	projectRoot, sessionDir, _, _ := prepare(t)
	manifest := filepath.Join(projectRoot, "k8s", "deploy.yaml")
	if err := os.MkdirAll(filepath.Dir(manifest), 0o777); err != nil {
		t.Fatalf("建 k8s 目录失败：%v", err)
	}
	body := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n"
	if err := os.WriteFile(manifest, []byte(body), 0o644); err != nil {
		t.Fatalf("写清单失败：%v", err)
	}
	lines, err := rollback.PerformConfirmed(rollback.Options{Environ: gateEnv(true)},
		sessionDir, projectRoot, "k8s")
	if err != nil {
		t.Fatalf("PerformConfirmed 出错：%v", err)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "kubectl delete -f") || !strings.Contains(joined, "deploy.yaml") {
		t.Fatalf("确认档必须按静态发现的清单给 kubectl delete -f：\n%s", joined)
	}
}

// 确认档 + 事实空（工程里没有清单）⇒ 如实说「确认不了」，不编命令。
func TestPerformConfirmedWithoutFactsSaysItCannotTell(t *testing.T) {
	projectRoot, sessionDir, _, _ := prepare(t)
	lines, err := rollback.PerformConfirmed(rollback.Options{Environ: gateEnv(true)},
		sessionDir, projectRoot, "k8s")
	if err != nil {
		t.Fatalf("PerformConfirmed 出错：%v", err)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "确认不了") {
		t.Errorf("没有事实时必须如实说「确认不了」（三态纪律）：\n%s", joined)
	}
	// 旧指引里那句 "kubectl delete -f <清单>" 是给用户看的**命令形状**，不算"编了命令"；
	// 真正的判据是"有没有真跑"（✓ / ✗ 行）。
	for _, line := range lines {
		if strings.HasPrefix(line, "✓ ") || strings.HasPrefix(line, "✗ ") {
			t.Fatalf("没有事实就不许编命令去跑，实际有执行行：%q", line)
		}
	}
}
