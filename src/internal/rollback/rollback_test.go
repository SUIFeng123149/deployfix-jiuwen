package rollback_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/rollback"
	"deployfix/src/internal/sandbox"
)

func gateEnv(open bool) func(string) string {
	return func(name string) string {
		if open && name == agent.EnvAllowSubprocess {
			return "1"
		}
		return ""
	}
}

func prepare(t *testing.T) (projectRoot string, sessionDir string, target string, modified string) {
	t.Helper()
	projectRoot, sessionDir = t.TempDir(), t.TempDir()
	target = filepath.Join(projectRoot, "docker-compose.yml")
	original := "services: {}\n"
	if err := os.WriteFile(target, []byte(original), 0o644); err != nil {
		t.Fatalf("写原始文件失败：%v", err)
	}
	manager, err := sandbox.NewSnapshotManager(
		sandbox.SnapshotSystem(sandbox.SystemOptions{GateEnv: gateEnv(false)}),
		sessionDir, projectRoot)
	if err != nil {
		t.Fatalf("建快照管理器失败：%v", err)
	}
	if _, err := manager.BackupFile(target); err != nil {
		t.Fatalf("备份失败：%v", err)
	}
	modified = "services: {}\n# Agent 改过这里\n"
	if err := os.WriteFile(target, []byte(modified), 0o644); err != nil {
		t.Fatalf("改坏文件失败：%v", err)
	}
	return projectRoot, sessionDir, target, modified
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", path, err)
	}
	return string(raw)
}

func TestPerformRestoresTheBackedUpFile(t *testing.T) {
	projectRoot, sessionDir, target, _ := prepare(t)

	lines, err := rollback.Perform(rollback.Options{Environ: gateEnv(true)},
		sessionDir, projectRoot, "local")
	if err != nil {
		t.Fatalf("Perform 出错：%v", err)
	}
	if got := readFile(t, target); got != "services: {}\n" {
		t.Errorf("文件没恢复成快照里的样子：%q", got)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "恢复: "+target) {
		t.Errorf("过程行里必须点名恢复了哪个文件：\n%s", joined)
	}
	if !strings.Contains(joined, "注意：") {
		t.Errorf("过程行末尾必须有那句「注意：git 工作区变更…」：\n%s", joined)
	}
	if !strings.Contains(joined, "本地服务") {
		t.Errorf("local 形态必须给出后端进程的说明（不是空行）：\n%s", joined)
	}
}

func TestPerformStopsAtTheClosedGate(t *testing.T) {
	projectRoot, sessionDir, target, modified := prepare(t)

	_, err := rollback.Perform(rollback.Options{Environ: gateEnv(false)},
		sessionDir, projectRoot, "local")
	var closed agent.GatesClosedError
	if !errors.As(err, &closed) {
		t.Fatalf("闸门关着必须回 GatesClosedError，实际 %v", err)
	}
	if !strings.Contains(err.Error(), agent.EnvAllowSubprocess) {
		t.Errorf("必须点名环境变量（用户要知道开哪一道）：%v", err)
	}
	if got := readFile(t, target); got != modified {
		t.Errorf("闸门关着时不许碰文件：%q", got)
	}
}

func TestPerformKeepsTheSnapshotError(t *testing.T) {
	projectRoot, sessionDir, _, _ := prepare(t)
	if err := os.WriteFile(filepath.Join(sessionDir, "snapshots.jsonl"),
		[]byte("{ 这不是 JSON }\n"), 0o644); err != nil {
		t.Fatalf("写坏快照失败：%v", err)
	}

	_, err := rollback.Perform(rollback.Options{Environ: gateEnv(true)},
		sessionDir, projectRoot, "local")
	if err == nil {
		t.Fatal("快照读坏了必须报错（否则就是「回滚跑过了、文件没回来」）")
	}
	if !strings.Contains(err.Error(), "snapshots.jsonl") {
		t.Errorf("必须点名坏在哪：%v", err)
	}
	if strings.Contains(err.Error(), "无已备份文件") {
		t.Errorf("「快照读坏了」不许折成「没有备份」：%v", err)
	}
}

func TestPlanListsTheFilesWithoutTouchingThem(t *testing.T) {
	projectRoot, sessionDir, target, modified := prepare(t)

	preview, err := rollback.Plan(rollback.Options{Environ: gateEnv(false)},
		sessionDir, projectRoot, "local")
	if err != nil {
		t.Fatalf("Plan 出错：%v", err)
	}
	if got := readFile(t, target); got != modified {
		t.Fatalf("预览不许碰文件：%q", got)
	}
	if len(preview.Files) != 1 {
		t.Fatalf("预览应当列出 1 个文件动作，实际 %d：%+v", len(preview.Files), preview.Files)
	}
	item := preview.Files[0]
	if item.Path != target || item.Action != "restore" {
		t.Errorf("预览这一条应当是 restore %s，实际 %s %s", target, item.Action, item.Path)
	}
	if preview.Service.Kind != "local" {
		t.Errorf("local 形态的服务计划应当是 local，实际 %q", preview.Service.Kind)
	}
	if preview.Service.Summary == "" {
		t.Error("服务那一侧必须有一句人话（界面直接显示它）")
	}
	if len(preview.Notes) == 0 {
		t.Error("必须带上「git 工作区不会回滚 / 命令历史保留」那几条说明")
	}
}

