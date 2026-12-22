// 命令：p221 —— P2 第二十一块（`internal/verify` + `internal/k8senv` + 四个工具解卡）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（平台原语接没接上、闸门在不在原语上、dispatch 有没有接错）
// —— 那部分只能在真机上验。这个程序做七件事（**全程零出网、零子进程、零用户目录**）：
//
//	① 三个新包的生产装配真的接上了（`System()` 不 panic）：verify 15 项 / k8senv 3 项 /
//	   tools 18 项，且**子进程闸门常量逐字节相同**；
//	② **8 种验证策略的判据表**在真机上跑一遍（用本程序自带的假探测件，**不真连网**），
//	   再与**已提交的** `testdata/golden/verify/expected.json` 里的 `result.ok` 逐条对账
//	   —— 判据表与金标不许漂移；
//	③ `verify_probe` 的**策略分派表**（deploy_method → 调哪条策略）在真机上跑一遍，
//	   与已提交的 `testdata/golden/tools/expected.json` 逐条对账（"用错策略"是假绿）；
//	④ `env_plan` 的输出形状（部署方式 → 运行时缺口 → 集群段 → 建议命令序列）在真机上验；
//	⑤ **闸门关着时零外部调用**：verify / k8senv / tools 三个落痕哨兵恒 0，措辞如实"未执行"；
//	⑥ 已提交的 verify 金标里**没有这台机器的** home / 用户名 / 主机名（掩码自查）；
//	⑦ `winservice.plan_install` 的生产子集（启动文件夹 / SCM 两个机制）与
//	   `WindowsPlan` 的空名/空命令两条前置分支。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"deployfix/src/internal/k8senv"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/toolchain"
	"deployfix/src/internal/tools"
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

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	verifyGolden := loadGolden(filepath.Join(root, "src", "testdata", "golden", "verify", "expected.json"))
	toolsGolden := loadGolden(filepath.Join(root, "src", "testdata", "golden", "tools", "expected.json"))

	checkAssemblies()
	checkGates()
	checkStrategyTable(verifyGolden)
	checkDispatchTable(toolsGolden)
	checkEnvPlan(toolsGolden)
	checkMasking(root)
	checkWinserviceSubset()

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
		fmt.Println("FAIL  读金标（请在仓库根跑：acceptance/p221 认相对路径）:", err)
		os.Exit(1)
	}
	obj, err := pyjson.DecodeObject(raw)
	if err != nil {
		fmt.Println("FAIL  解析金标:", err)
		os.Exit(1)
	}
	return obj
}

func goldenCase(bucket *pyjson.Object, id string) *pyjson.Object {
	if bucket == nil {
		return nil
	}
	cases := objOf(valueOf(bucket, "cases"))
	if cases == nil {
		return nil
	}
	return objOf(valueOf(cases, id))
}

func goldenOK(bucket *pyjson.Object, id string) (bool, bool) {
	row := goldenCase(bucket, id)
	if row == nil {
		return false, false
	}
	result := objOf(valueOf(row, "result"))
	if result == nil {
		return false, false
	}
	if _, present := result.Get("ok"); !present {
		return false, false
	}
	value, _ := result.Get("ok")
	flag, ok := value.(bool)
	return flag, ok
}

// ── ① 生产装配 ──────────────────────────────────────────────────────────────

func checkAssemblies() {
	emptyEnv := func(string) string { return "" }
	verifyDeps := verify.System(verify.SystemOptions{GateEnv: emptyEnv})
	// 期望值同步：v0.56.120 给 verify 加了 `Getenv`（形态预检要认 `COMPOSE_PROJECT_NAME`）⇒ 15 → 16。
	check("① verify.System 16 个注入点全接上", verify.InjectionPointCount() == 16 &&
		verifyDeps.Run != nil && verifyDeps.Which != nil && verifyDeps.Connect != nil &&
		verifyDeps.HTTP != nil && verifyDeps.FreePort != nil && verifyDeps.Sleep != nil &&
		verifyDeps.Monotonic != nil && verifyDeps.IsDir != nil && verifyDeps.NativeWindows != nil &&
		verifyDeps.PidAlive != nil && verifyDeps.Kill != nil && verifyDeps.ServiceState != nil &&
		verifyDeps.IsElevated != nil && verifyDeps.PlanInstall != nil &&
		verifyDeps.ResolveCompose != nil && verifyDeps.Getenv != nil,
		fmt.Sprintf("InjectionPointCount=%d", verify.InjectionPointCount()))

	k8sDeps := k8senv.System(k8senv.SystemOptions{GateEnv: emptyEnv})
	check("① k8senv.System 3 个注入点全接上", k8senv.InjectionPointCount() == 3 &&
		k8sDeps.Which != nil && k8sDeps.Run != nil && k8sDeps.GateEnv != nil,
		fmt.Sprintf("InjectionPointCount=%d", k8senv.InjectionPointCount()))

	toolsDeps := tools.System(tools.SystemOptions{GateEnv: emptyEnv})
	// 期望值同步：`internal/tools.InjectionPointCount()` 已是 **18**（`GetKB` / `ProjectIssues`
	// 两个知识库检索面是后来接上的），旧值 16 是**过期期望**。判据强度没降：个数对账 + 逐项
	// 非 nil（`tools.System()` 自己以 `Require()` 收尾，缺一个会当场 panic 点名）。
	check("① tools.System 18 个注入点全接上（含 Verify/ClusterPlan/ResolveTool/GetKB/ProjectIssues）",
		tools.InjectionPointCount() == 18 && toolsDeps.Verify != nil &&
			toolsDeps.ClusterPlan != nil && toolsDeps.ResolveTool != nil &&
			toolsDeps.GetKB != nil && toolsDeps.ProjectIssues != nil,
		fmt.Sprintf("InjectionPointCount=%d", tools.InjectionPointCount()))
}

