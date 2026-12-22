package checker_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/checker"
	"deployfix/src/internal/models"
	"deployfix/src/internal/verify"
)

// 装配守卫（每个新包两条，逐项点名）——
// 一个注入点没接上就是**假判据**（缺 `FS` 的写面 = `check --init` 静默不落盘、
// 缺 `HTTPOk` 会把 http 探针判成"不可达"而用户以为真探过），所以这里既钉"全接上"，
// 也钉"少一个必须点名 panic"（`docs/dev/go-architecture.md` §10.4 第 69 条）。

// TestSystemHasEveryInjectionPoint 生产装配 16 项逐项非 nil。
func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := checker.System(checker.SystemOptions{GateEnv: func(string) string { return "" }})
	checks := []struct {
		name  string
		value any
	}{
		{"Run", system.Run}, {"HTTPOk", system.HTTPOk}, {"FS", system.FS},
		{"SafeLoad", system.SafeLoad}, {"SafeDump", system.SafeDump},
		{"FindCompose", system.FindCompose}, {"ResolveCompose", system.ResolveCompose},
		{"WithFile", system.WithFile}, {"ComposeHealthy", system.ComposeHealthy},
		{"PortReachable", system.PortReachable}, {"SystemdRunning", system.SystemdRunning},
		{"ParsePodStates", system.ParsePodStates}, {"MatchPods", system.MatchPods},
		{"VerifyHelm", system.VerifyHelm}, {"PrepareProject", system.PrepareProject},
		{"GateEnv", system.GateEnv},
	}
	if len(checks) != checker.InjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), checker.InjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
}

// TestRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
//
// **值类型装箱进 `any` 之后不等于 nil** —— 所以这里必须在 `Deps` 上直接置 nil 再判，
// 不能走 `any` 中转。
func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := checker.System(checker.SystemOptions{GateEnv: func(string) string { return "" }})
	drops := []struct {
		name string
		drop func(d *checker.Deps)
	}{
		{"Run", func(d *checker.Deps) { d.Run = nil }},
		{"HTTPOk", func(d *checker.Deps) { d.HTTPOk = nil }},
		{"FS", func(d *checker.Deps) { d.FS = nil }},
		{"SafeLoad", func(d *checker.Deps) { d.SafeLoad = nil }},
		{"SafeDump", func(d *checker.Deps) { d.SafeDump = nil }},
		{"FindCompose", func(d *checker.Deps) { d.FindCompose = nil }},
		{"ResolveCompose", func(d *checker.Deps) { d.ResolveCompose = nil }},
		{"WithFile", func(d *checker.Deps) { d.WithFile = nil }},
		{"ComposeHealthy", func(d *checker.Deps) { d.ComposeHealthy = nil }},
		{"PortReachable", func(d *checker.Deps) { d.PortReachable = nil }},
		{"SystemdRunning", func(d *checker.Deps) { d.SystemdRunning = nil }},
		{"ParsePodStates", func(d *checker.Deps) { d.ParsePodStates = nil }},
		{"MatchPods", func(d *checker.Deps) { d.MatchPods = nil }},
		{"VerifyHelm", func(d *checker.Deps) { d.VerifyHelm = nil }},
		{"PrepareProject", func(d *checker.Deps) { d.PrepareProject = nil }},
		{"GateEnv", func(d *checker.Deps) { d.GateEnv = nil }},
	}
	if len(drops) != checker.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), checker.InjectionPointCount())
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

