// 命令：53 —— P4 第八块（`docker_setup.py` 迁移 + Setup GUI P1 真动作接线）的**真机验收**。
//
// 金标能冻住"判据"（`testdata/golden/dockersetup` 29 例），
// 但**冻不住装配**：三条 Docker 缝到底接没接上真实现、销账是不是真的销了、**出网那道新闸门**
// 关着时到底有没有真碰机器、Setup GUI 的 `Actions` 是不是真接到了 `internal/install/win`、
// 取消面到底是真原语还是假的"取消成功" —— 那部分只能在真机上验。
//
// 必须在**仓库根**跑（下面的路径都是相对的：`testdata/golden/dockersetup/…`、
// `internal/install/win/setup.go`）。两平台都要跑（Windows 侧交叉编译后原生跑）：
//
//	cd src && go run ./acceptance/53
//
// 通过判据：最后一行 `ACCEPT_RESULT=PASS` 且退出码 0。`WARN` 不计入失败，但每条都带理由。
//
// # 纪律（`docs/dev/go-architecture.md` §10.4 第 55 条 / `run_all_acceptance.sh` 的文件头）
//
// 全程**零出网、零真安装、零改用户目录**：
//   - 生产闸门**全关**（`GateEnv` 恒空）跑大部分判据 ⇒ 一次子进程、一个字节、一次外连都没有
//     （落痕哨兵四个全 0，这一条在 ②.4 里逐个数）；
//   - 唯一一次"真"的网络动作打的是**本机回环**（`httptest`，②.5），落盘只在 `os.MkdirTemp` 的
//     临时目录里，跑完删掉；
//   - docker 的三条函数全部走**注入的假件**（假 runner / 假下载器 / 假启动器）：`install_docker`
//     只走 `reuse` / `blocked` 两条早退分支 —— **绝不下 500MB 的安装器**（真走了就是本程序的 bug，
//     ③.3 会当场判红）。
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"deployfix/src/internal/clientshell"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/install"
	"deployfix/src/internal/install/win"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/setupinstall"
)

var failures []string

var maskList []string

