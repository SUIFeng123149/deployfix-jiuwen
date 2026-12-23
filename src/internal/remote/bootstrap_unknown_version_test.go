package remote_test

// bootstrap_unknown_version_test.go —— D13（v0.56.177）：本地包版本读不出时**不许判 reuse**。
//
// 老行为：same := wantVersion == "" 或 probe.InstalledVersion == wantVersion ——
// 本地包读不出版本（不是 zip / 没有 bundle.json / 版本字段不是字符串）被当成「与远端一致」⇒
// 用户换上新的引擎包跑 remote deploy，远端仍是旧引擎，命令却回一句「与本地包一致」。
//
// 判据四条：① 读不出 → push 且 reason 点名「本地包版本读不出」；
// ② 反证：读得出版本且一致 → 仍然 reuse（没把整条复用路径砍掉）；
// ③ 读得出版本但不一致 → 仍然是「升级」那一档（老文案不变）；
// ④ 远端没装 / force=true 两条老路径的文案与结论不动。

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/remote"
)

// unreadableBundle 造一个**是真 zip、但里面没有可读版本**的本地分发包。
//
// 为什么不是「随便一个字节文件」：那种输入连「是不是分发包」都不知道，参考实现
// 按「不知道就当一致」处理（金标 `reuse_path` 冻结的口径）；D13 只处理**确实是个
// 分发包、只是版本读不出**这一档（那才是「换了包却不升级」的真实形态）。
func unreadableBundle(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bundle.zip")
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("建本地包失败：%v", err)
	}
	defer file.Close()
	writer := zip.NewWriter(file)
	entry, err := writer.Create("DeployFix")
	if err != nil {
		t.Fatalf("写 zip 条目失败：%v", err)
	}
	if _, err := entry.Write([]byte("binary")); err != nil {
		t.Fatalf("写 zip 内容失败：%v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("收尾 zip 失败：%v", err)
	}
	return path
}

func TestPlanBootstrapUnknownLocalVersionPushes(t *testing.T) {
	target, err := remote.ParseTarget("root@example.com")
	if err != nil {
		t.Fatalf("ParseTarget：%v", err)
	}
	path := unreadableBundle(t)
	installed := remote.ProbeResult{Reachable: true, OSName: "linux", Arch: "x86_64",
		Python: "/usr/bin/python3", Installed: true, InstalledVersion: "0.9.9"}

	plan := remote.PlanBootstrap(target, path, installed, false)
	if plan.Action != "push" {
		t.Fatalf("本地包版本读不出时不许判 reuse：action=%q reason=%q", plan.Action, plan.Reason)
	}
	if !strings.Contains(plan.Reason, "本地包版本读不出") {
		t.Fatalf("reason 要点名「本地包版本读不出」：%q", plan.Reason)
	}
	joined := strings.Join(plan.Steps, " | ")
	if !strings.Contains(joined, "本地包版本读不出") {
		t.Fatalf("步骤里也要说清楚为什么不判复用：%q", joined)
	}

	// 反证 ①：本地包读得出版本且与远端一致 ⇒ 仍然 reuse（复用路径没被砍掉）。
	readable := writeBundle(t, "")
	sameProbe := remote.ProbeResult{Reachable: true, OSName: "linux", Arch: "x86_64",
		Python: "/usr/bin/python3", Installed: true, InstalledVersion: "9.9.9-test"}
	if got := remote.PlanBootstrap(target, readable, sameProbe, false); got.Action != "reuse" {
		t.Fatalf("版本一致时应当仍然 reuse：action=%q reason=%q", got.Action, got.Reason)
	}

	// 反证 ②：版本读得出但不一致 ⇒ 仍然是「升级」那一档（老文案不变，只多一条说明步骤）。
	olderProbe := sameProbe
	olderProbe.InstalledVersion = "0.0.1"
	upgrade := remote.PlanBootstrap(target, readable, olderProbe, false)
	if upgrade.Action != "push" {
		t.Fatalf("版本不一致应当 push：action=%q", upgrade.Action)
	}
	if !strings.Contains(strings.Join(upgrade.Steps, " | "), "→ 升级") {
		t.Fatalf("版本不一致时步骤里应当有「→ 升级」：%q", strings.Join(upgrade.Steps, " | "))
	}
	if upgrade.Reason != "远端无安装或需要升级" {
		t.Fatalf("版本不一致时的 reason 应当保持老文案：%q", upgrade.Reason)
	}

	// 反证 ③：远端根本没装 ⇒ 仍然是老 reason（D13 的文案只属于「读不出」那一档）。
	notInstalled := remote.ProbeResult{Reachable: true, OSName: "linux", Python: "/usr/bin/python3"}
	if got := remote.PlanBootstrap(target, path, notInstalled, false); got.Reason != "远端无安装或需要升级" {
		t.Fatalf("远端没装时 reason 不该被 D13 的文案污染：%q", got.Reason)
	}

	// 反证 ④：force=true 时本来就不判 reuse —— 读不出版本也一样 push（行为不变）。
	if forced := remote.PlanBootstrap(target, path, installed, true); forced.Action != "push" {
		t.Fatalf("force 时应当 push：action=%q", forced.Action)
	}
}
