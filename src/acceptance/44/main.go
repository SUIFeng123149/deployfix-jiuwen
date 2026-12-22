// 命令：44 —— P4 第四块（`internal/clientshell` + `internal/packaging` 客户端产物面）的
// **真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（闸门在不在生产原语上、降级链在真机上走不走得完、
// 落点是不是标准交付物路径）—— 那部分只能在真机上验。
//
// 必须在**仓库根**跑（下面的路径都是相对的：testdata/golden/clientshell/…）。
// 两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/round_p4_4/build_44.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\round_p4_4\accept_44.ps1
//
// 通过判据：最后一行 `ACCEPT_RESULT=PASS` 且退出码 0。
//
// 纪律（用户明令）：**不真起 GUI、不真起引擎、不真打 PyInstaller、不真打开浏览器** ——
// 一律临时目录 + 注入假件 + **闸门关着**。缺能力的地方如实 `WARN` 带理由，**不许伪装 PASS**。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/clientshell"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/install"
	linuxpkg "deployfix/src/internal/install/linux"
	"deployfix/src/internal/k8senv"
	"deployfix/src/internal/packaging"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/release"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/verify"
)

var failures []string
var checks int
var warns []string

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

// warn 是**如实标注**：某项在这台机器上做不到（缺能力 / 平台分支），写清理由。
func warn(name string, reason string) {
	warns = append(warns, name)
	fmt.Printf("WARN  %s —— %s\n", name, reason)
}

func closedGates(string) string { return "" }
func openGates(string) string   { return "1" }

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	goldenDir := filepath.Join(root, "src", "testdata", "golden", "clientshell")
	fmt.Printf("平台：%s/%s  金标：%s\n", runtime.GOOS, runtime.GOARCH, goldenDir)

	cases := loadCases(goldenDir)
	expected := loadExpected(goldenDir)

	checkAssembly()
	checkGates()
	checkDegradeChain(cases, expected)
	checkGoldenRecompute(cases, expected)
	checkRealTree(root)
	checkNotMigrated()
	checkMasking(goldenDir)

	fmt.Println()
	if len(warns) > 0 {
		fmt.Printf("WARN 项数：%d（逐条在上面，理由已写明）\n", len(warns))
	}
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d（WARN %d）\n", checks, len(warns))
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	os.Exit(1)
}

// ── 读金标 ──────────────────────────────────────────────────────────────────

func loadCases(goldenDir string) *pyjson.Object {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "cases.json"))
	if err != nil {
		fmt.Println("FAIL  读 cases.json（请在仓库根跑）：", err)
		os.Exit(1)
	}
	doc, err := pyjson.DecodeObject(raw)
	if err != nil {
		fmt.Println("FAIL  解析 cases.json:", err)
		os.Exit(1)
	}
	return doc
}

func loadExpected(goldenDir string) *pyjson.Object {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		fmt.Println("FAIL  读 expected.json（先跑参考侧 regen）：", err)
		os.Exit(1)
	}
	doc, err := pyjson.DecodeObject(raw)
	if err != nil {
		fmt.Println("FAIL  解析 expected.json:", err)
		os.Exit(1)
	}
	return doc
}

func caseByID(cases *pyjson.Object, id string) *pyjson.Object {
	for _, raw := range asList(field(cases, "cases")) {
		item, _ := raw.(*pyjson.Object)
		if item == nil {
			continue
		}
		if text := strField(item, "id"); text == id {
			return item
		}
	}
	return nil
}

// expectedResult 取金标里某条用例的 `result`。
//
// **回 `any` 而不是 `*pyjson.Object`**：这一域的 `result` 有一大半是**标量**（字符串 / bool /
// 数组），用 `*pyjson.Object` 会把它们全判成"金标缺条"（第一版实测踩到）。
func expectedResult(expected *pyjson.Object, id string) (any, bool) {
	bucket := objField(expected, "cases")
	item := objField(bucket, id)
	if item == nil {
		return nil, false
	}
	return item.Get("result")
}

