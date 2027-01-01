package verify

import (
	"strings"
	"testing"

	"deployfix/src/internal/containercli"
	"deployfix/src/internal/models"
)

// backendFake 是这一组的最小假件：记下每一条 argv，按空格拼接查表回结果。
type backendFake struct {
	runs     map[string]RunResult
	recorded []string
}

func (f *backendFake) run(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
	key := strings.Join(argv, " ")
	f.recorded = append(f.recorded, key)
	if spec, present := f.runs[key]; present {
		copy := spec
		return &copy, nil
	}
	return &RunResult{Code: 0}, nil
}

func (f *backendFake) deps(base []string, backend containercli.Backend) Deps {
	return Deps{
		Run:            f.run,
		ResolveCompose: func() []string { return append([]string{}, base...) },
		Monotonic:      func() float64 { return 0 },
		Sleep:          func(float64) {},
		Container:      &backend,
	}
}

// depsByName 走「只给后端名」的那条惰性缝（生产 `ContainerBackend` 的形状）。
func (f *backendFake) depsByName(base []string, name string) Deps {
	return Deps{
		Run:              f.run,
		ResolveCompose:   func() []string { return append([]string{}, base...) },
		Monotonic:        func() float64 { return 0 },
		Sleep:            func(float64) {},
		ContainerBackend: func() string { return name },
	}
}

func hasArgv(recorded []string, want string) bool {
	for _, argv := range recorded {
		if argv == want {
			return true
		}
	}
	return false
}

func TestRestartCountsUsesPodmanWhenBackendIsPodman(t *testing.T) {
	fake := &backendFake{runs: map[string]RunResult{
		"podman compose ps -q": {Code: 0, Stdout: "abc123\n"},
		"podman inspect -f {{.Name}} {{.RestartCount}} abc123": {Code: 0,
			Stdout: "/proj-web-1 3\n"},
		// 若有人把 M0 的「一律降级」写回来，这条答案会让断言红（表里读得到 3）。
		"docker inspect -f {{.Name}} {{.RestartCount}} abc123": {Code: 0,
			Stdout: "/proj-web-1 9\n"},
	}}
	deps := fake.deps([]string{"podman", "compose"}, containercli.Backend{Name: containercli.Podman})
	counts, err := RestartCountsOf(deps, "/proj", nil)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !hasArgv(fake.recorded, "podman inspect -f {{.Name}} {{.RestartCount}} abc123") {
		t.Fatalf("后端是 podman 时必须用 podman inspect：%v", fake.recorded)
	}
	for _, argv := range fake.recorded {
		if strings.HasPrefix(argv, "docker ") {
			t.Fatalf("后端是 podman 时不该出现 docker 命令：%v", fake.recorded)
		}
	}
	if counts.Get("proj-web-1") != 3 {
		t.Fatalf("重启计数没读到（应来自 podman inspect）：%v", counts.ToObject())
	}
	if note := counts.DegradedNote(); note != "" {
		t.Fatalf("认得出的后端不该降级：%s", note)
	}
}

// 只给后端名（生产惰性缝）也要走 podman。
func TestRestartCountsUsesBackendNameSeam(t *testing.T) {
	fake := &backendFake{runs: map[string]RunResult{
		"podman compose ps -q": {Code: 0, Stdout: "abc123\n"},
		"podman inspect -f {{.Name}} {{.RestartCount}} abc123": {Code: 0,
			Stdout: "/proj-web-1 2\n"},
	}}
	counts, err := RestartCountsOf(fake.depsByName([]string{"podman", "compose"}, "podman"), "/proj", nil)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if counts.Get("proj-web-1") != 2 {
		t.Fatalf("只给后端名时也应调 podman inspect，实得 %v（calls=%v）",
			counts.ToObject(), fake.recorded)
	}
}

func TestRestartCountsDegradesOnUnknownBackend(t *testing.T) {
	fake := &backendFake{runs: map[string]RunResult{
		// 万一降级分支被挖空，这些"正常路径"的答案会让 inspect 真的被调到，断言当场红。
		"crictl compose ps -q": {Code: 0, Stdout: "abc123\n"},
		"docker inspect -f {{.Name}} {{.RestartCount}} abc123": {Code: 0,
			Stdout: "/proj-web-1 0\n"},
	}}
	deps := fake.deps([]string{"crictl", "compose"}, containercli.Backend{Name: "crictl"})
	counts, err := RestartCountsOf(deps, "/proj", nil)
	if err != nil {
		t.Fatalf("降级不该报错：%v", err)
	}
	for _, argv := range fake.recorded {
		if strings.Contains(argv, "inspect") {
			t.Fatalf("认不出来的后端不该调 inspect：%v", fake.recorded)
		}
	}
	note := counts.DegradedNote()
	if note == "" {
		t.Fatal("认不出来的后端必须给出降级说明，不许静默当 0")
	}
	for _, want := range []string{"crictl", "未取"} {
		if !strings.Contains(note, want) {
			t.Fatalf("降级说明缺 %q：%s", want, note)
		}
	}
	if len(counts.Counts) != 0 {
		t.Fatalf("降级时不该凭空造出计数：%v", counts.Counts)
	}
}

