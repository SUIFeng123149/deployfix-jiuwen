package deps_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/compose"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/k8senv"
	"deployfix/src/internal/reuse"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/services"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/verify"
)

// 装配守卫（每个新包两条，逐项点名）——
// 一个注入点没接上就是**假判据**（缺 `Run` 一个容器都起不来、缺 `FS` 的写面等于
// compose 文件静默不生成、缺 `ResolveCompose` 会拿一个空 argv 去起进程），
// 所以这里既钉"全接上"，也钉"少一个必须点名 panic"（§10.4 第 69 条）。

// TestSystemHasEveryInjectionPoint 生产装配 7 项逐项非 nil。
func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := deps.System(deps.SystemOptions{GateEnv: func(string) string { return "" }})
	checks := []struct {
		name  string
		value any
	}{
		{"FS", system.FS}, {"Run", system.Run},
		{"ResolveCompose", system.ResolveCompose}, {"PortReachable", system.PortReachable},
		{"Sleep", system.Sleep}, {"Monotonic", system.Monotonic}, {"GateEnv", system.GateEnv},
	}
	if len(checks) != deps.InjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), deps.InjectionPointCount())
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
	base := deps.System(deps.SystemOptions{GateEnv: func(string) string { return "" }})
	drops := []struct {
		name string
		drop func(d *deps.Deps)
	}{
		{"FS", func(d *deps.Deps) { d.FS = nil }},
		{"Run", func(d *deps.Deps) { d.Run = nil }},
		{"ResolveCompose", func(d *deps.Deps) { d.ResolveCompose = nil }},
		{"PortReachable", func(d *deps.Deps) { d.PortReachable = nil }},
		{"Sleep", func(d *deps.Deps) { d.Sleep = nil }},
		{"Monotonic", func(d *deps.Deps) { d.Monotonic = nil }},
		{"GateEnv", func(d *deps.Deps) { d.GateEnv = nil }},
	}
	if len(drops) != deps.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), deps.InjectionPointCount())
	}
	for _, drop := range drops {
		func() {
			broken := base
			drop.drop(&broken)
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
			broken.Require()
		}()
	}
}

// TestGateConstantsAreByteIdentical 闸门常量**逐字节相同**。
//
// 子进程那道现在挂**十二处**（intake / compose / reuse / envfingerprint / sandbox /
// tools ×3 / verify / k8senv / selfcheck / **deps**）；端口探测那道本层**复用**
// `internal/verify` 的那一个名字（因为探测原语就是 verify 的，重写一个探测就是判据分叉）。
func TestGateConstantsAreByteIdentical(t *testing.T) {
	pairs := []struct {
		what string
		got  string
		want string
	}{
		{"subprocess vs verify", deps.EnvAllowSubprocess, verify.EnvAllowSubprocess},
		{"subprocess vs selfcheck", deps.EnvAllowSubprocess, selfcheck.EnvAllowSubprocess},
		{"subprocess vs k8senv", deps.EnvAllowSubprocess, k8senv.EnvAllowSubprocess},
		{"subprocess vs compose", deps.EnvAllowSubprocess, compose.EnvAllowSubprocess},
		{"subprocess vs intake", deps.EnvAllowSubprocess, intake.EnvAllowSubprocess},
		{"subprocess vs reuse", deps.EnvAllowSubprocess, reuse.EnvAllowSubprocess},
		{"subprocess vs envfp", deps.EnvAllowSubprocess, envfingerprint.EnvAllowSubprocess},
		{"subprocess vs sandbox", deps.EnvAllowSubprocess, sandbox.EnvAllowSubprocess},
		{"subprocess vs tools", deps.EnvAllowSubprocess, tools.EnvAllowSubprocess},
		{"network vs verify", deps.EnvAllowNetwork, verify.EnvAllowNetwork},
	}
	for _, pair := range pairs {
		if pair.got != pair.want {
			t.Errorf("闸门名不一致（%s）：deps=%q 对方=%q", pair.what, pair.got, pair.want)
		}
	}
	if deps.EnvAllowWrite == "" {
		t.Error("本层新增的写闸门常量不能为空")
	}
	if deps.EnvAllowWrite == deps.EnvAllowSubprocess || deps.EnvAllowWrite == deps.EnvAllowNetwork {
		t.Error("写闸门必须与子进程/端口闸门是**不同的**环境变量")
	}
}

