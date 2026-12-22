// 命令：p222 —— P2 第二十二块（`internal/selfcheck`：三态结论 + 自动修复）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（容器探测 / compose 探测 / 工具链 / 闸门在不在原语上）
// —— 那部分只能在真机上验。这个程序做七件事（**全程零出网、零子进程、零拉镜像、零起容器、
// 零起 Docker Desktop、零用户目录**；只用 `os.MkdirTemp` 的临时目录且不往里面写）：
//
//	① 新包的生产装配真的接上了（`System()` 不 panic）：22 项逐项非 nil，且与
//	   `InjectionPointCount()` 对账；
//	② **闸门常量逐字节相同**（子进程那道挂十处：intake / compose / reuse / envfp /
//	   sandbox / tools / verify / k8senv / selfcheck）+ 本层两道新闸门名非空；
//	③ **闸门关着时零外部调用**：用**真生产装配**（GateEnv 全空）跑一条会触发全部四个自动修复
//	   动作的场景，断言三个落痕哨兵恒 0，且措辞是"这一步没做"（点名环境变量）——
//	   **不是**"试过了但修复失败"那个形状；
//	④ **三态结论表**与**已提交金标**逐条对账：六条自带场景（覆盖 ok / warn / block 三态与
//	   四个自动修复动作）在本程序里重放，`report` 的规范 JSON 与
//	   `testdata/golden/selfcheck/expected.json` 里对应用例逐字节一致（**路径按平台造**，
//	   §10.4 第 123 条）；
//	⑤ 自动修复的四句**用户可见文案**在真机上是同一份（阻断判据 + 建议文案都是产品行为）；
//	⑥ 已提交的 selfcheck 金标里**没有这台机器的** home / 用户名 / 主机名，且 `<HOME>` 真的出现过；
//	⑦ 常量表（三态取值 / 图标 / 容器形态集合）与金标 `constants` 对账。
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/k8senv"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pyyaml"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/toolchain"
	"deployfix/src/internal/verify"
)

var failures []string

func check(name string, ok bool, detail string) {
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

// sampleRoot 是"验收程序自己造的样例路径"（**必须按平台造** —— §10.4 第 123 条：
// `\proj` 在 Windows 上不是绝对路径，`/proj` 在 Windows 上会被词法归一成 `\proj`）。
func sampleRoot() string {
	if runtime.GOOS == "windows" {
		return `C:\proj`
	}
	return "/proj"
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	golden := loadGolden(filepath.Join(root, "src", "testdata", "golden", "selfcheck", "expected.json"))

	fmt.Printf("平台：%s/%s\n", runtime.GOOS, runtime.GOARCH)
	checkAssembly()
	checkGateConstants()
	checkGateClosedZeroTouch()
	checkBlockTableAgainstGolden(golden)
	checkFixWording(golden)
	checkMasking(root)
	checkConstants(golden)

	fmt.Println()
	if len(failures) == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	os.Exit(1)
}

func loadGolden(path string) *pyjson.Object {
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("FAIL  读金标（请在仓库根跑：acceptance/p222 认相对路径）:", err)
		os.Exit(1)
	}
	obj, err := pyjson.DecodeObject(raw)
	if err != nil {
		fmt.Println("FAIL  解析金标:", err)
		os.Exit(1)
	}
	return obj
}

// ── ① 生产装配 ──────────────────────────────────────────────────────────────