// ── ② 闸门常量与"关着时零外部调用" ──────────────────────────────────────────

func checkGates() {
	// 逐项比较（写成 `a==b && a==c` 会被 `go vet` 的 "suspect and" 拦下）。
	gateNames := []struct {
		label string
		value string
	}{
		{"tools", tools.EnvAllowSubprocess},
		{"k8senv", k8senv.EnvAllowSubprocess},
		{"sandbox", sandbox.EnvAllowSubprocess},
	}
	sameGate := verify.EnvAllowSubprocess == "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	gateDetail := verify.EnvAllowSubprocess
	for _, row := range gateNames {
		if row.value != verify.EnvAllowSubprocess {
			sameGate = false
		}
		gateDetail += " / " + row.value
	}
	check("② 子进程闸门常量四处逐字节相同", sameGate, gateDetail)

	emptyEnv := func(string) string { return "" }
	toolsDeps := tools.System(tools.SystemOptions{GateEnv: emptyEnv})
	verify.ResetSentinels()
	k8senv.ResetSentinels()
	tools.ResetSentinels()
	deps := verify.System(verify.SystemOptions{GateEnv: emptyEnv})

	_, _, err := verify.VerifyCompose(deps, "/proj", nil, nil, nil, true)
	gateNamesSubprocess := err != nil && strings.Contains(err.Error(), verify.EnvAllowSubprocess)
	check("② 闸门关着时 compose 策略如实回错并点名闸门", gateNamesSubprocess,
		fmt.Sprintf("err=%v", err))

	_, _, err = verify.K8sEvents(deps, "default")
	gateEvents := err == nil || strings.Contains(err.Error(), verify.EnvAllowSubprocess) ||
		strings.Contains(err.Error(), "未安装 kubectl")
	check("② 闸门关着时 k8s 事件要么点名闸门、要么如实说未装 kubectl", gateEvents,
		fmt.Sprintf("err=%v", err))

	if err := deps.Connect("127.0.0.1", 1, 0.5); err == nil {
		check("② 闸门关着时 TCP 探测如实回错", false, "Connect 没有报错")
	} else {
		check("② 闸门关着时 TCP 探测如实回错",
			strings.Contains(err.Error(), verify.EnvAllowNetwork), err.Error())
	}

	check("② 落痕哨兵恒 0（verify 子进程 / verify 出网 / k8senv 子进程）",
		verify.ExternalCalls() == 0 && verify.NetworkCalls() == 0 && k8senv.ExternalCalls() == 0,
		fmt.Sprintf("verify=%d/%d k8senv=%d", verify.ExternalCalls(), verify.NetworkCalls(),
			k8senv.ExternalCalls()))

	// 工具层：三个验证类工具在闸门关着时也如实"未执行"。
	root, _ := os.MkdirTemp("", "p221-gate-")
	defer func() { _ = os.RemoveAll(root) }()
	project := models.NewProjectProfile(root)
	project.DeployMethod = "compose"
	ctx := tools.NewToolContext(project, models.NewEnvFingerprint(), root)
	probe := tools.VerifyProbe(toolsDeps, pyjson.NewObjectFrom(), ctx)
	check("② 工具层 verify_probe 闸门关着时如实说「验证未执行」",
		!probe.OK && strings.Contains(probe.Output, "验证未执行") &&
			strings.Contains(probe.Output, verify.EnvAllowSubprocess),
		probe.Output)
	check("② 工具层闸门关着时零外部调用",
		tools.ExternalCalls() == 0 && tools.NetworkCalls() == 0,
		fmt.Sprintf("%d/%d", tools.ExternalCalls(), tools.NetworkCalls()))
}

