package selfcheck_test

import (
	"os"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/compose"
	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/k8senv"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/toolchain"
	"deployfix/src/internal/verify"
)

// 装配守卫（每个新包两条，逐项点名）——
// 一个注入点没接上就是**假判据**（缺 FS 的写面 = 自动修复静默失效、缺 ProbeContainers
// 会把容器结论判成"本机什么都没有"），所以这里既钉"全接上"，也钉"少一个必须点名 panic"
// （§10.4 第 69 条）。

// TestSystemHasEveryInjectionPoint 生产装配 22 项逐项非 nil。
func TestSystemHasEveryInjectionPoint(t *testing.T) {
	deps := selfcheck.System(selfcheck.SystemOptions{GateEnv: func(string) string { return "" }})
	checks := []struct {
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
	if len(checks) != selfcheck.InjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), selfcheck.InjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
}

// TestRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
//
// **值类型装箱进 `any` 之后不等于 nil**（§10.4 第 69 条）—— 所以这里必须在
// `Deps` 上直接置 nil 再判，不能走 `any` 中转。
func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := selfcheck.System(selfcheck.SystemOptions{GateEnv: func(string) string { return "" }})
	drops := []struct {
		name string
		drop func(d *selfcheck.Deps)
	}{
		{"Proc", func(d *selfcheck.Deps) { d.Proc = nil }},
		{"Which", func(d *selfcheck.Deps) { d.Which = nil }},
		{"Sleep", func(d *selfcheck.Deps) { d.Sleep = nil }},
		{"Now", func(d *selfcheck.Deps) { d.Now = nil }},
		{"ProbeLLM", func(d *selfcheck.Deps) { d.ProbeLLM = nil }},
		{"Prober", func(d *selfcheck.Deps) { d.Prober = nil }},
		{"FS", func(d *selfcheck.Deps) { d.FS = nil }},
		{"Environ", func(d *selfcheck.Deps) { d.Environ = nil }},
		{"Platform", func(d *selfcheck.Deps) { d.Platform = nil }},
		{"ProbeContainers", func(d *selfcheck.Deps) { d.ProbeContainers = nil }},
		{"LaunchDesktop", func(d *selfcheck.Deps) { d.LaunchDesktop = nil }},
		{"ProbeCompose", func(d *selfcheck.Deps) { d.ProbeCompose = nil }},
		{"ComposeReason", func(d *selfcheck.Deps) { d.ComposeReason = nil }},
		{"LoadYAML", func(d *selfcheck.Deps) { d.LoadYAML = nil }},
		{"DetectLocalKind", func(d *selfcheck.Deps) { d.DetectLocalKind = nil }},
		{"GetSpec", func(d *selfcheck.Deps) { d.GetSpec = nil }},
		{"SupportedVersions", func(d *selfcheck.Deps) { d.SupportedVersions = nil }},
		{"JavaPlan", func(d *selfcheck.Deps) { d.JavaPlan = nil }},
		{"ResolveTool", func(d *selfcheck.Deps) { d.ResolveTool = nil }},
		{"PrepareContainerShim", func(d *selfcheck.Deps) { d.PrepareContainerShim = nil }},
		{"InstallTool", func(d *selfcheck.Deps) { d.InstallTool = nil }},
		{"GateEnv", func(d *selfcheck.Deps) { d.GateEnv = nil }},
	}
	if len(drops) != selfcheck.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), selfcheck.InjectionPointCount())
	}
	for _, drop := range drops {
		func() {
			deps := base
			drop.drop(&deps)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("drop %s 之后 Require() 没有 panic（= 假判据的入口）", drop.name)
					return
				}
				message := ""
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message, _ = recovered.(string)
				}
				if !strings.Contains(message, drop.name) {
					t.Errorf("drop %s 的 panic 没有点名它：%s", drop.name, message)
				}
			}()
			deps.Require()
		}()
	}
}