// TestGateConstantsAreByteIdentical 闸门常量**逐字节对账**：
//
//	① 本层两道新闸门属于家族（`DEPLOYFIX_*_ALLOW_*`）且**互不相同**；
//	② 与既有每一道都**不同名**（撞名 = 两道闸门联动，用户开一道连带开了另一道）；
//	③ **复用**的那道（子进程）与 `internal/verify` 的那个常量逐字节相同
//	   —— 这一层不另造一道子进程闸门。
func TestGateConstantsAreByteIdentical(t *testing.T) {
	if checker.EnvAllowNetwork != "DEPLOYFIX_CHECKER_ALLOW_NETWORK" {
		t.Errorf("出网闸门名变了：%q", checker.EnvAllowNetwork)
	}
	if checker.EnvAllowWrite != "DEPLOYFIX_CHECKER_ALLOW_WRITE" {
		t.Errorf("写盘闸门名变了：%q", checker.EnvAllowWrite)
	}
	existing := map[string]string{
		"intake.Llm":        "DEPLOYFIX_INTAKE_ALLOW_LLM",
		"intake.Clone":      "DEPLOYFIX_INTAKE_ALLOW_CLONE",
		"intake.Subprocess": "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS",
		"caps.Container":    "DEPLOYFIX_CAPS_ALLOW_CONTAINER",
		"caps.LocalHTTP":    "DEPLOYFIX_CAPS_ALLOW_LOCAL_HTTP",
		"toolchain.Probe":   "DEPLOYFIX_TOOLCHAIN_ALLOW_PROBE",
		"toolchain.Install": "DEPLOYFIX_TOOLCHAIN_ALLOW_INSTALL",
		"deps.Network":      "DEPLOYFIX_VERIFY_ALLOW_NETWORK",
		"deps.Write":        "DEPLOYFIX_DEPS_ALLOW_WRITE",
		"engine.Network":    "DEPLOYFIX_ENGINE_ALLOW_NETWORK",
		"engine.Write":      "DEPLOYFIX_ENGINE_ALLOW_WRITE",
		"agent.Write":       "DEPLOYFIX_AGENT_ALLOW_WRITE",
		"install.Write":     "DEPLOYFIX_INSTALL_ALLOW_WRITE",
		"packaging.Write":   "DEPLOYFIX_PACKAGING_ALLOW_WRITE",
		"linux.Network":     "DEPLOYFIX_LINUX_PACKAGE_ALLOW_NETWORK",
		"linux.Write":       "DEPLOYFIX_LINUX_PACKAGE_ALLOW_WRITE",
		"wininstall.Net":    "DEPLOYFIX_WININSTALL_ALLOW_NETWORK",
		"wininstall.Reg":    "DEPLOYFIX_WININSTALL_ALLOW_REGISTRY",
		"winservice.Write":  "DEPLOYFIX_WINSERVICE_ALLOW_WRITE",
		"release.Network":   "DEPLOYFIX_RELEASE_ALLOW_NETWORK",
		"release.Write":     "DEPLOYFIX_RELEASE_ALLOW_WRITE",
		"llm.Network":       "DEPLOYFIX_LLM_ALLOW_NETWORK",
		"verify.Network":    "DEPLOYFIX_VERIFY_ALLOW_NETWORK",
		"selfcheck.Network": "DEPLOYFIX_SELFCHECK_ALLOW_NETWORK",
		"selfcheck.Write":   "DEPLOYFIX_SELFCHECK_ALLOW_WRITE",
		"kb.Network":        "DEPLOYFIX_KB_ALLOW_NETWORK",
		"kb.Write":          "DEPLOYFIX_KB_ALLOW_WRITE",
		"setupwizard.Write": "DEPLOYFIX_SETUPWIZARD_ALLOW_WRITE",
		"tools.Network":     "DEPLOYFIX_TOOLS_ALLOW_NETWORK",
		"doctor.Network":    "DEPLOYFIX_DOCTOR_ALLOW_NETWORK",
	}
	for _, gate := range []string{checker.EnvAllowNetwork, checker.EnvAllowWrite} {
		if !strings.HasPrefix(gate, "DEPLOYFIX_") || !strings.Contains(gate, "_ALLOW_") {
			t.Errorf("闸门不在 DEPLOYFIX_*_ALLOW_* 家族里：%q", gate)
		}
		for name, value := range existing {
			if gate == value {
				t.Errorf("本层闸门 %q 与 %s 撞名（两道闸门会联动）", gate, name)
			}
		}
	}
	if checker.EnvAllowNetwork == checker.EnvAllowWrite {
		t.Error("本层两道闸门撞名了")
	}
	if verify.EnvAllowSubprocess != "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS" {
		t.Errorf("复用的子进程闸门与 verify 不一致：%q", verify.EnvAllowSubprocess)
	}
}