// TestGateClosedNeverTouchesPrimitives 闸门关着时**一个进程都不起、一次连接都不发、
// 一个字节都不写盘**，而且措辞是"这一步没做"（点名环境变量）——
// **不是**参考实现里"依赖栈启动失败: …" / "（等待超时，请查 deployfix-deps.yml）"那个形状。
//
// **判据是落痕哨兵**：把闸门判定从生产原语上摘掉，这条立刻红；而它红的时候
// **不会真的碰到机器**（哨兵在真起进程 / 真出网 / 真写盘之前就 +1）。
func TestGateClosedNeverTouchesPrimitives(t *testing.T) {
	deps.ResetSentinels()
	system := deps.System(deps.SystemOptions{GateEnv: func(string) string { return "" }})

	// ① 子进程原语：如实回错 + 点名环境变量。
	if _, err := system.Run([]string{"docker", "compose", "version"}, 20); err == nil {
		t.Error("闸门关着时 Run 没有如实回错")
	} else if !strings.Contains(err.Error(), deps.EnvAllowSubprocess) {
		t.Errorf("子进程闸门关着的错误没有点名环境变量：%v", err)
	}
	// ② 端口探测原语：不发起连接。
	if system.PortReachable(6379, 2) {
		t.Error("闸门关着时 PortReachable 竟然回了 true")
	}
	// ③ 写盘原语：一个字节都不写。
	root := t.TempDir()
	target := filepath.Join(root, deps.DepsFileName)
	if err := system.FS.WriteText(target, "services: {}\n"); err == nil {
		t.Error("闸门关着时 FS.WriteText 没有如实回错")
	} else if !strings.Contains(err.Error(), deps.EnvAllowWrite) {
		t.Errorf("写闸门关着的错误没有点名环境变量：%v", err)
	}
	if err := system.FS.MkdirAll(filepath.Join(root, "ops")); err == nil {
		t.Error("闸门关着时 FS.MkdirAll 没有如实回错")
	}
	if _, statErr := os.Stat(target); statErr == nil {
		t.Error("写闸门关着却真的落了盘")
	}

	// ④ 整条编排：闸门关着时**零外部调用**，且措辞是"未执行"而不是"启动失败"。
	ready, err := deps.EnsureDeps(system, []deps.Dependency{{Kind: "redis", Port: 6379}}, root)
	if err != nil {
		t.Fatalf("闸门关着时 EnsureDeps 不该冒泡错误：%v", err)
	}
	joined := strings.Join(ready, "\n")
	if !strings.Contains(joined, deps.EnvAllowSubprocess) {
		t.Errorf("闸门关着时的措辞没有点名环境变量：%q", joined)
	}
	for _, forbidden := range []string{"依赖栈启动失败", "等待超时"} {
		if strings.Contains(joined, forbidden) {
			t.Errorf("闸门关着时落进了「试过了但起不来」的形状（%q）：%q", forbidden, joined)
		}
	}
	if _, statErr := os.Stat(target); statErr == nil {
		t.Error("闸门关着却生成了 deployfix-deps.yml")
	}

	// ⑤ 下线：没有文件时说"无 deployfix-deps.yml"；有文件且闸门关着时说"未执行"。
	text, err := deps.DownDeps(system, root)
	if err != nil || !strings.Contains(text, deps.DepsFileName) {
		t.Errorf("没有 compose 文件时的措辞不对：%q（err=%v）", text, err)
	}
	if writeErr := os.WriteFile(target, []byte("services: {}\n"), 0o644); writeErr != nil {
		t.Fatalf("造样例 compose 失败：%v", writeErr)
	}
	text, err = deps.DownDeps(system, root)
	if err != nil {
		t.Fatalf("闸门关着时 DownDeps 不该冒泡错误：%v", err)
	}
	if !strings.Contains(text, deps.EnvAllowSubprocess) {
		t.Errorf("下线闸门关着时的措辞没有点名环境变量：%q", text)
	}

	if calls := deps.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着却起了 %d 个进程（落痕哨兵）", calls)
	}
	if calls := deps.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着却探了 %d 次端口（落痕哨兵）", calls)
	}
	if calls := deps.WriteCalls(); calls != 0 {
		t.Errorf("闸门关着却写了 %d 次盘（落痕哨兵）", calls)
	}
}

