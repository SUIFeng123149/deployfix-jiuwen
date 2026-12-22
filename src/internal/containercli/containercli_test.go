package containercli_test

import (
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/containercli"
)

// 后端 → 期望 argv 的**表驱动**判据（卡里点名的两条就长在这张表里）：
//
//	backend=podman  ⇒ podman build … / podman inspect … / podman pull … …
//	backend=nerdctl ⇒ compose ps **降级**成 nerdctl ps -a + 一句说明
//	backend=docker  ⇒ 与改造前写死的 docker … 字面量**逐字节相同**
//
// docker 那一列同时是**反证**：把任一构造器改成永远返回 docker 字面量，podman 列当场红。
func TestBuildArgvPerBackend(t *testing.T) {
	cases := []struct {
		what string
		got  []string
		want []string
	}{
		{
			what: "build（podman，带 -f）",
			got:  containercli.Backend{Name: containercli.Podman}.Build("img:1", "Dockerfile", "."),
			want: []string{"podman", "build", "-t", "img:1", "-f", "Dockerfile", "."},
		},
		{
			what: "build（nerdctl，带 -f）",
			got:  containercli.Backend{Name: containercli.Nerdctl}.Build("img:1", "Dockerfile.dev", "/ctx"),
			want: []string{"nerdctl", "build", "-t", "img:1", "-f", "Dockerfile.dev", "/ctx"},
		},
		{
			what: "build（docker，不带 -f）",
			got:  containercli.Backend{Name: containercli.Docker}.Build("img:1", "", "."),
			want: []string{"docker", "build", "-t", "img:1", "."},
		},
		{
			what: "inspect -f（podman）",
			got:  containercli.Backend{Name: containercli.Podman}.InspectFormat("/x", "{{.Name}} {{.RestartCount}}"),
			want: []string{"podman", "inspect", "-f", "{{.Name}} {{.RestartCount}}", "/x"},
		},
		{
			what: "inspect -f 多容器（nerdctl）",
			got:  containercli.Backend{Name: containercli.Nerdctl}.InspectFormatMany("{{.Name}}", []string{"a", "b"}),
			want: []string{"nerdctl", "inspect", "-f", "{{.Name}}", "a", "b"},
		},
		{
			what: "run（podman）",
			got:  containercli.Backend{Name: containercli.Podman}.Run("-d", "--name", "probe", "img:1"),
			want: []string{"podman", "run", "-d", "--name", "probe", "img:1"},
		},
		{
			what: "rm（nerdctl）",
			got:  containercli.Backend{Name: containercli.Nerdctl}.Rm("probe"),
			want: []string{"nerdctl", "rm", "-f", "probe"},
		},
		{
			what: "images（podman，无 ref）",
			got:  containercli.Backend{Name: containercli.Podman}.Images(""),
			want: []string{"podman", "images"},
		},
		{
			what: "images（podman，带 ref）",
			got:  containercli.Backend{Name: containercli.Podman}.Images("nginx:1"),
			want: []string{"podman", "images", "nginx:1"},
		},
		{
			what: "ps（docker）",
			got:  containercli.Backend{Name: containercli.Docker}.Ps(),
			want: []string{"docker", "ps"},
		},
		{
			what: "pull（podman）",
			got:  containercli.Backend{Name: containercli.Podman}.PullImage("nginx:1"),
			want: []string{"podman", "pull", "nginx:1"},
		},
		{
			what: "tag（nerdctl）",
			got:  containercli.Backend{Name: containercli.Nerdctl}.Tag("mirror/nginx:1", "nginx:1"),
			want: []string{"nerdctl", "tag", "mirror/nginx:1", "nginx:1"},
		},
		{
			what: "image inspect（podman）",
			got:  containercli.Backend{Name: containercli.Podman}.ImageInspect("img:1"),
			want: []string{"podman", "image", "inspect", "img:1"},
		},
		{
			what: "image inspect -f（docker）",
			got: containercli.Backend{Name: containercli.Docker}.ImageInspectFormat("img:1",
				"{{json .Config.ExposedPorts}}"),
			want: []string{"docker", "image", "inspect", "-f", "{{json .Config.ExposedPorts}}", "img:1"},
		},
	}
	for _, c := range cases {
		if got, want := strings.Join(c.got, " "), strings.Join(c.want, " "); got != want {
			t.Errorf("%s：argv 应为 %q，实得 %q", c.what, want, got)
		}
	}
}