// ── ③ 8 种策略的判据表（真机跑判定，假探测件，不真连网）─────────────────────

func checkStrategyTable(bucket *pyjson.Object) {
	rows := []struct {
		caseID string
		name   string
		run    func() (bool, bool, string)
	}{
		{"vc_ok", "compose：Up 稳定 + 端口 OPEN → 成功", func() (bool, bool, string) {
			return runCompose(true, true, "web Up 4 seconds\n", true)
		}},
		{"vc_unhealthy", "compose：Up (unhealthy) → 失败", func() (bool, bool, string) {
			return runCompose(true, true, "web Up 4 seconds (unhealthy)\n", true)
		}},
		{"vc_port_closed", "compose：容器 Up 但端口 CLOSED → 失败", func() (bool, bool, string) {
			return runCompose(true, false, "web Up 4 seconds\n", true)
		}},
		{"vd_ok_no_expose", "dockerfile：build 通过 + 容器存活 10s → 成功", func() (bool, bool, string) {
			return runDockerfile("", true)
		}},
		{"vd_http_500_fails", "dockerfile：EXPOSE 深检遇 HTTP 5xx → 失败", func() (bool, bool, string) {
			return runDockerfile("500", true)
		}},
		{"vs_ok", "script：端口 OPEN → 成功", func() (bool, bool, string) {
			return runScript(true, true)
		}},
		{"vs_no_targets", "script：无观测目标 → 失败（不许空转成功）", func() (bool, bool, string) {
			return runScript(false, false)
		}},
		{"vl_empty", "local：无端口无 pid → 失败（什么都没启动）", func() (bool, bool, string) {
			return runLocal(false, false)
		}},
		{"vl_port_ok", "local：端口是权威 → 成功", func() (bool, bool, string) {
			return runLocal(true, true)
		}},
		{"sd_no_systemd", "systemd：宿主没跑 systemd → 降级为纯端口探测", func() (bool, bool, string) {
			return runSystemd(true)
		}},
		{"k8s_ready", "k8s：Pod 全 Ready → 成功", func() (bool, bool, string) {
			return runK8s(true)
		}},
		{"k8s_not_ready", "k8s：CrashLoopBackOff → 失败", func() (bool, bool, string) {
			return runK8s(false)
		}},
		{"helm_ok", "helm：release deployed + Pod Ready → 成功", func() (bool, bool, string) {
			return runHelm(true)
		}},
		{"helm_pods_bad", "helm：release deployed 但 Pod 未就绪 → 失败", func() (bool, bool, string) {
			return runHelm(false)
		}},
	}
	allOK := true
	details := []string{}
	for _, row := range rows {
		want, present := goldenOK(bucket, row.caseID)
		if !present {
			allOK = false
			details = append(details, row.caseID+" 金标里没有 result.ok")
			continue
		}
		got, ran, note := row.run()
		if !ran {
			allOK = false
			details = append(details, row.caseID+" 没跑起来："+note)
			continue
		}
		if got != want {
			allOK = false
			details = append(details, fmt.Sprintf("%s 判据漂移：真机 %v / 金标 %v", row.caseID, got, want))
		} else {
			fmt.Printf("      · %-34s → ok=%v（与金标一致）\n", row.name, got)
		}
	}
	check("③ 8 种策略的判据表与已提交金标逐条一致", allOK, strings.Join(details, "；"))
}

// probeFake 是验收程序自带的**假探测件**（绝不碰机器）。
type probeFake struct {
	clock     float64
	openPorts map[string]bool
	runs      map[string]probeRun
	httpStat  map[string]int
	units     map[string]string // 单元名 → is-active 输出
	systemd   bool
}

type probeRun struct {
	code   int
	stdout string
	stderr string
}

func newProbeFake() *probeFake {
	return &probeFake{openPorts: map[string]bool{}, runs: map[string]probeRun{},
		httpStat: map[string]int{}, units: map[string]string{}}
}

