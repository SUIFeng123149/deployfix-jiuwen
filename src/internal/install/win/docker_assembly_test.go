package win_test

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/install"
	"deployfix/src/internal/install/win"
	"deployfix/src/internal/pyjson"
)

// `dockersetup` 那一族的装配守卫（P4 第八块：`docker_setup.py` 242 行迁完）。
//
// 与 `assembly_test.go` 的分工：那一份管**入口面**（29 个注入点 + 入口那三道闸门 + 两张登记表）；
// 这一份管**docker 族**（出网那道新闸门 + 取消边界 + 销账 + 常量）。
// **两份都不改注入点个数**（`InjectionPointCount()` 仍是 29，被 `acceptance/45` / `49` 钉着）：
// docker 那一族的机器面是**函数参数**（参考实现的关键字参数），不是 `Deps` 的字段
// —— 理由写在 `docker.go` 文件头。

// ── ① 闸门账（先数原语再定闸门数）────────────────────────────────────────────
//
// 这一族碰机器的原语三类：真出网 / 真起子进程 / 真写盘。⇒ **新增 1 道 + 复用 2 道**。
// 这一组钉四件事（与入口面那一组同形，但**判据是这一族自己的**）：
//
//	① 家族命名 `DEPLOYFIX_*_ALLOW_*`；
//	② 计数 **3 道 / 新增 1 道**；
//	③ 新增那道**既不撞既有每一道、也不撞同包入口面那道**（撞名 = 开一道连带开另一道）；
//	④ 复用的两道与父层**逐字节相同**（不是"又造了一个同义名"）。

func TestDockerGateFamilyIsDistinctAndReusesParentGates(t *testing.T) {
	names := win.DockerGateNames()
	for _, name := range names {
		if !strings.HasPrefix(name, "DEPLOYFIX_") || !strings.Contains(name, "_ALLOW_") {
			t.Errorf("闸门名不在家族里（DEPLOYFIX_*_ALLOW_*）：%s", name)
		}
	}
	if len(names) != 3 || len(win.NewDockerGateNames()) != 1 {
		t.Fatalf("docker 族的闸门账变了：DockerGateNames=%d、NewDockerGateNames=%d（%v）",
			len(names), len(win.NewDockerGateNames()), names)
	}
	novel := win.NewDockerGateNames()[0]
	if novel != win.EnvAllowNet {
		t.Fatalf("docker 族新增的那道不是出网闸门：%s", novel)
	}
	// ③ 与**既有每一道**（其它包）都不同名 —— 也**不许**撞同包入口面那三道。
	for _, other := range append(otherGates(), win.GateNames()...) {
		if novel == other {
			t.Errorf("新增的闸门与既有闸门撞名：%s（撞名 = 用户开一道连带开了另一道）", novel)
		}
	}
	// ④ 复用的两道**逐字节相同**。
	if win.EnvAllowWrite != install.EnvAllowWrite {
		t.Errorf("写盘闸门必须与父层逐字节相同：win=%s install=%s", win.EnvAllowWrite, install.EnvAllowWrite)
	}
	if win.EnvAllowSubprocess != install.EnvAllowSubprocess {
		t.Errorf("子进程闸门必须与父层逐字节相同：win=%s install=%s",
			win.EnvAllowSubprocess, install.EnvAllowSubprocess)
	}
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			t.Errorf("DockerGateNames 里有重复：%s", name)
		}
		seen[name] = true
	}
}