func check(name string, ok bool, detail ...string) {
	text := ""
	if len(detail) > 0 {
		text = detail[0]
	}
	if ok {
		fmt.Printf("PASS  %s\n", mask(name))
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", mask(name), mask(text))
}

func mask(text string) string {
	out := text
	for _, needle := range maskList {
		if needle != "" {
			out = strings.ReplaceAll(out, needle, "<MASKED>")
		}
	}
	return out
}

func main() {
	maskList = sensitiveValues()
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	temp, err := os.MkdirTemp("", "deployfix-acc53-")
	if err != nil {
		fmt.Println("FAIL  造临时目录:", err)
		os.Exit(1)
	}
	defer func() { _ = os.RemoveAll(temp) }()

	fmt.Printf("平台：%s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Printf("仓库根：%s\n", mask(root))
	fmt.Printf("临时根：%s（**本程序全部真写盘只在这里**）\n\n", mask(temp))

	checkAssembly()
	checkRetired()
	checkGates(temp)
	checkGolden(root)
	checkDockerFunctions()
	checkCancelAndP1()
	checkMasking()

	if len(failures) > 0 {
		fmt.Printf("\nACCEPT_RESULT=FAIL（%d 项）: %s\n", len(failures),
			mask(strings.Join(failures, " / ")))
		os.Exit(1)
	}
	fmt.Println("\nACCEPT_RESULT=PASS")
}

func sensitiveValues() []string {
	out := []string{}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		out = append(out, home)
	}
	for _, name := range []string{"USERNAME", "USER", "LOGNAME"} {
		if value := os.Getenv(name); value != "" && len(value) >= 3 {
			out = append(out, value)
		}
	}
	if host, err := os.Hostname(); err == nil && len(host) >= 3 {
		out = append(out, host)
	}
	return out
}

// ── ⓪ 装配 ───────────────────────────────────────────────────────────────────

func checkAssembly() {
	system := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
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
	check("⓪.1 注入点个数与 InjectionPointCount() 对账（29 —— docker 族的机器面是函数参数，不进这张表）",
		len(points) == win.InjectionPointCount(),
		"列了 "+strconv.Itoa(len(points))+" 个、包自报 "+strconv.Itoa(win.InjectionPointCount()))
	missing := []string{}
	for _, point := range points {
		if point.value == nil {
			missing = append(missing, point.name)
		}
	}
	check("⓪.2 生产装配逐项非 nil（win.System）", len(missing) == 0, strings.Join(missing, "、"))

	// P1 的接线：`RealActions` 四条缝必须齐全（缺一个就 panic）。
	actions := setupinstall.RealActions(setupinstall.RealOptions{Win: &system, Logf: func(string, ...any) {}})
	check("⓪.3 Setup GUI 的 Actions 四条缝齐全（Plan / Install / Cancel / Result，且已 Require）",
		actions.Plan != nil && actions.Install != nil && actions.Cancel != nil && actions.Result != nil,
		fmt.Sprintf("%v", actions))
	panicked := false
	func() {
		defer func() { panicked = recover() != nil }()
		setupinstall.RealActions(setupinstall.RealOptions{})
	}()
	check("⓪.3 `RealActions` 缺 `Win` 必须响亮 panic（缺它只能给假结论）", panicked, "")

	// 安装动作的装配：`RealActions` 的 `Plan` 必须接上**真的** `win.DockerPlan`。
	// 本程序的纪律是闸门**全关**跑，所以这里要的不是"探得动"，而是"探不动就如实报"：
	// 真接上了 ⇒ 回的是**闸门**错误（不是未迁移、也不是编一份看着像成功的空计划）。
	withAdmin := setupinstall.RealActions(setupinstall.RealOptions{
		Win: &system, Info: setupinstall.PayloadInfo{Version: "0.0.0-acc53"},
		Logf: func(string, ...any) {}})
	_, planErr := withAdmin.Plan()
	check("⓪.4 `RealActions.Plan` 接上真 `win.DockerPlan`：闸门关着时如实回闸门错误（不编空计划）",
		planErr != nil && win.IsGateClosed(planErr) && !win.IsNotMigrated(planErr),
		fmt.Sprintf("err=%v", planErr))

	// 宿主三档链还在（搬到了 `internal/clientshell`）：档次序与词表是契约，
	// 客户端壳按它对账（`Session.Window` 的三档）。
	check("⓪.5 宿主三档链的次序与词表未变（window → browser → none）",
		strings.Join(clientshell.HostTiers(), ",") == "window,browser,none" &&
			clientshell.HostWindow == "window" && clientshell.HostBrowser == "browser" &&
			clientshell.HostNone == "none",
		fmt.Sprint(clientshell.HostTiers()))
}

// ── ① 销账（可断言）─────────────────────────────────────────────────────────

func checkRetired() {
	names := win.NotMigratedNames()
	retired := []string{"docker_setup.plan_docker", "docker_setup.detect_docker",
		"docker_setup.install_docker"}
	still := []string{}
	for _, needle := range retired {
		if strings.Contains(names, needle) {
			still = append(still, needle)
		}
	}
	check("①.1 三条 Docker 缝**已销账**（不再登记为未迁移）", len(still) == 0,
		"仍在册："+strings.Join(still, "、")+" / 全表："+names)
	check("①.2 提权那一支**仍在册**（D4：提权步骤永不代跑）",
		strings.Contains(names, "relaunch_as_admin"), names)
	check("①.2 `RelaunchAsAdmin` 非 Windows 照参考实现回 false；Windows 响亮回未迁移",
		func() bool {
			posix, err := win.RelaunchAsAdmin(win.Deps{}, win.DockerOptions{
				OSName: func() string { return "posix" }}, []string{"--elevate"})
			if posix || err != nil {
				return false
			}
			nt, ntErr := win.RelaunchAsAdmin(win.Deps{}, win.DockerOptions{
				OSName: func() string { return "nt" }}, nil)
			return !nt && win.IsNotMigrated(ntErr)
		}(), "")

	deps := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
	win.ResetSentinels()
	notGate := []string{}
	for name, call := range map[string]func() error{
		"DockerPlan":    func() error { _, err := deps.DockerPlan(); return err },
		"DockerDetect":  func() error { _, err := deps.DockerDetect(); return err },
		"DockerInstall": func() error { _, err := deps.DockerInstall(nil); return err },
	} {
		err := call()
		if !win.IsGateClosed(err) || win.IsNotMigrated(err) {
			notGate = append(notGate, name+"="+fmt.Sprint(err))
		}
	}
	check("①.3 三条缝闸门全关时回**闸门**错误（证明接上了真实现，不是未迁移）",
		len(notGate) == 0, strings.Join(notGate, " | "))
	check("①.3 闸门全关时四条缝零落痕（external / write / registry / net 全 0）",
		win.ExternalCalls() == 0 && win.WriteCalls() == 0 && win.RegistryCalls() == 0 &&
			win.NetCalls() == 0,
		fmt.Sprintf("external=%d write=%d registry=%d net=%d",
			win.ExternalCalls(), win.WriteCalls(), win.RegistryCalls(), win.NetCalls()))
}

// ── ② 闸门账 ─────────────────────────────────────────────────────────────────

func checkGates(temp string) {
	names := win.DockerGateNames()
	family := true
	for _, name := range names {
		if !strings.HasPrefix(name, "DEPLOYFIX_") || !strings.Contains(name, "_ALLOW_") {
			family = false
		}
	}
	check("②.1 docker 族闸门在家族里（`DEPLOYFIX_*_ALLOW_*`）", family, fmt.Sprint(names))
	check("②.2 闸门账：3 道（新增 1 道 + 复用 2 道）",
		len(names) == 3 && len(win.NewDockerGateNames()) == 1 &&
			win.NewDockerGateNames()[0] == win.EnvAllowNet,
		fmt.Sprintf("DockerGateNames=%v NewDockerGateNames=%v", names, win.NewDockerGateNames()))

	existing := []string{
		"DEPLOYFIX_AGENT_ALLOW_WRITE", "DEPLOYFIX_CAPS_ALLOW_CONTAINER",
		"DEPLOYFIX_CAPS_ALLOW_LOCAL_HTTP", "DEPLOYFIX_DEPS_ALLOW_WRITE",
		"DEPLOYFIX_ENGINE_ALLOW_NETWORK", "DEPLOYFIX_ENGINE_ALLOW_WRITE",
		"DEPLOYFIX_INSTALL_ALLOW_WRITE", "DEPLOYFIX_INTAKE_ALLOW_CLONE",
		"DEPLOYFIX_INTAKE_ALLOW_LLM", "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS",
		"DEPLOYFIX_KB_ALLOW_NETWORK", "DEPLOYFIX_LINUX_PACKAGE_ALLOW_NETWORK",
		"DEPLOYFIX_LINUX_PACKAGE_ALLOW_WRITE", "DEPLOYFIX_LLM_ALLOW_NETWORK",
		"DEPLOYFIX_PACKAGING_ALLOW_WRITE", "DEPLOYFIX_RELEASE_ALLOW_NETWORK",
		"DEPLOYFIX_RELEASE_ALLOW_WRITE", "DEPLOYFIX_SELFCHECK_ALLOW_NETWORK",
		"DEPLOYFIX_SELFCHECK_ALLOW_WRITE", "DEPLOYFIX_TOOLCHAIN_ALLOW_INSTALL",
		"DEPLOYFIX_TOOLCHAIN_ALLOW_PROBE", "DEPLOYFIX_TOOLS_ALLOW_NETWORK",
		"DEPLOYFIX_VERIFY_ALLOW_NETWORK",
	}
	collisions := []string{}
	for _, other := range append(existing, win.GateNames()...) {
		if other == win.EnvAllowNet {
			collisions = append(collisions, other)
		}
	}
	check("②.2 新增那道**既不撞既有每一道、也不撞同包入口面那三道**",
		len(collisions) == 0, strings.Join(collisions, "、"))
	check("②.3 复用的两道与父层**逐字节相同**（不是造了个同义名）",
		win.EnvAllowWrite == install.EnvAllowWrite &&
			win.EnvAllowSubprocess == install.EnvAllowSubprocess,
		"win="+win.EnvAllowWrite+"/"+win.EnvAllowSubprocess)
	check("②.3 入口面那三道闸门**没被动过**（GateNames=3 / NewGateNames=1）",
		len(win.GateNames()) == 3 && len(win.NewGateNames()) == 1 &&
			win.NewGateNames()[0] == win.EnvAllowRegistry,
		fmt.Sprint(win.GateNames()))

	// ②.4 出网原语：闸门关着 ⇒ **响亮 + 零落痕 + 盘上没东西**。
	win.ResetSentinels()
	target := filepath.Join(temp, "DockerDesktopInstaller.exe")
	err := win.SystemDockerDownload(func(string) string { return "" })(
		win.DockerDesktopURL, target)
	_, statErr := os.Stat(target)
	check("②.4 出网闸门关着：下载原语响亮回「未执行（闸门未开：ENV=1）」+ 零落痕 + 盘上没有文件",
		err != nil && win.IsGateClosed(err) && strings.Contains(err.Error(), win.EnvAllowNet+"=1") &&
			strings.Contains(err.Error(), "未执行") && win.NetCalls() == 0 &&
			win.WriteCalls() == 0 && statErr != nil,
		fmt.Sprintf("err=%v net=%d write=%d stat=%v", err, win.NetCalls(), win.WriteCalls(), statErr))

	// ②.5 闸门开着 ⇒ 走**真原语**（只打本机回环 + 只写临时目录）。
	payload := []byte("acc53-installer-bytes")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()
	win.ResetSentinels()
	realTarget := filepath.Join(temp, "sub", "DockerDesktopInstaller.exe")
	err = win.SystemDockerDownload(func(name string) string {
		if name == win.EnvAllowNet || name == win.EnvAllowWrite {
			return "1"
		}
		return ""
	})(server.URL, realTarget)
	data, readErr := os.ReadFile(realTarget)
	check("②.5 出网闸门开着：真下载到盘上（本机回环）+ 哨兵落痕",
		err == nil && readErr == nil && string(data) == string(payload) &&
			win.NetCalls() > 0 && win.WriteCalls() > 0,
		fmt.Sprintf("err=%v read=%v net=%d write=%d", err, readErr, win.NetCalls(), win.WriteCalls()))
}

// ── ③ 金标对账 ───────────────────────────────────────────────────────────────

func loadObject(dir string, name string) *pyjson.Object {
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return nil
	}
	object, err := pyjson.DecodeObject(data)
	if err != nil {
		return nil
	}
	return object
}