func (f *probeFake) deps() verify.Deps {
	return verify.Deps{
		Run: func(argv []string, cwd string, timeoutSeconds int) (*verify.RunResult, error) {
			spec, present := f.runs[strings.Join(argv, " ")]
			if !present {
				return &verify.RunResult{Code: 0}, nil
			}
			return &verify.RunResult{Code: spec.code, Stdout: spec.stdout, Stderr: spec.stderr}, nil
		},
		Which: func(name string) string { return "/usr/bin/" + name },
		Connect: func(host string, port int, timeoutSeconds float64) error {
			if f.openPorts[fmt.Sprintf("%s:%d", host, port)] {
				return nil
			}
			return &verify.PyNetError{Name: "ConnectionRefusedError", Msg: "refused"}
		},
		HTTP:          func() verify.HTTPDoer { return &probeDoer{fake: f} },
		FreePort:      func() (int, error) { return 49152, nil },
		Sleep:         func(seconds float64) { f.clock += seconds },
		Monotonic:     func() float64 { return f.clock },
		IsDir:         func(path string) bool { return f.systemd && path == "/run/systemd/system" },
		NativeWindows: func() bool { return false },
		PidAlive:      func(int) bool { return false },
		Kill:          func(int) error { return fmt.Errorf("ProcessLookupError") },
		ServiceState:  func(string) (string, bool) { return "RUNNING", true },
		IsElevated:    func() (bool, bool) { return false, false },
		PlanInstall: func(name string, command string, platform string, elevated bool,
			prefer string) (verify.WindowsPlan, error) {
			return verify.WindowsPlan{Mechanism: verify.MechanismSCM}, nil
		},
		ResolveCompose: func() []string { return []string{"docker", "compose"} },
	}
}

type probeDoer struct{ fake *probeFake }

func (d *probeDoer) Open(url string, timeoutSeconds float64) (int, error) {
	status := d.fake.httpStat[url]
	if status == 0 {
		return 200, nil
	}
	if status >= 300 {
		return 0, &verify.PyNetError{Name: "HTTPError", Msg: fmt.Sprintf("HTTP %d", status)}
	}
	return status, nil
}

func runCompose(healthy bool, portOpen bool, ps string, _ bool) (bool, bool, string) {
	fake := newProbeFake()
	fake.runs["docker compose up -d"] = probeRun{code: 0}
	fake.runs["docker compose ps -q"] = probeRun{code: 0, stdout: "abc\n"}
	fake.runs["docker inspect -f {{.Name}} {{.RestartCount}} abc"] = probeRun{code: 0, stdout: "/w-1 0\n"}
	fake.runs["docker compose ps --format {{.Service}} {{.Status}}"] = probeRun{code: 0, stdout: ps}
	if portOpen {
		fake.openPorts["127.0.0.1:8080"] = true
	}
	targets := []models.HealthTarget{{Port: intPtr(8080), Origin: "ports"}}
	ok, _, err := verify.VerifyCompose(fake.deps(), "/proj", targets,
		map[string]any{"verify": map[string]any{"wait_window_s": 4}}, nil, true)
	if err != nil {
		return false, false, err.Error()
	}
	_ = healthy
	return ok, true, ""
}

func runDockerfile(httpStatus string, _ bool) (bool, bool, string) {
	fake := newProbeFake()
	fake.runs["docker build -t deployfix-probe:latest ."] = probeRun{code: 0}
	if httpStatus == "" {
		fake.runs["docker image inspect -f {{json .Config.ExposedPorts}} deployfix-probe:latest"] =
			probeRun{code: 0, stdout: "{}"}
	} else {
		fake.runs["docker image inspect -f {{json .Config.ExposedPorts}} deployfix-probe:latest"] =
			probeRun{code: 0, stdout: `{"80/tcp": {}}`}
		fake.openPorts["127.0.0.1:49152"] = true
		fake.httpStat["http://127.0.0.1:49152/"] = atoiOr(httpStatus, 500)
	}
	fake.runs["docker run -d --name deployfix-probe-run deployfix-probe:latest"] = probeRun{code: 0}
	fake.runs["docker run -d --name deployfix-probe-run -p 127.0.0.1:49152:80 deployfix-probe:latest"] =
		probeRun{code: 0}
	fake.runs["docker ps --filter name=deployfix-probe-run --format {{.Status}}"] =
		probeRun{code: 0, stdout: "Up 12 seconds\n"}
	ok, _, err := verify.VerifyDockerfile(fake.deps(), "/proj", nil, true)
	if err != nil {
		return false, false, err.Error()
	}
	return ok, true, ""
}

func runScript(portOpen bool, probe bool) (bool, bool, string) {
	fake := newProbeFake()
	targets := []models.HealthTarget{}
	if probe {
		targets = append(targets, models.HealthTarget{Port: intPtr(8080)})
		if portOpen {
			fake.openPorts["127.0.0.1:8080"] = true
		}
	}
	ok, _, err := verify.VerifyScript(fake.deps(), targets)
	if err != nil {
		return false, false, err.Error()
	}
	return ok, true, ""
}

func runLocal(portOpen bool, probe bool) (bool, bool, string) {
	fake := newProbeFake()
	targets := []models.HealthTarget{}
	if probe {
		targets = append(targets, models.HealthTarget{Port: intPtr(3000)})
		if portOpen {
			fake.openPorts["127.0.0.1:3000"] = true
		}
	}
	ok, _, err := verify.VerifyLocal(fake.deps(), targets, "node", nil)
	if err != nil {
		return false, false, err.Error()
	}
	return ok, true, ""
}