// TestDockerGatesClosedLeaveNoTrace 闸门关着时**零落痕**，且措辞是"未执行"。
//
// 这一条同时是"闸门挂在**生产原语**上、不是挂在业务分支上"的机械证据：三条缝在闸门全关时
// 一个子进程都不起、一个字节都不落、一次外网都不连（哨兵恒 0）。
func TestDockerGatesClosedLeaveNoTrace(t *testing.T) {
	win.ResetSentinels()
	system := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})

	// 出网原语（生产实现）单独判：闸门关着时**连 DNS 都不查**。
	target := filepath.Join(t.TempDir(), "DockerDesktopInstaller.exe")
	err := win.SystemDockerDownload(func(string) string { return "" })(
		"https://desktop.docker.com/win/main/amd64/Docker%20Desktop%20Installer.exe", target)
	if err == nil {
		t.Error("出网闸门关着时下载原语不该成功")
	} else if !win.IsGateClosed(err) || !strings.Contains(err.Error(), win.EnvAllowNet+"=1") ||
		!strings.Contains(err.Error(), "未执行") {
		t.Errorf("出网闸门关着的文案不对（必须点名环境变量 + 说「未执行」）：%v", err)
	}
	if win.NetCalls() != 0 {
		t.Errorf("出网闸门关着时哨兵必须恒 0：net=%d", win.NetCalls())
	}
	if _, statErr := os.Stat(target); statErr == nil {
		t.Errorf("出网闸门关着时不许在盘上留下任何东西：%s", target)
	}

	// 三条缝（闸门全关）：一律响亮，且零落痕。
	for name, call := range map[string]func() error{
		"DockerPlan":    func() error { _, err := system.DockerPlan(); return err },
		"DockerDetect":  func() error { _, err := system.DockerDetect(); return err },
		"DockerInstall": func() error { _, err := system.DockerInstall(nil); return err },
	} {
		err := call()
		if !win.IsGateClosed(err) {
			t.Errorf("%s 闸门全关时必须回闸门错误（不是「试过了但失败」）：%v", name, err)
		}
	}
	if win.ExternalCalls() != 0 || win.WriteCalls() != 0 || win.RegistryCalls() != 0 ||
		win.NetCalls() != 0 {
		t.Errorf("闸门全关时落痕哨兵必须全 0：external=%d write=%d registry=%d net=%d",
			win.ExternalCalls(), win.WriteCalls(), win.RegistryCalls(), win.NetCalls())
	}
}

