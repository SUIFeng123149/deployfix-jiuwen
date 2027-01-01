package rollback_test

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

func TestPerformStaysGuidanceOnlyForSystemd(t *testing.T) {
	projectRoot, sessionDir := confirmedFixture(t)
	lines, err := rollback.Perform(rollback.Options{Environ: gateEnv(true)},
		sessionDir, projectRoot, "systemd")
	if err != nil {
		t.Fatalf("Perform 出错：%v", err)
	}
	joined := strings.Join(lines, "\n")
	for _, line := range lines {
		if strings.HasPrefix(line, "✓ ") || strings.HasPrefix(line, "✗ ") {
			t.Fatalf("未确认档只给指引，不许真跑命令，实际有执行行：%q", line)
		}
	}
	if !strings.Contains(joined, "未自动下线") {
		t.Errorf("未确认档必须仍然是那句旧指引：\n%s", joined)
	}
}

func TestPerformConfirmedRunsTheOfflineCommands(t *testing.T) {
	projectRoot, sessionDir := confirmedFixture(t)
	lines, err := rollback.PerformConfirmed(rollback.Options{Environ: gateEnv(true)},
		sessionDir, projectRoot, "systemd")
	if err != nil {
		t.Fatalf("PerformConfirmed 出错：%v", err)
	}
	joined := strings.Join(lines, "\n")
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
	for _, line := range lines {
		if strings.HasPrefix(line, "✓ ") || strings.HasPrefix(line, "✗ ") {
			t.Fatalf("没有事实就不许编命令去跑，实际有执行行：%q", line)
		}
	}
}
