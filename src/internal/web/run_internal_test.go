package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/models"
)

func intPtr(v int) *int { return &v }

func TestSessionDoneFactsComeFromTheRefreshedProfile(t *testing.T) {
	stale := models.ProjectProfile{ // 接入那一刻：目录还是空的
		Root:          "D:/xt",
		Stack:         "unknown",
		DeployMethod:  "unknown",
		HealthTargets: []models.HealthTarget{},
		Warnings:      []string{"目录还是空的（还没有项目文件）：接入时无法识别部署形态，代码就位后会自动重新识别"},
	}
	refreshed := models.ProjectProfile{ // agent 就位之后重新探测到的
		Root:         "D:/xt",
		Stack:        "java",
		Stacks:       []string{"java", "node"},
		DeployMethod: "compose",
		ComposeFile:  strPtr("D:/xt/deploy/docker-compose.yml"),
		HealthTargets: []models.HealthTarget{
			{ComposeService: strPtr("yudao-server"), Origin: "ports", Port: intPtr(48080)},
		},
		Warnings: []string{},
	}

	got := sessionDoneFacts(&refreshed)
	if method := golden.Str(got, "deploy_method"); method != "compose" {
		t.Errorf("终局 project.deploy_method = %q（期望 compose —— 用的是**刷新后**那份）", method)
	}
	if port := golden.Int(got, "port"); port != 48080 {
		t.Errorf("终局 project.port = %d（期望 48080）", port)
	}
	if stack := golden.Str(got, "stack"); stack != "java" {
		t.Errorf("终局 project.stack = %q（期望 java）", stack)
	}
	other := sessionDoneFacts(&stale)
	if golden.Str(other, "deploy_method") != "unknown" || golden.Int(other, "port") != 0 {
		t.Errorf("接入期那份喂进去应当得到 unknown/0，实际 %s/%d",
			golden.Str(other, "deploy_method"), golden.Int(other, "port"))
	}
}

func TestRunSessionPassesTheRefreshedProfileToSessionDone(t *testing.T) {
	text, err := os.ReadFile(filepath.Join(".", "run.go"))
	if err != nil {
		t.Fatalf("读 run.go 失败：%v", err)
	}
	source := string(text)
	if !strings.Contains(source, `pyjson.F("project", sessionDoneFacts(&agentCtx.Project))`) {
		t.Error(`run.go 的终局 payload 必须传 &agentCtx.Project（agent 刷新后的那份）——` +
			`别再用 profile（接入那一刻的）`)
	}
	if !strings.Contains(source, `pyjson.F("project", intake.FactsOf(profile))`) {
		t.Error("被阻断那条分支必须保留 `intake.FactsOf(profile)`（与参考实现 app.py:706 一致）")
	}
}

func strPtr(v string) *string { return &v }