func runSystemd(portOpen bool) (bool, bool, string) {
	fake := newProbeFake() // systemd=false → 降级
	if portOpen {
		fake.openPorts["127.0.0.1:8080"] = true
	}
	targets := []models.HealthTarget{{Port: intPtr(8080)}}
	ok, _, err := verify.VerifySystemd(fake.deps(), targets)
	if err != nil {
		return false, false, err.Error()
	}
	return ok, true, ""
}

func k8sPods(ready bool) string {
	if ready {
		return `{"items": [{"metadata": {"name": "web-1", "labels": {"app": "web"}},` +
			` "status": {"phase": "Running", "containerStatuses": [{"ready": true, "restartCount": 0}]}}]}`
	}
	return `{"items": [{"metadata": {"name": "web-1", "labels": {"app": "web"}},` +
		` "status": {"phase": "Running", "containerStatuses": [{"ready": false, "restartCount": 7,` +
		` "state": {"waiting": {"reason": "CrashLoopBackOff"}}}]}}]}`
}

func runK8s(ready bool) (bool, bool, string) {
	fake := newProbeFake()
	fake.runs["kubectl get pods -n prod -o json"] = probeRun{code: 0, stdout: k8sPods(ready)}
	targets := []models.HealthTarget{{K8sApp: strPtr("web"), K8sNamespace: strPtr("prod")}}
	ok, _, err := verify.VerifyK8s(fake.deps(), targets)
	if err != nil {
		return false, false, err.Error()
	}
	return ok, true, ""
}

func runHelm(podsReady bool) (bool, bool, string) {
	fake := newProbeFake()
	fake.runs["helm list -A --output json"] = probeRun{code: 0,
		stdout: `[{"name": "web", "namespace": "prod", "status": "deployed"}]`}
	fake.runs["kubectl get pods -n prod -o json"] = probeRun{code: 0, stdout: k8sPods(podsReady)}
	ok, _, err := verify.VerifyHelm(fake.deps(), nil)
	if err != nil {
		return false, false, err.Error()
	}
	return ok, true, ""
}

// ── ④ verify_probe 的策略分派表（与已提交金标对账）──────────────────────────

type recordingEngine struct{ fn string }

func (e *recordingEngine) Compose(root string, targets []models.HealthTarget, cfg map[string]any,
	composeFile *string, ensure bool) (bool, []string, error) {
	e.fn = "verify_compose"
	return true, []string{"ok"}, nil
}

func (e *recordingEngine) Dockerfile(root string, dockerfile *string,
	ensure bool) (bool, []string, error) {
	e.fn = "verify_dockerfile"
	return true, []string{"ok"}, nil
}

func (e *recordingEngine) Script(targets []models.HealthTarget) (bool, []string, error) {
	e.fn = "verify_script"
	return true, []string{"ok"}, nil
}

func (e *recordingEngine) Local(targets []models.HealthTarget, hint string,
	bgPids []int) (bool, []string, error) {
	e.fn = "verify_local"
	return true, []string{"ok"}, nil
}

func (e *recordingEngine) Services(targets []models.HealthTarget) (bool, []string, error) {
	e.fn = "verify_services"
	return true, []string{"ok"}, nil
}

func (e *recordingEngine) K8s(targets []models.HealthTarget) (bool, []string, error) {
	e.fn = "verify_k8s"
	return true, []string{"ok"}, nil
}

func (e *recordingEngine) Helm(targets []models.HealthTarget) (bool, []string, error) {
	e.fn = "verify_helm"
	return true, []string{"ok"}, nil
}

func (e *recordingEngine) WaitK8sPods(app string, namespace string,
	timeoutS float64) (bool, []string, error) {
	e.fn = "wait_k8s_pods"
	return true, []string{"ok"}, nil
}

func (e *recordingEngine) WaitPortReady(port int, timeoutS float64) (bool, []string, error) {
	e.fn = "wait_port_ready"
	return true, []string{"ok"}, nil
}

func (e *recordingEngine) K8sEvents(namespace string) (bool, []string, error) {
	e.fn = "k8s_events"
	return true, []string{"ok"}, nil
}

func (e *recordingEngine) PortOpen(port int) (bool, error) {
	e.fn = "port_open"
	return false, nil
}

