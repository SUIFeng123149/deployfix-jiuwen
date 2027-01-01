package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// realMiddlewareArgv 是现场那条命令（`transcript.jsonl` 第 44/48 条，一个字节不改）。
func realMiddlewareArgv() []any {
	return []any{
		"docker", "compose",
		"-f", "script/docker/docker-compose.yml",
		"-f", ".deployfix/compose.override.yml",
		"--env-file", "script/docker/docker.env",
		"up", "-d", "mysql", "redis",
	}
}

// execRegistry 造一个"真注册表 + 观察器"的最小形状，`exec_command` 回 `result`。
func execRegistry(t *testing.T, session *LiveSession, result tools.ToolResult) portObserverRegistry {
	t.Helper()
	registry := tools.DefaultRegistry()
	registry.MustRegister(tools.ToolSpec{
		Name:       "exec_command",
		Parameters: pyjson.NewObjectFrom(pyjson.F("type", "object")),
		Handler: func(_ tools.Deps, _ *pyjson.Object, _ *tools.ToolContext) tools.ToolResult {
			return result
		},
	})
	return portObserverRegistry{
		inner:   sessionRegistry{registry: registry, deps: tools.Deps{}},
		session: session,
	}
}

func TestMiddlewareObservedFromExecCommand(t *testing.T) {
	session := NewLiveSession("s1", "D:/yudao", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	registry := execRegistry(t, session, tools.ToolResult{OK: true, Output: "容器已启动"})
	registry.Execute("exec_command", argsOf(
		"argv", realMiddlewareArgv(), "cwd", `D:\yudao`), &agent.Context{})

	specs := session.middlewareOrNil()
	if len(specs) != 1 {
		t.Fatalf("起中间件的那条命令必须被收下来，实际 %d 条：%v", len(specs), specs)
	}
	object, _ := specs[0].(*pyjson.Object)
	services := pyStrOr(objectField(object, "services"))
	if !strings.Contains(services, "mysql") || !strings.Contains(services, "redis") {
		t.Errorf("服务名必须拆出来（停止时要按它们收），实际 %q", services)
	}
	if strings.Contains(services, "docker-compose.yml") || strings.Contains(services, "docker.env") {
		t.Errorf("`-f` / `--env-file` 的**值**不许被当成服务名，实际 %q", services)
	}
	if cwd := pyStrOr(objectField(object, "cwd")); cwd != `D:\yudao` {
		t.Errorf("cwd 必须一起记下来（`-f` 是相对路径，停止时靠它），实际 %q", cwd)
	}
}

func TestMiddlewareCriterionRejectsNonMiddleware(t *testing.T) {
	cases := []struct {
		name string
		argv []any
		why  string
	}{
		{"只起应用本身的服务", []any{"docker", "compose", "up", "-d", "web"},
			"`web` 是应用不是基础设施 ⇒ 不算中间件"},
		{"不带服务名", []any{"docker", "compose", "up", "-d"},
			"不带服务名起的是整个工程（含应用）⇒ 不算中间件"},
		{"不是起服务", []any{"docker", "compose", "logs", "--tail", "20", "mysql"},
			"`logs` 不是起服务"},
		{"compose 之外", []any{"docker", "ps", "--format", "{{.Names}}"},
			"不是 compose"},
		{"exec 进容器", []any{"docker", "exec", "yudao-mysql", "mysql", "-uroot", "-e", "show databases;"},
			"`exec` 不是起服务"},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			session := NewLiveSession("s1", "D:/yudao", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
			registry := execRegistry(t, session, tools.ToolResult{OK: true, Output: "ok"})
			registry.Execute("exec_command", argsOf("argv", item.argv), &agent.Context{})
			if specs := session.middlewareOrNil(); specs != nil {
				t.Errorf("%s：不该收进来，实际 %v", item.why, specs)
			}
		})
	}
}