// TestGateClosedWordingNamesWriteAndNetwork 另外两道闸门的措辞也要点名自己
// （子进程那道开着、写/端口那道关着 —— 假件顶掉 `Run`，**一个真进程都不起**）。
func TestGateClosedWordingNamesWriteAndNetwork(t *testing.T) {
	deps.ResetSentinels()
	root := t.TempDir()
	composePath := filepath.Join(root, deps.DepsFileName)

	// 写闸门关着（子进程开着）：**连 compose 文件都不生成**。
	writeClosed := deps.System(deps.SystemOptions{GateEnv: func(name string) string {
		if name == deps.EnvAllowSubprocess || name == deps.EnvAllowNetwork {
			return "1"
		}
		return ""
	}})
	writeClosed.Run = func([]string, int) (*deps.RunResult, error) {
		t.Error("写闸门关着时不该走到 Run")
		return &deps.RunResult{Code: 0}, nil
	}
	ready, err := deps.EnsureDeps(writeClosed,
		[]deps.Dependency{{Kind: "redis", Port: 6379}}, root)
	if err != nil {
		t.Fatalf("EnsureDeps 冒泡了错误：%v", err)
	}
	joined := strings.Join(ready, "\n")
	if !strings.Contains(joined, deps.EnvAllowWrite) {
		t.Errorf("写闸门关着时的措辞没有点名它：%q", joined)
	}
	if _, statErr := os.Stat(composePath); statErr == nil {
		t.Error("写闸门关着却生成了 compose 文件")
	}

	// 端口闸门关着（子进程/写闸门开着，`Run` 换成假件）：如实说"未探测就绪"，
	// **不说**"等待超时，请查 deployfix-deps.yml"。
	networkClosed := deps.System(deps.SystemOptions{GateEnv: func(name string) string {
		if name == deps.EnvAllowSubprocess || name == deps.EnvAllowWrite {
			return "1"
		}
		return ""
	}})
	networkClosed.Run = func(argv []string, timeoutSeconds int) (*deps.RunResult, error) {
		return &deps.RunResult{Code: 0}, nil
	}
	ready, err = deps.EnsureDeps(networkClosed,
		[]deps.Dependency{{Kind: "redis", Port: 6379}}, root)
	if err != nil {
		t.Fatalf("EnsureDeps 冒泡了错误：%v", err)
	}
	joined = strings.Join(ready, "\n")
	if !strings.Contains(joined, deps.EnvAllowNetwork) {
		t.Errorf("端口闸门关着时的措辞没有点名它：%q", joined)
	}
	if strings.Contains(joined, "等待超时") {
		t.Errorf("端口闸门关着却落进了「等过了」的形状：%q", joined)
	}
	if _, statErr := os.Stat(composePath); statErr != nil {
		t.Errorf("写闸门开着却没生成 compose 文件：%v", statErr)
	}
	if calls := deps.ExternalCalls(); calls != 0 {
		t.Errorf("假件顶掉 Run 之后仍记到了 %d 个进程（落痕哨兵）", calls)
	}
	if calls := deps.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着却探了 %d 次端口（落痕哨兵）", calls)
	}
}

// TestGateOpenUsesPrimitives 闸门**开着**时走的是注入的真原语（证明闸门不是写死的）。
//
// 这里注入**自己的假原语**（真起 `docker compose up -d` / 真探端口会碰机器，
// 验收纪律见 §10.4 第 55 条），断言"原语被调到了"——与 `internal/verify` /
// `internal/selfcheck` 的同名单测同一手法。
func TestGateOpenUsesPrimitives(t *testing.T) {
	openEnv := func(string) string { return "1" }
	if deps.GateClosedSubprocess(openEnv) || deps.GateClosedNetwork(openEnv) ||
		deps.GateClosedWrite(openEnv) {
		t.Fatal("闸门开着却仍报关着")
	}
	if !deps.GateClosedSubprocess(func(string) string { return "" }) {
		t.Fatal("闸门关着却没报关着")
	}
	reached := map[string]bool{}
	fake := &depsFake{
		files: map[string]string{}, dirs: map[string]bool{},
		glob: map[[2]string][]string{}, runs: map[string]depsRun{}, runFail: map[string]bool{},
		ports: map[string][]bool{"6379": {true}}, portHit: map[string]int{},
		unreadable: map[string]bool{}, unwritable: map[string]bool{},
		resolve: []string{"docker", "compose"}}
	engine := fake.deps()
	engine.ResolveCompose = func() []string { reached["resolve"] = true; return []string{"docker", "compose"} }
	engine.Run = func(argv []string, timeoutSeconds int) (*deps.RunResult, error) {
		reached["run"] = true
		return &deps.RunResult{Code: 0}, nil
	}
	engine.PortReachable = func(port int, timeoutSeconds float64) bool {
		reached["port"] = true
		return true
	}
	engine.GateEnv = openEnv
	if _, err := deps.EnsureDeps(engine, []deps.Dependency{{Kind: "redis", Port: 6379}},
		t.TempDir()); err != nil {
		t.Fatalf("EnsureDeps 冒泡了错误：%v", err)
	}
	for _, name := range []string{"resolve", "run", "port"} {
		if !reached[name] {
			t.Errorf("闸门开着时原语 %s 没被走到", name)
		}
	}
	// 落痕哨兵只在**生产**原语里 +1：这里用的是假件，所以仍然恒 0。
	deps.ResetSentinels()
	if calls := deps.ExternalCalls(); calls != 0 {
		t.Errorf("假件不该动生产哨兵：%d", calls)
	}
}

