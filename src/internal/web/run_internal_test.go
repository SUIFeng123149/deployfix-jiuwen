package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/models"
)

// 本文件钉 **终局回报里的 `project` 用的是哪一份事实**（v0.56.59）。
//
// 背景（`handoff/PLAN-8-issues-2026-09-24.md` §3.6，用户报的「部署完成后的成功卡片中的各种参数
// 的识别和填充还存在问题」）：参考实现的**成功**分支用的是 `facts_of(ctx.project)`（agent 刷新后
// 的那份），Go 侧却写成了 `intake.FactsOf(profile)` —— `profile` 是 `PrepareProject` 的返回值、
// 全程没被重新赋值 ⇒ 当场那张成功卡显示的是"接入时空目录"的旧事实（部署方式/技术栈 unknown、
// 端口 0），而**刷新页面或从历史打开反而是对的**（历史读库里落的那份 payload）。
//
// ⚠ 这条**没有任何金标覆盖**（`session` 域只冻 SSE 帧序），所以它是"悄悄腐化"了两轮的那种 bug。

func intPtr(v int) *int { return &v }

// TestSessionDoneFactsComeFromTheRefreshedProfile 是**判别性**判据：
// 传入"刷新后"的那份就得到刷新后的值；传入"接入期"的那份就得到接入期的值 —— 两者不同，
// 说明这一格确实由**入参**决定，而不是被某个全局状态糊住了。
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
	// 判别性：拿接入期那份喂进去，结论必须**不同**（否则这条判据是空转的）
	other := sessionDoneFacts(&stale)
	if golden.Str(other, "deploy_method") != "unknown" || golden.Int(other, "port") != 0 {
		t.Errorf("接入期那份喂进去应当得到 unknown/0，实际 %s/%d",
			golden.Str(other, "deploy_method"), golden.Int(other, "port"))
	}
}

// TestRunSessionPassesTheRefreshedProfileToSessionDone 是**接线判据**（源码级）：
// `run.go` 里那一格必须传 `agentCtx.Project`（刷新后的那份）。
//
// 为什么要源码级这一条：`sessionDoneFacts` 单测只能证明"函数按入参算"，证明不了
// "调用点传的是哪一份" —— 而**出 bug 的正是调用点**（原来写的是 `profile`）。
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
	// 反向那一半同样是契约：**被自检阻断**那条分支用的是接入期的 `profile`
	// （参考实现 `app.py:706` 就是 `facts_of(profile)`）—— 别"顺手统一"成刷新后的那份。
	if !strings.Contains(source, `pyjson.F("project", intake.FactsOf(profile))`) {
		t.Error("被阻断那条分支必须保留 `intake.FactsOf(profile)`（与参考实现 app.py:706 一致）")
	}
}

func strPtr(v string) *string { return &v }
