package main

// `--selftest`：**只验装配与载荷、一个动作都不做**的那条自动化通路。
//
// # 为什么内层安装器还要有这条路
//
// 构建脚本（`src/scripts/build-setup.sh` / `build-inno.sh`）与 `acceptance/66` 都要在
// **不真装东西**的前提下问一句"这个 exe 肚子里到底有没有载荷、装配齐不齐"。
// 这条路上的三条纪律（都写死在代码里）：
//
//	① **不起任何子进程、不写任何文件**（`win` 的四个落痕哨兵最后逐个数过必须是 0）；
//	② **一个载荷字节都不摊**（`--selftest` 与 `--dry-run` 同档：`ExtractEmbeddedFile` 不调）；
//	③ **跳过的动作响亮说 WARN**（真安装 / 提权各自一条），绝不静默当成通过。
//
// # 它判什么
//
//	装配：`win.System()` 的 29 个注入点逐个非 nil + `setupinstall.RealActions` 四条缝齐全
//	      （缺 `Win` 必须响亮 panic —— 缺它只能给假结论）
//	提权：`relaunch_as_admin` 在 Windows 上仍响亮回未迁移（D4：提权**永不代跑**）
//	载荷：内嵌目录里有没有客户端产物（没有 ⇒ **WARN**，不是 FAIL —— 见 `payload.go`）
//	落痕：四个哨兵 == 0
//
// 2026-12-16：自研 Setup 向导删除时，这里一并删掉了契约/页面/鉴权/HTTP/宿主那五组判据
// —— 它们判的东西（六条路由、向导页、一次性令牌、SSE、宿主三档的起进程）**已经不存在**。
// 宿主三档链本身还在（搬到了 `internal/clientshell`），判据也跟过去了（`clientshell/host_test.go`）。

import (
	"fmt"
	"io"
	"runtime"
	"strings"

	"deployfix/src/internal/install/win"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/setupinstall"
)

// 检查状态三档（判据落在字面量上，不落在人话上）。
const (
	stateOK   = "ok"
	stateWarn = "warn"
	stateFail = "fail"
)

// selftestCheck 是一条判据的结论。
type selftestCheck struct {
	Name   string
	State  string
	Detail string
}

// selftestReport 是 `--selftest` 的全部结论（人工读 `Human()`，机器读 `Object()`）。
type selftestReport struct {
	Platform string
	Version  string
	Exe      string
	Checks   []selftestCheck
}

// add 记一条判据。
func (r *selftestReport) add(name string, state string, format string, args ...any) {
	r.Checks = append(r.Checks, selftestCheck{Name: name, State: state,
		Detail: fmt.Sprintf(format, args...)})
}

// Counts 是 ok / warn / fail 三个数。
func (r selftestReport) Counts() (int, int, int) {
	ok, warn, fail := 0, 0, 0
	for _, check := range r.Checks {
		switch check.State {
		case stateOK:
			ok++
		case stateWarn:
			warn++
		default:
			fail++
		}
	}
	return ok, warn, fail
}

// Result 是总判：有 FAIL 就是 FAIL（WARN 不算失败，但**必须被看见**）。
func (r selftestReport) Result() string {
	if _, _, fail := r.Counts(); fail > 0 {
		return "FAIL"
	}
	return "PASS"
}

// ExitCode 是 `--selftest` 的退出码（0 = PASS）。
func (r selftestReport) ExitCode() int {
	if r.Result() == "PASS" {
		return 0
	}
	return 1
}

// Object 把报告编成保序对象（`acceptance/66` 按它读 `payload.embedded` 那一格）。
func (r selftestReport) Object() *pyjson.Object {
	checks := make([]any, 0, len(r.Checks))
	for _, check := range r.Checks {
		checks = append(checks, pyjson.NewObjectFrom(
			pyjson.F("name", check.Name), pyjson.F("state", check.State),
			pyjson.F("detail", check.Detail)))
	}
	ok, warn, fail := r.Counts()
	return pyjson.NewObjectFrom(
		pyjson.F("platform", r.Platform),
		pyjson.F("version", r.Version),
		pyjson.F("exe", r.Exe),
		pyjson.F("checks", checks),
		pyjson.F("counts", pyjson.NewObjectFrom(
			pyjson.F("ok", ok), pyjson.F("warn", warn), pyjson.F("fail", fail))),
		pyjson.F("result", r.Result()))
}