func TestPlanAndPerformAgree(t *testing.T) {
	projectRoot, sessionDir, target, _ := prepare(t)
	preview, err := rollback.Plan(rollback.Options{Environ: gateEnv(true)},
		sessionDir, projectRoot, "local")
	if err != nil {
		t.Fatalf("Plan 出错：%v", err)
	}
	lines, err := rollback.Perform(rollback.Options{Environ: gateEnv(true)},
		sessionDir, projectRoot, "local")
	if err != nil {
		t.Fatalf("Perform 出错：%v", err)
	}
	joined := strings.Join(lines, "\n")
	for _, item := range preview.Files {
		want := "恢复: " + item.Path
		if item.Action == "delete" {
			want = "删除新建文件 " + item.Path
		}
		if !strings.Contains(joined, want) {
			t.Errorf("预览承诺了 %s，执行时过程行里没有：\n%s", want, joined)
		}
	}
	if got := readFile(t, target); got != "services: {}\n" {
		t.Errorf("执行后应当恢复成快照里的样子：%q", got)
	}
}

func TestPlanWorksWithTheGateClosed(t *testing.T) {
	projectRoot, sessionDir, _, _ := prepare(t)
	preview, err := rollback.Plan(rollback.Options{Environ: gateEnv(false)},
		sessionDir, projectRoot, "local")
	if err != nil {
		t.Fatalf("闸门关着时预览也必须能看：%v", err)
	}
	if preview.GateOpen {
		t.Error("闸门关着时 gate.open 必须是 false（界面据此禁用确认按钮，别让用户白点）")
	}
	if preview.GateEnv == "" {
		t.Error("必须告诉界面是哪一道闸门（用户要知道开什么）")
	}
}

// ⑦ 快照读坏了：预览同样如实报错（不许显示"没有要恢复的文件"让人以为没风险）。
func TestPlanKeepsTheSnapshotError(t *testing.T) {
	projectRoot, sessionDir, _, _ := prepare(t)
	if err := os.WriteFile(filepath.Join(sessionDir, "snapshots.jsonl"),
		[]byte("{ 这不是 JSON }\n"), 0o644); err != nil {
		t.Fatalf("写坏快照失败：%v", err)
	}
	_, err := rollback.Plan(rollback.Options{Environ: gateEnv(true)},
		sessionDir, projectRoot, "local")
	if err == nil || !strings.Contains(err.Error(), "snapshots.jsonl") {
		t.Fatalf("快照读坏了必须点名报错，实际 %v", err)
	}
}

func TestVerifyLocalWithoutBackgroundPidsIsClean(t *testing.T) {
	projectRoot, sessionDir, target, modified := prepare(t)
	check, err := rollback.Verify(rollback.Options{Environ: gateEnv(true)},
		sessionDir, projectRoot, "local")
	if err != nil {
		t.Fatalf("核验本身不该报错：%v", err)
	}
	if !check.Ran || !check.OK {
		t.Fatalf("没有 pid 记录就是干净的，实际 ran=%v ok=%v（reason=%q）", check.Ran, check.OK, check.Reason)
	}
	if len(check.Lines) == 0 {
		t.Error("跑过就要说话 —— 通过也要给一行，别让界面显示空白")
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("读文件失败：%v", err)
	}
	if string(raw) != modified {
		t.Errorf("核验不许碰文件，实际内容变了：%q", string(raw))
	}
}

func TestVerifyLocalReportsLeftoverPids(t *testing.T) {
	projectRoot, sessionDir, _, _ := prepare(t)
	if err := os.WriteFile(filepath.Join(sessionDir, "bg_pids.json"),
		[]byte(`{"pids":[4321]}`+"\n"), 0o644); err != nil {
		t.Fatalf("写残留 pid 失败：%v", err)
	}
	check, err := rollback.Verify(rollback.Options{Environ: gateEnv(true)},
		sessionDir, projectRoot, "local")
	if err != nil {
		t.Fatalf("核验本身不该报错：%v", err)
	}
	if !check.Ran || check.OK {
		t.Fatalf("有残留 pid 就不该说干净，实际 ran=%v ok=%v", check.Ran, check.OK)
	}
	joined := strings.Join(check.Lines, "\n")
	if !strings.Contains(joined, "4321") || !strings.Contains(joined, "gc --kill-stale") {
		t.Errorf("要说清是哪几个 pid、以及怎么收尾，实际：%q", joined)
	}
}

func TestVerifyComposeWithClosedGateSaysItDidNotRun(t *testing.T) {
	projectRoot, sessionDir, _, _ := prepare(t)
	if err := os.WriteFile(filepath.Join(projectRoot, "docker-compose.yml"),
		[]byte("services: {}\n"), 0o644); err != nil {
		t.Fatalf("写 compose 失败：%v", err)
	}
	check, err := rollback.Verify(rollback.Options{Environ: gateEnv(false)},
		sessionDir, projectRoot, "compose")
	if err != nil {
		t.Fatalf("闸门关着不该让核验报错（回滚本身已经成功）：%v", err)
	}
	if check.Ran {
		t.Fatalf("闸门关着时不可能真去问 compose，ran 必须是 false：%+v", check)
	}
	if check.Reason == "" {
		t.Error("没跑就要说清为什么（用户要知道是闸门挡的还是这一档不支持）")
	}
}

func TestVerifyUnsupportedDeployMethodExplainsItself(t *testing.T) {
	projectRoot, sessionDir, _, _ := prepare(t)
	for _, method := range []string{"systemd", "k8s", "helm", "dockerfile"} {
		check, err := rollback.Verify(rollback.Options{Environ: gateEnv(true)},
			sessionDir, projectRoot, method)
		if err != nil {
			t.Fatalf("%s：核验不该报错：%v", method, err)
		}
		if check.Ran {
			t.Errorf("%s：这一档没有可自动核验的服务面，ran 必须是 false", method)
		}
		if check.Reason == "" {
			t.Errorf("%s：必须给一句说明（沉默会被读成\"没问题\"）", method)
		}
	}
}
