package remote_test

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/remote"
)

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

	readable := writeBundle(t, "")
	sameProbe := remote.ProbeResult{Reachable: true, OSName: "linux", Arch: "x86_64",
		Python: "/usr/bin/python3", Installed: true, InstalledVersion: "9.9.9-test"}
	if got := remote.PlanBootstrap(target, readable, sameProbe, false); got.Action != "reuse" {
		t.Fatalf("版本一致时应当仍然 reuse：action=%q reason=%q", got.Action, got.Reason)
	}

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

	notInstalled := remote.ProbeResult{Reachable: true, OSName: "linux", Python: "/usr/bin/python3"}
	if got := remote.PlanBootstrap(target, path, notInstalled, false); got.Reason != "远端无安装或需要升级" {
		t.Fatalf("远端没装时 reason 不该被 D13 的文案污染：%q", got.Reason)
	}

	if forced := remote.PlanBootstrap(target, path, installed, true); forced.Action != "push" {
		t.Fatalf("force 时应当 push：action=%q", forced.Action)
	}
}
