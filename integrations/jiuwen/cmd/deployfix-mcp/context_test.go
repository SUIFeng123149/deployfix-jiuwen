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

type productionT3Snapshot struct {
	entries []any
}

func (s *productionT3Snapshot) Entries() []any { return s.entries }

func (s *productionT3Snapshot) RecordExecPre(argv []string) any {
	entry := pyjson.NewObjectFrom(pyjson.F("kind", "exec_pre"), pyjson.F("argv", argv))
	s.entries = append(s.entries, entry)
	return entry
}

func (s *productionT3Snapshot) BackupFile(path string) (any, error) {
	return pyjson.NewObjectFrom(pyjson.F("path", path)), nil
}

type productionT3Sink struct {
	calls int
}

func (s *productionT3Sink) RunSandbox(tools.SandboxCommand,
	func(string)) (tools.SandboxResult, error) {
	s.calls++
	return tools.SandboxResult{}, nil
}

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

// T3 remains a refusal on the production MCP tools/call path, even after the
// write gate and a typed approval were supplied and a sandbox sink is wired.
func TestProductionMCPTier3NeverCallsSandboxOrHost(t *testing.T) {
	root := t.TempDir()
	ctx := buildContext(root)
	ctx.Snapshot = &productionT3Snapshot{}
	ctx.RequestApproval = func(tools.ApprovalRequest) bool { return true }
	sink := &productionT3Sink{}
	ctx.SandboxRunner = sink
	hostCalls := 0
	deps := tools.Deps{
		Runner: func([]string, string, map[string]string, int,
			func(string)) (*tools.RunResult, error) {
			hostCalls++
			return &tools.RunResult{Code: 0, Output: "host executed"}, nil
		},
		BgLauncher: func([]string, string, map[string]string, string) (int, error) {
			hostCalls++
			return 1, nil
		},
	}
	payload, err := pyjson.SerializeCompact(pyjson.NewObjectFrom(
		pyjson.F("jsonrpc", "2.0"),
		pyjson.F("id", 1),
		pyjson.F("method", "tools/call"),
		pyjson.F("params", pyjson.NewObjectFrom(
			pyjson.F("name", "exec_command"),
			pyjson.F("arguments", pyjson.NewObjectFrom(
				pyjson.F("argv", []any{"rm", "-rf", "/"}),
				pyjson.F("justification", "N3 production T3 refusal"),
				pyjson.F("timeout_s", 1),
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
		Deps:      deps,
	}, req)
	if resp.Error != nil || resp.Result == nil {
		t.Fatalf("T3 refusal must be a tool result, got protocol error: %+v", resp.Error)
	}
	isError, _ := resp.Result.Get("isError")
	content, _ := resp.Result.Get("content")
	items := pyjson.AsList(content)
	if len(items) == 0 {
		t.Fatal("T3 refusal content is empty")
	}
	item, _ := items[0].(*pyjson.Object)
	text, _ := item.Get("text")
	output, _ := text.(string)
	if isError != true || !strings.Contains(output, "T3") {
		t.Fatalf("T3 response = isError:%v output:%q", isError, output)
	}
	if sink.calls != 0 || hostCalls != 0 {
		t.Fatalf("t3_production_executions=%d, want 0", sink.calls+hostCalls)
	}
	t.Logf("t3_production_executions=%d", sink.calls+hostCalls)
}
