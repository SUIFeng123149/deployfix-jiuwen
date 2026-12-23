package tools

import (
	"strings"
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

// 本文件钉 v0.56.162 的「占位理由」拦截（`CURRENT.md` 下一轮候选 ⑨）。
//
// 两件事：① 哪些话算"等于没写"、哪些话**不许**误伤；② 被拦下时这条命令真的没跑，
// 模型看到的是"没执行 + 该怎么写"，不是"失败了"。

func TestPlaceholderJustificationCatchesWhiteFlags(t *testing.T) {
	hits := []string{
		"",
		"   ",
		"占位：不适用",
		"不适用",
		"TODO",
		"todo。",
		"无",
		"——",
		"n/a",
		"none",
		"占位的",
		"测试用",
		"仅为测试",
	}
	for _, text := range hits {
		if _, ok := placeholderJustification(text); !ok {
			t.Errorf("这句话等于没写，应当拦下：%q", text)
		}
	}

	// 以下是**真实的一句话**：拦住它们就是冤案，比漏放一句更糟。
	misses := []string{
		"启动服务并确认 8080 能访问",
		"构建前端产物，然后看 dist 有没有生成",
		"跑一次 npm test，看有没有失败用例",
		"清理构建目录，给下一步腾空间",
		"看看 8080 有没有人监听",
		"删掉代码里的 TODO 注释",
		"build",
		"j",
		"清理",
	}
	for _, text := range misses {
		if token, ok := placeholderJustification(text); ok {
			t.Errorf("这是真实目的，不该拦：%q（命中 %q）", text, token)
		}
	}
}

func TestExecCommandRefusesAPlaceholderJustification(t *testing.T) {
	root := t.TempDir()
	deps := System(SystemOptions{GateEnv: openGate})
	ctx := NewToolContext(models.NewProjectProfile(root), models.NewEnvFingerprint(), root)
	prompts := 0
	ctx.RequestApproval = func(ApprovalRequest) bool { prompts++; return true }

	refused := ExecCommand(deps, pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"/bin/sh", "-c", "echo hi"}),
		pyjson.F("justification", "占位：不适用")), ctx)
	if refused.OK {
		t.Fatalf("理由是占位符，命令不该被执行，实际成功了：%s", refused.Output)
	}
	for _, want := range []string{"justification", "没有执行", "占位：不适用", "echo hi"} {
		if !strings.Contains(refused.Output, want) {
			t.Errorf("模型看到的说明里缺「%s」：\n%s", want, refused.Output)
		}
	}
	if prompts != 0 {
		t.Errorf("理由没写就不该弹审批（弹了等于逼用户替模型编目的），实际弹了 %d 次", prompts)
	}

	// 换成真实的一句话：同一条命令照旧能跑（这一道只拦"没写"，不拦命令本身）。
	ok := ExecCommand(deps, pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"/bin/sh", "-c", "echo hi"}),
		pyjson.F("justification", "确认 echo 能正常输出，验证子进程起得来")), ctx)
	if !ok.OK {
		t.Fatalf("理由写得清清楚楚，命令应当放行：%s", ok.Output)
	}
}