// TestDockerDownloadPrimitiveIsReal 闸门开着时走的是**真原语**（证明闸门不是写死的）。
//
// 只碰**本机回环**（`httptest`）与 `t.TempDir()` —— **绝不出网、绝不碰真安装根**
// （§10.4 第 55 条：验收/单测不许做会打断宿主的动作）。
func TestDockerDownloadPrimitiveIsReal(t *testing.T) {
	win.ResetSentinels()
	payload := []byte("installer-bytes")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	target := filepath.Join(t.TempDir(), "sub", "DockerDesktopInstaller.exe")
	download := win.SystemDockerDownload(func(name string) string {
		if name == win.EnvAllowNet || name == win.EnvAllowWrite {
			return "1"
		}
		return ""
	})
	if err := download(server.URL, target); err != nil {
		t.Fatalf("闸门开着时下载原语必须成功：%v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != string(payload) {
		t.Fatalf("下载下来的字节不对：%v %q", err, data)
	}
	if win.NetCalls() == 0 || win.WriteCalls() == 0 {
		t.Errorf("闸门开着时哨兵必须落痕（否则哨兵没挂在原语上）：net=%d write=%d",
			win.NetCalls(), win.WriteCalls())
	}
}

// ── ② 取消面（P1 新增的真原语）─────────────────────────────────────────────
//
// 这一组钉四件事：
//
//	① **每一次 `Cancel()` 只在第一次回 true**（绝不"每次都回 true" = 假的取消成功）；
//	② 取消**落在步骤边界**：令牌在 `ClientInstall` 中途被翻 ⇒ 在**下一个边界**上收尾，
//	   错误类型可断言、人话里带"已完成且不回滚的步骤"；
//	③ `Cancelled` 缺省（nil）⇒ 行为与参考实现**逐字一致**（一次都不查、不报错）；
//	④ `CancellableSteps()` 的**每一个名字**都能在 `setup.go` 里找到对应调用点
//	   （少一个 = "页面上说能取消、其实那一步不停"）—— 源码级判据，**只扫代码不扫注释**。

func TestCancelTokenOnlyReportsTheFirstCancel(t *testing.T) {
	token := win.NewCancelToken()
	if token.Cancelled() {
		t.Fatal("新令牌不该是已取消")
	}
	if !token.Cancel() {
		t.Error("第一次 Cancel() 必须回 true（真的把它翻过来了）")
	}
	if !token.Cancelled() {
		t.Error("Cancel() 之后 Cancelled() 必须是真")
	}
	if token.Cancel() {
		t.Error("第二次 Cancel() 必须回 false —— 回 true 就是假的取消成功")
	}
	var nilToken *win.CancelToken
	if nilToken.Cancel() || nilToken.Cancelled() {
		t.Error("nil 令牌必须安全且回 false（缺省 = 不可取消）")
	}
}

func TestPerformInstallStopsAtTheNextBoundary(t *testing.T) {
	steps := win.CancellableSteps()
	if len(steps) < 3 {
		t.Fatalf("可取消的步骤边界太少（判据会变成摆设）：%v", steps)
	}
	if len(win.NonCancellableSteps()) == 0 {
		t.Error("「不可取消的步骤」必须如实登记（否则用户以为点一下立刻停）")
	}

	// ① 一开始就取消 ⇒ 在**第一个**边界上停下，且"已完成"是空的。
	early := win.NewCancelToken()
	early.Cancel()
	deps := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
	_, err := win.PerformInstall(deps, "payload.zip", win.PerformInstallOptions{
		Root: "/tmp/df-cancel-early", Cancelled: early.Cancelled, Say: func(string) {}})
	if !win.IsInstallCancelled(err) {
		t.Fatalf("取消后必须在边界上响亮收尾：%v", err)
	}
	var typed *win.InstallCancelledError
	if !errors.As(err, &typed) {
		t.Fatalf("错误类型不对：%T", err)
	}
	if typed.Step != steps[0] {
		t.Errorf("应当停在第一个边界 %q，实际 %q", steps[0], typed.Step)
	}
	if len(typed.Done) != 0 {
		t.Errorf("第一个边界就取消 ⇒ 还没有任何步骤完成，实际 %v", typed.Done)
	}
	if !strings.Contains(err.Error(), "还没有任何步骤完成") {
		t.Errorf("人话里必须说清「还没有任何步骤完成」：%v", err)
	}
	if !strings.Contains(err.Error(), win.InstallCancelBoundary) {
		t.Errorf("人话里必须带上取消边界那一句口径：%v", err)
	}

	// ② 在**铺文件那一半**中途翻令牌（用假的 ClientInstall 模拟"做到一半收到取消"）⇒
	//    在下一个边界上收尾，且"已完成"里有第一步。
	late := win.NewCancelToken()
	midway := deps
	midway.ClientInstall = func(source string, o install.ClientInstallOptions) (*install.ClientInstallResult, error) {
		late.Cancel() // 模拟用户在这条长步骤跑到一半时点了取消
		o.Say("（假件：铺文件做到一半）")
		return &install.ClientInstallResult{Root: "/tmp/df-cancel-midway"}, nil
	}
	midway.ClientStatus = func(string) *pyjson.Object {
		return pyjson.NewObjectFrom(pyjson.F("installed", false), pyjson.F("version", ""))
	}
	_, err = win.PerformInstall(midway, "payload.zip", win.PerformInstallOptions{
		Root: "/tmp/df-cancel-midway", Cancelled: late.Cancelled, Say: func(string) {}})
	if !win.IsInstallCancelled(err) {
		t.Fatalf("中途取消必须在下一个边界上收尾：%v", err)
	}
	if !errors.As(err, &typed) {
		t.Fatalf("错误类型不对：%T", err)
	}
	if typed.Step != steps[1] {
		t.Errorf("应当停在第二个边界 %q，实际 %q（取消了却在更后面才停 ⇒ 边界没落在对地方）",
			steps[1], typed.Step)
	}
	if len(typed.Done) != 1 || typed.Done[0] != steps[0] {
		t.Errorf("已完成且不回滚的步骤应当只有第一步 %q，实际 %v", steps[0], typed.Done)
	}
	if !strings.Contains(err.Error(), "不回滚") {
		t.Errorf("中途取消时人话里必须说清「已完成的步骤不回滚」：%v", err)
	}

	// ③ `Cancelled` 缺省 ⇒ 与参考实现逐字一致：不报取消类错误。
	plain := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
	_, plainErr := win.PerformInstall(plain, "payload.zip", win.PerformInstallOptions{
		Root: "/tmp/df-cancel-none", Say: func(string) {}})
	if win.IsInstallCancelled(plainErr) {
		t.Errorf("没给取消面却报了取消：%v", plainErr)
	}
}

// asInstallCancelled 已并入 `errors.As`（见上面的断言）—— 这里不再留自定义判定。

// TestCancelBoundariesAreCoveredByPerformInstall 取消边界的**源码级**守据。
//
// `CancellableSteps()` 是给用户看的契约（"取消能停在哪"）⇒ 它的每一个名字都必须在
// `setup.go` 的源码里**真的**有一个 `checkCancel("<名字>")` 调用点。
// 只扫代码不扫注释（`parser.ParseFile` 不带 `ParseComments`）—— 第 214 条。
func TestCancelBoundariesAreCoveredByPerformInstall(t *testing.T) {
	literals := stringLiteralsIn(t, filepath.Join(winPackageDir(t), "setup.go"))
	for _, step := range win.CancellableSteps() {
		if !literals[step] {
			t.Errorf("可取消步骤 %q 在 setup.go 里没有对应调用点（页面上说能取消、其实那一步不停）", step)
		}
	}
	if !literals["准备安装（铺文件）"] {
		t.Error("第一个边界必须逐字写在源码里（下标/常量数组会让清单与源码各说各话）")
	}
}

// stringLiteralsIn 收集一个文件里所有**字符串字面量**（只扫代码，不含注释）。
func stringLiteralsIn(t *testing.T, path string) map[string]bool {
	t.Helper()
	parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("解析 %s 失败：%v", path, err)
	}
	out := map[string]bool{}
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

// ── ③ 销账（可断言）─────────────────────────────────────────────────────────

// TestDockerSeamsAreRetiredFromNotMigrated 三条 Docker 缝**已销账**，提权那一支仍在册。
//
// 判据**精确到函数名**（不能用"整个 `docker_setup` 前缀" —— `relaunch_as_admin` 还在册）。
func TestDockerSeamsAreRetiredFromNotMigrated(t *testing.T) {
	retired := []string{"docker_setup.plan_docker", "docker_setup.detect_docker",
		"docker_setup.install_docker"}
	for _, name := range win.NotMigratedFunctions() {
		for _, needle := range retired {
			if strings.Contains(name, needle) {
				t.Errorf("%s 已迁完，不该再登记为未迁移：%s", needle, name)
			}
		}
	}
	if !strings.Contains(win.NotMigratedNames(), "relaunch_as_admin") {
		t.Errorf("提权那一支必须仍在册（D4：提权步骤永不代跑）：%s", win.NotMigratedNames())
	}
	if win.NotMigratedIsEmpty() {
		t.Error("NotMigratedModules 被清空了 —— 归零必须是一次可断言的账")
	}
	// 三条缝的**行为面**：闸门全关时回的是闸门错误（真实现那条路），不是未迁移。
	deps := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
	for name, call := range map[string]func() error{
		"DockerPlan":    func() error { _, err := deps.DockerPlan(); return err },
		"DockerDetect":  func() error { _, err := deps.DockerDetect(); return err },
		"DockerInstall": func() error { _, err := deps.DockerInstall(nil); return err },
	} {
		if err := call(); win.IsNotMigrated(err) {
			t.Errorf("%s 已销账却仍回未迁移：%v", name, err)
		}
	}
}

// TestRelaunchAsAdminIsHonest 提权重跑：非 Windows 照参考实现回 false；Windows 响亮回未迁移。
func TestRelaunchAsAdminIsHonest(t *testing.T) {
	fake := &dockerFake{state: map[string]any{"os_name": "posix"}}
	ok, err := win.RelaunchAsAdmin(win.Deps{}, win.DockerOptions{
		OSName: dockerOSName(fake), Runner: fake.run}, []string{"--elevate"})
	if ok || err != nil {
		t.Errorf("非 Windows 上必须照参考实现回 (false, nil)：%v %v", ok, err)
	}
	nt := &dockerFake{state: map[string]any{"os_name": "nt"}}
	ok, err = win.RelaunchAsAdmin(win.Deps{}, win.DockerOptions{OSName: dockerOSName(nt)}, nil)
	if ok {
		t.Error("提权绝不许假装成功（D4）")
	}
	if !win.IsNotMigrated(err) {
		t.Errorf("Windows 上必须响亮回未迁移：%v", err)
	}
}

// ── ④ 常量与注入面 ──────────────────────────────────────────────────────────

func TestDockerConstantsAreSingleSourced(t *testing.T) {
	want := []string{"DOCKER_DESKTOP_EXE", "DOCKER_DESKTOP_URL", "DOCKER_SERVICE", "WINGET_ID"}
	got := win.DockerConstantsKeys()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("docker 常量键变了\n  want %v\n  got  %v", want, got)
	}
	table := win.DockerConstants()
	for key, value := range map[string]string{
		"DOCKER_DESKTOP_EXE": win.DockerDesktopExe,
		"DOCKER_DESKTOP_URL": win.DockerDesktopURL,
		"DOCKER_SERVICE":     win.DockerService,
		"WINGET_ID":          win.WingetID,
	} {
		text, ok := table.Get(key)
		if !ok {
			t.Errorf("常量表缺 %s", key)
			continue
		}
		if asText, isText := text.(string); !isText || asText != value {
			t.Errorf("常量 %s 与包里的字面量不一致：%#v vs %q", key, text, value)
		}
	}
}