func TestVerifyComposeReportsUnknownBackendDegradeInLines(t *testing.T) {
	fake := &backendFake{runs: map[string]RunResult{
		"crictl compose up -d --pull missing": {Code: 0},
		"crictl compose ps --format {{.Service}} {{.Status}}": {Code: 0,
			Stdout: "web Up 4 seconds\n"},
		"docker inspect -f {{.Name}} {{.RestartCount}} abc123": {Code: 0,
			Stdout: "/proj-web-1 0\n"},
	}}
	deps := fake.deps([]string{"crictl", "compose"}, containercli.Backend{Name: "crictl"})
	ok, lines, err := VerifyCompose(deps, "/proj", []models.HealthTarget{}, nil, nil, true)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !ok {
		t.Fatalf("降级不该把部署判死（D15 口径）：%v", lines)
	}
	for _, argv := range fake.recorded {
		if strings.Contains(argv, "inspect") {
			t.Fatalf("认不出来的后端不该调 inspect：%v", fake.recorded)
		}
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "crictl") || !strings.Contains(joined, "未取重启计数") {
		t.Fatalf("输出里必须有降级说明（后端名 + 未取语义）：%v", lines)
	}
}

func TestRestartCountsKeepsDockerPathUnchanged(t *testing.T) {
	fake := &backendFake{runs: map[string]RunResult{
		"docker compose ps -q": {Code: 0, Stdout: "abc123\n"},
		"docker inspect -f {{.Name}} {{.RestartCount}} abc123": {Code: 0,
			Stdout: "/proj-web-1 3\n"},
	}}
	deps := fake.deps([]string{"docker", "compose"}, containercli.Backend{Name: containercli.Docker})
	counts, err := RestartCountsOf(deps, "/proj", nil)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !hasArgv(fake.recorded, "docker inspect -f {{.Name}} {{.RestartCount}} abc123") {
		t.Fatalf("后端是 docker 时必须照旧调 docker inspect：%v", fake.recorded)
	}
	if counts.Get("proj-web-1") != 3 {
		t.Fatalf("重启计数没读到：%v", counts.ToObject())
	}
	if note := counts.DegradedNote(); note != "" {
		t.Fatalf("docker 后端不该出现降级说明：%s", note)
	}
}

func TestRestartCountsWithoutBackendSeamTakesOldPath(t *testing.T) {
	fake := &backendFake{runs: map[string]RunResult{
		"docker compose ps -q": {Code: 0, Stdout: "abc123\n"},
		"docker inspect -f {{.Name}} {{.RestartCount}} abc123": {Code: 0,
			Stdout: "/proj-web-1 0\n"},
	}}
	deps := Deps{
		Run:            fake.run,
		ResolveCompose: func() []string { return []string{"docker", "compose"} },
	}
	counts, err := RestartCountsOf(deps, "/proj", nil)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !hasArgv(fake.recorded, "docker inspect -f {{.Name}} {{.RestartCount}} abc123") {
		t.Fatalf("空缝必须逐字走老路（仍然调 docker inspect）：%v", fake.recorded)
	}
	if note := counts.DegradedNote(); note != "" {
		t.Fatalf("空缝不该出现降级说明：%s", note)
	}
}

func TestVerifyDockerfileUsesPodmanArgv(t *testing.T) {
	fake := &backendFake{runs: map[string]RunResult{
		"podman build -t deployfix-probe:latest .": {Code: 0},
		"podman image inspect -f {{json .Config.ExposedPorts}} deployfix-probe:latest": {Code: 0,
			Stdout: "{}"},
		"podman run -d --name deployfix-probe-run deployfix-probe:latest": {Code: 0},
		"podman ps --filter name=deployfix-probe-run --format {{.Status}}": {Code: 0,
			Stdout: "Up 12 seconds"},
		"podman rm -f deployfix-probe-run": {Code: 0},
	}}
	deps := fake.deps([]string{"podman", "compose"}, containercli.Backend{Name: containercli.Podman})
	ok, lines, err := VerifyDockerfile(deps, "/proj", nil, true)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !ok {
		t.Fatalf("podman 后端应当验证成功，实得 %v", lines)
	}
	want := []string{
		"podman build -t deployfix-probe:latest .",
		"podman image inspect -f {{json .Config.ExposedPorts}} deployfix-probe:latest",
		"podman run -d --name deployfix-probe-run deployfix-probe:latest",
		"podman ps --filter name=deployfix-probe-run --format {{.Status}}",
		"podman rm -f deployfix-probe-run",
	}
	for _, argv := range want {
		if !hasArgv(fake.recorded, argv) {
			t.Fatalf("缺命令 %q，实得 %v", argv, fake.recorded)
		}
	}
	for _, argv := range fake.recorded {
		if strings.HasPrefix(argv, "docker ") {
			t.Fatalf("backend=podman 时不该出现 docker 命令：%v", fake.recorded)
		}
	}
	if !strings.Contains(strings.Join(lines, "\n"), "podman build: exit=0") {
		t.Fatalf("文案应点名实际跑的后端：%v", lines)
	}
}