func checkDispatchTable(toolsGolden *pyjson.Object) {
	rows := []struct {
		caseID string
		method string
	}{
		{"vp_compose_auto", "compose"},
		{"vp_dockerfile", "dockerfile"},
		{"vp_local", "local"},
		{"vp_systemd", "systemd"},
		{"vp_k8s", "k8s"},
		{"vp_helm", "helm"},
		{"vp_script_fallback", "script"},
		{"vp_unknown_falls_back_to_script", "unknown"},
	}
	allOK := true
	details := []string{}
	for _, row := range rows {
		want := goldenDispatch(toolsGolden, row.caseID)
		if want == "" {
			allOK = false
			details = append(details, row.caseID+" 金标里没有 verify.fn")
			continue
		}
		engine := &recordingEngine{}
		root, _ := os.MkdirTemp("", "p221-dispatch-")
		project := models.NewProjectProfile(root)
		project.DeployMethod = row.method
		ctx := tools.NewToolContext(project, models.NewEnvFingerprint(), root)
		deps := tools.Deps{
			FS: depsFS{}, ExpandUser: func(path string) string { return path },
			Platform: func() string { return "linux" },
			Runner: func([]string, string, map[string]string, int,
				func(string)) (*tools.RunResult, error) {
				return &tools.RunResult{}, nil
			},
			RunText: func([]string, string, int) (*tools.RunResult, error) {
				return &tools.RunResult{}, nil
			},
			BgLauncher: func([]string, string, map[string]string, string) (int, error) { return 1, nil },
			HTTP: func(tools.HTTPRequest) (*tools.HTTPResponse, error) {
				return &tools.HTTPResponse{Status: 200}, nil
			},
			Env:         func() map[string]string { return map[string]string{} },
			Compose:     func(map[string]any) []string { return []string{"docker", "compose"} },
			Toolchain:   func(map[string]any) map[string]string { return map[string]string{} },
			Now:         func() int64 { return 1 },
			UUID:        func() string { return "abcdef" },
			GateEnv:     func(string) string { return "" },
			Verify:      engine,
			ClusterPlan: func(map[string]any) (k8senv.Plan, error) { return k8senv.Plan{}, nil },
			ResolveTool: func(string, *string, map[string]any) (*toolchain.Plan, error) { return nil, nil },
			// 知识库检索面两项（`internal/tools` 后来加上的注入点）：本夹具只验
			// `verify_probe` 的策略分派表，这两项**一次都不会被调用**，但 `Require()` 要求
			// 装配齐全 —— 不填就是"验收自己造的第二份注入点清单又过期了"（32 ①.1 同一个坑）。
			GetKB:         func(map[string]any) (tools.KBSearcher, error) { return nil, nil },
			ProjectIssues: func(string, string, int) ([]*kb.Issue, error) { return nil, nil },
		}
		deps.Require()
		result := tools.VerifyProbe(deps, pyjson.NewObjectFrom(), ctx)
		_ = result
		if engine.fn != want {
			allOK = false
			details = append(details, fmt.Sprintf("%s：method=%s 真机走了 %q，金标是 %q",
				row.caseID, row.method, engine.fn, want))
		} else {
			fmt.Printf("      · deploy_method=%-10s → %s（与金标一致）\n", row.method, engine.fn)
		}
		_ = os.RemoveAll(root)
	}
	check("④ verify_probe 的策略分派表与已提交金标逐条一致", allOK, strings.Join(details, "；"))
}

func goldenDispatch(bucket *pyjson.Object, id string) string {
	row := goldenCase(bucket, id)
	if row == nil {
		return ""
	}
	calls := arrOf(valueOf(row, "calls"))
	for _, raw := range calls {
		call := objOf(raw)
		verifyCall := objOf(valueOf(call, "verify"))
		if verifyCall == nil {
			continue
		}
		return strOf(valueOf(verifyCall, "fn"))
	}
	return ""
}

// ── ⑤ env_plan 的输出形状 ───────────────────────────────────────────────────