func checkGolden(root string) {
	groups := []struct{ casesKey, expectedKey string }{
		{"detect_cases", "detect"}, {"admin_cases", "admin"}, {"plan_cases", "plan"},
		{"install_cases", "install"}, {"misc_cases", "misc"},
	}
	dir := filepath.Join(root, "src", "testdata", "golden", "dockersetup")
	cases := loadObject(dir, "cases.json")
	expected := loadObject(dir, "expected.json")
	if cases == nil || expected == nil {
		check("③.1 dockersetup 金标可读", false, dir)
		return
	}
	total, problems := 0, []string{}
	for _, group := range groups {
		rows := golden.Arr(cases, group.casesKey)
		bucket := golden.Obj(golden.Value(expected, group.expectedKey))
		if bucket == nil {
			problems = append(problems, group.expectedKey+"：金标里没有这一组")
			continue
		}
		seen := map[string]bool{}
		for _, raw := range rows {
			id := golden.Str(golden.Obj(raw), "id")
			if seen[id] {
				problems = append(problems, group.casesKey+"：id 重复 "+id)
			}
			seen[id] = true
			if golden.Obj(golden.Value(bucket, id)) == nil {
				problems = append(problems, group.casesKey+"/"+id+"：金标缺这一条")
			}
		}
		if len(rows) != bucket.Len() {
			problems = append(problems, fmt.Sprintf("%s：cases %d 条 vs expected %d 条",
				group.casesKey, len(rows), len(bucket.Fields())))
		}
		total += len(rows)
		fmt.Printf("      %s: %d 例（id 唯一 + 与 expected 键逐个对上）\n", group.expectedKey, len(rows))
	}
	check("③.1 dockersetup 金标：5 组 29 例，用例 id 唯一且与 expected 键逐个对上",
		len(problems) == 0 && total == 29, strings.Join(problems, "、"))

	constants := golden.Obj(golden.Value(expected, "constants"))
	gotConstants := pyjson.NewObjectFrom(pyjson.F("result", win.DockerConstants()),
		pyjson.F("calls", []any{}))
	check("③.2 dockersetup 的 constants 那 1 条（四个口径常量）与生产常量表逐字节一致",
		constants != nil && pyjson.CanonicalString(constants) == pyjson.CanonicalString(gotConstants),
		pyjson.CanonicalString(gotConstants))

	check("③.4 dockersetup 金标里没有这台机器的 home / 用户名 / 主机名（掩码自查）",
		func() bool {
			data, err := os.ReadFile(filepath.Join(dir, "expected.json"))
			if err != nil {
				return false
			}
			text := string(data)
			for _, needle := range sensitiveValues() {
				if needle != "" && len(needle) >= 3 && strings.Contains(text, needle) {
					return false
				}
			}
			return true
		}(), "")
}

