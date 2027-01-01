package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/deployed"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// realDockerRunArgvs 是现场那两条 `docker run`（一个字节不改，含 `-v` 的 Windows 路径）。
func realDockerRunArgvs() [][]string {
	return [][]string{
		{"docker", "run", "-d", "--name", "yudao-redis", "-p", "6379:6379", "redis:6-alpine"},
		{"docker", "run", "-d", "--name", "yudao-mysql", "-p", "13306:3306",
			"-e", "MYSQL_ROOT_PASSWORD=123456", "-e", "MYSQL_DATABASE=ruoyi-vue-pro",
			"-v", "D:/yudao/sql/mysql/ruoyi-vue-pro.sql:/docker-entrypoint-initdb.d/01-ruoyi-vue-pro.sql:ro",
			"mysql:8", "--character-set-server=utf8mb4", "--collation-server=utf8mb4_general_ci"},
	}
}

func TestMiddlewareObservedFromDockerRun(t *testing.T) {
	session := NewLiveSession("s1", "D:/yudao", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	registry := execRegistry(t, session, tools.ToolResult{OK: true, Output: "容器 id"})
	for _, argv := range realDockerRunArgvs() {
		registry.Execute("exec_command", argsOf(
			"argv", pyjson.AsList(argv), "cwd", `D:\yudao`), &agent.Context{})
	}

	specs := session.middlewareOrNil()
	if len(specs) != 1 {
		t.Fatalf("两条 `docker run` 应当并成**一条**容器面，实际 %d 条：%v", len(specs), specs)
	}
	object, _ := specs[0].(*pyjson.Object)
	containers := stringListOf(objectField(object, "containers"))
	if strings.Join(containers, ",") != "yudao-redis,yudao-mysql" {
		t.Fatalf("容器名必须收齐（顺序 = 真跑过的顺序），实际 %v", containers)
	}
	if argv := stringListOf(objectField(object, "argv")); len(argv) != 0 {
		t.Errorf("`docker run` 那档**不许**留下可重放的 argv（重放会撞名字），实际 %v", argv)
	}
	other := NewLiveSession("s2", "D:/yudao", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	registry2 := execRegistry(t, other, tools.ToolResult{OK: true, Output: "ok"})
	registry2.Execute("exec_command", argsOf("argv", pyjson.AsList([]string{
		"docker", "run", "-d", "--name", "web", "-p", "80:80", "nginx:latest"}), "cwd", `D:\yudao`),
		&agent.Context{})
	registry2.Execute("exec_command", argsOf("argv", pyjson.AsList([]string{
		"docker", "run", "--rm", "-v", "yudao-maven-repo:/root/.m2", "maven:3.9", "mvn", "package"}),
		"cwd", `D:\yudao`), &agent.Context{})
	if specs := other.middlewareOrNil(); specs != nil {
		t.Errorf("非基础设施的 `docker run` 一条都不许收，实际 %v", specs)
	}
}

func TestMiddlewareRecordCarriesExplicitProjectName(t *testing.T) {
	root := t.TempDir()
	// 项目自带 compose 声明 `name: yudao-system`（现场那份的形状，见
	// `D:\yudao\script\docker\docker-compose.yml` 第 3 行）。
	dir := filepath.Join(root, "script", "docker")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"),
		[]byte("version: \"3.4\"\n\nname: yudao-system\n\nservices:\n  mysql:\n    image: mysql:8\n"),
		0o644); err != nil {
		t.Fatal(err)
	}
	session := NewLiveSession("s1", root, "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	session.seedMiddlewareRoot(root)
	registry := execRegistry(t, session, tools.ToolResult{OK: true, Output: "ok"})
	registry.Execute("exec_command", argsOf("argv", realMiddlewareArgv(), "cwd", root), &agent.Context{})

	written := map[string]string{}
	session.publishMiddlewareSidecar("", func(path, text string) error {
		written[path] = text
		return nil
	})
	script := written[filepath.Join(root, ".deployfix", "start-middleware.cmd")]
	if script == "" {
		t.Fatalf("收尾必须写出项目内脚本，实际写了：%v", keysOf(written))
	}
	if !strings.Contains(script, "-p yudao-system") {
		t.Errorf("脚本里的 compose 命令必须带显式项目名（分组只由它决定）：%s", script)
	}
	got := deployed.MiddlewareProjectNameForCommands("yudao", root,
		[][]string{stringsFromAny(realMiddlewareArgv())})
	if got != "yudao-system" {
		t.Errorf("两侧必须算出同一个项目名：记录里是 yudao-system，deployed 侧是 %q", got)
	}
}

// stringsFromAny 把 `[]any` 的命令摊成 `[]string`（判据里把两边的形状对上）。
func stringsFromAny(items []any) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, pyStrOr(item))
	}
	return out
}

// TestMiddlewareRecordForDockerRunUsesDockerStart：`docker run` 那档的记录是
// `docker start <容器名>`（不是会撞名字的 `docker run`）。
func TestMiddlewareRecordForDockerRunUsesDockerStart(t *testing.T) {
	root := t.TempDir()
	session := NewLiveSession("s1", root, "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	session.seedMiddlewareRoot(root)
	registry := execRegistry(t, session, tools.ToolResult{OK: true, Output: "ok"})
	for _, argv := range realDockerRunArgvs() {
		registry.Execute("exec_command", argsOf("argv", pyjson.AsList(argv), "cwd", root), &agent.Context{})
	}
	written := map[string]string{}
	session.publishMiddlewareSidecar("", func(path, text string) error {
		written[path] = text
		return nil
	})
	script := written[filepath.Join(root, ".deployfix", "start-middleware.cmd")]
	if !strings.Contains(script, "docker start yudao-redis yudao-mysql") {
		t.Errorf("`docker run` 那档的记录应当是 `docker start <容器名…>`：%s", script)
	}
	if strings.Contains(script, "docker run ") {
		t.Errorf("记录里不许出现可重放的 `docker run`（会撞名字，且可能动数据）：%s", script)
	}
}

// keysOf 列出写过的文件（失败信息用）。
func keysOf(written map[string]string) []string {
	out := []string{}
	for key := range written {
		out = append(out, key)
	}
	return out
}