// TestGateClosedNeverTouchesPrimitives 闸门关着时**一个进程都不起、一次连接都不发、
// 一个字节都不写盘**，而且措辞是"这一步没做"（点名环境变量）——
// **不是**参考实现里"试过了但连不上 / 写不进"那个形状（§10.4 第 55 / 72 条）。
//
// **判据是落痕哨兵**：把闸门判定从生产原语上摘掉，这条立刻红；而它红的时候
// **不会真的碰到机器**（哨兵在真起进程 / 真出网 / 真写盘之前就 +1）。
func TestGateClosedNeverTouchesPrimitives(t *testing.T) {
	checker.ResetSentinels()
	deps := checker.System(checker.SystemOptions{GateEnv: func(string) string { return "" }})

	// ① 出网原语：如实回错 + 点名环境变量；**哨兵恒 0**。
	if _, err := deps.HTTPOk(8080, "/", nil); err == nil {
		t.Error("闸门关着时 HTTPOk 没有如实回错")
	} else if !strings.Contains(err.Error(), checker.EnvAllowNetwork) {
		t.Errorf("出网闸门关着的错误没有点名环境变量：%v", err)
	}
	// ② 写盘原语：一个字节都不写。
	path := filepath.Join(t.TempDir(), "deployfix-check.yml")
	if err := deps.FS.WriteText(path, "probes: []\n"); err == nil {
		t.Error("闸门关着时 FS.WriteText 没有如实回错")
	} else if !strings.Contains(err.Error(), checker.EnvAllowWrite) {
		t.Errorf("写闸门关着的错误没有点名环境变量：%v", err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("闸门关着却真的写了盘")
	}
	if err := deps.FS.Mkdir(filepath.Join(t.TempDir(), ".github"), true, true); err == nil {
		t.Error("闸门关着时 FS.Mkdir 没有如实回错")
	} else if !strings.Contains(err.Error(), checker.EnvAllowWrite) {
		t.Errorf("写闸门关着的 Mkdir 错误没有点名环境变量：%v", err)
	}
	// ③ 子进程原语（**复用 verify 的那一道**）。
	if _, err := deps.Run([]string{"docker", "compose", "ps"}, "", 60); err == nil {
		t.Error("闸门关着时 Run 没有如实回错")
	} else if !strings.Contains(err.Error(), verify.EnvAllowSubprocess) {
		t.Errorf("子进程闸门关着的错误没有点名环境变量：%v", err)
	}
	// ④ TCP 探测原语（同样在 verify 那一层）。
	if _, err := deps.PortReachable(8080); err == nil {
		t.Error("闸门关着时 PortReachable 没有如实回错")
	} else if !strings.Contains(err.Error(), verify.EnvAllowNetwork) {
		t.Errorf("出网闸门关着的 PortReachable 错误没有点名环境变量：%v", err)
	}

	if calls := checker.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着却起了 %d 个进程（落痕哨兵）", calls)
	}
	if calls := checker.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着却发了 %d 次网络调用（落痕哨兵）", calls)
	}
	if calls := checker.WriteCalls(); calls != 0 {
		t.Errorf("闸门关着却写了 %d 次盘（落痕哨兵）", calls)
	}
}

// TestGateClosedWordingIsNotAFakeConclusion 整条检查在闸门关着时的**措辞**：
// 必须是"未执行"（点名闸门），**不许**是"不可达 / docker 未安装"那种
// "试过了但失败"的形状 —— 那会被用户当成真实体检结论。
func TestGateClosedWordingIsNotAFakeConclusion(t *testing.T) {
	checker.ResetSentinels()
	root := t.TempDir()
	// 直接落一份清单：闸门关着时**不能**走 deps.FS 写面（那是判据本身），
	// 所以这里用 os.WriteFile 造输入（测试允许写临时目录）。
	list := "probes:\n- type: http\n  port: 8080\n  path: /healthz\n  expect: 200\n" +
		"- type: port\n  port: 8081\n- type: compose_ps\n- type: k8s_pods\n  app: web\n"
	if err := os.WriteFile(filepath.Join(root, "deployfix-check.yml"), []byte(list), 0o644); err != nil {
		t.Fatalf("造样例清单失败：%v", err)
	}
	deps := checker.System(checker.SystemOptions{GateEnv: func(string) string { return "" }})
	ok, lines, err := checker.RunCheck(deps, root)
	if err != nil {
		t.Fatalf("闸门关着时 RunCheck 不该回原语错误：%v", err)
	}
	if ok {
		t.Error("闸门关着时整条检查竟然判通过（空转通过）")
	}
	joined := strings.Join(lines, "\n")
	for _, needle := range []string{
		checker.EnvAllowNetwork, verify.EnvAllowNetwork, verify.EnvAllowSubprocess,
	} {
		if !strings.Contains(joined, needle) {
			t.Errorf("结论里没有点名闸门 %s：\n%s", needle, joined)
		}
	}
	// 写闸门**不在 `run_check` 那条路上**（只有清单生成 / CI 模板才写盘）——
	// 单独在这里点名，免得"结论里没有它"被误当成漏测。
	if _, err := checker.InitCheck(deps, &models.ProjectProfile{Root: root}); err == nil {
		t.Error("写闸门关着时 InitCheck 竟然成功了")
	} else if !strings.Contains(err.Error(), checker.EnvAllowWrite) {
		t.Errorf("InitCheck 的闸门错误没有点名环境变量：%v", err)
	}
	if _, err := checker.WriteCIWorkflow(deps, root); err == nil {
		t.Error("写闸门关着时 WriteCIWorkflow 竟然成功了")
	} else if !strings.Contains(err.Error(), checker.EnvAllowWrite) {
		t.Errorf("WriteCIWorkflow 的闸门错误没有点名环境变量：%v", err)
	}
	for _, forbidden := range []string{"不可达", "docker 未安装", "无匹配 Pod", "不通过"} {
		if strings.Contains(joined, forbidden) {
			t.Errorf("闸门关着却给出了「试过了但失败」的形状（含 %q）：\n%s", forbidden, joined)
		}
	}
	for _, line := range lines {
		if !strings.Contains(line, "未执行") {
			t.Errorf("闸门关着时的结论行不是「未执行」：%q", line)
		}
	}
	if calls := checker.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着却起了 %d 个进程（落痕哨兵）", calls)
	}
	if calls := checker.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着却发了 %d 次网络调用（落痕哨兵）", calls)
	}
	if calls := checker.WriteCalls(); calls != 0 {
		t.Errorf("闸门关着却写了 %d 次盘（落痕哨兵）", calls)
	}
}