// ── ④ docker 三函数（注入假件；零真子进程 / 零真出网）────────────────────────

// fakeDockerRunner 假 runner：只认 `docker version` / `docker compose version` / `sc query` / `net session`。
type fakeDockerRunner struct {
	dockerExe string
	engineOK  bool
	version   string
	admin     bool
	calls     []string
}

func (f *fakeDockerRunner) run(argv []string, options win.RunOptions) (*win.RunResult, error) {
	f.calls = append(f.calls, strings.Join(argv, " ")+" @"+strconv.Itoa(options.TimeoutSeconds))
	head := argv[0]
	switch {
	case head == f.dockerExe && contains(argv, "version"):
		if f.engineOK {
			return &win.RunResult{Code: 0, Stdout: f.version}, nil
		}
		return &win.RunResult{Code: 1, Stdout: "Cannot connect to the Docker daemon"}, nil
	case head == f.dockerExe && contains(argv, "compose"):
		return &win.RunResult{Code: 1}, nil
	case head == "sc":
		return &win.RunResult{Code: 0, Stdout: "        STATE              : 4  RUNNING\n"}, nil
	case head == "net":
		if f.admin {
			return &win.RunResult{Code: 0}, nil
		}
		return &win.RunResult{Code: 2, Stderr: "Access is denied."}, nil
	}
	return &win.RunResult{Code: 1}, nil
}