func checkEnvPlan(toolsGolden *pyjson.Object) {
	plan := k8senv.Plan{
		Kubectl: "/usr/bin/kubectl", Kind: "", KindVersion: "", Helm: "/usr/local/bin/helm",
		Clusters: []string{}, Mirrors: []string{"docker.m.daocloud.io"},
		NodeImage: "docker.m.daocloud.io/kindest/node:v1.31.0",
		Commands:  []string{"curl -Lo ~/bin/kind https://example.invalid/kind", "kind create cluster --config /opt/k.conf"},
	}
	fake := &planToolsDeps{plan: plan}
	root, _ := os.MkdirTemp("", "p221-envplan-")
	defer func() { _ = os.RemoveAll(root) }()
	project := models.NewProjectProfile(root)
	project.DeployMethod = "k8s"
	env := models.NewEnvFingerprint()
	disk := 42.5
	mem := 8192
	env.DiskFreeGB = &disk
	env.FreeMemMB = &mem
	env.EnvKind = "wsl"
	ctx := tools.NewToolContext(project, env, root)
	result := tools.EnvPlan(fake.deps(), pyjson.NewObjectFrom(), ctx)
	checks := []struct {
		name string
		ok   bool
	}{
		{"③ env_plan 整体成功", result.OK},
		{"③ 第一行是「部署方式: k8s」", strings.HasPrefix(result.Output, "部署方式: k8s\n")},
		{"③ 磁盘/内存行在", strings.Contains(result.Output, "磁盘可用: 42.5 GB | 内存可用: 8192 MB | 环境: wsl")},
		{"③ kind 未安装如实说", strings.Contains(result.Output, "kind: 未安装（版本 —）")},
		{"③ 已有集群为空时给「无」", strings.Contains(result.Output, "已有集群: 无")},
		{"③ 建议命令序列逐条列出", strings.Contains(result.Output,
			"建议命令序列（先提交计划批准，再用 exec_command 逐步执行）:\n- "+plan.Commands[0]+
				"\n- "+plan.Commands[1])},
	}
	allOK := true
	details := []string{}
	for _, row := range checks {
		if !row.ok {
			allOK = false
			details = append(details, row.name)
		}
	}
	check("⑤ env_plan 的输出形状正确", allOK, strings.Join(details, "；")+"\n--- 实际输出 ---\n"+result.Output)

	// 与已提交金标对账：`ep_k8s_no_commands` 那条用例里"无建议命令"的一档文案。
	if row := goldenCase(toolsGolden, "ep_k8s_no_commands"); row != nil {
		result := objOf(valueOf(row, "result"))
		output := strOf(valueOf(result, "output"))
		check("⑤ 金标里「无命令」那一档的文案与生产分支一致（关键词）",
			strings.Contains(output, "工具链齐全且有集群"), output)
	} else {
		check("⑤ 金标里能找到 ep_k8s_no_commands", false, "缺失")
	}
}

// ── ⑥ 掩码自查 ──────────────────────────────────────────────────────────────

func checkMasking(root string) {
	raw, err := os.ReadFile(filepath.Join(root, "src", "testdata", "golden", "verify", "expected.json"))
	if err != nil {
		check("⑥ 读已提交的 verify 金标", false, err.Error())
		return
	}
	blob := string(raw)
	needles := liveSensitive()
	leaked := []string{}
	for _, needle := range needles {
		if needle != "" && strings.Contains(blob, needle) {
			leaked = append(leaked, fmt.Sprintf("<%d 字符>", len(needle)))
		}
	}
	check("⑥ 已提交的 verify 金标里没有这台机器的 home / 用户名 / 主机名",
		len(leaked) == 0, strings.Join(leaked, "、"))
	check("⑥ `<HOME>` 占位符真的出现过（掩码被验证过，不是「有代码」）",
		strings.Contains(blob, "<HOME>"), "金标里没有 <HOME>")
}

// ── ⑦ winservice 生产子集 ───────────────────────────────────────────────────

func checkWinserviceSubset() {
	getenv := func(name string) string {
		if name == "APPDATA" {
			return `/home/tester/AppData/Roaming`
		}
		return ""
	}
	planInstall := verify.PlanInstall(getenv)
	startup, err := planInstall("DeployFixWeb", "cmd /c run.cmd", "win32", false, "")
	check("⑦ plan_install（未提权）走启动文件夹并给出落点",
		err == nil && startup.Mechanism == verify.MechanismStartup && len(startup.Files) == 1 &&
			strings.HasSuffix(startup.Files[0], "deployfix-DeployFixWeb.cmd"),
		fmt.Sprintf("%+v err=%v", startup, err))
	scm, err := planInstall("DeployFixWeb", "cmd /c run.cmd", "win32", true, "scm")
	check("⑦ plan_install（已提权/显式 scm）给 sc create 的 argv",
		err == nil && scm.Mechanism == verify.MechanismSCM && len(scm.ElevatedSteps) == 3 &&
			strings.Join(scm.ElevatedSteps[0], " ") ==
				"sc create DeployFixWeb binPath= cmd /c run.cmd start= auto",
		fmt.Sprintf("%+v err=%v", scm, err))
	if _, err := planInstall("", "x", "win32", false, ""); err == nil {
		check("⑦ 空服务名要如实报错", false, "没有报错")
	} else {
		check("⑦ 空服务名要如实报错", true, "")
	}
	if _, err := planInstall("web", "  ", "win32", false, ""); err == nil {
		check("⑦ 空命令要如实报错", false, "没有报错")
	} else {
		check("⑦ 空命令要如实报错", true, "")
	}
	// P4 第六块起 `winservice.py` 的**全部机制**都迁完了（`internal/winservice`）：
	// 这条接缝改成**薄转发** ⇒ `nssm` 不再是"未迁移"，而是**真的出计划**。
	if nssm, err := planInstall("web", "x", "win32", false, "nssm"); err != nil {
		check("⑦ nssm 机制已迁（不再是「尚未迁移」）", false, err.Error())
	} else {
		check("⑦ nssm 机制已迁（出计划 + 可复制的 manual）",
			nssm.Mechanism == verify.MechanismNSSM && len(nssm.ElevatedSteps) == 3 &&
				strings.HasPrefix(nssm.ElevatedSteps[0][0], "nssm"),
			fmt.Sprintf("%+v", nssm))
	}
	// **拼错的机制名**仍然要响亮回 error（与"没迁"是两件事）。
	if _, err := planInstall("web", "x", "win32", false, "upstart"); err == nil {
		check("⑦ 不认识的机制响亮回 error", false, "没有报错")
	} else {
		check("⑦ 不认识的机制响亮回 error", strings.Contains(err.Error(), "不认识的机制"), err.Error())
	}
	script := verify.StartupEntryScript("web", "cmd /c run.cmd", "/proj")
	check("⑦ 启动文件夹脚本是 CRLF 结尾的批处理",
		strings.HasPrefix(script, "@echo off\r\n") && strings.HasSuffix(script, "\r\n") &&
			strings.Contains(script, "cd /d \"/proj\""), script)
}