// Human 是给人读的那一份（一行一条；`--json` 时改印 `Object()`）。
func (r selftestReport) Human() []string {
	lines := []string{
		"DeployFix-Setup 自检（只验装配与载荷，**一个动作都不做**）",
		"  平台 " + r.Platform + "｜版本 " + r.Version,
		"  本程序 " + r.Exe,
	}
	for _, check := range r.Checks {
		mark := map[string]string{stateOK: "[ ok ]", stateWarn: "[warn]", stateFail: "[FAIL]"}[check.State]
		line := "  " + mark + " " + check.Name
		if check.Detail != "" {
			line += " — " + check.Detail
		}
		lines = append(lines, line)
	}
	ok, warn, fail := r.Counts()
	lines = append(lines, fmt.Sprintf("  合计：ok=%d warn=%d fail=%d ⇒ %s（WARN 不是通过，读它）",
		ok, warn, fail, r.Result()))
	return lines
}

// selftestOptions 是自检的输入（入口给真值；单测/验收给确定性的假件）。
type selftestOptions struct {
	Version string
	Exe     string
	Environ func(string) string
	Out     io.Writer
	JSON    bool
}

// runSelftest 跑完自检并写出报告，返回（报告, 退出码）。
func runSelftest(opts selftestOptions) (selftestReport, int) {
	if opts.Environ == nil {
		opts.Environ = func(string) string { return "" }
	}
	report := selftestReport{Platform: runtime.GOOS, Version: opts.Version, Exe: opts.Exe}
	out := opts.Out
	if out == nil {
		out = io.Discard
	}
	// 哨兵从 0 起算：这一场自检结束之后四个必须还是 0（"零落痕"的机械判据）。
	win.ResetSentinels()

	selftestAssembly(&report, opts)
	selftestElevate(&report)
	selftestPayload(&report)
	selftestSentinels(&report)

	if opts.JSON {
		text, err := pyjson.Indent(report.Object(), "  ")
		if err != nil {
			text = "{}"
		}
		_, _ = io.WriteString(out, text+"\n")
	} else {
		for _, line := range report.Human() {
			_, _ = io.WriteString(out, line+"\n")
		}
	}
	// 机器可读的结论行（构建脚本与 `run_all_acceptance.sh` 认的标记）。
	_, _ = io.WriteString(out, "SETUP_SELFTEST="+report.Result()+"\n")
	return report, report.ExitCode()
}

// ── ① 装配 ──────────────────────────────────────────────────────────────────

func selftestAssembly(report *selftestReport, opts selftestOptions) {
	system := win.System(win.SystemOptions{GateEnv: opts.Environ})
	points := []struct {
		name  string
		value any
	}{
		{"FS", system.FS}, {"ZIP", system.ZIP}, {"Run", system.Run},
		{"SetRegistryValues", system.SetRegistryValues},
		{"DeleteRegistryKey", system.DeleteRegistryKey},
		{"WinregAvailable", system.WinregAvailable}, {"Which", system.Which},
		{"Environ", system.Environ}, {"OSName", system.OSName}, {"HomeDir", system.HomeDir},
		{"EmbeddedBase", system.EmbeddedBase}, {"Mkdtemp", system.Mkdtemp},
		{"ExtractZip", system.ExtractZip}, {"ClientInstall", system.ClientInstall},
		{"ClientStatus", system.ClientStatus}, {"ClientUninstall", system.ClientUninstall},
		{"ClientDefaultRoot", system.ClientDefaultRoot}, {"FindArtifacts", system.FindArtifacts},
		{"DockerPlan", system.DockerPlan}, {"DockerDetect", system.DockerDetect},
		{"DockerInstall", system.DockerInstall}, {"ErrorType", system.ErrorType},
		{"GateEnv", system.GateEnv}, {"PerformInstall", system.PerformInstall},
		{"StdinIsTTY", system.StdinIsTTY}, {"StdoutPresent", system.StdoutPresent},
		{"AttachConsole", system.AttachConsole}, {"GUIAvailable", system.GUIAvailable},
		{"RunGUI", system.RunGUI},
	}
	switch {
	case len(points) != win.InjectionPointCount():
		report.add("assembly.injection_points", stateFail,
			"列了 %d 个、包自报 %d 个（清单与实现漂移了）", len(points), win.InjectionPointCount())
	default:
		missing := []string{}
		for _, point := range points {
			if point.value == nil {
				missing = append(missing, point.name)
			}
		}
		if len(missing) > 0 {
			report.add("assembly.injection_points", stateFail, "`win.System` 漏了：%s",
				strings.Join(missing, "、"))
		} else {
			report.add("assembly.injection_points", stateOK,
				"`win.System` 的 %d 个注入点逐个非 nil", len(points))
		}
	}

	// 安装动作那四条缝（缺一个就 panic —— 早 panic 比装到一半才发现好）。
	actions := setupinstall.RealActions(setupinstall.RealOptions{
		Win: &system, Logf: func(string, ...any) {}})
	if actions.Plan == nil || actions.Install == nil || actions.Cancel == nil || actions.Result == nil {
		report.add("assembly.actions", stateFail, "`RealActions` 四条缝不齐：%v", actions)
	} else {
		report.add("assembly.actions", stateOK,
			"`RealActions` 四条缝齐全（Plan / Install / Cancel / Result，且已 Require）")
	}
	panicked := false
	func() {
		defer func() { panicked = recover() != nil }()
		setupinstall.RealActions(setupinstall.RealOptions{})
	}()
	if panicked {
		report.add("assembly.actions_require_win", stateOK,
			"`RealActions` 缺 `Win` 时响亮 panic（缺它只能给假结论）")
	} else {
		report.add("assembly.actions_require_win", stateFail,
			"`RealActions` 缺 `Win` 却没 panic —— 它会静默给出一份假动作")
	}
	// 真安装**不在**自检里跑（那会真改机器）：如实报 WARN。
	report.add("install.skipped", stateWarn,
		"真安装没在自检里跑（那会真的改机器）—— 这条通路只验装配与载荷；"+
			"真装的判据在 `acceptance/66`（真跑 `/S`）与 `internal/install/win` 自己的测试上")
}

