package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/integrations/jiuwen/internal/mcp"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// TestBuildContextDerivesTheRealProfile 钉住「MCP 侧的项目画像必须真推导」。
//
// 2026-11-30 真机踩到：`buildContext` 只填 `models.ProjectProfile{Root: root}`，
// DeployMethod / Stacks / 健康目标全是空的。表现是一个明明有 `docker-compose.yml`
// 的项目，`verify_probe` 一直回「script 部署方式：无 compose 服务模型 … 无端口观测目标」——
// 四个 Agent 改了又改也判不过，整批评测白跑。
//
// 这条测试只读盘、不起进程、不出网：它验的是「画像里认出了 compose」，
// 不是「compose 真的能起来」（后者要 docker，属于评测场景的事）。
func TestBuildContextDerivesTheRealProfile(t *testing.T) {
	dir := t.TempDir()
	compose := "services:\n  app:\n    image: busybox:1.36\n    command: [\"sh\", \"-c\", \"sleep 3600\"]\n"
	if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte(compose), 0o644); err != nil {
		t.Fatalf("写 fixture 失败：%v", err)
	}

	ctx := buildContext(dir)
	if ctx == nil {
		t.Fatal("buildContext 返回了 nil 上下文")
	}
	if got := ctx.Project.DeployMethod; got != "compose" {
		t.Fatalf("形态 = %q，想要 compose（画像是空的，工具会一直报「无 compose 服务模型」）", got)
	}
	if ctx.Project.Root == "" {
		t.Fatal("项目根为空：相对路径将无处解析")
	}
}

// 判据 N2：生产 MCP 上下文不得把"没有地方弹审批"解释成"用户已批准"。
// 写闸门只允许尝试写/执行工具，但 fs_patch 仍需显式审批；MCP 没有审批 UI，
// 所以生产上下文必须拒绝，并以正常 tools/call 的 isError 结果返回。
func TestMCPContextDeniesApprovalGatedWrite(t *testing.T) {
	root := t.TempDir()
	ctx := buildContext(root)

	payload, err := pyjson.SerializeCompact(pyjson.NewObjectFrom(
		pyjson.F("jsonrpc", "2.0"),
		pyjson.F("id", 1),
		pyjson.F("method", "tools/call"),
		pyjson.F("params", pyjson.NewObjectFrom(
			pyjson.F("name", "fs_patch"),
			pyjson.F("arguments", pyjson.NewObjectFrom(
				pyjson.F("path", "blocked.txt"),
				pyjson.F("old", ""),
				pyjson.F("new", "must not be written\n"),
			)),
		)),
	))
	if err != nil {
		t.Fatal(err)
	}
	req, protoErr := mcp.ParseRequest([]byte(payload))
	if protoErr != nil {
		t.Fatalf("parse error: %+v", protoErr)
	}
	resp := mcp.HandleWithCall(mcp.CallHandler{
		Registry:  tools.DefaultRegistry(),
		Context:   ctx,
		WriteGate: true,
	}, req)
	if resp.Error != nil {
		t.Fatalf("工具拒绝必须是 MCP 工具错误，不是协议错误: %+v", resp.Error)
	}
	if resp.Result == nil {
		t.Fatal("tools/call 缺少 result")
	}
	isError, _ := resp.Result.Get("isError")
	if isError != true {
		t.Fatalf("isError = %v, want true（审批未授予时必须拒绝）", isError)
	}
	content, _ := resp.Result.Get("content")
	items := pyjson.AsList(content)
	if len(items) == 0 {
		t.Fatal("tools/call content 为空")
	}
	item, _ := items[0].(*pyjson.Object)
	text, _ := item.Get("text")
	output, _ := text.(string)
	if !strings.Contains(output, "用户拒绝") {
		t.Fatalf("拒绝理由必须说明用户拒绝，实际: %q", output)
	}
	if _, err := os.Stat(filepath.Join(root, "blocked.txt")); !os.IsNotExist(err) {
		t.Fatalf("未获批准的文件不得写入，stat err = %v", err)
	}
}

// TestRecordedDeployMethodReadsPlanEvidenceMarker 钉住「PLAN 实际部署方式」的读端：
// 只认白名单里的形态，损坏 / 缺失 / 超限一律回空，交回磁盘现读。
func TestRecordedDeployMethodReadsPlanEvidenceMarker(t *testing.T) {
	dir := t.TempDir()
	if got := recordedDeployMethod(dir); got != "" {
		t.Fatalf("没有 marker 时必须回空，实际 %q", got)
	}
	marker := filepath.Join(dir, ".deployfix", "deploy-method.json")
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(marker, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"schema":1,"method":"script","declared":"dockerfile","source":"plan-evidence"}`)
	if got := recordedDeployMethod(dir); got != "script" {
		t.Fatalf("有效 marker 必须回 script，实际 %q", got)
	}
	write(`{"schema":1,"method":"Compose"}`)
	if got := recordedDeployMethod(dir); got != "compose" {
		t.Fatalf("形态应归一化成小写 compose，实际 %q", got)
	}
	for name, text := range map[string]string{
		"损坏的 JSON": `{"method":`,
		"白名单外形态":   `{"method":"mystery"}`,
		"空形态":      `{"method":""}`,
		"超限文件":     `{"method":"script","pad":"` + strings.Repeat("x", 9*1024) + `"}`,
	} {
		write(text)
		if got := recordedDeployMethod(dir); got != "" {
			t.Fatalf("%s：必须回空交回磁盘现读，实际 %q", name, got)
		}
	}
	if got := recordedDeployMethod(""); got != "" {
		t.Fatalf("空根必须回空，实际 %q", got)
	}
}

// TestBuildContextPrefersRecordedDeployMethodOverDiskShape 钉住端到端接缝：
// 盘上是 Dockerfile 的项目，PLAN 实际按 script 部署后，verify_probe 的现读必须先信 marker。
func TestBuildContextPrefersRecordedDeployMethodOverDiskShape(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"),
		[]byte("FROM nginx:alpine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := buildContext(dir)
	if ctx == nil {
		t.Fatal("buildContext 返回了 nil 上下文")
	}
	if ctx.Project.DeployMethod != "dockerfile" {
		t.Fatalf("接入快照应为 dockerfile，实际 %q", ctx.Project.DeployMethod)
	}
	if ctx.RecheckDeployMethod == nil {
		t.Fatal("生产 MCP 上下文必须接上现读形态接缝")
	}
	if got := ctx.RecheckDeployMethod(dir); got != "dockerfile" {
		t.Fatalf("没有 marker 时应回磁盘现读的 dockerfile，实际 %q", got)
	}
	marker := filepath.Join(dir, ".deployfix", "deploy-method.json")
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker,
		[]byte(`{"schema":1,"method":"script","declared":"dockerfile"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ctx.RecheckDeployMethod(dir); got != "script" {
		t.Fatalf("marker 存在时必须优先回 PLAN 锁定的 script，实际 %q", got)
	}
}