// TestGateConstantsAreByteIdentical 闸门常量**逐字节相同**（子进程那道现在挂十处：
// intake / compose / reuse / envfingerprint / sandbox / tools×3 / verify / k8senv / selfcheck）。
func TestGateConstantsAreByteIdentical(t *testing.T) {
	if selfcheck.EnvAllowSubprocess != verify.EnvAllowSubprocess {
		t.Errorf("子进程闸门名不一致：selfcheck=%q verify=%q",
			selfcheck.EnvAllowSubprocess, verify.EnvAllowSubprocess)
	}
	if selfcheck.EnvAllowSubprocess != k8senv.EnvAllowSubprocess {
		t.Errorf("子进程闸门名不一致：selfcheck=%q k8senv=%q",
			selfcheck.EnvAllowSubprocess, k8senv.EnvAllowSubprocess)
	}
	if selfcheck.EnvAllowSubprocess != compose.EnvAllowSubprocess {
		t.Errorf("子进程闸门名不一致：selfcheck=%q compose=%q",
			selfcheck.EnvAllowSubprocess, compose.EnvAllowSubprocess)
	}
	if selfcheck.EnvAllowWrite == "" || selfcheck.EnvAllowNetwork == "" {
		t.Error("本层的两道新闸门常量不能为空")
	}
}

// TestGateClosedNeverTouchesPrimitives 闸门关着时**一个进程都不起、一次连接都不发、
// 一个字节都不写盘**，而且措辞是"这一步没做"（点名环境变量）——
// **不是**参考实现里"试过了但修复失败"那个形状（§10.4 第 55 / 72 条）。
//
// **判据是落痕哨兵**：把闸门判定从生产原语上摘掉，这条立刻红；而它红的时候
// **不会真的碰到机器**（哨兵在真起进程 / 真出网 / 真写盘之前就 +1）。
func TestGateClosedNeverTouchesPrimitives(t *testing.T) {
	selfcheck.ResetSentinels()
	deps := selfcheck.System(selfcheck.SystemOptions{GateEnv: func(string) string { return "" }})

	// ① 子进程原语：如实回非零码 + 点名环境变量（`Run` 把原语错误折成 `(1, str(exc))`）。
	code, out := selfcheck.Run(deps, []string{"docker", "info"}, 20, nil, false)
	if code == 0 {
		t.Error("闸门关着时 Run 没有如实回非零码")
	}
	if !strings.Contains(out, selfcheck.EnvAllowSubprocess) {
		t.Errorf("闸门关着时的输出没有点名环境变量：%q", out)
	}
	// ② 出网原语：不发起请求。
	if status, body := selfcheck.ProbeOllama(deps, "http://127.0.0.1:11434", 2.0); status != 0 || body != "" {
		t.Errorf("闸门关着时 ProbeOllama 竟然返回了 (%d, %q)", status, body)
	}
	// ③ 写盘原语：一个字节都不写。
	path := t.TempDir() + "/x.sh"
	if err := deps.FS.WriteText(path, "hi"); err == nil {
		t.Error("闸门关着时 FS.WriteText 没有如实回错")
	} else if !strings.Contains(err.Error(), selfcheck.EnvAllowWrite) {
		t.Errorf("写闸门关着的错误没有点名环境变量：%v", err)
	}

	// ④ 整条自检：闸门关着时**零外部调用**，且措辞是"未执行"而不是"修复失败"。
	report := selfcheck.RunSelfCheck(deps, func() selfcheck.Options {
		opts := selfcheck.DefaultOptions()
		opts.ProjectRoot = t.TempDir()
		opts.DeployMethod = "compose"
		opts.ComposeRequired = true
		opts.Platform = "win32"
		opts.Images = []string{"nginx:1.25"}
		opts.Ports = []int{8080}
		opts.Env = selfcheck.EnvFacts{PortsInUse: []int{8080}}
		opts.ComposePath = opts.ProjectRoot + "/docker-compose.yml"
		return opts
	}())
	for _, check := range report.Checks {
		if strings.Contains(check.Detail, "自动启动失败") || strings.Contains(check.Detail, "自动拉取失败") ||
			strings.Contains(check.Detail, "自动改写失败") {
			t.Errorf("%s 落进了「试过了但修复失败」的形状：%s", check.Key, check.Detail)
		}
	}
	if calls := selfcheck.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着却起了 %d 个进程（落痕哨兵）", calls)
	}
	if calls := selfcheck.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着却发了 %d 次网络调用（落痕哨兵）", calls)
	}
	if calls := selfcheck.WriteCalls(); calls != 0 {
		t.Errorf("闸门关着却写了 %d 次盘（落痕哨兵）", calls)
	}
}

