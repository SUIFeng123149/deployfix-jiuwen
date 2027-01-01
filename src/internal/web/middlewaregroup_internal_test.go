package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/deployed"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/tools"
)

func groupRootWithName(t *testing.T, name string) string {
	t.Helper()
	root := t.TempDir()
	text := "version: \"3.4\"\n\nname: " + name + "\n\nservices:\n  mysql:\n    image: mysql:8\n"
	if err := os.WriteFile(filepath.Join(root, "docker-compose.yml"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func groupSession(t *testing.T, root string) *LiveSession {
	t.Helper()
	session := NewLiveSession("s1", root, "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	session.seedMiddlewareRoot(root)
	session.SetProjectRoot(root, tools.NewRootSet(root))
	return session
}

func recordingRegistry(t *testing.T, session *LiveSession) (portObserverRegistry, *[][]string) {
	t.Helper()
	seen := [][]string{}
	registry := tools.DefaultRegistry()
	registry.MustRegister(tools.ToolSpec{
		Name:       "exec_command",
		Parameters: pyjson.NewObjectFrom(pyjson.F("type", "object")),
		Handler: func(_ tools.Deps, args *pyjson.Object, _ *tools.ToolContext) tools.ToolResult {
			seen = append(seen, argvOfArgs(args))
			return tools.ToolResult{OK: true, Output: "容器 id"}
		},
	})
	return portObserverRegistry{
		inner:   sessionRegistry{registry: registry, deps: tools.Deps{}},
		session: session,
	}, &seen
}

// serializedArgs 把入参序列化成一个可比对的字符串（"一个字节都不改"用它当判据）。
func serializedArgs(t *testing.T, args *pyjson.Object) string {
	t.Helper()
	text, err := pyjson.Serialize(args)
	if err != nil {
		t.Fatalf("序列化入参失败：%v", err)
	}
	return text
}

func probeDockerRun(t *testing.T, session *LiveSession, argv []string, cwd string) ([]string, []string) {
	t.Helper()
	registry, seen := recordingRegistry(t, session)
	pairs := []any{"argv", pyjson.AsList(argv)}
	if cwd != "" {
		pairs = append(pairs, "cwd", cwd)
	}
	args := argsOf(pairs...)
	result := registry.Execute("exec_command", args, &agent.Context{})
	if !result.OK {
		t.Fatalf("包装层不许改返回值，实际 ok=false：%s", result.Output)
	}
	if len(*seen) != 1 {
		t.Fatalf("假工具必须被调用一次，实际 %d 次", len(*seen))
	}
	return argvOfArgs(args), (*seen)[0]
}

func TestDockerRunGetsProjectLabelFromSingleSourceOfTruth(t *testing.T) {
	root := groupRootWithName(t, "yudao-system")
	session := groupSession(t, root)
	original := []string{"docker", "run", "-d", "--name", "yudao-mysql",
		"-p", "13306:3306", "-e", "MYSQL_ROOT_PASSWORD=1", "mysql:8"}

	got, toolSaw := probeDockerRun(t, session, original, root)

	want := deployed.MiddlewareProjectNameForCommands("", root, nil)
	if want != "yudao-system" {
		t.Fatalf("脚手架没生效：根下那份 compose 的 `name:` 应当被采用，实际 %q", want)
	}
	if len(got) != len(original)+1 {
		t.Fatalf("应当只多一个 argv 元素，实际 %d 个：%v", len(got), got)
	}
	if got[2] != "--label=com.docker.compose.project="+want {
		t.Fatalf("注入形状不对：%q（期望 `--label=com.docker.compose.project=%s`）", got[2], want)
	}
	if got[0] != "docker" || got[1] != "run" {
		t.Fatalf("前两个元素必须是子命令本体，实际 %v", got[:2])
	}
	// 其余一个字节都不动、顺序也不变。
	if strings.Join(got[3:], "\x00") != strings.Join(original[2:], "\x00") {
		t.Fatalf("除注入的那一格，别的 argv 元素一个字节都不许改：\n原 %v\n新 %v", original[2:], got[3:])
	}
	if strings.Join(toolSaw, "\x00") != strings.Join(got, "\x00") {
		t.Fatalf("工具必须收到注入后的 argv：\n接缝返回 %v\n工具看到 %v", got, toolSaw)
	}
	if again := deployed.MiddlewareProjectNameForCommands("", root, [][]string{got}); again != want {
		t.Fatalf("两条路必须收敛到同一个组名：注入的是 %q，compose 侧算出 %q", want, again)
	}
}

func TestDockerRunFollowsComposeProjectOptionObservedEarlier(t *testing.T) {
	root := groupRootWithName(t, "from-file")
	composeArgv := []string{"docker", "compose", "-f", "docker-compose.yml",
		"-p", "from-option", "up", "-d", "mysql"}
	if fromOption := deployed.MiddlewareProjectNameForCommands("", root, [][]string{composeArgv}); fromOption != "from-option" {
		t.Fatalf("脚手架没生效：观测到的 `-p` 应当赢过文件里的 `name:`，实际 %q", fromOption)
	}
	if fromFile := deployed.MiddlewareProjectNameForCommands("", root, nil); fromFile != "from-file" {
		t.Fatalf("脚手架没生效：不带观测 argv 时应当用文件里的 `name:`，实际 %q", fromFile)
	}

	session := groupSession(t, root)
	registry, seen := recordingRegistry(t, session)

	if result := registry.Execute("exec_command",
		argsOf("argv", pyjson.AsList(composeArgv), "cwd", root), &agent.Context{}); !result.OK {
		t.Fatalf("compose 那条调用必须成功：%s", result.Output)
	}

	runArgv := []string{"docker", "run", "-d", "--name", "yudao-redis", "redis:6-alpine"}
	runArgs := argsOf("argv", pyjson.AsList(runArgv), "cwd", root)
	registry.Execute("exec_command", runArgs, &agent.Context{})

	got := argvOfArgs(runArgs)
	want := "--label=com.docker.compose.project=from-option"
	if len(got) != len(runArgv)+1 || got[2] != want {
		t.Fatalf("必须沿用观测到的 `-p`（同一个组）：期望 argv[2] = %q，实际 %v", want, got)
	}
	if len(*seen) != 2 || strings.Join((*seen)[1], "\x00") != strings.Join(got, "\x00") {
		t.Fatalf("第二条调用工具看到的必须是注入后的 argv：%v", *seen)
	}
}

func TestDockerRunWithExistingProjectLabelIsUntouched(t *testing.T) {
	root := groupRootWithName(t, "yudao-system")
	cases := [][]string{
		{"docker", "run", "-d", "--label", "com.docker.compose.project=mine", "mysql:8"},
		{"docker", "run", "-d", "--label=com.docker.compose.project=mine", "mysql:8"},
		{"docker", "run", "-d", "-l", "com.docker.compose.project=mine", "mysql:8"},
	}
	for _, argv := range cases {
		session := groupSession(t, root)
		registry, _ := recordingRegistry(t, session)
		args := argsOf("argv", pyjson.AsList(argv), "cwd", root)
		before := serializedArgs(t, args)
		registry.Execute("exec_command", args, &agent.Context{})
		if after := serializedArgs(t, args); after != before {
			t.Errorf("已经带了 project 标签就**一个字节都不许改**：\n原 %s\n新 %s\nargv=%v",
				before, after, argv)
		}
	}
}

func TestCommandsThatMustNotBeTouched(t *testing.T) {
	root := groupRootWithName(t, "yudao-system")
	cases := []struct {
		why  string
		tool string
		argv []string
	}{
		{"只读的 `docker ps`", "exec_command", []string{"docker", "ps", "-a"}},
		{"compose 那条路（v0.56.83 已修好，保持现状）", "exec_command",
			[]string{"docker", "compose", "-f", "docker-compose.yml", "up", "-d", "mysql"}},
		{"compose 的 one-off（不是 docker run）", "exec_command", []string{"docker", "compose", "run", "db"}},
		{"老的 docker-compose 二进制", "exec_command", []string{"docker-compose", "run", "db"}},
		{"`docker rm`（删容器，不是创建）", "exec_command", []string{"docker", "rm", "-f", "x"}},
		{"podman 刻意不算（本轮窄而明确）", "exec_command", []string{"podman", "run", "-d", "mysql:8"}},
		{"docker 全局选项排在前面 ⇒ 保守放过", "exec_command",
			[]string{"docker", "--context", "desktop-linux", "run", "-d", "mysql:8"}},
		{"sudo 前缀（argv[0] 不是 docker）", "exec_command", []string{"sudo", "docker", "run", "-d", "mysql:8"}},
		{"连镜像都没有的短形状", "exec_command", []string{"docker", "run"}},
		{"别的工具", "fs_patch", []string{"docker", "run", "-d", "mysql:8"}},
	}
	for _, item := range cases {
		session := groupSession(t, root)
		registry, _ := recordingRegistry(t, session)
		args := argsOf("argv", pyjson.AsList(item.argv), "cwd", root)
		before := serializedArgs(t, args)
		registry.Execute(item.tool, args, &agent.Context{})
		if after := serializedArgs(t, args); after != before {
			t.Errorf("%s：一个字节都不许改\n原 %s\n新 %s", item.why, before, after)
		}
	}

	session := groupSession(t, root)
	registry, _ := recordingRegistry(t, session)
	args := argsOf("command", "docker run -d mysql:8", "cwd", root)
	before := serializedArgs(t, args)
	registry.Execute("exec_command", args, &agent.Context{})
	if after := serializedArgs(t, args); after != before {
		t.Errorf("命令串形态不许改（本层不分词命令串）：\n原 %s\n新 %s", before, after)
	}
}

func TestOutOfSessionScopeIsUntouched(t *testing.T) {
	root := groupRootWithName(t, "yudao-system")
	other := t.TempDir()
	argv := []string{"docker", "run", "-d", "--name", "unrelated", "mysql:8"}

	bare := NewLiveSession("s0", root, "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	registry, _ := recordingRegistry(t, bare)
	args := argsOf("argv", pyjson.AsList(argv), "cwd", root)
	before := serializedArgs(t, args)
	registry.Execute("exec_command", args, &agent.Context{})
	if after := serializedArgs(t, args); after != before {
		t.Errorf("没接入项目的会话一个字节都不许改：\n原 %s\n新 %s", before, after)
	}

	session := groupSession(t, root)
	registry2, _ := recordingRegistry(t, session)
	args2 := argsOf("argv", pyjson.AsList(argv), "cwd", other)
	before2 := serializedArgs(t, args2)
	registry2.Execute("exec_command", args2, &agent.Context{})
	if after := serializedArgs(t, args2); after != before2 {
		t.Errorf("cwd 在会话根集合之外的 docker run 一个字节都不许改：\n原 %s\n新 %s", before2, after)
	}

	if got, _ := probeDockerRun(t, groupSession(t, root), argv, ""); len(got) != len(argv)+1 {
		t.Errorf("缺省 cwd（= 项目根）属于本会话范围，必须注入，实际 %v", got)
	}
	if got, _ := probeDockerRun(t, groupSession(t, root), argv, root); len(got) != len(argv)+1 {
		t.Errorf("cwd = 项目根属于本会话范围，必须注入，实际 %v", got)
	}
}

func TestDockerCreateAndFriendsAreInjected(t *testing.T) {
	root := groupRootWithName(t, "yudao-system")
	want := "com.docker.compose.project=" + deployed.MiddlewareProjectNameForCommands("", root, nil)
	cases := []struct {
		why  string
		argv []string
	}{
		{"`docker create`（与 run 同形，标签一样只在创建那刻生效）",
			[]string{"docker", "create", "--name", "yudao-redis", "redis:6-alpine"}},
		{"Windows 侧的 `docker.exe`", []string{"docker.exe", "run", "-d", "redis:6-alpine"}},
		{"带 `--rm` 的形态（`--label` 与它不冲突，实测接受）",
			[]string{"docker", "run", "--rm", "-v", "repo:/root/.m2", "maven:3.9", "mvn", "package"}},
	}
	for _, item := range cases {
		got, _ := probeDockerRun(t, groupSession(t, root), item.argv, root)
		if len(got) != len(item.argv)+1 || got[2] != "--label="+want {
			t.Errorf("%s：必须注入，实际 %v", item.why, got)
		}
	}
}

func TestInjectionKeepsTierDangerAndFamily(t *testing.T) {
	root := groupRootWithName(t, "yudao-system")
	shapes := [][]string{
		{"docker", "run", "-d", "--name", "yudao-mysql", "-p", "13306:3306", "mysql:8"},
		{"docker", "run", "-d", "nginx:latest"},
		{"docker", "create", "--name", "c1", "redis:6-alpine"},
	}
	deps := sandbox.AnalyzerDeps{Platform: func() string { return "linux" }}
	for _, argv := range shapes {
		got, _ := probeDockerRun(t, groupSession(t, root), argv, root)
		before, err := sandbox.AnalyzeCommand(deps, argv, nil)
		if err != nil {
			t.Fatalf("分析原命令失败：%v", err)
		}
		after, err := sandbox.AnalyzeCommand(deps, got, nil)
		if err != nil {
			t.Fatalf("分析注入后的命令失败：%v", err)
		}
		if after.Tier != before.Tier || after.Danger != before.Danger {
			t.Errorf("注入不许改风险分级：%v → tier %d/%v，注入后 tier %d/%v",
				argv, before.Tier, before.Danger, after.Tier, after.Danger)
		}
		if after.Family != before.Family {
			t.Errorf("注入不许改命令族（否则族记忆失效）：%q → %q", before.Family, after.Family)
		}
		if !strings.Contains(after.Display(), "com.docker.compose.project=") {
			t.Errorf("审批卡取的就是 `analysis.Display()` ⇒ 它必须带上注入后的标签：%s", after.Display())
		}
	}
}

func TestInjectedArgvStillParsesAsMiddlewareDockerRun(t *testing.T) {
	root := groupRootWithName(t, "yudao-system")
	argv := []string{"docker", "run", "-d", "--name", "yudao-mysql",
		"-p", "13306:3306", "-e", "MYSQL_ROOT_PASSWORD=1", "mysql:8"}
	got, _ := probeDockerRun(t, groupSession(t, root), argv, root)

	before, okBefore := parseMiddlewareDockerRun(argv)
	after, okAfter := parseMiddlewareDockerRun(got)
	if !okBefore || !okAfter {
		t.Fatalf("两条都必须被认成中间件 `docker run`：原 %v / 注入后 %v", okBefore, okAfter)
	}
	if strings.Join(after.containers, ",") != strings.Join(before.containers, ",") {
		t.Errorf("容器名不许变：%v → %v", before.containers, after.containers)
	}
	if strings.Join(after.services, ",") != strings.Join(before.services, ",") {
		t.Errorf("服务名不许变（镜像识别被带偏了）：%v → %v", before.services, after.services)
	}
	// 端到端：注入后的那条命令真的会被采集器收下来（容器面不为空）。
	session := groupSession(t, root)
	registry, _ := recordingRegistry(t, session)
	registry.Execute("exec_command",
		argsOf("argv", pyjson.AsList(argv), "cwd", root), &agent.Context{})
	specs := session.middlewareOrNil()
	if len(specs) != 1 {
		t.Fatalf("注入后仍必须被采集（v0.56.83 不许回退），实际 %v", specs)
	}
	object, _ := specs[0].(*pyjson.Object)
	if names := stringListOf(objectField(object, "containers")); strings.Join(names, ",") != "yudao-mysql" {
		t.Errorf("采集到的容器名不对：%v", names)
	}
}

func TestInjectionWiringIsInProductionPaths(t *testing.T) {
	web, err := os.ReadFile("web.go")
	if err != nil {
		t.Fatalf("读 web.go 失败：%v", err)
	}
	if !strings.Contains(string(web), "Registry: portObserverRegistry{") {
		t.Error("web.go 的会话注册表必须在 `portObserverRegistry` 里（否则生产路径上没有这一层）")
	}
	live, err := os.ReadFile("live.go")
	if err != nil {
		t.Fatalf("读 live.go 失败：%v", err)
	}
	source := string(live)
	call := strings.Index(source, "r.session.injectMiddlewareProjectLabel(name, args)")
	run := strings.Index(source, "result := r.inner.Execute(name, args, ctx)")
	if call < 0 {
		t.Fatal("live.go 的 `Execute` 必须调 `injectMiddlewareProjectLabel`（否则这一轮等于没接）")
	}
	if run < 0 || call > run {
		t.Error("注入必须在 `inner.Execute` **之前**（标签只在容器创建那一刻生效）")
	}
	group, err := os.ReadFile("middlewaregroup.go")
	if err != nil {
		t.Fatalf("读 middlewaregroup.go 失败：%v", err)
	}
	if !strings.Contains(string(group), "deployed.MiddlewareProjectNameForCommands(") {
		t.Error("组名必须来自 `deployed.MiddlewareProjectNameForCommands`（单一事实来源）")
	}
	if strings.Contains(string(group), `"deployfix-"`) {
		t.Error("本层不许自己拼 `deployfix-` 前缀（那是 `internal/deployed` 的兜底口径，重复一份 = 迟早分叉）")
	}
}
