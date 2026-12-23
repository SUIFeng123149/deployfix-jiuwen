package verify

// 候选②（v0.56.116）的两条新行为，用**直接喂假件**的方式钉住 —— 不进金标：
// 这两条是 Go 侧新增的"验证策略"，参考实现里没有对位，塞进金标只会把新行为冻在
// 一份以 Python 为准的期望值里（下一个人改不动）。
//
//	① 老 compose 不认 `--pull` ⇒ 退回默认策略重跑一次，并把这件事写进 lines（不许判死）；
//	② `up` 撞上"容器重名" ⇒ 追加一句人话（这次部署很可能不是用 compose 起的）。

import (
	"strings"
	"testing"
)

// composeFake 是这一层最小可用的假件：Run 按 argv 的**空格拼接**查表并记账。
type composeFake struct {
	runs   [][]string
	script map[string]RunResult
}

func (f *composeFake) run(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
	f.runs = append(f.runs, append([]string{}, argv...))
	key := strings.Join(argv, " ")
	if result, ok := f.script[key]; ok {
		copy := result
		return &copy, nil
	}
	return &RunResult{Code: 1, Stderr: "unexpected: " + key}, nil
}

// ups 只挑出 `up` 那几条调用 —— v0.56.117 起 up 之前会多跑一次 `compose config`（候选① 的形态预检），
// 断言"up 的次序"时不该被它带偏。
func (f *composeFake) ups() [][]string {
	out := [][]string{}
	for _, argv := range f.runs {
		for _, part := range argv {
			if part == "up" {
				out = append(out, argv)
				break
			}
		}
	}
	return out
}

func (f *composeFake) deps() Deps {
	return Deps{
		Run:            f.run,
		ResolveCompose: func() []string { return []string{"docker", "compose"} },
		Monotonic:      func() float64 { return 0 },
		Sleep:          func(float64) {},
		IsDir:          func(string) bool { return false },
	}
}

func TestVerifyComposeRetriesWithoutPullFlagOnOldCLI(t *testing.T) {
	good := RunResult{Code: 0, Stdout: "Container web Started\n"}
	fake := &composeFake{
		script: map[string]RunResult{
			"docker compose up -d --pull missing":                  {Code: 1, Stderr: "unknown flag: --pull\n"},
			"docker compose up -d":                                 good,
			"docker compose ps -q":                                 {Code: 0, Stdout: "abc123\n"},
			"docker inspect -f {{.Name}} {{.RestartCount}} abc123": {Code: 0, Stdout: "/proj-web-1 0\n"},
			"docker compose ps --format {{.Service}} {{.Status}}":  {Code: 0, Stdout: "web Up 4 seconds\n"},
		},
	}
	ok, lines, err := VerifyCompose(fake.deps(), "/proj", nil, map[string]any{}, nil, true)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !ok {
		t.Fatalf("老 CLI 退回默认策略后应当通过，lines=%v", lines)
	}
	ups := fake.ups()
	if len(ups) < 2 || strings.Join(ups[0], " ") != "docker compose up -d --pull missing" ||
		strings.Join(ups[1], " ") != "docker compose up -d" {
		t.Fatalf("调用次序不对：%v", ups)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "不认 --pull") {
		t.Fatalf("lines 里应当写明「退回了默认拉取策略」：%v", lines)
	}
}

func TestVerifyComposeDoesNotRetryOnOtherFailures(t *testing.T) {
	fake := &composeFake{
		script: map[string]RunResult{
			"docker compose up -d --pull missing": {Code: 1, Stderr: "no such image\n"},
		},
	}
	ok, lines, err := VerifyCompose(fake.deps(), "/proj", nil, map[string]any{}, nil, true)
	if err != nil || ok {
		t.Fatalf("真的失败了就不许重试：ok=%v err=%v lines=%v", ok, err, lines)
	}
	if ups := fake.ups(); len(ups) != 1 {
		t.Fatalf("只该跑一次 up，实际 %v", ups)
	}
}

// ── 候选①（v0.56.117）：up **之前**先说「会不会撞名字」 ─────────────────────