// **逐字节**判据：docker 后端（含零值 / 未知后端名）造出来的 argv 必须与改造前 verify 里
// 写死的字面量一个字都不差 —— 金标 compose / dockerfile 域的 calls 就是这条的落地。
//
// 反证：任何一个构造器被改成「永远返回 docker 字面量」，上面那张表的 podman 列立刻红；
// 反过来，若把 docker 那一档写错（多一个 flag / 少一个空格），这一条红。
func TestDockerBackendIsByteIdenticalToLegacyLiterals(t *testing.T) {
	backends := []struct {
		name    string
		backend containercli.Backend
	}{
		{"显式 docker", containercli.Backend{Name: containercli.Docker}},
		{"零值（空 Name）", containercli.Backend{}},
		{"未知后端名", containercli.Backend{Name: "crictl"}},
	}
	for _, row := range backends {
		backend := row.backend
		// 改造前 verify/compose.go 与 verify/dockerfile.go 里那几行字面量，原样抄在这里。
		legacy := []struct {
			what string
			got  []string
			want []string
		}{
			{"重启计数 inspect",
				backend.InspectFormatMany("{{.Name}} {{.RestartCount}}", []string{"abc123"}),
				[]string{"docker", "inspect", "-f", "{{.Name}} {{.RestartCount}}", "abc123"}},
			{"docker build（无 -f）",
				backend.Build("deployfix-probe:latest", "", "."),
				[]string{"docker", "build", "-t", "deployfix-probe:latest", "."}},
			{"docker build（有 -f）",
				backend.Build("deployfix-probe:latest", "Dockerfile.dev", "."),
				[]string{"docker", "build", "-t", "deployfix-probe:latest", "-f", "Dockerfile.dev", "."}},
			{"docker image inspect -f",
				backend.ImageInspectFormat("deployfix-probe:latest", "{{json .Config.ExposedPorts}}"),
				[]string{"docker", "image", "inspect", "-f", "{{json .Config.ExposedPorts}}",
					"deployfix-probe:latest"}},
			{"docker run（无端口）",
				backend.Run("-d", "--name", "deployfix-probe-run", "deployfix-probe:latest"),
				[]string{"docker", "run", "-d", "--name", "deployfix-probe-run",
					"deployfix-probe:latest"}},
			{"docker run（映射端口）",
				backend.Run("-d", "--name", "deployfix-probe-run", "-p", "127.0.0.1:49152:80",
					"deployfix-probe:latest"),
				[]string{"docker", "run", "-d", "--name", "deployfix-probe-run", "-p",
					"127.0.0.1:49152:80", "deployfix-probe:latest"}},
			{"docker rm -f",
				backend.Rm("deployfix-probe-run"),
				[]string{"docker", "rm", "-f", "deployfix-probe-run"}},
			{"docker ps --filter --format",
				backend.PsWith("--filter", "name=deployfix-probe-run", "--format", "{{.Status}}"),
				[]string{"docker", "ps", "--filter", "name=deployfix-probe-run", "--format",
					"{{.Status}}"}},
			{"docker logs",
				backend.Logs("deployfix-probe-run"),
				[]string{"docker", "logs", "deployfix-probe-run"}},
			{"docker compose ps --format",
				backend.ComposePsFormat([]string{"docker", "compose"}).Argv,
				[]string{"docker", "compose", "ps", "--format", "{{.Service}} {{.Status}}"}},
			{"docker compose ps --format（带 -f）",
				backend.ComposePsFormat([]string{"docker", "compose", "-f", "compose.yml"}).Argv,
				[]string{"docker", "compose", "-f", "compose.yml", "ps", "--format",
					"{{.Service}} {{.Status}}"}},
			{"pull / tag",
				append(backend.PullImage("nginx:1"), backend.Tag("mirror/nginx:1", "nginx:1")...),
				[]string{"docker", "pull", "nginx:1", "docker", "tag", "mirror/nginx:1", "nginx:1"}},
		}
		for _, item := range legacy {
			// 用  拼接：比空格更严（能看出空元素与多余空格），但可读。
			if strings.Join(item.got, "") != strings.Join(item.want, "") {
				t.Errorf("%s / %s：argv 与改造前的 docker 字面量不一致 / 旧: %q / 新: %q",
					row.name, item.what, item.want, item.got)
			}
		}
		if !backend.IsDocker() {
			t.Errorf("%s：IsDocker 应当为真（否则调用方没法判「会不会改变老行为」）", row.name)
		}
	}
}