func contains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

// dockerFace 造一份全假件的机器面（`which` / `environ` / `exists` / runner）。
func dockerFace(runner *fakeDockerRunner, dockerExe string, winget string, desktop bool) win.DockerOptions {
	return win.DockerOptions{
		Runner: runner.run,
		Which: func(name string) string {
			switch name {
			case "docker":
				return dockerExe
			case "winget":
				return winget
			}
			return ""
		},
		Environ:    func(string) string { return "C:/Users/tester/AppData/Local" },
		OSName:     func() string { return "nt" },
		Exists:     func(string) bool { return desktop },
		DesktopExe: win.DockerDesktopExe,
		Say:        func(string) {},
		Downloader: func(string, string) error {
			return errAcc53("下载器不许被调用（本程序绝不下 500MB 安装器）")
		},
		Launcher: func(string) error {
			return errAcc53("启动器不许被调用（本程序绝不起 Docker Desktop）")
		},
	}
}

type errAcc53 string

func (e errAcc53) Error() string { return string(e) }

func checkDockerFunctions() {
	deps := win.Deps{ErrorType: func(error) string { return "OSError" }}

	// ④.1 detect_docker：十格值与**键序**。
	runner := &fakeDockerRunner{dockerExe: "/usr/bin/docker", engineOK: true, version: "27.0.3"}
	state, err := win.DetectDocker(deps, dockerFace(runner, "/usr/bin/docker", "winget", true))
	keys := []string{}
	if state != nil {
		for _, field := range state.Fields() {
			keys = append(keys, field.Key)
		}
	}
	wantKeys := "docker,compose,desktop,service,engine_ok,engine_version,engine_note,winget,localappdata,installed"
	check("④.1 `DetectDocker` 走真实现：十格值与参考实现的**键序**逐条对上",
		err == nil && strings.Join(keys, ",") == wantKeys &&
			fieldString(state, "docker") == "/usr/bin/docker" &&
			fieldBool(state, "engine_ok") && fieldString(state, "engine_version") == "27.0.3" &&
			fieldString(state, "service") == "4  RUNNING" && fieldBool(state, "desktop") &&
			fieldBool(state, "installed") && fieldString(state, "winget") == "winget",
		fmt.Sprintf("err=%v keys=%v", err, keys))

	// ④.2 plan_docker 三档。
	kinds := []string{}
	for _, item := range []struct {
		exe      string
		engineOK bool
		desktop  bool
	}{
		{"/usr/bin/docker", true, false},
		{"", false, false},
		{"/usr/bin/docker", false, false},
	} {
		runner2 := &fakeDockerRunner{dockerExe: item.exe, engineOK: item.engineOK, version: "27.0.3"}
		plan, planErr := win.PlanDocker(deps, dockerFace(runner2, item.exe, "", item.desktop))
		if planErr != nil {
			kinds = append(kinds, "err="+planErr.Error())
			continue
		}
		kinds = append(kinds, fieldString(plan, "kind"))
	}
	check("④.2 `PlanDocker` 三档（ready / install / start）逐条与参考实现一致",
		strings.Join(kinds, ",") == "ready,install,start", strings.Join(kinds, ","))

	// ④.3 install_docker **只走两条早退分支**（重分支会下 500MB ⇒ 本程序的 bug）。
	reuseRunner := &fakeDockerRunner{dockerExe: "/usr/bin/docker", engineOK: true, version: "27.0.3"}
	reuse, reuseErr := win.InstallDocker(deps, dockerFace(reuseRunner, "/usr/bin/docker", "", false))
	blockedRunner := &fakeDockerRunner{dockerExe: "", admin: false}
	blocked, blockedErr := win.InstallDocker(deps, dockerFace(blockedRunner, "", "winget", false))
	blockedKeys := []string{}
	if blocked != nil {
		for _, field := range blocked.Fields() {
			blockedKeys = append(blockedKeys, field.Key)
		}
	}
	check("④.3 `InstallDocker` 早退两支：reuse（引擎已在跑）/ blocked（没提权，needs_admin）",
		reuseErr == nil && blockedErr == nil &&
			fieldString(reuse, "action") == "reuse" && fieldBool(reuse, "ok") &&
			fieldString(blocked, "action") == "blocked" && !fieldBool(blocked, "ok") &&
			fieldBool(blocked, "needs_admin"),
		fmt.Sprintf("reuse=%v/%v blocked=%v/%v", reuseErr, reuse, blockedErr, blocked))
	check("④.3 blocked 那一支的结果**键序**照参考实现的 update 次序（action,before,ok,steps,needs_admin,reason）",
		strings.Join(blockedKeys, ",") == "action,before,ok,steps,needs_admin,reason",
		strings.Join(blockedKeys, ","))

	// ④.4 is_admin 口径：`net session` 退出码 == 0（**不是** token 检查）。
	posixRunner := &fakeDockerRunner{admin: true}
	posix, posixErr := win.IsAdmin(win.Deps{}, win.DockerOptions{
		Runner: posixRunner.run, OSName: func() string { return "posix" }})
	ntTrue, ntTrueErr := win.IsAdmin(win.Deps{}, win.DockerOptions{
		Runner: (&fakeDockerRunner{admin: true}).run, OSName: func() string { return "nt" }})
	ntFalse, ntFalseErr := win.IsAdmin(win.Deps{}, win.DockerOptions{
		Runner: (&fakeDockerRunner{admin: false}).run, OSName: func() string { return "nt" }})
	check("④.4 `IsAdmin` = `net session` 退出码 == 0：posix 恒假（且不问 runner）/ nt 真=rc0 / nt 假=rc2",
		posixErr == nil && !posix && len(posixRunner.calls) == 0 &&
			ntTrueErr == nil && ntTrue && ntFalseErr == nil && !ntFalse,
		fmt.Sprintf("posix=%v(%v, calls=%d) ntTrue=%v ntFalse=%v",
			posix, posixErr, len(posixRunner.calls), ntTrue, ntFalse))
}