func field(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

func objField(obj *pyjson.Object, key string) *pyjson.Object {
	item, _ := field(obj, key).(*pyjson.Object)
	return item
}

func strField(obj *pyjson.Object, key string) string {
	text, _ := field(obj, key).(string)
	return text
}

func asList(value any) []any {
	items, _ := value.([]any)
	return items
}

// toPosix 把宿主路径换成 posix 形状再比（金标在 Linux 上生成；Windows 上是反斜杠）。
func toPosix(path string) string { return strings.ReplaceAll(path, `\`, "/") }

// same 逐字节比"规范串"。
func same(got any, want any) bool {
	return pyjson.CanonicalString(got) == pyjson.CanonicalString(want)
}

// ── ① 生产装配 ──────────────────────────────────────────────────────────────

func checkAssembly() {
	defer func() {
		if recovered := recover(); recovered != nil {
			check("①.1 clientshell.System() 不 panic", false, fmt.Sprint(recovered))
		}
	}()
	system := clientshell.System(clientshell.SystemOptions{GateEnv: closedGates})
	points := []struct {
		name  string
		value any
	}{
		{"Threads", system.Threads}, {"Webview", system.Webview}, {"Winhost", system.Winhost},
		{"Browser", system.Browser}, {"Foreground", system.Foreground}, {"Clock", system.Clock},
		{"HTTPProbe", system.HTTPProbe}, {"EngineStart", system.EngineStart},
		{"EngineStop", system.EngineStop}, {"Capabilities", system.Capabilities},
		{"UpdateCheck", system.UpdateCheck}, {"Tray", system.Tray},
		{"ConfigLoader", system.ConfigLoader}, {"OSName", system.OSName},
		{"GateEnv", system.GateEnv},
	}
	missing := []string{}
	for _, point := range points {
		if point.value == nil {
			missing = append(missing, point.name)
		}
	}
	check("①.1 clientshell 生产装配逐项非 nil", len(missing) == 0, strings.Join(missing, "、"))
	check("①.2 注入点个数与 InjectionPointCount() 对账",
		len(points) == clientshell.InjectionPointCount(),
		"单测列了 "+strconv.Itoa(len(points))+" 个、包自报 "+
			strconv.Itoa(clientshell.InjectionPointCount()))

	drops := []struct {
		name string
		drop func(d *clientshell.Deps)
	}{
		{"Threads", func(d *clientshell.Deps) { d.Threads = nil }},
		{"Webview", func(d *clientshell.Deps) { d.Webview = nil }},
		{"Winhost", func(d *clientshell.Deps) { d.Winhost = nil }},
		{"Browser", func(d *clientshell.Deps) { d.Browser = nil }},
		{"Foreground", func(d *clientshell.Deps) { d.Foreground = nil }},
		{"Clock", func(d *clientshell.Deps) { d.Clock = nil }},
		{"HTTPProbe", func(d *clientshell.Deps) { d.HTTPProbe = nil }},
		{"EngineStart", func(d *clientshell.Deps) { d.EngineStart = nil }},
		{"EngineStop", func(d *clientshell.Deps) { d.EngineStop = nil }},
		{"Capabilities", func(d *clientshell.Deps) { d.Capabilities = nil }},
		{"UpdateCheck", func(d *clientshell.Deps) { d.UpdateCheck = nil }},
		{"Tray", func(d *clientshell.Deps) { d.Tray = nil }},
		{"ConfigLoader", func(d *clientshell.Deps) { d.ConfigLoader = nil }},
		{"OSName", func(d *clientshell.Deps) { d.OSName = nil }},
		{"GateEnv", func(d *clientshell.Deps) { d.GateEnv = nil }},
	}
	badDrops := []string{}
	for _, drop := range drops {
		broken := system
		drop.drop(&broken)
		message := recoverPanic(func() { broken.Require() })
		if message == "" || !strings.Contains(message, drop.name) {
			badDrops = append(badDrops, drop.name)
		}
	}
	check("①.3 逐项 drop → Require() 点名 panic（clientshell）",
		len(badDrops) == 0, strings.Join(badDrops, "、"))

	client := packaging.SystemClient(packaging.ClientSystemOptions{GateEnv: closedGates})
	clientPoints := []struct {
		name  string
		value any
	}{
		{"FS", client.FS}, {"Shutil", client.Shutil}, {"Run", client.Run},
		{"EnvironAll", client.EnvironAll}, {"Executable", client.Executable},
		{"ModuleFile", client.ModuleFile}, {"Cwd", client.Cwd}, {"Clock", client.Clock},
		{"Version", client.Version}, {"Platform", client.Platform}, {"OSName", client.OSName},
		{"ZipBundle", client.ZipBundle}, {"GateEnv", client.GateEnv},
	}
	clientMissing := []string{}
	for _, point := range clientPoints {
		if point.value == nil {
			clientMissing = append(clientMissing, point.name)
		}
	}
	check("①.4 客户端产物面生产装配逐项非 nil", len(clientMissing) == 0,
		strings.Join(clientMissing, "、"))
	check("①.5 注入点个数与 ClientInjectionPointCount() 对账",
		len(clientPoints) == packaging.ClientInjectionPointCount(),
		"单测列了 "+strconv.Itoa(len(clientPoints))+" 个、包自报 "+
			strconv.Itoa(packaging.ClientInjectionPointCount()))
}

func recoverPanic(run func()) (message string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if text, ok := recovered.(string); ok {
				message = text
			} else if err, ok := recovered.(error); ok {
				message = err.Error()
			} else {
				message = fmt.Sprint(recovered)
			}
		}
	}()
	run()
	return ""
}

// ── ② 闸门 ──────────────────────────────────────────────────────────────────

func checkGates() {
	check("②.1 子进程闸门是共享的那一个",
		clientshell.EnvAllowSubprocess == "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS",
		clientshell.EnvAllowSubprocess)
	check("②.2 出网闸门是引擎那一个（同一个原语不另开一道）",
		clientshell.EnvAllowNetwork == "DEPLOYFIX_ENGINE_ALLOW_NETWORK",
		clientshell.EnvAllowNetwork)
	forbidden := map[string]string{
		"deps写": deps.EnvAllowWrite, "selfcheck网络": selfcheck.EnvAllowNetwork,
		"selfcheck写": selfcheck.EnvAllowWrite, "verify网络": verify.EnvAllowNetwork,
		"k8senv": k8senv.EnvAllowSubprocess, "install写": install.EnvAllowWrite,
		"release网络": release.EnvAllowNetwork, "release写": release.EnvAllowWrite,
		"linux网络": linuxpkg.EnvAllowNetwork, "linux写": linuxpkg.EnvAllowWrite,
		"packaging写": packaging.EnvAllowWrite,
	}
	clashes := []string{}
	for name, env := range forbidden {
		if clientshell.EnvAllowNetwork == env {
			clashes = append(clashes, name)
		}
	}
	check("②.3 与既有每一道闸门都不同名", len(clashes) == 0, strings.Join(clashes, "、"))

	clientshell.ResetSentinels()
	packaging.ResetSentinels()
	system := clientshell.System(clientshell.SystemOptions{GateEnv: closedGates})
	_, _, probeErr := system.HTTPProbe("http://127.0.0.1:8988/api/v1/health", 1)
	check("②.4 闸门关着时探活如实回「未执行」并点名环境变量",
		probeErr != nil && strings.Contains(probeErr.Error(), "未执行") &&
			strings.Contains(probeErr.Error(), clientshell.EnvAllowNetwork),
		errText(probeErr))
	ok, browserErr := system.Browser("http://127.0.0.1:8988/")
	check("②.5 闸门关着时打开浏览器如实回「未执行」",
		!ok && browserErr != nil && strings.Contains(browserErr.Error(), "未执行") &&
			strings.Contains(browserErr.Error(), clientshell.EnvAllowSubprocess),
		errText(browserErr))

	client := packaging.SystemClient(packaging.ClientSystemOptions{GateEnv: closedGates})
	_, buildErr := client.BuildClient(packaging.ClientBuildOptions{
		OutDir: "/definitely/not/written", SrcDir: "/definitely/not/read"})
	check("②.6 闸门关着时构建产物如实回「未执行」",
		buildErr != nil && strings.Contains(buildErr.Error(), "未执行"),
		errText(buildErr))
	_, zipErr := client.ZipClient(packaging.ZipClientOptions{
		OutDir: "/definitely/not/written", ZipPath: "/definitely/not/written/x.zip"})
	check("②.7 闸门关着时打包如实回「未执行」并点名写闸门",
		zipErr != nil && strings.Contains(zipErr.Error(), packaging.EnvAllowWrite),
		errText(zipErr))
	check("②.8 闸门关着时两个哨兵恒 0",
		clientshell.NetworkCalls() == 0 && clientshell.ExternalCalls() == 0 &&
			packaging.WriteCalls() == 0 && packaging.ExternalCalls() == 0,
		fmt.Sprintf("net=%d ext=%d write=%d packaging_ext=%d",
			clientshell.NetworkCalls(), clientshell.ExternalCalls(),
			packaging.WriteCalls(), packaging.ExternalCalls()))

	// 闸门**开着**时走注入的原语（证明闸门不是写死的）。
	opened := clientshell.System(clientshell.SystemOptions{GateEnv: openGates})
	hit := 0
	opened.HTTPProbe = func(string, float64) (int, []byte, error) {
		hit++
		return 200, []byte("{}"), nil
	}
	check("②.9 闸门开着时走注入的原语（不是写死的判定）",
		opened.EngineHealthOK("http://127.0.0.1:8988", 1) && hit == 1, "hit="+strconv.Itoa(hit))
}

func errText(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

// ── ③ 降级链三档（真机、真 Shell）──────────────────────────────────────────

func checkDegradeChain(cases *pyjson.Object, expected *pyjson.Object) {
	ids := []string{"cl_open_ui_native", "cl_open_ui_empty_then_browser",
		"cl_open_ui_raise_then_browser", "cl_open_ui_print_url", "cl_open_ui_browser_raise"}
	for _, id := range ids {
		item := caseByID(cases, id)
		want, found := expectedResult(expected, id)
		if item == nil || !found {
			check("③ 降级链 "+id, false, "金标里找不到这一条")
			continue
		}
		got := recomputeOpenUI(item)
		check("③ 降级链 "+id+"（真 Shell 逐字对平金标）", same(got, want),
			"got="+pyjson.CanonicalString(got)+" want="+pyjson.CanonicalString(want))
	}

	// 生产装配 + 闸门关着 = 第三档（**不真起 GUI / 不真打开浏览器**）。
	system := clientshell.System(clientshell.SystemOptions{GateEnv: closedGates})
	said := []string{}
	shell := clientshell.NewShell(system, clientshell.ShellOptions{
		Config: map[string]any{}, ConfigGiven: true,
		Say: func(message string) { said = append(said, message) },
	})
	session := clientshell.NewSession("http://127.0.0.1:8988", "tok")
	backend := shell.OpenUI(session, clientshell.WindowTitle)
	joined := strings.Join(said, "\n")
	check("③.6 生产（无 Go 侧 webview + 闸门关着）降到「打印 URL」那一档",
		backend == clientshell.WindowNone && session.Window == clientshell.WindowNone &&
			strings.Contains(joined, "请手动打开：http://127.0.0.1:8988/?token=tok"),
		backend+" | "+joined)
	check("③.7 降级时如实点名闸门环境变量（不是「浏览器坏了」）",
		strings.Contains(joined, clientshell.EnvAllowSubprocess), joined)
	check("③.8 降级全程一个浏览器进程都没起", clientshell.ExternalCalls() == 0,
		strconv.FormatInt(clientshell.ExternalCalls(), 10))
}

// recomputeOpenUI 用真 `Shell` + 注入假件复算 `cl_open_ui` 那一组（与 regen 侧同一份输入）。
func recomputeOpenUI(item *pyjson.Object) *pyjson.Object {
	mode := strField(item, "window_mode")
	browserOK := true
	if value, present := field(item, "browser_ok").(bool); present {
		browserOK = value
	}
	browserRaise, _ := field(item, "browser_raise").(bool)
	said := []string{}
	system := clientshell.System(clientshell.SystemOptions{GateEnv: openGates})
	system.Browser = func(string) (bool, error) {
		if browserRaise {
			return false, fmt.Errorf("OSError: no browser")
		}
		return browserOK, nil
	}
	shell := clientshell.NewShell(system, clientshell.ShellOptions{
		Config: map[string]any{}, ConfigGiven: true,
		Say: func(message string) { said = append(said, message) },
		WindowOpener: func(request clientshell.WindowOpenRequest) (string, error) {
			switch mode {
			case "raise":
				return "", fmt.Errorf("RuntimeError: 建窗失败")
			case "empty":
				return "", nil
			}
			return clientshell.WindowNative, nil
		},
	})
	session := clientshell.NewSession(strField(item, "base"), strField(item, "token"))
	backend := shell.OpenUI(session, clientshell.WindowTitle)
	saidItems := make([]any, 0, len(said))
	for _, message := range said {
		saidItems = append(saidItems, message)
	}
	return pyjson.NewObjectFrom(pyjson.F("backend", backend),
		pyjson.F("window", session.Window), pyjson.F("said", saidItems))
}

// ── ④ 金标逐条对账（真机复算）──────────────────────────────────────────────

func checkGoldenRecompute(cases *pyjson.Object, expected *pyjson.Object) {
	// 4.1 产物命名矩阵（含老键别名读取侧仍认）—— 真机复算 + 落点。
	matrix := caseByID(cases, "cp_artifact_matrix")
	if matrix == nil {
		check("④.1 产物命名矩阵", false, "金标里没有 cp_artifact_matrix")
	} else {
		client := packaging.SystemClient(packaging.ClientSystemOptions{
			GateEnv:  openGates,
			Platform: func() (string, string) { return "Linux", "x86_64" },
		})
		got := recomputeArtifactMatrix(matrix, client)
		want, found := expectedResult(expected, "cp_artifact_matrix")
		if !found {
			check("④.1 产物命名矩阵", false, "金标里找不到这一条")
		} else {
			check("④.1 产物命名矩阵（真机复算，逐字对平金标）", same(posixify(got), posixify(want)),
				"got="+pyjson.CanonicalString(posixify(got)))
		}
	}

	// 4.2 平台键四档（真机复算，平台由注入给）。
	for _, entry := range []struct {
		id      string
		system  string
		machine string
	}{
		{"cp_platform_key_windows", "Windows", "AMD64"},
		{"cp_platform_key_linux_arm", "Linux", "aarch64"},
		{"cp_platform_key_darwin", "Darwin", "x86_64"},
		{"cp_platform_key_unknown", "Plan9", "mips"},
	} {
		client := packaging.SystemClient(packaging.ClientSystemOptions{
			GateEnv:  openGates,
			Platform: func() (string, string) { return entry.system, entry.machine },
		})
		want, found := expectedResult(expected, entry.id)
		if !found {
			check("④.2 "+entry.id, false, "金标里找不到这一条")
			continue
		}
		check("④.2 "+entry.id+"（真机复算）", same(client.PlatformKey(), want),
			client.PlatformKey()+" vs "+pyjson.CanonicalString(want))
	}

	// 4.3 纯函数若干组（真机复算）。
	type pureCase struct {
		id  string
		got any
		fn  string
	}
	pure := []pureCase{}
	addPure := func(id string, got any, fn string) {
		pure = append(pure, pureCase{id: id, got: got, fn: fn})
	}
	for _, id := range []string{"cp_first_url", "cp_first_url_none"} {
		if item := caseByID(cases, id); item != nil {
			addPure(id, packaging.FirstURL(strField(item, "text")), "FirstURL")
		}
	}
	for _, id := range []string{"cp_templates_ok_true", "cp_templates_ok_false"} {
		if item := caseByID(cases, id); item != nil {
			addPure(id, packaging.TemplatesOK(strField(item, "output")), "TemplatesOK")
		}
	}
	for _, id := range []string{"cp_hidden_imports_client", "cp_hidden_imports_engine"} {
		if item := caseByID(cases, id); item != nil {
			value, _ := field(item, "client").(bool)
			addPure(id, packaging.HiddenImports(value), "HiddenImports")
		}
	}
	for _, id := range []string{"cl_ui_url_with_token", "cl_ui_url_plain"} {
		if item := caseByID(cases, id); item != nil {
			addPure(id, clientshell.UIURL(strField(item, "base"), strField(item, "token")), "UIURL")
		}
	}
	for _, id := range []string{"cl_preflight_hints_empty", "cl_preflight_hints_all_ok",
		"cl_preflight_hints_no_forms", "cl_preflight_hints_local_ollama",
		"cl_preflight_hints_no_llm", "cl_preflight_hints_no_container",
		"cl_preflight_hints_numeric_zero", "cl_preflight_hints_numeric_one"} {
		if item := caseByID(cases, id); item != nil {
			addPure(id, clientshell.PreflightHints(field(item, "caps")), "PreflightHints")
		}
	}
	badPure := []string{}
	for _, entry := range pure {
		want, found := expectedResult(expected, entry.id)
		if !found || !same(entry.got, want) {
			badPure = append(badPure, entry.id+"("+entry.fn+")")
		}
	}
	check("④.3 纯函数 "+strconv.Itoa(len(pure))+" 条真机复算（含 `json.Number` 那两档形状）",
		len(badPure) == 0, strings.Join(badPure, "、"))

	// 4.4 health 探活四档（真机复算：URL + 200/非 200/坏 JSON/URLError）。
	badHealth := []string{}
	for _, id := range []string{"cl_engine_health_ok_200", "cl_engine_health_ok_500",
		"cl_engine_health_ok_bad_json", "cl_engine_health_ok_urlerror"} {
		item := caseByID(cases, id)
		want, found := expectedResult(expected, id)
		if item == nil || !found {
			badHealth = append(badHealth, id+"(金标缺条)")
			continue
		}
		health := objField(item, "health")
		status := int(golden.Int(health, "status"))
		body := strField(health, "body")
		raise, _ := field(health, "raise").(bool)
		system := clientshell.System(clientshell.SystemOptions{GateEnv: openGates})
		probedURL := ""
		system.HTTPProbe = func(url string, _ float64) (int, []byte, error) {
			probedURL = url
			if raise {
				return 0, nil, fmt.Errorf("URLError: probe failed")
			}
			return status, []byte(body), nil
		}
		got := system.EngineHealthOK(strField(item, "base"), 1)
		wantURL := strings.TrimRight(strField(item, "base"), "/") + "/api/v1/health"
		if !same(got, want) || probedURL != wantURL {
			badHealth = append(badHealth, id)
		}
	}
	check("④.4 health 探活四档（URL + 判定逐字对平金标）", len(badHealth) == 0,
		strings.Join(badHealth, "、"))

	// 4.5 `constants`（生产常量表逐项对平金标）。
	if want, found := expectedResult(expected, "constants"); found {
		check("④.5 常量表（生产那一份，逐项对平金标）", same(productionConstants(), want),
			pyjson.CanonicalString(productionConstants()))
	} else {
		check("④.5 常量表", false, "金标里没有 constants")
	}
}

func recomputeArtifactMatrix(item *pyjson.Object, client packaging.ClientDeps) *pyjson.Object {
	version := strField(item, "version")
	if version == "" {
		version = "0.56.55"
	}
	name := func(kind, ver, platform string) string {
		value, err := artifacts.ArtifactName(kind, ver, platform, "")
		if err != nil {
			return "<ERR:" + err.Error() + ">"
		}
		return value
	}
	pathOf := func(root string) string {
		value, err := packaging.ClientZipTarget(version, "linux-x86_64", root)
		if err != nil {
			return "<ERR:" + err.Error() + ">"
		}
		return value
	}
	return pyjson.NewObjectFrom(
		pyjson.F("client_win", name("client", version, "windows-x86_64")),
		pyjson.F("client_mac_old_key", name("client", "v"+version, "darwin-arm64")),
		pyjson.F("setup_win_arm", name("setup", version, "windows-aarch64")),
		pyjson.F("engine_flat", name("engine", version, "")),
		pyjson.F("path_client", pathOf("/proj")),
		pyjson.F("path_idempotent", pathOf("/proj/dist/artifacts")),
		pyjson.F("build_dir_client", packaging.ClientBuildDir("windows-x86_64", "/proj")),
		pyjson.F("normalize_darwin", artifacts.NormalizePlatform("darwin-x86_64")),
		pyjson.F("normalize_aarch64", artifacts.NormalizePlatform("linux-aarch64")),
		pyjson.F("normalize_macos_aarch64", artifacts.NormalizePlatform("macos-aarch64")),
		pyjson.F("candidates_arm", artifacts.PlatformCandidates("linux-arm64")),
		pyjson.F("candidates_mac", artifacts.PlatformCandidates("macos-x86_64")),
		pyjson.F("cp_platform_key", client.PlatformKey()),
	)
}

// posixify 把一份含路径的结果换成 posix 形状（金标在 Linux 上生成）。
func posixify(value any) any {
	switch typed := value.(type) {
	case string:
		return toPosix(typed)
	case *pyjson.Object:
		out := pyjson.NewObject()
		for _, item := range typed.Fields() {
			out.Set(item.Key, posixify(item.Value))
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, posixify(item))
		}
		return out
	}
	return value
}

// productionConstants 是金标 `constants` 那一段的**生产侧**取值（与 golden_test 同一份清单）。
func productionConstants() *pyjson.Object {
	aliases := map[string]any{}
	for key, value := range artifacts.PlatformAliases {
		aliases[key] = value
	}
	listOf := func(items []string) []any {
		out := make([]any, 0, len(items))
		for _, item := range items {
			out = append(out, item)
		}
		return out
	}
	kinds := listOf(artifacts.Kinds)
	return pyjson.NewObjectFrom(
		pyjson.F("WINDOW_TITLE", clientshell.WindowTitle),
		pyjson.F("TRAY_ICON_NAME", clientshell.TrayIconName),
		pyjson.F("SPLASH_HTML", clientshell.SplashHTML),
		pyjson.F("SPEC_NAME", packaging.ClientSpecName),
		pyjson.F("MANIFEST_NAME", packaging.ClientManifestName),
		pyjson.F("MANIFEST_SCHEMA", packaging.ClientManifestSchema),
		pyjson.F("DEFAULT_NAME", packaging.ClientDefaultName),
		pyjson.F("ASSET_ROOTS", listOf(packaging.ClientAssetRoots)),
		pyjson.F("HIDDEN_IMPORTS", listOf(packaging.ClientHiddenImports)),
		pyjson.F("PLATFORM_ALIASES", aliases),
		pyjson.F("ARTIFACTS_DIR", artifacts.ArtifactsDir),
		pyjson.F("BUILD_DIR", artifacts.BuildDir),
		pyjson.F("PRODUCT", artifacts.Product),
		pyjson.F("KINDS", kinds),
	)
}

// ── ⑤ 真仓库树上的等价断言（读，不写）──────────────────────────────────────

func checkRealTree(root string) {
	src := filepath.Join(root, "python-reference", "src", "deployfix")
	client := packaging.SystemClient(packaging.ClientSystemOptions{GateEnv: openGates})
	assets, err := client.TreeAssets(src)
	if err != nil {
		check("⑤.1 真源码树的资产遍历", false, err.Error())
	} else {
		bad := []string{}
		for _, asset := range assets {
			if strings.HasSuffix(asset, ".py") || strings.Contains(toPosix(asset), "__pycache__") {
				bad = append(bad, asset)
			}
		}
		hasRoots := map[string]bool{}
		for _, asset := range assets {
			for _, assetRoot := range packaging.ClientAssetRoots {
				if strings.HasPrefix(toPosix(asset), assetRoot+"/") {
					hasRoots[assetRoot] = true
				}
			}
		}
		check("⑤.1 真源码树的资产遍历（不含 .py / __pycache__，三条资产根都在）",
			len(assets) > 0 && len(bad) == 0 && len(hasRoots) == len(packaging.ClientAssetRoots),
			fmt.Sprintf("资产 %d 项、越界 %d、命中资产根 %d/%d", len(assets), len(bad),
				len(hasRoots), len(packaging.ClientAssetRoots)))
	}

	spec, err := client.RenderSpec(packaging.RenderSpecOptions{SrcDir: src,
		Name: packaging.ClientDefaultName, Client: true, Console: true})
	if err != nil {
		check("⑤.2 真源码树上生成 client.spec", false, err.Error())
	} else {
		// **入口与 `pathex` 用宿主形状**（参考实现那两行就是 `f"    [r'{entry}'],"` ——
		// Windows 上写出来就是反斜杠的 raw string）；`datas` 那一半才统一走 `as_posix()`。
		entry := filepath.Join(src, "__main__.py")
		check("⑤.2 真源码树上生成 client.spec（含真入口 + 真资产 + tkinter 那一档）",
			strings.Contains(spec, entry) &&
				strings.Contains(spec, "datas = [") &&
				strings.Contains(spec, "'deployfix/services'") &&
				strings.Contains(spec, "'deployfix/intake/templates'") &&
				strings.Contains(spec, "'tkinter',") &&
				strings.Contains(spec, "excludes=['pytest', 'unittest', 'pydoc_data'],"),
			"spec 长度 "+strconv.Itoa(len(spec)))
	}

	// 临时目录里的真文件系统那一半（FindExe / TreeStats）：**只碰 os.MkdirTemp**。
	temp, tempErr := os.MkdirTemp("", "deployfix-44-")
	if tempErr != nil {
		warn("⑤.3 临时目录里的 FindExe/TreeStats", "建临时目录失败："+tempErr.Error())
	} else {
		defer func() { _ = os.RemoveAll(temp) }()
		exeDir := filepath.Join(temp, packaging.ClientDefaultName)
		if err := os.MkdirAll(exeDir, 0o755); err != nil {
			check("⑤.3 临时目录里的 FindExe/TreeStats", false, err.Error())
		} else {
			exe := filepath.Join(exeDir, packaging.ClientDefaultName)
			if err := os.WriteFile(exe, []byte("ELF"), 0o755); err != nil {
				check("⑤.3 临时目录里的 FindExe/TreeStats", false, err.Error())
			} else {
				found, ok := client.FindExe(filepath.Join(temp), packaging.ClientDefaultName)
				count, size := client.TreeStats(exeDir)
				check("⑤.3 临时目录里的 FindExe/TreeStats（真文件系统）",
					ok && found == exe && count == 1 && size == 3,
					fmt.Sprintf("found=%q count=%d size=%d", found, count, size))
			}
		}
	}

	// 落点（按平台）：交付物 → dist/artifacts；中间产物 → dist/build/client-<平台>。
	target, err := packaging.ClientZipTarget("0.56.55", client.PlatformKey(), filepath.Join(root, "x"))
	if err != nil {
		check("⑤.4 交付物落点（标准交付物路径）", false, err.Error())
	} else {
		want := filepath.Join(root, "x", "dist", "artifacts",
			"deployfix-client-"+client.PlatformKey()+"-0.56.55.zip")
		check("⑤.4 交付物落点（标准交付物路径，按平台）", target == want,
			target+" vs "+want)
	}
	buildDir := packaging.ClientBuildDir(client.PlatformKey(), filepath.Join(root, "x"))
	wantBuild := filepath.Join(root, "x", "dist", "build", "client-"+client.PlatformKey())
	check("⑤.5 中间产物落点（dist/build/client-<平台>）", buildDir == wantBuild,
		buildDir+" vs "+wantBuild)

	// 平台分支：`os.name` 决定图标候选（Windows 用 .ico）。
	platformKey := client.PlatformKey()
	if runtime.GOOS == "windows" {
		check("⑤.6 平台键取的是构建机平台（Windows）",
			strings.HasPrefix(platformKey, "windows-"), platformKey)
	} else {
		check("⑤.6 平台键取的是构建机平台（非 Windows）",
			!strings.HasPrefix(platformKey, "windows-"), platformKey)
	}
}

// ── ⑥ 未迁移登记（响亮、不是静默成功）──────────────────────────────────────

func checkNotMigrated() {
	system := clientshell.System(clientshell.SystemOptions{GateEnv: closedGates})
	_, engineErr := system.EngineStart(map[string]any{})
	_, capsErr := system.Capabilities(map[string]any{})
	_, updateErr := system.UpdateCheck(map[string]any{})
	_, configErr := system.ConfigLoader()
	_, trayErr := system.Tray(clientshell.NewSession("http://127.0.0.1:8988", ""),
		nil, false)
	silent := []string{}
	for name, err := range map[string]error{
		"EngineStart": engineErr, "Capabilities": capsErr, "UpdateCheck": updateErr,
		"ConfigLoader": configErr, "Tray": trayErr,
	} {
		if err == nil {
			silent = append(silent, name)
			continue
		}
		if !strings.Contains(err.Error(), "未迁移") {
			silent = append(silent, name+"(措辞不含「未迁移」)")
		}
	}
	check("⑥.1 五个上层钩子都**响亮**回「未迁移」（没有静默成功值的桩）",
		len(silent) == 0, strings.Join(silent, "、"))
	check("⑥.2 生产 Webview 如实回不可用（不是假装有原生窗）",
		!system.Webview.Available(), "Available()==true")
	check("⑥.3 未迁移登记非空且可断言",
		len(clientshell.NotMigratedFunctions()) == 2 &&
			len(packaging.NotMigratedClientNames()) == 2 &&
			!clientshell.NotMigratedIsEmpty(),
		fmt.Sprintf("clientshell=%d packaging=%d", len(clientshell.NotMigratedFunctions()),
			len(packaging.NotMigratedClientNames())))
	// ⑥.4 双向判据：销账之后**不许**把那两条再登记回去（把"已经能用"说成"没做"，
	// 与"明明没做却登记成做完了"是同一种不诚实）。T4 轨销「导出诊断包」、
	// T5 轨销「`cmd/deployfix` 无参数默认动作」（它不是没做，是拆成
	// `cmd/deployfix` 打帮助 + `cmd/deployfix-client` 无参数补 `client` 两条路做了）。
	joined := strings.Join(clientshell.NotMigratedFunctions(), " / ")
	for _, gone := range []string{"导出诊断包", "无参数默认动作"} {
		check("⑥.4 已销账的条目不许回到未迁移表里："+gone,
			!strings.Contains(joined, gone), joined)
	}
}

// ── ⑦ 掩码自查 ──────────────────────────────────────────────────────────────

func checkMasking(goldenDir string) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("⑦.1 读 expected.json", false, err.Error())
		return
	}
	text := string(raw)
	secrets := []string{}
	if home, err := os.UserHomeDir(); err == nil {
		secrets = append(secrets, home)
	}
	if user := os.Getenv("USERNAME") + os.Getenv("USER"); user != "" {
		secrets = append(secrets, user)
	}
	if host, err := os.Hostname(); err == nil {
		secrets = append(secrets, host)
	}
	leaked := []string{}
	for _, secret := range secrets {
		if len(secret) >= 4 && strings.Contains(text, secret) {
			leaked = append(leaked, "<敏感值 "+strconv.Itoa(len(secret))+" 字符>")
		}
	}
	check("⑦.1 已提交金标里没有这台机器的 home/用户名/主机名", len(leaked) == 0,
		strings.Join(leaked, "、"))
	check("⑦.2 掩码真的生效过（金标里出现过 <HOME>）", strings.Contains(text, "<HOME>"), "")
}