// TestMiddlewareTakesOnlySuccessfulCalls 是"失败不收"那一条：起失败的命令记下来会让
// 「停止」去收一堆根本没起来的东西。
func TestMiddlewareTakesOnlySuccessfulCalls(t *testing.T) {
	session := NewLiveSession("s1", "D:/yudao", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	registry := execRegistry(t, session, tools.ToolResult{OK: false, Output: "docker: 命令没找到"})
	registry.Execute("exec_command", argsOf("argv", realMiddlewareArgv()), &agent.Context{})
	if specs := session.middlewareOrNil(); specs != nil {
		t.Errorf("失败的那次调用不许进采集器，实际 %v", specs)
	}
}

func TestMiddlewareSidecarAndScriptAreWrittenAtTeardown(t *testing.T) {
	session := NewLiveSession("s1", "D:/yudao", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	sessionDir := t.TempDir()
	root := t.TempDir()
	session.seedMiddlewareRoot(root)

	registry := execRegistry(t, session, tools.ToolResult{OK: true, Output: "容器已启动"})
	registry.Execute("exec_command", argsOf(
		"argv", realMiddlewareArgv(), "cwd", `D:\yudao`), &agent.Context{})

	session.publishMiddlewareSidecar(sessionDir, nil)

	raw, err := os.ReadFile(filepath.Join(sessionDir, MiddlewareFile))
	if err != nil {
		t.Fatalf("收尾没落 `middleware.json`：%v", err)
	}
	text := string(raw)
	for _, token := range []string{"mysql", "redis", "docker-compose.yml", "docker.env"} {
		if !strings.Contains(text, token) {
			t.Errorf("sidecar 缺少 %q：%s", token, text)
		}
	}

	script := filepath.Join(root, middlewareDirName, MiddlewareScriptName)
	scriptRaw, err := os.ReadFile(script)
	if err != nil {
		t.Fatalf("收尾没在项目内生成启动脚本：%v", err)
	}
	scriptText := string(scriptRaw)
	cdIndex := strings.Index(scriptText, "cd /d ")
	if cdIndex < 0 {
		t.Error("脚本必须有 `cd /d`（compose 的 `-f` 是相对路径）")
	}
	upIndex := strings.Index(scriptText, "docker compose")
	if cdIndex >= 0 && upIndex >= 0 && cdIndex > upIndex {
		t.Error("`cd /d` 必须排在 compose 命令之前")
	}
	if !strings.Contains(scriptText, "|| exit /b 1") {
		t.Error("脚本必须把失败透出退出码（否则「启动」永远显示 ✓）")
	}
	if strings.Contains(scriptText, " down ") {
		t.Error("生成的脚本里不许出现 `down`（删容器 ⇒ 数据丢失风险）")
	}

	emptyDir := t.TempDir()
	emptyRoot := t.TempDir()
	empty := NewLiveSession("s2", "D:/other", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	empty.seedMiddlewareRoot(emptyRoot)
	empty.publishMiddlewareSidecar(emptyDir, nil)
	if _, err := os.Stat(filepath.Join(emptyDir, MiddlewareFile)); !os.IsNotExist(err) {
		t.Errorf("没起过中间件时不该写 sidecar（实际 err=%v）", err)
	}
	if _, err := os.Stat(filepath.Join(emptyRoot, middlewareDirName, MiddlewareScriptName)); !os.IsNotExist(err) {
		t.Errorf("没起过中间件时不该在项目里生成脚本（实际 err=%v）", err)
	}
}

func TestMiddlewareStopSubcommandIsStop(t *testing.T) {
	raw, err := os.ReadFile("../deployed/middleware.go")
	if err != nil {
		t.Fatalf("读 deployed/middleware.go 失败：%v", err)
	}
	text := string(raw)
	if !strings.Contains(text, `const middlewareStopSubcommand = "stop"`) {
		t.Error("中间件的停止子命令必须是 `stop`（`down` 会删容器/网络 ⇒ 用户数据有丢失风险）")
	}
	if strings.Contains(text, `const middlewareStopSubcommand = "down"`) {
		t.Error("停止子命令被改成了 `down` —— 这条是用户明确拍板的硬边界")
	}
}