func TestComposeFormPreflightWarnsOnForeignContainer(t *testing.T) {
	configJSON := `{"services":{"web":{"container_name":"deeptutor"},"db":{}}}`
	runs := map[string]RunResult{
		"docker compose config --format json": {Code: 0, Stdout: configJSON},
		`docker ps -a --format {{.Names}}|{{.Label "com.docker.compose.project"}}|{{.Label "com.docker.compose.project.config_files"}}`: {
			Code:   0,
			Stdout: "deeptutor||\nredis-web-1|myproj|\n",
		},
	}
	deps := Deps{
		Run: func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
			key := strings.Join(argv, " ")
			spec, ok := runs[key]
			if !ok {
				t.Fatalf("意外的 run：%s", key)
			}
			return &spec, nil
		},
	}
	lines := composeFormPreflight(deps, []string{"docker", "compose"}, "/proj")
	if len(lines) != 1 {
		t.Fatalf("应当只有一条提示，得到 %d 条：%v", len(lines), lines)
	}
	if !strings.Contains(lines[0], "deeptutor") || !strings.Contains(lines[0], "不是**") {
		t.Fatalf("提示没点出容器名 / 来源：%s", lines[0])
	}
}

func TestComposeFormPreflightFlagsOtherComposeProject(t *testing.T) {
	deps := Deps{
		Run: func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
			switch strings.Join(argv, " ") {
			case "docker compose config --format json":
				return &RunResult{Code: 0, Stdout: `{"services":{"web":{"container_name":"web"}}}`}, nil
			case `docker ps -a --format {{.Names}}|{{.Label "com.docker.compose.project"}}|{{.Label "com.docker.compose.project.config_files"}}`:
				return &RunResult{Code: 0, Stdout: "web|otherproj|\n"}, nil
			}
			t.Fatalf("意外的 run：%v", argv)
			return nil, nil
		},
	}
	lines := composeFormPreflight(deps, []string{"docker", "compose"}, "/proj")
	if len(lines) != 1 || !strings.Contains(lines[0], "otherproj") {
		t.Fatalf("应当点名另一个 compose 项目：%v", lines)
	}
}

// ── 候选①的下一半（v0.56.118）：**没写 container_name 的默认名**也要比 ──────────

func TestComposeFormPreflightCoversDefaultContainerNames(t *testing.T) {
	deps := Deps{
		Run: func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
			switch strings.Join(argv, " ") {
			case "docker compose config --format json":
				return &RunResult{Code: 0, Stdout: `{"name":"myproj","services":{"web":{}}}`}, nil
			case `docker ps -a --format {{.Names}}|{{.Label "com.docker.compose.project"}}|{{.Label "com.docker.compose.project.config_files"}}`:
				return &RunResult{Code: 0, Stdout: "myproj-web-1||\n"}, nil
			}
			t.Fatalf("意外的 run：%v", argv)
			return nil, nil
		},
	}
	lines := composeFormPreflight(deps, []string{"docker", "compose"}, "/proj")
	if len(lines) != 1 || !strings.Contains(lines[0], "myproj-web-1") {
		t.Fatalf("默认名（<project>-<service>-1）也要被认出来：%v", lines)
	}
}

func TestComposeFormPreflightIgnoresOwnProject(t *testing.T) {
	deps := Deps{
		Run: func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
			switch strings.Join(argv, " ") {
			case "docker compose config --format json":
				return &RunResult{Code: 0, Stdout: `{"name":"myproj","services":{"web":{"container_name":"deeptutor"}}}`}, nil
			case `docker ps -a --format {{.Names}}|{{.Label "com.docker.compose.project"}}|{{.Label "com.docker.compose.project.config_files"}}`:
				return &RunResult{Code: 0, Stdout: "deeptutor|myproj|\n"}, nil
			}
			t.Fatalf("意外的 run：%v", argv)
			return nil, nil
		},
	}
	// 本项目自己的容器：`up` 会照常重建它，**不是**冲突。把它说成冲突，会把正常部署吓停。
	if lines := composeFormPreflight(deps, []string{"docker", "compose"}, "/proj"); len(lines) != 0 {
		t.Fatalf("同一个 compose 项目的容器不该报冲突：%v", lines)
	}
}

func TestComposeFormPreflightDerivesProjectFromDir(t *testing.T) {
	deps := Deps{
		Run: func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
			switch strings.Join(argv, " ") {
			case "docker compose config --format json":
				// 老一点的 compose 不给 `name` ⇒ 只能按部署目录名推。
				return &RunResult{Code: 0, Stdout: `{"services":{"api":{}}}`}, nil
			case `docker ps -a --format {{.Names}}|{{.Label "com.docker.compose.project"}}|{{.Label "com.docker.compose.project.config_files"}}`:
				return &RunResult{Code: 0, Stdout: "my_app-api-1||\n"}, nil
			}
			t.Fatalf("意外的 run：%v", argv)
			return nil, nil
		},
	}
	lines := composeFormPreflight(deps, []string{"docker", "compose"}, "/srv/My_App")
	if len(lines) != 1 || !strings.Contains(lines[0], "my_app-api-1") {
		t.Fatalf("目录名 My_App 应当折成项目名 my_app：%v", lines)
	}
}