// ── nerdctl 的 compose ps 降级（卡里点名的那条坑）───────────────────────────

// 判据：nerdctl ⇒ 降级 argv + **如实说明**（含后端名与「降级」语义）；docker/podman ⇒
// 原样模板查询、**不许**出现降级说明。
func TestComposePsFormatDegradesOnNerdctl(t *testing.T) {
	nerdctl := containercli.Backend{Name: containercli.Nerdctl}
	ps := nerdctl.ComposePsFormat([]string{"nerdctl", "compose"})
	if !ps.Degraded {
		t.Fatal("nerdctl 的 compose ps 必须降级（它不认 --format 模板）")
	}
	if got, want := strings.Join(ps.Argv, " "), "nerdctl ps -a"; got != want {
		t.Fatalf("降级后的 argv 应为 %q，实得 %q", want, got)
	}
	if ps.Format != "" {
		t.Fatalf("降级后不该再声称有模板，实得 %q", ps.Format)
	}
	for _, want := range []string{"nerdctl", "降级", "ps -a"} {
		if !strings.Contains(ps.Note, want) {
			t.Fatalf("降级说明缺 %q：%s", want, ps.Note)
		}
	}
	// base 为空时也必须降级（调用方常常直接传 nil）。
	if got := strings.Join(nerdctl.ComposePsFormat(nil).Argv, " "); got != "nerdctl ps -a" {
		t.Fatalf("base 为空时也必须是降级写法，实得 %q", got)
	}

	for _, name := range []string{containercli.Docker, containercli.Podman, ""} {
		backend := containercli.Backend{Name: name}
		ps := backend.ComposePsFormat([]string{backend.CLI() + "-compose"})
		if ps.Degraded || ps.Note != "" {
			t.Fatalf("%q 后端不该降级：%+v", name, ps)
		}
		if ps.Format != containercli.DefaultComposePsFormat {
			t.Fatalf("%q 后端的模板应为默认值，实得 %q", name, ps.Format)
		}
	}
}

// 自定义模板（deployed 那一档用 {{.Service}} {{.State}}）也要能被 nerdctl 降级拦下 ——
// 这正是卡里点名的「--format {{.State}} 字段 nerdctl 不支持」。
func TestComposePsFormatOfDegradesForStateTemplate(t *testing.T) {
	nerdctl := containercli.Backend{Name: containercli.Nerdctl}
	ps := nerdctl.ComposePsFormatOf([]string{"nerdctl", "compose"}, "{{.Service}} {{.State}}")
	if !ps.Degraded || !strings.Contains(ps.Note, "{{.Service}} {{.State}}") {
		t.Fatalf("降级说明必须点名那个模板：%+v", ps)
	}
	podman := containercli.Backend{Name: containercli.Podman}
	ok := podman.ComposePsFormatOf([]string{"podman", "compose"}, "{{.Service}} {{.State}}")
	want := "podman compose ps --format {{.Service}} {{.State}}"
	if ok.Degraded || strings.Join(ok.Argv, " ") != want {
		t.Fatalf("podman 应当原样带模板，实得 %+v", ok)
	}
}

// ── Resolve：复用 compose 的探测结论（不自己再探一遍）────────────────────────

// 假件挂在 Which + Run 上（与生产同一条路）：只有 available 那条探测命令返回 0。
func fakeComposeDeps(available string) compose.Deps {
	return compose.Deps{
		Which: func(name string) string { return "/usr/bin/" + name },
		Run: func(argv []string, _ time.Duration) (int, string, error) {
			if strings.Join(argv, " ") == available {
				return 0, "Docker Compose version v2.24.5", nil
			}
			return -1, "", nil
		},
		Now:     func() float64 { return 0 },
		GateEnv: func(string) string { return "" },
	}
}