// ── 杂项 ────────────────────────────────────────────────────────────────────

// planToolsDeps 是 `env_plan` 验收用的最小假件（只实现它读的那几个接缝）。
type planToolsDeps struct{ plan k8senv.Plan }

func (p *planToolsDeps) deps() tools.Deps {
	return tools.Deps{
		FS: depsFS{}, ExpandUser: func(path string) string { return path },
		Platform: func() string { return "linux" },
		Runner: func([]string, string, map[string]string, int,
			func(string)) (*tools.RunResult, error) {
			return &tools.RunResult{}, nil
		},
		RunText: func([]string, string, int) (*tools.RunResult, error) {
			return &tools.RunResult{}, nil
		},
		BgLauncher: func([]string, string, map[string]string, string) (int, error) { return 1, nil },
		HTTP: func(tools.HTTPRequest) (*tools.HTTPResponse, error) {
			return &tools.HTTPResponse{Status: 200}, nil
		},
		Env:       func() map[string]string { return map[string]string{} },
		Compose:   func(map[string]any) []string { return []string{"docker", "compose"} },
		Toolchain: func(map[string]any) map[string]string { return map[string]string{} },
		Now:       func() int64 { return 1 },
		UUID:      func() string { return "abcdef" },
		GateEnv:   func(string) string { return "" },
		Verify:    &recordingEngine{},
		ClusterPlan: func(map[string]any) (k8senv.Plan, error) {
			return p.plan, nil
		},
		ResolveTool: func(string, *string, map[string]any) (*toolchain.Plan, error) { return nil, nil },
	}
}

// depsFS 是"什么都不存在"的假文件系统（本程序不碰盘）。
type depsFS struct{}

func (depsFS) Exists(string) bool                       { return false }
func (depsFS) IsFile(string) bool                       { return false }
func (depsFS) IsDir(string) bool                        { return true }
func (depsFS) ReadBytes(string) ([]byte, error)         { return nil, os.ErrNotExist }
func (depsFS) ReadText(string) (string, error)          { return "", os.ErrNotExist }
func (depsFS) WriteText(string, string) error           { return nil }
func (depsFS) MkdirAll(string) error                    { return nil }
func (depsFS) Unlink(string) error                      { return nil }
func (depsFS) Rename(string, string) error              { return nil }
func (depsFS) AllFiles(string, string) []string         { return nil }
func (depsFS) ReadDir(string) ([]tools.DirEntry, error) { return nil, nil }

func intPtr(value int) *int       { return &value }
func strPtr(value string) *string { return &value }
func atoiOr(text string, fallback int) int {
	value := 0
	for _, char := range text {
		if char < '0' || char > '9' {
			return fallback
		}
		value = value*10 + int(char-'0')
	}
	if value == 0 {
		return fallback
	}
	return value
}

func valueOf(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

func objOf(value any) *pyjson.Object {
	if obj, ok := value.(*pyjson.Object); ok {
		return obj
	}
	return nil
}

func arrOf(value any) []any {
	if items, ok := value.([]any); ok {
		return items
	}
	return nil
}

func strOf(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func liveSensitive() []string {
	out := []string{}
	if home, err := os.UserHomeDir(); err == nil && len(home) >= 3 {
		out = append(out, home)
	}
	if user := os.Getenv("USER"); len(user) >= 3 {
		out = append(out, user)
	}
	if user := os.Getenv("USERNAME"); len(user) >= 3 {
		out = append(out, user)
	}
	if host, err := os.Hostname(); err == nil && len(host) >= 3 {
		out = append(out, host)
	}
	return out
}