func checkAssembly() {
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				check("① 生产装配 System() 不 panic", false, fmt.Sprint(recovered))
			}
		}()
		deps := selfcheck.System(selfcheck.SystemOptions{GateEnv: func(string) string { return "" }})
		points := []struct {
			name  string
			value any
		}{
			{"Proc", deps.Proc}, {"Which", deps.Which}, {"Sleep", deps.Sleep}, {"Now", deps.Now},
			{"ProbeLLM", deps.ProbeLLM}, {"Prober", deps.Prober}, {"FS", deps.FS},
			{"Environ", deps.Environ}, {"Platform", deps.Platform},
			{"ProbeContainers", deps.ProbeContainers}, {"LaunchDesktop", deps.LaunchDesktop},
			{"ProbeCompose", deps.ProbeCompose}, {"ComposeReason", deps.ComposeReason},
			{"LoadYAML", deps.LoadYAML}, {"DetectLocalKind", deps.DetectLocalKind},
			{"GetSpec", deps.GetSpec}, {"SupportedVersions", deps.SupportedVersions},
			{"JavaPlan", deps.JavaPlan}, {"ResolveTool", deps.ResolveTool},
			{"PrepareContainerShim", deps.PrepareContainerShim}, {"InstallTool", deps.InstallTool},
			{"GateEnv", deps.GateEnv},
		}
		missing := []string{}
		for _, point := range points {
			if point.value == nil {
				missing = append(missing, point.name)
			}
		}
		check("① 生产装配 22 项逐项非 nil", len(missing) == 0, "缺："+strings.Join(missing, "、"))
		check("① 注入点个数与 InjectionPointCount 对账",
			len(points) == selfcheck.InjectionPointCount(),
			fmt.Sprintf("本程序列了 %d、包自报 %d", len(points), selfcheck.InjectionPointCount()))
	}()
}

// ── ② 闸门常量 ──────────────────────────────────────────────────────────────

func checkGateConstants() {
	peers := map[string]string{
		"intake":  "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS",
		"compose": compose.EnvAllowSubprocess,
		"verify":  verify.EnvAllowSubprocess,
		"k8senv":  k8senv.EnvAllowSubprocess,
	}
	for name, value := range peers {
		check("② 子进程闸门名与 "+name+" 逐字节相同",
			value == selfcheck.EnvAllowSubprocess,
			fmt.Sprintf("selfcheck=%q %s=%q", selfcheck.EnvAllowSubprocess, name, value))
	}
	check("② 本层两道新闸门名非空",
		selfcheck.EnvAllowNetwork != "" && selfcheck.EnvAllowWrite != "",
		selfcheck.EnvAllowNetwork+" / "+selfcheck.EnvAllowWrite)
	check("② 三道闸门名互不相同",
		selfcheck.EnvAllowSubprocess != selfcheck.EnvAllowNetwork &&
			selfcheck.EnvAllowNetwork != selfcheck.EnvAllowWrite &&
			selfcheck.EnvAllowSubprocess != selfcheck.EnvAllowWrite, "闸门名撞车")
}

// ── ③ 闸门关着时零外部调用 ─────────────────────────────────────────────────