func TestResolveFollowsComposeProbe(t *testing.T) {
	cases := []struct {
		name    string
		probe   string // 哪条探测命令返回 0（"" = 都不返回）
		wantCLI string
		wantPs  string
	}{
		{"docker compose", "docker compose version --short", "docker",
			"docker compose ps --format {{.Service}} {{.Status}}"},
		{"podman compose", "podman compose version --short", "podman",
			"podman compose ps --format {{.Service}} {{.Status}}"},
		{"nerdctl compose", "nerdctl compose --help", "nerdctl", "nerdctl ps -a"},
	}
	for _, c := range cases {
		compose.InvalidateCache()
		backend := containercli.Resolve(fakeComposeDeps(c.probe))
		if backend.Name != c.wantCLI {
			t.Fatalf("%s：后端应为 %q，实得 %q（ComposeArgv=%v）", c.name, c.wantCLI,
				backend.Name, backend.ComposeArgv)
		}
		if got := strings.Join(backend.ComposePsFormat(nil).Argv, " "); got != c.wantPs {
			t.Fatalf("%s：compose ps 应为 %q，实得 %q", c.name, c.wantPs, got)
		}
	}
	compose.InvalidateCache()
}

// 探测全落空 ⇒ 回落 docker（= 今天的行为），不是空后端。
func TestResolveFallsBackToDockerWhenNothingDetected(t *testing.T) {
	compose.InvalidateCache()
	defer compose.InvalidateCache()
	backend := containercli.Resolve(fakeComposeDeps(""))
	if backend.Name != containercli.Docker {
		t.Fatalf("全落空时应回落 docker，实得 %q", backend.Name)
	}
	if got, want := strings.Join(backend.ComposeArgv, " "), "docker compose"; got != want {
		t.Fatalf("ComposeArgv 应为 %q，实得 %q", want, got)
	}
}

// FromComposeCmd 是纯函数：未知 CLI / 空 argv ⇒ Default（不猜）。
func TestFromComposeCmdNeverGuesses(t *testing.T) {
	for _, cmd := range [][]string{nil, {}, {"crictl", "compose"}} {
		backend := containercli.FromComposeCmd(cmd)
		if backend.Name != containercli.Docker {
			t.Fatalf("%v 应回落 docker，实得 %q", cmd, backend.Name)
		}
	}
	backend := containercli.FromComposeCmd([]string{"docker-compose"})
	if backend.Name != containercli.Docker {
		t.Fatalf("standalone docker-compose 属 docker 家族，实得 %q", backend.Name)
	}
	if backend.CLI() != "docker" {
		t.Fatalf("standalone docker-compose 的容器 CLI 应是 docker，实得 %q", backend.CLI())
	}
}

// ComposeArgv 必须是副本：调用方原地改它不许污染后端结论（否则「后端」会漂）。
func TestFromComposeCmdCopiesArgv(t *testing.T) {
	source := []string{"podman", "compose"}
	backend := containercli.FromComposeCmd(source)
	source[0] = "docker"
	if backend.ComposeArgv[0] != "podman" {
		t.Fatalf("ComposeArgv 不该与入参共享底层数组：%v", backend.ComposeArgv)
	}
}

// BackendFromName 是「只知道后端名」那一档的纯函数：名字 → 完整结论。
func TestBackendFromName(t *testing.T) {
	cases := []struct {
		name    string
		wantCLI string
		wantPs  string
	}{
		{containercli.Docker, "docker", "docker compose ps --format {{.Service}} {{.Status}}"},
		{containercli.Podman, "podman", "podman compose ps --format {{.Service}} {{.Status}}"},
		// nerdctl 的 compose ps 一律降级 —— 名字一进来就要带上这条坑。
		{containercli.Nerdctl, "nerdctl", "nerdctl ps -a"},
		{"crictl", "docker", "docker compose ps --format {{.Service}} {{.Status}}"},
		{"", "docker", "docker compose ps --format {{.Service}} {{.Status}}"},
	}
	for _, c := range cases {
		backend := containercli.BackendFromName(c.name)
		if backend.CLI() != c.wantCLI {
			t.Errorf("%q 的 CLI 应为 %q，实得 %q", c.name, c.wantCLI, backend.CLI())
		}
		if got := strings.Join(backend.ComposePsFormat(nil).Argv, " "); got != c.wantPs {
			t.Errorf("%q 的 compose ps 应为 %q，实得 %q", c.name, c.wantPs, got)
		}
	}
}