// TestDockerFaceDoesNotGrowTheInjectionPointTable docker 族的机器面**不是** `Deps` 的注入点。
//
// 为什么单钉一条：`InjectionPointCount()` 那个数被 `acceptance/45` / `acceptance/49` 的清单
// 逐项钉着；参考实现里 `runner` / `downloader` / `launcher` 是**函数的关键字参数**，
// 塞进 `Deps` 会让"注入点个数"与"参考实现的关键字参数个数"混成一件事。
func TestDockerFaceDoesNotGrowTheInjectionPointTable(t *testing.T) {
	if win.InjectionPointCount() != 29 {
		t.Errorf("注入点个数变了：%d（docker 族的机器面不该进这张表，见 docker.go 文件头）",
			win.InjectionPointCount())
	}
	system := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
	for name, value := range map[string]any{
		"DockerPlan": system.DockerPlan, "DockerDetect": system.DockerDetect,
		"DockerInstall": system.DockerInstall,
	} {
		if assemblyguard.InjectionMissing(value) {
			t.Errorf("生产装配漏了注入点：%s", name)
		}
	}
}

// TestDockerSentinelsResetTogether 第四个哨兵（出网）必须与其余三个一起清零。
func TestDockerSentinelsResetTogether(t *testing.T) {
	win.ResetSentinels()
	if win.NetCalls() != 0 || win.WriteCalls() != 0 || win.ExternalCalls() != 0 ||
		win.RegistryCalls() != 0 {
		t.Errorf("ResetSentinels 没把四个哨兵一起清零：net=%d write=%d external=%d registry=%d",
			win.NetCalls(), win.WriteCalls(), win.ExternalCalls(), win.RegistryCalls())
	}
	// 「docker 族的闸门名字」是**唯一一份**清单（GateNames 那一份没被改过 —— 入口面那三道）。
	if fmt.Sprint(win.GateNames()) != fmt.Sprint([]string{
		win.EnvAllowRegistry, win.EnvAllowWrite, win.EnvAllowSubprocess}) {
		t.Errorf("入口面那三道闸门的**次序**变了：%v", win.GateNames())
	}
}