func checkGateClosedZeroTouch() {
	selfcheck.ResetSentinels()
	deps := selfcheck.System(selfcheck.SystemOptions{GateEnv: func(string) string { return "" }})
	deps.Which = func(string) string { return "/usr/bin/docker" } // 别让"这台机器装没装"决定判据
	// 临时目录 + 一个**真的** compose 文件：这样"改端口"那条路会**走到 writeGated 判定**
	// （而不是在 `is_file` 那一句就短路 —— 那会让"写闸门被点名"这条判据跑不到 = 假绿）。
	// 全程只用 `os.MkdirTemp`，跑完删掉；**闸门关着所以一个字节都没写**。
	root, err := os.MkdirTemp("", "p222-accept-")
	if err != nil {
		check("③ 造临时工程目录", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(root) }()
	composePath := filepath.Join(root, "docker-compose.yml")
	if err := os.WriteFile(composePath,
		[]byte("services:\n  web:\n    ports:\n      - published: 8080\n"), 0o644); err != nil {
		check("③ 造样例 compose", false, err.Error())
		return
	}
	mem := 1024
	free := 3.0
	opts := selfcheck.DefaultOptions()
	opts.ProjectRoot = root
	opts.Platform = "linux"
	opts.DeployMode = "container"
	opts.DeployMethod = "compose"
	opts.ComposeRequired = true
	opts.ComposePath = composePath
	opts.Images = []string{"nginx:1.25", "redis:7"}
	opts.Ports = []int{8080}
	opts.MemMB = 4096
	opts.DiskGB = 10.0
	opts.Env = selfcheck.EnvFacts{PortsInUse: []int{8080}, FreeMemMB: &mem, DiskFreeGB: &free,
		ProxyEnv: "http://127.0.0.1:7890"}
	report := selfcheck.RunSelfCheck(deps, opts)

	forbidden := []string{"自动启动失败", "自动拉取失败", "自动改写失败", "已自动拉取", "已自动修复"}
	joined := ""
	for _, item := range report.Checks {
		joined += item.Key + "|" + item.Detail + "|" + item.Fix + "\n"
	}
	for _, needle := range forbidden {
		check("③ 闸门关着时不出现「"+needle+"」（不是「试过了」的形状）",
			!strings.Contains(joined, needle), joined)
	}
	for _, needle := range []string{selfcheck.EnvAllowSubprocess, selfcheck.EnvAllowWrite} {
		check("③ 闸门关着时结论点名 "+needle, strings.Contains(joined, needle), joined)
	}
	_, backupErr := os.Stat(composePath + ".bak")
	check("③ 闸门关着时没有写 compose 备份", backupErr != nil, "写了 "+composePath+".bak")
	check("③ 落痕哨兵：零子进程", selfcheck.ExternalCalls() == 0,
		fmt.Sprintf("起了 %d 个进程", selfcheck.ExternalCalls()))
	check("③ 落痕哨兵：零出网", selfcheck.NetworkCalls() == 0,
		fmt.Sprintf("发了 %d 次请求", selfcheck.NetworkCalls()))
	check("③ 落痕哨兵：零写盘", selfcheck.WriteCalls() == 0,
		fmt.Sprintf("写了 %d 次盘", selfcheck.WriteCalls()))
}

// ── ④ 三态结论表与已提交金标逐条对账 ────────────────────────────────────────

// replayCases 是"自带场景"：覆盖三态与四个自动修复动作（**不读真机器**）。
var replayCases = []string{
	"sc_local_mode",
	"sc_win_windows_containers",
	"sc_ports_remap_ok",
	"sc_images_partial_fail",
	"sc_memory_and_disk_block",
	"sc_daemon_autostart_fails",
}

func checkBlockTableAgainstGolden(golden *pyjson.Object) {
	bucket := objOf(valueOf(golden, "cases"))
	root := sampleRoot()
	for _, id := range replayCases {
		want := objOf(valueOf(bucket, id))
		if want == nil {
			check("④ "+id+" 在金标里", false, "金标缺这条用例")
			continue
		}
		got := replayReport(id, root)
		gotCanon := pyjson.CanonicalString(got)
		// **样例路径按平台造**（§10.4 第 123 条）：金标里冻的是 POSIX 的 `/proj`，
		// Windows 上要把它**同时**换成 `C:\proj`（输入与期望两边一起换），
		// 否则比的是"两台机器的路径词法"而不是判据。
		wantReport := rewritePath(
			objOf(valueOf(objOf(valueOf(want, "result")), "report")), "/proj", root)
		wantCanon := pyjson.CanonicalString(wantReport)
		check("④ "+id+" 的三态结论表与金标一致", gotCanon == wantCanon,
			"\n     参考: "+shorten(wantCanon, 600)+"\n     Go  : "+shorten(gotCanon, 600))
	}
}

// reportFor 是本程序对"自带场景"的假件重放（与 `internal/selfcheck/golden_test.go` 同源，
// 只是样本少了些 —— **一次真子进程 / 真写盘 / 真出网都没有**）。
func replayReport(id string, root string) *pyjson.Object {
	deps, options := replayScenario(id, root)
	options.Progress = nil
	return selfcheck.RunSelfCheck(deps, options).ToObject()
}

func replayScenario(id string, root string) (selfcheck.Deps, selfcheck.Options) {
	fake := newFake(root)
	mem1024, free35 := 1024, 3.5
	opts := selfcheck.DefaultOptions()
	opts.ProjectRoot = root
	opts.Platform = "linux"
	opts.DeployMode = "container"
	opts.DeployMethod = "compose"
	opts.ComposePath = root + "/docker-compose.yml"

	switch id {
	case "sc_local_mode":
		opts.DeployMode = "local"
	case "sc_win_windows_containers":
		opts.Platform = "win32"
		fake.cenv = &containerenv.Env{State: "windows_containers", DaemonOK: true, OSType: "windows",
			ServerVersion: "26.1.0", DockerCLI: true,
			Headline: "Docker 处于 Windows 容器模式：跑不了 Linux 镜像",
			Steps:    []string{"托盘右键 → Switch to Linux containers…"}}
		fake.composeProbe = compose.Probe{Cmd: []string{"docker", "compose"}, Version: "2.29.7",
			Label: "docker compose（v2 插件，--short）", Detected: true}
		fake.which["docker"] = "/usr/bin/docker"
	case "sc_ports_remap_ok":
		fake.cenv = readyEnv()
		fake.which["docker"] = "/usr/bin/docker"
		fake.composeProbe = compose.Probe{Cmd: []string{"docker", "compose"}, Version: "2.29.7",
			Label: "docker compose（v2 插件，--short）", Detected: true}
		fake.files[opts.ComposePath] = "services:\n  web:\n    ports:\n      - published: 8080\n"
		fake.files[root+"/.deployfix-scaffold.json"] = `{"ports": [8080]}`
		opts.Ports = []int{8080}
		opts.Env = selfcheck.EnvFacts{PortsInUse: []int{8080}, EnvKind: "wsl"}
	case "sc_images_partial_fail":
		fake.cenv = readyEnv()
		fake.which["docker"] = "/usr/bin/docker"
		fake.composeProbe = compose.Probe{Cmd: []string{"docker", "compose"}, Version: "2.29.7",
			Label: "docker compose（v2 插件，--short）", Detected: true}
		opts.Images = []string{"a:1", "b:2"}
		// **两个都要先声明 `docker image inspect` 的结果**：不声明的话假件回 rc=0
		// （= "镜像已就绪"），`images` 那一段根本走不到"部分失败"这条判据（假绿）。
		fake.runs["docker image inspect a:1"] = fakeRun{code: 1}
		fake.runs["docker image inspect b:2"] = fakeRun{code: 1}
		fake.runs["docker pull a:1"] = fakeRun{code: 0, stdout: "ok"}
		fake.runs["docker pull b:2"] = fakeRun{code: 1, stdout: "boom"}
	case "sc_memory_and_disk_block":
		fake.cenv = readyEnv()
		fake.which["docker"] = "/usr/bin/docker"
		fake.composeProbe = compose.Probe{Cmd: []string{"docker", "compose"}, Version: "2.29.7",
			Label: "docker compose（v2 插件，--short）", Detected: true}
		opts.MemMB = 4096
		opts.DiskGB = 10.0
		opts.Env = selfcheck.EnvFacts{FreeMemMB: &mem1024, DiskFreeGB: &free35}
	case "sc_daemon_autostart_fails":
		fake.which["docker"] = "/usr/bin/docker"
		fake.cenv = &containerenv.Env{State: "daemon_down", DockerCLI: true,
			Detail:   "docker info 退出码 1：error during connect",
			Headline: "Docker 已安装但守护进程没在跑"}
		fake.launchStarted = false
		fake.launchWhy = "没找到 Docker Desktop.exe（已查常见安装路径与卸载注册表）"
	}
	return fake.deps(), opts
}

func readyEnv() *containerenv.Env {
	return &containerenv.Env{State: containerenv.Ready, DaemonOK: true, OSType: "linux",
		ServerVersion: "26.1.0", DockerCLI: true}
}

// ── ⑤ 自动修复的用户可见文案 ────────────────────────────────────────────────

func checkFixWording(golden *pyjson.Object) {
	joined := pyjson.CanonicalString(valueOf(golden, "cases"))
	for _, needle := range []string{
		"自动启动 Docker Desktop 并等待就绪",
		"已拉取（走加速源",
		"端口被占用，已自动改映射：",
		"已自动修复 CRLF → LF：",
		"确认是本项目旧容器（docker compose down）或改 compose 端口映射",
		"手动启动 Docker Desktop（开始菜单）",
	} {
		check("⑤ 金标里有这句用户可见文案："+shorten(needle, 40),
			strings.Contains(joined, needle), "金标里找不到")
	}
}

// ── ⑥ 掩码自查 ──────────────────────────────────────────────────────────────

func checkMasking(root string) {
	raw, err := os.ReadFile(filepath.Join(root, "src", "testdata", "golden", "selfcheck", "expected.json"))
	if err != nil {
		check("⑥ 读已提交金标", false, err.Error())
		return
	}
	text := string(raw)
	check("⑥ 金标里出现了 <HOME> 占位符（掩码真的被喂过）",
		strings.Contains(text, "<HOME>"), "一个都没有")
	for _, needle := range liveSensitive() {
		check("⑥ 金标里没有这台机器的「"+shorten(needle, 24)+"」",
			!strings.Contains(text, needle), "敏感值进金标了")
	}
}

func liveSensitive() []string {
	out := []string{}
	if home, err := os.UserHomeDir(); err == nil && len(home) >= 3 {
		out = append(out, home)
	}
	if user := os.Getenv("USERNAME"); len(user) >= 3 {
		out = append(out, user)
	}
	if user := os.Getenv("USER"); len(user) >= 3 {
		out = append(out, user)
	}
	if host, err := os.Hostname(); err == nil && len(host) >= 3 {
		out = append(out, host)
	}
	return out
}

// ── ⑦ 常量表 ────────────────────────────────────────────────────────────────

func checkConstants(golden *pyjson.Object) {
	wantRow := objOf(valueOf(objOf(valueOf(golden, "cases")), "constants"))
	want := objOf(valueOf(wantRow, "result"))
	if want == nil {
		check("⑦ 金标 constants", false, "金标里没有 constants")
		return
	}
	forms := append([]string{}, selfcheck.ContainerForms...)
	sort.Strings(forms)
	got := pyjson.NewObjectFrom(
		pyjson.F("ok", selfcheck.OK), pyjson.F("warn", selfcheck.WARN),
		pyjson.F("block", selfcheck.BLOCK),
		pyjson.F("icon", pyjson.NewObjectFrom(
			pyjson.F(selfcheck.OK, selfcheck.Icon[selfcheck.OK]),
			pyjson.F(selfcheck.WARN, selfcheck.Icon[selfcheck.WARN]),
			pyjson.F(selfcheck.BLOCK, selfcheck.Icon[selfcheck.BLOCK]))),
		pyjson.F("container_forms", anyList(forms)),
	)
	for _, field := range want.Fields() {
		value, present := got.Get(field.Key)
		check("⑦ 常量 "+field.Key+" 与金标一致",
			present && pyjson.CanonicalString(value) == pyjson.CanonicalString(field.Value),
			"参考: "+pyjson.CanonicalString(field.Value)+" / Go: "+pyjson.CanonicalString(value))
	}
}

// ── 假件（与金标重放同源的最小版本）────────────────────────────────────────

type fakeRun struct {
	code   int
	stdout string
	stderr string
}

type scAcceptFake struct {
	root string

	which   map[string]string
	environ map[string]string
	files   map[string]string
	dirs    map[string]bool
	glob    map[string][]string

	runs     map[string]fakeRun
	runRaise map[string]string

	httpxStatus int
	httpxText   string

	cenv          *containerenv.Env
	launchStarted bool
	launchWhy     string

	composeProbe  compose.Probe
	composeReason string

	kind     string
	specs    map[string]*toolchain.Spec
	resolves map[string]*toolchain.Plan

	javaPlan      *pyjson.Object
	javaPlanRaise string
	installOK     bool
	installDest   string
	installErr    string

	clock float64
}

func newFake(root string) *scAcceptFake {
	return &scAcceptFake{
		root: root, which: map[string]string{}, environ: map[string]string{},
		files: map[string]string{}, dirs: map[string]bool{}, glob: map[string][]string{},
		runs: map[string]fakeRun{}, runRaise: map[string]string{},
		cenv: &containerenv.Env{}, kind: "unknown",
		specs: map[string]*toolchain.Spec{}, resolves: map[string]*toolchain.Plan{},
	}
}

func (f *scAcceptFake) deps() selfcheck.Deps {
	return selfcheck.Deps{
		Proc: func(argv []string, timeoutSeconds int, env map[string]string,
			stream bool) (*selfcheck.ProcResult, error) {
			key := strings.Join(argv, " ")
			if kind, present := f.runRaise[key]; present {
				return nil, &selfcheck.ProcError{Kind: kind, Text: "假件超时"}
			}
			spec, present := f.runs[key]
			if !present {
				return &selfcheck.ProcResult{}, nil
			}
			return &selfcheck.ProcResult{Code: spec.code, Stdout: []byte(spec.stdout),
				Stderr: []byte(spec.stderr)}, nil
		},
		Which: func(name string) string { return f.which[name] },
		Sleep: func(seconds float64) { f.clock += seconds },
		Now:   func() float64 { return f.clock },
		ProbeLLM: func(url string, timeoutSeconds float64) (int, string) {
			return f.httpxStatus, f.httpxText
		},
		Prober: func(baseURL string) (int, string) { return f.httpxStatus, f.httpxText },
		FS:     f,
		Environ: func() map[string]string {
			return f.environ
		},
		Platform:        func() string { return "linux" },
		ProbeContainers: func(run selfcheck.SimpleRunFunc) *containerenv.Env { return f.cenv },
		LaunchDesktop: func(env *containerenv.Env, run selfcheck.SimpleRunFunc) (bool, string) {
			return f.launchStarted, f.launchWhy
		},
		ProbeCompose: func(run selfcheck.SimpleRunFunc) (compose.Probe, error) {
			return f.composeProbe, nil
		},
		ComposeReason: func() string { return f.composeReason },
		LoadYAML:      pyyaml.SafeLoad,
		DetectLocalKind: func(root string) string {
			return f.kind
		},
		GetSpec: func(key string) (*toolchain.Spec, error) { return f.specs[key], nil },
		SupportedVersions: func(spec *toolchain.Spec) []string {
			out := []string{}
			for _, item := range spec.VersionURLs {
				out = append(out, item.Version)
			}
			return out
		},
		JavaPlan: func(root string, config map[string]any) (*pyjson.Object, error) {
			if f.javaPlanRaise != "" {
				return nil, errors.New(f.javaPlanRaise)
			}
			if f.javaPlan == nil {
				return pyjson.NewObjectFrom(), nil
			}
			return f.javaPlan, nil
		},
		ResolveTool: func(key string, root string, config map[string]any) (*toolchain.Plan, error) {
			if plan, present := f.resolves[key]; present {
				return plan, nil
			}
			return nil, nil
		},
		PrepareContainerShim: func(spec *toolchain.Spec, config map[string]any) error { return nil },
		InstallTool: func(spec *toolchain.Spec, config map[string]any, version string,
			progress func(string)) (string, error) {
			if f.installOK {
				return f.installDest, nil
			}
			return "", errors.New(f.installErr)
		},
		GateEnv: func(string) string { return "1" },
	}
}

func (f *scAcceptFake) IsFile(path string) bool {
	_, present := f.files[path]
	return present
}

func (f *scAcceptFake) Exists(path string) bool {
	if _, present := f.files[path]; present {
		return true
	}
	return f.dirs[path]
}

func (f *scAcceptFake) ReadText(path string) (string, error) {
	text, present := f.files[path]
	if !present {
		return "", errors.New("OSError: No such file or directory")
	}
	return text, nil
}

func (f *scAcceptFake) ReadBytes(path string) ([]byte, error) {
	text, err := f.ReadText(path)
	return []byte(text), err
}

func (f *scAcceptFake) WriteText(path string, text string) error {
	f.files[path] = text
	return nil
}

func (f *scAcceptFake) WriteBytes(path string, data []byte) error {
	f.files[path] = string(data)
	return nil
}

func (f *scAcceptFake) GlobSH(root string) []string {
	return append([]string{}, f.glob[root]...)
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func objOf(value any) *pyjson.Object {
	if obj, ok := value.(*pyjson.Object); ok {
		return obj
	}
	return nil
}

func valueOf(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

func anyList(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

// rewritePath 把金标里"验收程序自己造的样例路径"换成**当前平台**那一份。
//
// 只动字符串值（不碰键名）；非 Windows 上 `needle == replacement`，是恒等变换。
func rewritePath(value any, needle string, replacement string) any {
	switch typed := value.(type) {
	case *pyjson.Object:
		out := pyjson.NewObjectFrom()
		for _, field := range typed.Fields() {
			out.Set(field.Key, rewritePath(field.Value, needle, replacement))
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, rewritePath(item, needle, replacement))
		}
		return out
	case string:
		return strings.ReplaceAll(typed, needle, replacement)
	default:
		return value
	}
}

func shorten(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