// TestGateOpenActuallyReadsTheEnvironment 闸门**开着**时判定翻转，并且写面真的走原语
// （证明闸门不是写死的）。
//
// **不在这里真发 HTTP**：本机真探测属于"会打断宿主"的动作（§10.4 第 55 条），
// 与 `internal/verify` 的同一取舍一致 —— 出网那一路由金标（注入的假原语）与
// `acceptance/55` 分段测量覆盖。
func TestGateOpenActuallyReadsTheEnvironment(t *testing.T) {
	open := func(string) string { return "1" }
	if checker.GateClosedNetwork(open) || checker.GateClosedWrite(open) {
		t.Fatal("闸门开着却仍报关着")
	}
	if !checker.GateClosedNetwork(func(string) string { return "" }) {
		t.Fatal("闸门关着却没报关着")
	}
	checker.ResetSentinels()
	deps := checker.System(checker.SystemOptions{GateEnv: open})
	path := filepath.Join(t.TempDir(), "deployfix-check.yml")
	if err := deps.FS.WriteText(path, "probes: []\n"); err != nil {
		t.Fatalf("闸门开着时写面竟然失败：%v", err)
	}
	if checker.WriteCalls() != 1 {
		t.Errorf("闸门开着时写面没记落痕：WriteCalls=%d", checker.WriteCalls())
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("闸门开着时没真的写盘：%v", err)
	}
}

// TestExecutableNotFoundReachesChecker 钉住 v0.56.176 修掉的那个**假判据**：
// 生产路径上「程序没装」必须真的产出 `verify.ExecutableNotFoundError`。
//
// 为什么值得一条单测（而不是只信金标）：金标 `run_compose_docker_missing` 是**注入**这个错
// 造出来的（`golden_test.go` 直接 `return verify.ExecutableNotFoundError{...}`），
// 所以它能证明"收到这个错会怎样"，**证明不了"这个错会不会来"**。
// v0.56.175 及以前 `verify/system.go` 用 `os.IsNotExist(err)` 判"程序没装"，
// 而 `exec.Command` 起不来交回的是 `*exec.Error` —— `os.IsNotExist` 对它**恒为 false**，
// 于是那条分支在生产上从未成立过，`checker` 里「docker 未安装——跳过」成了死代码。
//
// 这条测试走**真子进程原语**（起一个不存在的程序），不注入、不假造错误。
func TestExecutableNotFoundReachesChecker(t *testing.T) {
	deps := checker.System(checker.SystemOptions{GateEnv: func(string) string { return "1" }})
	// 名字里带随机后缀，避免撞上真存在的程序。
	const missing = "definitely-no-such-binary-v056176-xyz"
	_, err := deps.Run([]string{missing, "version"}, "", 5)
	if err == nil {
		t.Fatalf("起一个不存在的程序竟然没报错（%s）", missing)
	}
	var notFound verify.ExecutableNotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("生产路径没有产出 ExecutableNotFoundError —— 「工具没装」这条分支又成死代码了。\n"+
			"实际错误：%v（类型 %T）", err, err)
	}
	if notFound.Path != missing {
		t.Errorf("ExecutableNotFoundError.Path = %q，期望 %q", notFound.Path, missing)
	}
}

// TestMissingWorkingDirectoryIsNotAMissingTool 反向：**项目目录没了 ≠ 工具没装**。
//
// `os.IsNotExist` 真正认得的是这一档（`chdir …: no such file or directory`）。
// 两者都算「没查成」，但归因不同 —— 混成一个会让用户去装一个已经装好的 docker。
func TestMissingWorkingDirectoryIsNotAMissingTool(t *testing.T) {
	deps := checker.System(checker.SystemOptions{GateEnv: func(string) string { return "1" }})
	// 用真存在的程序（`ls` 在 POSIX 上必有），配一个不存在的 cwd。
	_, err := deps.Run([]string{"ls"}, "/definitely-no-such-dir-v056176-xyz", 5)
	if err == nil {
		t.Fatal("cwd 不存在时竟然没报错")
	}
	var notFound verify.ExecutableNotFoundError
	if errors.As(err, &notFound) {
		t.Errorf("cwd 不存在被误判成「工具没装」（Path=%q）—— 用户会去装一个已经装好的程序", notFound.Path)
	}
}