func TestVerifyDockerfileDegradesOnUnknownBackend(t *testing.T) {
	fake := &backendFake{runs: map[string]RunResult{}}
	deps := fake.deps([]string{"crictl", "compose"}, containercli.Backend{Name: "crictl"})
	ok, lines, err := VerifyDockerfile(deps, "/proj", nil, true)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if ok {
		t.Fatalf("认不出来的后端不该判成功：%v", lines)
	}
	if len(fake.recorded) != 0 {
		t.Fatalf("认不出来的后端不该起任何容器命令：%v", fake.recorded)
	}
	joined := strings.Join(lines, "\n")
	for _, want := range []string{"crictl", "认不出", "未执行"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("降级说明缺 %q：%v", want, lines)
		}
	}
}

func TestVerifyDockerfileSilentWithoutBackendSeam(t *testing.T) {
	fake := &backendFake{runs: map[string]RunResult{
		"docker build -t deployfix-probe:latest .": {Code: 1, Stderr: "boom\n"},
	}}
	deps := Deps{
		Run:            fake.run,
		ResolveCompose: func() []string { return []string{"docker", "compose"} },
	}
	_, lines, err := VerifyDockerfile(deps, "/proj", nil, true)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !hasArgv(fake.recorded, "docker build -t deployfix-probe:latest .") {
		t.Fatalf("空缝必须走 docker 字面量：%v", fake.recorded)
	}
	for _, line := range lines {
		if strings.Contains(line, "本机后端是") || strings.Contains(line, "认不出") {
			t.Fatalf("空缝不该多说一句：%v", lines)
		}
	}
}

// DegradedNote 的边界：nil / 非降级 / 降级三档。
func TestRestartCountsDegradedNote(t *testing.T) {
	var nilCounts *RestartCounts
	if note := nilCounts.DegradedNote(); note != "" {
		t.Fatalf("nil 表不该给说明：%s", note)
	}
	if note := (&RestartCounts{Counts: map[string]int{}}).DegradedNote(); note != "" {
		t.Fatalf("没有降级标记就不该给说明：%s", note)
	}
	note := (&RestartCounts{Counts: map[string]int{}, DegradedBackend: "nerdctl"}).DegradedNote()
	if !strings.Contains(note, "nerdctl") || !strings.Contains(note, "未取") {
		t.Fatalf("降级说明要点名后端与「未取」：%s", note)
	}
}

func TestProductionWiresContainerBackend(t *testing.T) {
	deps := System(SystemOptions{GateEnv: func(string) string { return "" }})
	if deps.ContainerBackend == nil {
		t.Fatal("生产装配没接 ContainerBackend —— 这条缝会变成「写了没人走」")
	}
	if got := deps.ContainerBackend(); got != "docker" {
		t.Fatalf("闸门关着时按既有口径应回落到 docker，实得 %q", got)
	}
}

func TestExplicitContainerSeamWinsOverBackendName(t *testing.T) {
	fake := &backendFake{}
	deps := Deps{
		Run:              fake.run,
		ResolveCompose:   func() []string { return []string{"docker", "compose"} },
		ContainerBackend: func() string { return "docker" },
		Container:        &containercli.Backend{Name: containercli.Podman},
	}
	backend, known := containerBackend(deps)
	if !known || backend.Name != containercli.Podman {
		t.Fatalf("显式缝应优先（podman），实得 %q known=%v", backend.Name, known)
	}
}

// 不认识的后端名在 `ContainerBackend` 那一档同样要判成「不 known」。
func TestUnknownBackendNameIsNotKnown(t *testing.T) {
	deps := Deps{
		Run:              func([]string, string, int) (*RunResult, error) { return &RunResult{Code: 0}, nil },
		ResolveCompose:   func() []string { return []string{"crictl", "compose"} },
		ContainerBackend: func() string { return "crictl" },
	}
	backend, known := containerBackend(deps)
	if known {
		t.Fatalf("crictl 不是适配过的后端，不该判 known（否则会静默按 docker 跑）")
	}
	if backend.Name != "crictl" {
		t.Fatalf("降级说明里要点名它，实得 %q", backend.Name)
	}
}