// ── ⑤ 取消面 + P1 接线 ──────────────────────────────────────────────────────

func checkCancelAndP1() {
	token := win.NewCancelToken()
	check("⑤.1 取消令牌：第一次 `Cancel()` 回 true、第二次回 false（绝不「每次都回 true」）",
		!token.Cancelled() && token.Cancel() && token.Cancelled() && !token.Cancel(), "")

	// P1 接线：`RealActions.Install` 把 `say` 推进进度通道 + 终局映射 + 取消那一档。
	fake := &fakePerformInstall{}
	winDeps := win.Deps{PerformInstall: fake.install}
	actions := setupinstall.RealActions(setupinstall.RealOptions{
		Win: &winDeps, Payload: "C:/embedded/deployfix-client.zip", Logf: func(string, ...any) {}})
	texts := []string{}
	result, err := actions.Install("j-acc53", setupinstall.InstallRequest{
		Root: "C:/Apps/DeployFix", Shortcut: true, Docker: "install"},
		func(item setupinstall.Progress) { texts = append(texts, item.Text) })
	check("⑤.2 `RealActions.Install` 把 `say` 与 `progress` 两条通道都推进 SSE（次序逐条）+ 终局映射成 succeeded",
		err == nil && result.State == setupinstall.StateSucceeded && result.OK &&
			strings.Join(texts, "|") == "· 安装包：12.3 MB（就绪）|准备安装…|（说明）|铺开完成…" &&
			fake.seen.Cancelled != nil && fake.seen.Root == "C:/Apps/DeployFix",
		fmt.Sprintf("err=%v state=%s ok=%v texts=%v", err, result.State, result.OK, texts))

	// 取消是**独立的一档**（不是失败），并且"已完成的步骤不回滚"要说清。
	cancelFake := &fakePerformInstall{cancelAt: true}
	cancelDeps := win.Deps{PerformInstall: cancelFake.install}
	cancelActions := setupinstall.RealActions(setupinstall.RealOptions{
		Win: &cancelDeps, Logf: func(string, ...any) {}})
	cancelResult, cancelErr := cancelActions.Install("j-acc53-cancel", setupinstall.InstallRequest{},
		func(setupinstall.Progress) {})
	check("⑤.3 安装中途被取消 ⇒ 终局是 `cancelled`（不是 failed），人话里带「不回滚」",
		cancelErr == nil && cancelResult.State == setupinstall.StateCancelled && !cancelResult.OK &&
			strings.Contains(cancelResult.Reason, "不回滚"),
		fmt.Sprintf("err=%v result=%+v", cancelErr, cancelResult))

	// `Cancel` 对"已知但没在用"的 job 也必须如实：未知 job ⇒ false（绝不假装取消成功）。
	unknown, unknownErr := cancelActions.Cancel("j-never-existed")
	check("⑤.4 `Actions.Cancel` 对未知 job 回 false（绝不假装取消成功）",
		unknownErr == nil && !unknown, fmt.Sprintf("%v %v", unknown, unknownErr))
	// 已经结束的 job ⇒ 取消无效（与 `server.go` 的 `already_done` 同口径）。
	afterDone, afterErr := cancelActions.Cancel("j-acc53-cancel")
	check("⑤.4 已结束的 job 取消无效（回 false）", afterErr == nil && !afterDone,
		fmt.Sprintf("%v %v", afterDone, afterErr))

	// 取消边界：`CancellableSteps()` 的每一个名字都要在 `setup.go` 源码里真的有一个调用点；
	// 「不可取消的步骤」必须如实登记（否则用户以为点一下立刻停）。
	literals := stringLiterals("src/internal/install/win/setup.go")
	missing := []string{}
	for _, step := range win.CancellableSteps() {
		if !literals[step] {
			missing = append(missing, step)
		}
	}
	check("⑤.5 取消边界逐个落在 `setup.go` 的源码上（可取消 5 处）+ 不可取消的步骤如实登记",
		len(missing) == 0 && len(win.CancellableSteps()) == 5 &&
			len(win.NonCancellableSteps()) > 0,
		"缺："+strings.Join(missing, "、")+" / 不可取消 "+
			strconv.Itoa(len(win.NonCancellableSteps()))+" 项")
}