// ── ② 提权 ──────────────────────────────────────────────────────────────────

func selftestElevate(report *selftestReport) {
	// D4：**提权步骤永不代跑** —— `relaunch_as_admin` 的 Windows 那一支仍在册。
	if _, err := win.RelaunchAsAdmin(win.Deps{}, win.DockerOptions{
		OSName: func() string { return "nt" }}, nil); !win.IsNotMigrated(err) {
		report.add("elevate.never_auto", stateFail,
			"`relaunch_as_admin` 的 Windows 那一支应当仍响亮回未迁移，实际 err=%v", err)
		return
	}
	report.add("elevate.never_auto", stateOK,
		"`relaunch_as_admin` 仍在册（D4：本入口只如实说要管理员，绝不自己拉 UAC）")
}

// ── ③ 内嵌载荷 ──────────────────────────────────────────────────────────────

func selftestPayload(report *selftestReport) {
	files := EmbeddedPayloadFiles()
	client, ok := FindEmbeddedClient()
	engine, hasEngine := FindEmbeddedEngine()
	switch {
	case ok && hasEngine:
		report.add("payload.embedded", stateOK,
			"客户端 %s（%.1f MB）+ 引擎 %s（%.1f MB）；目录里还有 %d 份文件",
			client.Name, float64(client.Size)/(1<<20), engine.Name,
			float64(engine.Size)/(1<<20), len(files))
	case ok:
		report.add("payload.embedded", stateWarn,
			"只有客户端 %s（%.1f MB），没有引擎分发包（只影响远程部署首次推送）",
			client.Name, float64(client.Size)/(1<<20))
	default:
		report.add("payload.embedded", stateWarn,
			"这个 exe 里**没有**客户端产物（`cmd/deployfix-setup/payload/` 里只有 %d 份文件："+
				"%s）—— 安装时会在「找不到内嵌产物」处响亮停下（构建方式不对）",
			len(files), strings.Join(files, "、"))
	}
}

// ── ④ 零落痕 ────────────────────────────────────────────────────────────────

func selftestSentinels(report *selftestReport) {
	external, write, registry, network := win.ExternalCalls(), win.WriteCalls(),
		win.RegistryCalls(), win.NetCalls()
	if external != 0 || write != 0 || registry != 0 || network != 0 {
		report.add("sentinels.clean", stateFail,
			"自检期间有落痕：子进程=%d 写盘=%d 注册表=%d 出网=%d", external, write, registry, network)
		return
	}
	report.add("sentinels.clean", stateOK,
		"四个哨兵全 0（子进程 / 写盘 / 注册表 / 出网各 0 —— 自检一个原语都没碰）")
}
