package web

// v0.56.82：**中间件采集**这一半的白盒判据（`internal/deployed` 那半边另有其判据）。
//
// 为什么放在包内：采集进的是 `LiveSession` 的**会话级私有状态**，落盘走的是注入的
// `WriteFile`（金标/单测零真写盘），两者都只有包内能钉。
//
// 现场事实（`~/.deployfix/sessions/s778e941daf/transcript.jsonl` 第 44/48 条）：
// 中间件是 agent 用 `exec_command` 跑的一条 compose 命令起的 —— 所以采集点是
// **同一个只读观察接缝**（`portObserverRegistry.Execute`），不是新造一个壳。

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

// TestMiddlewareObservedFromExecCommand 是采集那一条：真跑成功的 `docker compose … up -d mysql redis`
// 必须进本会话的中间件采集器，且**服务名拆对**（`-f` / `--env-file` 的值不许被当成服务名）。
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

// TestMiddlewareCriterionRejectsNonMiddleware 是**判别性**那一条：只有"起中间件"那条命令收，
// 别的 compose 调用（或不带服务名的 `up`）**一条都不收**。
//
// 为什么"不带服务名的 up"必须排除：`docker compose up -d` 起的是**整个项目**（含应用本身）
// —— 把它当中间件会在启动面上重复起一遍，而且"停止中间件"会把项目自己的服务也停掉。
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

// TestMiddlewareSidecarAndScriptAreWrittenAtTeardown 是**判据 ①**（中间件那一半）：
// 收尾时必须落 sidecar **并在项目内生成启动脚本**，且脚本里**先 cd 到项目根**、
// 失败要透出退出码（`|| exit /b 1`）。
//
// 为什么必须收尾写：起跑那一刻中间件命令**还没跑过**（这正是 v0.56.78 只在起跑写、
// 结果真机上一个 sidecar 都没落过的原因）。
func TestMiddlewareSidecarAndScriptAreWrittenAtTeardown(t *testing.T) {
	session := NewLiveSession("s1", "D:/yudao", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	sessionDir := t.TempDir()
	root := t.TempDir()
	session.seedMiddlewareRoot(root)

	registry := execRegistry(t, session, tools.ToolResult{OK: true, Output: "容器已启动"})
	registry.Execute("exec_command", argsOf(
		"argv", realMiddlewareArgv(), "cwd", `D:\yudao`), &agent.Context{})

	// 收尾那一笔（`writeFile = nil` 走回落链 ⇒ 与 `RunSession` 同一条写盘原语）。
	session.publishMiddlewareSidecar(sessionDir, nil)

	// ① sidecar 落盘且含 mysql/redis 与那条 argv。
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

	// ② 项目内脚本落盘，且顺序/退出码都对。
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
	// ⚠ 停止**绝不许用 `down`**（用户拍板）：生成物里也不许出现。
	if strings.Contains(scriptText, " down ") {
		t.Error("生成的脚本里不许出现 `down`（删容器 ⇒ 数据丢失风险）")
	}

	// ③ 空集合 ⇒ **一个文件都不写**（既有路径零行为变化）。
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

// TestMiddlewareStopSubcommandIsStop 是**源码级**判据（web 侧那一半）：
// `internal/deployed` 的停止子命令常量必须是 `stop`，**不许是 `down`**。
//
// 为什么要在 web 包里也钉一条：中间件面的**两端**（收尾落盘 / 启停执行）分在两个包，
// 任一端把 `down` 写进来都是数据丢失风险 —— 这条跨越包边界把它钉住。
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
