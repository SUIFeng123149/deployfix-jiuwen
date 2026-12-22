package rollback_test

// 这一层是 **CLI 与界面共用**的那份回滚装配（2026-10-23 R1 从 `internal/cli` 抽出来的）。
// 判据全部落在**真文件**上：备份 → 改坏 → 回滚 → 恢复，一条桩都不打。
//
// 三条出口各一个用例（缺一条就等于那条路没人看着）：
//
//	① 闸门开着 → 文件真的回到快照里的样子，过程行里有「恢复: <路径>」与最后那句「注意：」；
//	② 闸门关着 → `agent.GatesClosedError`，且**一个字节都没动**（"没做"不许长得像"做过"）；
//	③ 快照文件读坏了 → error 必须点名 `snapshots.jsonl`，**绝不**折成「无已备份文件」。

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

// gateEnv 只回答那一道子进程闸门（**不改进程环境** —— 与 `cli.System` 的注入口径同形）。
func gateEnv(open bool) func(string) string {
	return func(name string) string {
		if open && name == agent.EnvAllowSubprocess {
			return "1"
		}
		return ""
	}
}

// prepare 造一份"部署改过一个文件"的现场：项目根 + 会话目录 + 真快照。
//
// 备份走的是**生产装配**（`sandbox.SnapshotSystem` + `SnapshotManager.BackupFile`），
// 与回滚读的是同一份 `snapshots.jsonl` —— 自己手搓一行 JSON 会把"两边格式对不上"藏起来。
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

// ① 闸门开着：真恢复 + 过程行。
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

// ② 闸门关着：如实报错、**一个字节都不动**。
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

// ③ 快照读坏了：error 原样带出来（**绝不**折成「无已备份文件」）。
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

// ④ 预览：**只描述、不执行** —— 文件一个字节没动，计划里却已经列出要恢复哪一个。
//
// 这条判据的意义：用户就是靠这张清单决定"要不要按下去"。清单错了（少一个文件、
// 多一条不存在的动作）比不给清单更糟 —— 他会以为自己看过了。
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

// ⑤ 预览与执行**同一条判据**：预览说会恢复的，执行时真的恢复；预览说不能跑，执行也别假装。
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

// ⑥ 预览**不查闸门**：闸门关着正是最需要先看一眼的时候（gate.open 只是告诉界面能不能跑）。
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

// ⑧–⑪ 回滚之后的**只读核验**（v0.56.129）。
//
// 它回答的不是"服务健康吗"（回滚本来就是要把服务停掉，健康检查必然说"连不上"，那是假失败），
// 而是"**停干净了吗**"：compose 数还在跑的容器、local 数残留的 pid 记录。

// ⑧ local 且没有后台进程记录 ⇒ 跑过、结论 ok（这是最常见的一档：脚本方式部署）。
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
	// 核验是**只读**的：文件必须还是"改坏"的样子（回滚才负责改回去）。
	raw, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("读文件失败：%v", err)
	}
	if string(raw) != modified {
		t.Errorf("核验不许碰文件，实际内容变了：%q", string(raw))
	}
}

// ⑨ local 且**有** pid 记录 ⇒ 跑过、结论不 ok —— 回滚不 kill 这些进程，必须如实说。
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

// ⑩ compose 且闸门关着 ⇒ 如实说"没跑"，而不是假装干净。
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

// ⑪ 没有可自动核验的服务面（systemd / k8s / dockerfile）⇒ ran=false + 说明，不许沉默。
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