// fakePerformInstall 是 `win.Deps.PerformInstall` 的假件（**零真安装**）。
type fakePerformInstall struct {
	seen     win.PerformInstallOptions
	cancelAt bool
}

func (f *fakePerformInstall) install(payload string, o win.PerformInstallOptions) (*pyjson.Object, error) {
	f.seen = o
	// **两条通道各走一遍**：`say` 是"说明文字"、`progress` 是"真进度" —— 它们都要进 SSE。
	o.Say("· 安装包：12.3 MB（就绪）")
	o.Progress(0.05, "准备安装…")
	if f.cancelAt {
		// 模拟"长步骤跑到一半收到取消"：真实现会在**下一个边界**上收尾。
		return nil, &win.InstallCancelledError{Step: "登记到「应用和功能」",
			Done: []string{"准备安装（铺文件）"}}
	}
	o.Say("（说明）")
	o.Say("铺开完成…")
	return pyjson.NewObjectFrom(pyjson.F("action", "install"), pyjson.F("ok", true),
		pyjson.F("root", "C:/Apps/DeployFix")), nil
}

func stringLiterals(relative string) map[string]bool {
	out := map[string]bool{}
	parsed, err := parser.ParseFile(token.NewFileSet(), relative, nil, 0)
	if err != nil {
		return out
	}
	ast.Inspect(parsed, func(node ast.Node) bool {
		lit, ok := node.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		if text, unquoteErr := strconv.Unquote(lit.Value); unquoteErr == nil {
			out[text] = true
		}
		return true
	})
	return out
}

// ── ⑥ 掩码自查 ───────────────────────────────────────────────────────────────

func checkMasking() {
	// 本程序的输出里不许出现这台机器的 home / 用户名 / 主机名（`mask()` 已经逐条替换）。
	// 这一条是**元判据**：它保证上面的 FAIL 详情不会把敏感值打出去。
	check("⑥.1 掩码表非空（空表会让 ⑥.2 变成摆设）", len(sensitiveValues()) > 0,
		strconv.Itoa(len(sensitiveValues())))
	check("⑥.2 掩码函数真的在工作（造一条含敏感值的文本，替换后必须不含它）",
		func() bool {
			for _, needle := range sensitiveValues() {
				if needle == "" || len(needle) < 3 {
					continue
				}
				if strings.Contains(mask("prefix "+needle+" suffix"), needle) {
					return false
				}
			}
			return true
		}(), "")
}

func fieldString(object *pyjson.Object, key string) string {
	if object == nil {
		return ""
	}
	value, _ := object.Get(key)
	text, _ := value.(string)
	return text
}

func fieldBool(object *pyjson.Object, key string) bool {
	if object == nil {
		return false
	}
	value, _ := object.Get(key)
	flag, _ := value.(bool)
	return flag
}