// TestGateClosedWordingNamesEveryGate 闸门关着时**每一处**都要点名自己那道闸门。
func TestGateClosedWordingNamesEveryGate(t *testing.T) {
	deps := selfcheck.System(selfcheck.SystemOptions{GateEnv: func(string) string { return "" }})
	// `Which` 换成常量：这台机器上有没有 docker **不该**决定这条判据跑不跑得到
	// （跑不到就变成"看起来全绿"的假绿）。
	deps.Which = func(string) string { return "/usr/bin/docker" }
	root := t.TempDir()
	composePath := root + "/docker-compose.yml"
	if err := os.WriteFile(composePath, []byte("services:\n  web:\n    ports:\n      - published: 8080\n"), 0o644); err != nil {
		t.Fatalf("造样例 compose 失败：%v", err)
	}
	opts := selfcheck.DefaultOptions()
	opts.ProjectRoot = root
	opts.Platform = "linux"
	opts.DeployMode = "container"
	opts.DeployMethod = "compose"
	opts.ComposeRequired = true
	opts.Images = []string{"nginx:1.25"}
	opts.Ports = []int{8080}
	opts.Env = selfcheck.EnvFacts{PortsInUse: []int{8080}}
	opts.ComposePath = composePath
	report := selfcheck.RunSelfCheck(deps, opts)
	joined := ""
	for _, check := range report.Checks {
		joined += check.Key + "|" + check.Detail + "\n"
	}
	for _, needle := range []string{selfcheck.EnvAllowSubprocess, selfcheck.EnvAllowWrite} {
		if !strings.Contains(joined, needle) {
			t.Errorf("结论里没有点名闸门 %s：\n%s", needle, joined)
		}
	}
	if _, err := os.Stat(composePath + ".bak"); err == nil {
		t.Error("闸门关着却写了 compose 备份（自动修复不该被绕过）")
	}
}

// TestGateOpenUsesPrimitives 闸门**开着**时走的是注入的真原语（证明闸门不是写死的）。
//
// 这里注入**自己的假原语**（真起进程 / 真探端口 / 真写盘会碰机器，验收纪律见 §10.4 第 55 条），
// 断言"原语被调到了" —— 与 `internal/verify` 的同名单测同一手法。
func TestGateOpenUsesPrimitives(t *testing.T) {
	openEnv := func(string) string { return "1" }
	if selfcheck.GateClosedSubprocess(openEnv) || selfcheck.GateClosedNetwork(openEnv) ||
		selfcheck.GateClosedWrite(openEnv) {
		t.Fatal("闸门开着却仍报关着")
	}
	if !selfcheck.GateClosedSubprocess(func(string) string { return "" }) {
		t.Fatal("闸门关着却没报关着")
	}
	reached := []string{}
	fake := &scFake{t: t, which: map[string]string{"docker": "/usr/bin/docker"},
		environ: map[string]string{}, platform: "linux",
		files: map[string]string{}, dirs: map[string]bool{}, glob: map[string][]string{},
		unreadable: map[string]bool{}, unwritable: map[string]bool{},
		runs: map[string]scRun{}, runRaise: map[string]string{}, runSeq: map[string][]scRun{},
		runSeen: map[string]int{}, kind: "unknown", specs: map[string]*toolchain.Spec{},
		resolves: map[string]*toolchain.Plan{}, resolveMissing: map[string]bool{},
		cenv: &containerenv.Env{State: containerenv.Ready, DaemonOK: true, OSType: "linux",
			DockerCLI: true, ServerVersion: "26.1.0"}}
	deps := fake.deps()
	deps.Proc = func(argv []string, timeoutSeconds int, env map[string]string,
		stream bool) (*selfcheck.ProcResult, error) {
		reached = append(reached, "proc")
		return &selfcheck.ProcResult{Code: 0, Stdout: []byte("26.1.0")}, nil
	}
	deps.Which = func(name string) string { reached = append(reached, "which"); return "/usr/bin/docker" }
	deps.ProbeLLM = func(url string, timeoutSeconds float64) (int, string) {
		reached = append(reached, "http")
		return 200, "{}"
	}
	deps.Prober = func(baseURL string) (int, string) { reached = append(reached, "prober"); return 200, "{}" }
	opts := selfcheck.DefaultOptions()
	opts.ProjectRoot = t.TempDir()
	opts.Platform = "linux"
	opts.DeployMode = "container"
	opts.DeployMethod = "compose"
	opts.ComposePath = opts.ProjectRoot + "/docker-compose.yml"
	// 有镜像才会走到"逐个 `docker image inspect`"那条路（也就是 `Run` → `Proc`）。
	opts.Images = []string{"a:1"}
	selfcheck.RunSelfCheck(deps, opts)
	want := map[string]bool{"proc": false, "which": false}
	for _, name := range reached {
		if _, known := want[name]; known {
			want[name] = true
		}
	}
	for name, hit := range want {
		if !hit {
			t.Errorf("闸门开着时原语 %s 没被走到", name)
		}
	}
}