// ── 候选①（v0.56.119）：项目名要按 **这次 up 真正用的那个** 取 ─────────────────

func TestComposeFormPreflightHonorsProjectFlag(t *testing.T) {
	deps := Deps{
		Run: func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
			switch strings.Join(argv, " ") {
			case "docker compose -p other config --format json":
				// 老 compose 不给 `name`：项目名只能从命令行 `-p` 来。
				return &RunResult{Code: 0, Stdout: `{"services":{"api":{}}}`}, nil
			case `docker ps -a --format {{.Names}}|{{.Label "com.docker.compose.project"}}|{{.Label "com.docker.compose.project.config_files"}}`:
				return &RunResult{Code: 0, Stdout: "other-api-1||\nmy_app-api-1||\n"}, nil
			}
			t.Fatalf("意外的 run：%v", argv)
			return nil, nil
		},
	}
	lines := composeFormPreflight(deps, []string{"docker", "compose", "-p", "other"}, "/srv/My_App")
	// 命令行给了 -p other ⇒ 这次 up 建的是 other-api-1；按目录名推的 my_app-api-1 是**另一回事**。
	if len(lines) != 1 || !strings.Contains(lines[0], "other-api-1") {
		t.Fatalf("应当按 -p 的项目名比：%v", lines)
	}
}

func TestComposeFormPreflightSilentForGuessedNameWithForeignProject(t *testing.T) {
	deps := Deps{
		Run: func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
			switch strings.Join(argv, " ") {
			case "docker compose config --format json":
				return &RunResult{Code: 0, Stdout: `{"services":{"web":{}}}`}, nil
			case `docker ps -a --format {{.Names}}|{{.Label "com.docker.compose.project"}}|{{.Label "com.docker.compose.project.config_files"}}`:
				return &RunResult{Code: 0, Stdout: "my_app-web-1|someoneelse|/x/compose.yml\n"}, nil
			}
			t.Fatalf("意外的 run：%v", argv)
			return nil, nil
		},
	}
	// 默认名是**按项目名推**的：现场那个 my_app-web-1 既然属于别的项目，说明我们推的项目名不对，
	// 这次 up 根本不会用到这个名字 ⇒ 报出来就是假警报。
	if lines := composeFormPreflight(deps, []string{"docker", "compose"}, "/srv/My_App"); len(lines) != 0 {
		t.Fatalf("猜出来的默认名 + 别人的项目 ⇒ 不该报警：%v", lines)
	}
}

func TestComposeFormPreflightNotesDifferentComposeFile(t *testing.T) {
	deps := Deps{
		Run: func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
			switch strings.Join(argv, " ") {
			case "docker compose -f /proj/compose.yml config --format json":
				return &RunResult{Code: 0, Stdout: `{"name":"myproj","services":{"web":{"container_name":"deeptutor"}}}`}, nil
			case `docker ps -a --format {{.Names}}|{{.Label "com.docker.compose.project"}}|{{.Label "com.docker.compose.project.config_files"}}`:
				return &RunResult{Code: 0, Stdout: "deeptutor|myproj|/srv/OTHER/compose.yml\n"}, nil
			}
			t.Fatalf("意外的 run：%v", argv)
			return nil, nil
		},
	}
	lines := composeFormPreflight(deps, []string{"docker", "compose", "-f", "/proj/compose.yml"}, "/proj")
	// 同一个项目名、另一份 compose 文件：up 会按**这一份**把它重建掉 —— 是提示，不是冲突。
	if len(lines) != 1 || !strings.Contains(lines[0], "另一份") || strings.Contains(lines[0], "⚠") {
		t.Fatalf("应当给一句不带告警的提示：%v", lines)
	}
}

// ── 候选①（v0.56.120）：`COMPOSE_PROJECT_NAME` 这一档 ────────────────────────