// TestDepKindsDerivedFromServicesTable `DEP_KINDS` 必须**从 `internal/services` 派生**
// （镜像 / 端口 / `dep` 标志是单一事实来源，手抄一份必然与脚手架漂移）。
//
// 这条同时是"复用没被绕开"的证据：连 `DEP_KEYS` 的顺序都必须与 `services.DepKeys` 一致。
func TestDepKindsDerivedFromServicesTable(t *testing.T) {
	if len(deps.DepKinds) != len(services.DepKeys) {
		t.Fatalf("DEP_KINDS 条数 %d != services.DepKeys %d", len(deps.DepKinds), len(services.DepKeys))
	}
	for index, kind := range deps.DepKinds {
		if kind != services.DepKeys[index] {
			t.Errorf("第 %d 个 kind 不一致：deps=%q services=%q", index, kind, services.DepKeys[index])
		}
		spec := services.ServiceSpecFor(kind)
		if spec == nil || spec.Image == "" || len(spec.Ports) == 0 || !spec.Dep {
			t.Errorf("%s 不该出现在 DEP_KINDS 里（image/ports/dep 三缺一）", kind)
			continue
		}
		row, present := deps.DepKindOf(kind)
		if !present {
			t.Errorf("DepKindOf(%s) 说不在表里", kind)
			continue
		}
		if row.Name != kind || row.Port != spec.Ports[0] {
			t.Errorf("%s 的默认行不对：%+v（期望 %s/%d）", kind, row, kind, spec.Ports[0])
		}
		// 生成的块里那个镜像是**表里那一份**（不是本层手写的字符串）。
		block, err := deps.ServiceBlock(kind, deps.Dependency{Kind: kind}, kind, nil)
		if err != nil {
			t.Errorf("ServiceBlock(%s) 报错：%v", kind, err)
			continue
		}
		image, _ := block.Get("image")
		if image != spec.Image {
			t.Errorf("%s 的镜像不是表里那一份：%v != %q", kind, image, spec.Image)
		}
	}
	for _, kind := range []string{"nginx", "ollama", "flink", "portainer", "grafana", "nacos",
		"wordpress"} {
		if _, present := deps.DepKindOf(kind); present {
			t.Errorf("%s 是脚手架专用组件（dep=False），不该进依赖编排", kind)
		}
	}
}

// TestServiceBlockRejectsNonDepAndUnknownKinds 两条"未捕获异常"的对位：
// 都不是"返回一个空壳块"，而是**响亮报错**。
//
// 金标只冻到 `<EXC>` 那一层（见 regen 文件头），所以"报错时点名了什么"由这条单测钉。
func TestServiceBlockRejectsNonDepAndUnknownKinds(t *testing.T) {
	if _, err := deps.ServiceBlock("nope", deps.Dependency{Kind: "nope"}, "nope", nil); err == nil {
		t.Error("未知依赖类型没有报错")
	} else if !strings.Contains(err.Error(), "nope") {
		t.Errorf("未知依赖类型的报错没有点名 kind：%v", err)
	}
	if _, err := deps.ServiceBlock("nginx", deps.Dependency{Kind: "nginx"}, "nginx", nil); err == nil {
		t.Error("dep=False 的脚手架组件没有报错")
	} else if !strings.Contains(err.Error(), "nginx") {
		t.Errorf("dep=False 组件那条报错没有点名 kind：%v", err)
	}
	// 有 host_base 时也要报错（不能因为绕开 DEP_KINDS 就放行）。
	base := 8080
	if _, err := deps.ServiceBlock("nginx", deps.Dependency{Kind: "nginx"}, "nginx", &base); err == nil {
		t.Error("给了 host_base 之后 dep=False 组件竟然被放行了")
	}
	// `generate_deps_compose` 那条路同样要响亮（参考实现是 `DEP_KINDS[dep.kind]` → KeyError）。
	root := t.TempDir()
	fake := &depsFake{
		files: map[string]string{}, dirs: map[string]bool{},
		glob: map[[2]string][]string{}, runs: map[string]depsRun{}, runFail: map[string]bool{},
		ports: map[string][]bool{}, portHit: map[string]int{},
		unreadable: map[string]bool{}, unwritable: map[string]bool{},
		resolve: []string{"docker", "compose"}}
	if _, err := deps.GenerateDepsCompose(fake.deps(), []deps.Dependency{{Kind: "nope"}},
		filepath.Join(root, deps.DepsFileName)); err == nil {
		t.Error("generate_deps_compose 对未知 kind 没有报错")
	}
	if len(fake.files) != 0 {
		t.Errorf("报错路径不该落盘：%v", fake.files)
	}
}