func TestComposeFormPreflightHonorsProjectNameEnv(t *testing.T) {
	psCalls := 0
	deps := Deps{
		Getenv: func(name string) string {
			if name == "COMPOSE_PROJECT_NAME" {
				return "Env_Proj"
			}
			return ""
		},
		Run: func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
			switch strings.Join(argv, " ") {
			case "docker compose config --format json":
				// 老 CLI 不给 `name` ⇒ 项目名只能靠 `-p` 或 `COMPOSE_PROJECT_NAME`。
				return &RunResult{Code: 0, Stdout: `{"services":{"web":{}}}`}, nil
			case `docker ps -a --format {{.Names}}|{{.Label "com.docker.compose.project"}}|{{.Label "com.docker.compose.project.config_files"}}`:
				psCalls++
				return &RunResult{Code: 0, Stdout: "env_proj-web-1||\n"}, nil
			}
			t.Fatalf("意外的 run：%v", argv)
			return nil, nil
		},
	}
	lines := composeFormPreflight(deps, []string{"docker", "compose"}, "/srv/whatever")
	// 环境变量给了项目名 ⇒ 这次 up 建的是 env_proj-web-1（按 compose 的规矩还会小写化）。
	if len(lines) != 1 || !strings.Contains(lines[0], "env_proj-web-1") {
		t.Fatalf("应当按 COMPOSE_PROJECT_NAME 比：%v", lines)
	}
}

// TestComposeFormPreflightIssuesSinglePsCall（候选②）：不管有几个服务，`docker ps` 只跑一次。
// 逐个名字去过滤会变成 N 次往返，而且本次要看的恰恰是「别人的容器」——按本项目名过滤会把它们滤掉。
func TestComposeFormPreflightIssuesSinglePsCall(t *testing.T) {
	psCalls := 0
	deps := Deps{
		Run: func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
			switch strings.Join(argv, " ") {
			case "docker compose config --format json":
				return &RunResult{Code: 0, Stdout: `{"name":"p","services":{"a":{},"b":{},"c":{},"d":{}}}`}, nil
			case `docker ps -a --format {{.Names}}|{{.Label "com.docker.compose.project"}}|{{.Label "com.docker.compose.project.config_files"}}`:
				psCalls++
				return &RunResult{Code: 0, Stdout: "p-a-1||\np-b-1|other|/x/c.yml\n"}, nil
			}
			t.Fatalf("意外的 run：%v", argv)
			return nil, nil
		},
	}
	composeFormPreflight(deps, []string{"docker", "compose"}, "/proj")
	if psCalls != 1 {
		t.Fatalf("`docker ps` 应当只跑一次，实际 %d 次", psCalls)
	}
}
func TestNormalizeComposeName(t *testing.T) {
	cases := map[string]string{
		"My_App":     "my_app",
		"proj.1":     "proj1",
		"-lead":      "lead",
		"  Mixed-9 ": "mixed-9",
		"":           "",
		"中文":         "",
	}
	for in, want := range cases {
		if got := normalizeComposeName(in); got != want {
			t.Fatalf("normalizeComposeName(%q) = %q，期望 %q", in, got, want)
		}
	}
}

func TestComposeFormPreflightSilentWhenNothingToCompare(t *testing.T) {
	cases := map[string]func(argv []string) (*RunResult, error){
		"老 compose 不认 --format": func(argv []string) (*RunResult, error) {
			if argv[2] == "config" {
				return &RunResult{Code: 1, Stderr: "unknown flag: --format"}, nil
			}
			return &RunResult{Code: 0, Stdout: "x|\n"}, nil
		},
		"compose 没声明 container_name": func(argv []string) (*RunResult, error) {
			if argv[2] == "config" {
				return &RunResult{Code: 0, Stdout: `{"services":{"web":{}}}`}, nil
			}
			return nil, nil
		},
		"docker ps 起不来": func(argv []string) (*RunResult, error) {
			if argv[2] == "config" {
				return &RunResult{Code: 0, Stdout: `{"services":{"web":{"container_name":"web"}}}`}, nil
			}
			return &RunResult{Code: 1, Stderr: "Cannot connect to the Docker daemon"}, nil
		},
	}
	for name, run := range cases {
		deps := Deps{Run: func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
			return run(argv)
		}}
		if lines := composeFormPreflight(deps, []string{"docker", "compose"}, "/proj"); len(lines) != 0 {
			t.Fatalf("%s：应当静默跳过，得到 %v", name, lines)
		}
	}
}

func TestComposeNameConflictHint(t *testing.T) {
	conflict := &RunResult{Code: 1, Stderr: "Error response from daemon: Conflict. " +
		"The container name \"/deeptutor\" is already in use by container \"abc\".\n"}
	hint := composeNameConflictHint(conflict)
	if hint == "" {
		t.Fatal("撞上容器重名时必须给一句人话（现场第一次 mark_done 就栽在这里）")
	}
	if !strings.Contains(hint, "docker run") || !strings.Contains(hint, "compose") {
		t.Fatalf("提示要点名「这次部署可能不是 compose 起的」：%q", hint)
	}
	if composeNameConflictHint(&RunResult{Code: 1, Stderr: "port is already allocated"}) != "" {
		t.Fatal("端口占用不是容器重名，不该套这句话")
	}
}
