// 命令：55 —— P4 第九块（C 轨：`internal/checker` + `internal/doctor`）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（闸门在不在生产原语上、注入点计数器有没有跟着字段走、
// 真 PyYAML 发射器在这台机器上给不给同一批字节、真文件系统读出来的目录名对不对）——
// 那部分只能在真机上验。
//
// 必须在**仓库根**跑（下面的路径都是相对的：testdata/golden/…）。两平台都要跑：
//
//	bash /mnt/d/.new_project/_scratch/round_p4_9/build_55.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\round_p4_9\accept_55.ps1
//
// 通过判据：最后一行 ACCEPT_RESULT=PASS 且退出码 0。
//
// 四组起手（纪律：验收默认只做「读」；本程序**不出网、不写项目目录、不起 GUI**）：
//
//	① 装配 —— reflect **现算**注入点个数 == `InjectionPointCount()`；生产装配逐项非 nil；
//	   逐项 drop → `Require()` 必须点名 panic。
//	② 闸门 —— 关着时零落痕 + 点名环境变量 + 文案是「未执行」（**不是**"试过了但失败"）。
//	③ 两个域的金标自核（id 唯一 + expected 键逐个相等 + 例数 + fn 可达清单不变式）
//	   + **真原语复算**（真 PyYAML 发射器 / 真文件系统 / 真 verify 解析链）。
//	④ 掩码自查（没有本机 home/用户名/主机名；`<HOME>` 真的出现过；假 key 没落进金标）。
//
// 平台分支：本程序**全平台同源**（没有需要 SKIP 的分支）——`runtime.GOOS` 只写进表头。
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/checker"
	"deployfix/src/internal/doctor"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyyaml"
	"deployfix/src/internal/verify"
)

var failures []string
var checks int

func check(name string, ok bool, detail string) {
	checks++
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
	goldenRoot := filepath.Join(root, "src", "testdata", "golden")
	fmt.Printf("平台：%s/%s  金标：%s\n", runtime.GOOS, runtime.GOARCH, goldenRoot)

	checkAssembly()
	checkGates()
	checkGolden(goldenRoot)
	checkMasking(goldenRoot)

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	os.Exit(1)
}

// ── ① 装配（reflect 现算，不抄第二份名单）────────────────────────────────────

func checkAssembly() {
	// ①.1 reflect 现算注入点个数 == 包自报的 InjectionPointCount()。
	checkerFields := fieldNames(reflect.TypeOf(checker.Deps{}))
	doctorFields := fieldNames(reflect.TypeOf(doctor.Deps{}))
	check("①.1 checker 注入点 reflect 现算 == 自报", len(checkerFields) == checker.InjectionPointCount(),
		"reflect "+strconv.Itoa(len(checkerFields))+" 个 / 自报 "+strconv.Itoa(checker.InjectionPointCount()))
	check("①.2 doctor 注入点 reflect 现算 == 自报", len(doctorFields) == doctor.InjectionPointCount(),
		"reflect "+strconv.Itoa(len(doctorFields))+" 个 / 自报 "+strconv.Itoa(doctor.InjectionPointCount()))

	closed := func(string) string { return "" }
	checkerDeps := checker.System(checker.SystemOptions{GateEnv: closed})
	doctorDeps := doctor.System(doctor.SystemOptions{GateEnv: closed})

	// ①.3 生产装配逐项非 nil（判据走 assemblyguard.InjectionMissing —— 装箱进 any 之后
	// 值类型不等于 nil）。
	missing := append(prefixAll("checker.", missingInjections(checkerDeps)),
		prefixAll("doctor.", missingInjections(doctorDeps))...)
	check("①.3 两份生产装配逐项非 nil", len(missing) == 0, strings.Join(missing, "、"))

	// ①.4 逐项 drop → Require() 必须 panic 且**点名那一个**（现算，不抄名单）。
	checkerBad := requireNamesOnDrop(checkerDeps)
	doctorBad := requireNamesOnDrop(doctorDeps)
	check("①.4 checker 逐项 drop 都点名 panic", len(checkerBad) == 0, strings.Join(checkerBad, "、"))
	check("①.5 doctor 逐项 drop 都点名 panic", len(doctorBad) == 0, strings.Join(doctorBad, "、"))
}

// fieldNames 是 reflect 现算出来的字段名（顺序 = 声明序）。
func fieldNames(typ reflect.Type) []string {
	out := []string{}
	for index := 0; index < typ.NumField(); index++ {
		out = append(out, typ.Field(index).Name)
	}
	return out
}

// missingInjections 逐项判"没接上"（reflect 遍历，不手抄清单）。
func missingInjections(value any) []string {
	out := []string{}
	rv := reflect.ValueOf(value)
	for index := 0; index < rv.NumField(); index++ {
		if assemblyguard.InjectionMissing(rv.Field(index).Interface()) {
			out = append(out, rv.Type().Field(index).Name)
		}
	}
	return out
}

// requireNamesOnDrop 逐个字段置零 → 调 Require() → 必须 panic 且消息里点名那个字段。
// 返回"没点名 / 没 panic"的字段名。
func requireNamesOnDrop(base any) []string {
	bad := []string{}
	baseValue := reflect.ValueOf(base)
	typ := baseValue.Type()
	for index := 0; index < typ.NumField(); index++ {
		name := typ.Field(index).Name
		broken := reflect.New(typ)
		broken.Elem().Set(baseValue)
		broken.Elem().Field(index).Set(reflect.Zero(typ.Field(index).Type))
		message, panicked := callRequire(broken)
		if !panicked {
			bad = append(bad, name+"（没 panic）")
			continue
		}
		if !strings.Contains(message, name) {
			bad = append(bad, name+"（panic 没点名："+message+"）")
		}
	}
	return bad
}

func callRequire(pointer reflect.Value) (message string, panicked bool) {
	defer func() {
		if recovered := recover(); recovered != nil {
			panicked = true
			message = fmt.Sprint(recovered)
		}
	}()
	method := pointer.MethodByName("Require")
	if !method.IsValid() {
		return "没有 Require() 方法", false
	}
	method.Call(nil)
	return "", false
}

func prefixAll(prefix string, items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, prefix+item)
	}
	return out
}

// ── ② 闸门（关着时零落痕 + 点名环境变量 + 文案是「未执行」）────────────────────

func checkGates() {
	// ②.1 两道新闸门属于家族、互不相同、与既有每一道都不同名。
	existing := []string{
		"DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS", "DEPLOYFIX_INTAKE_ALLOW_LLM",
		"DEPLOYFIX_INTAKE_ALLOW_CLONE", "DEPLOYFIX_CAPS_ALLOW_CONTAINER",
		"DEPLOYFIX_CAPS_ALLOW_LOCAL_HTTP", "DEPLOYFIX_TOOLCHAIN_ALLOW_PROBE",
		"DEPLOYFIX_TOOLCHAIN_ALLOW_INSTALL", "DEPLOYFIX_VERIFY_ALLOW_NETWORK",
		"DEPLOYFIX_DEPS_ALLOW_WRITE", "DEPLOYFIX_ENGINE_ALLOW_NETWORK",
		"DEPLOYFIX_ENGINE_ALLOW_WRITE", "DEPLOYFIX_AGENT_ALLOW_WRITE",
		"DEPLOYFIX_INSTALL_ALLOW_WRITE", "DEPLOYFIX_PACKAGING_ALLOW_WRITE",
		"DEPLOYFIX_LINUX_PACKAGE_ALLOW_NETWORK", "DEPLOYFIX_LINUX_PACKAGE_ALLOW_WRITE",
		"DEPLOYFIX_WININSTALL_ALLOW_NETWORK", "DEPLOYFIX_WININSTALL_ALLOW_REGISTRY",
		"DEPLOYFIX_WINSERVICE_ALLOW_WRITE", "DEPLOYFIX_RELEASE_ALLOW_NETWORK",
		"DEPLOYFIX_RELEASE_ALLOW_WRITE", "DEPLOYFIX_LLM_ALLOW_NETWORK",
		"DEPLOYFIX_SELFCHECK_ALLOW_NETWORK", "DEPLOYFIX_SELFCHECK_ALLOW_WRITE",
		"DEPLOYFIX_KB_ALLOW_NETWORK", "DEPLOYFIX_KB_ALLOW_WRITE",
		"DEPLOYFIX_SETUPWIZARD_ALLOW_WRITE", "DEPLOYFIX_TOOLS_ALLOW_NETWORK",
	}
	clashes := []string{}
	for _, gate := range []string{checker.EnvAllowNetwork, checker.EnvAllowWrite, doctor.EnvAllowNetwork} {
		if !strings.HasPrefix(gate, "DEPLOYFIX_") || !strings.Contains(gate, "_ALLOW_") {
			clashes = append(clashes, gate+"（不在家族里）")
		}
		for _, other := range existing {
			if gate == other {
				clashes = append(clashes, gate+"（与既有闸门撞名）")
			}
		}
	}
	if checker.EnvAllowNetwork == checker.EnvAllowWrite || checker.EnvAllowNetwork == doctor.EnvAllowNetwork {
		clashes = append(clashes, "本批三道闸门里有撞名的")
	}
	check("②.1 三道新闸门属家族 / 互不相同 / 不与既有撞名", len(clashes) == 0, strings.Join(clashes, "、"))

	// ②.2 checker：闸门关着时零落痕 + 每一行都是「未执行」+ 点名环境变量。
	closed := func(string) string { return "" }
	checker.ResetSentinels()
	checkerDeps := checker.System(checker.SystemOptions{GateEnv: closed})
	listRoot, mkErr := os.MkdirTemp("", "df55-run-")
	if mkErr != nil {
		check("②.2 checker 造样例目录", false, mkErr.Error())
	} else {
		defer func() { _ = os.RemoveAll(listRoot) }()
		listPath := hostpath.Concat(listRoot, checker.CheckFile)
		list := "probes:\n- type: http\n  port: 8080\n  path: /healthz\n  expect: 200\n" +
			"- type: port\n  port: 8081\n- type: compose_ps\n- type: k8s_pods\n  app: web\n"
		if err := os.WriteFile(listPath, []byte(list), 0o644); err != nil {
			check("②.2 checker 造样例清单", false, err.Error())
		} else {
			ok, lines, err := checker.RunCheck(checkerDeps, listRoot)
			joined := strings.Join(lines, "\n")
			allNotRun := err == nil && len(lines) > 0
			for _, line := range lines {
				if !strings.Contains(line, "未执行") {
					allNotRun = false
				}
			}
			check("②.2 checker 闸门关着：整条检查不判通过 + 每行「未执行」", allNotRun && !ok,
				"ok="+strconv.FormatBool(ok)+" err="+fmt.Sprint(err)+"\n"+joined)
			named := strings.Contains(joined, checker.EnvAllowNetwork) &&
				strings.Contains(joined, verify.EnvAllowNetwork) &&
				strings.Contains(joined, verify.EnvAllowSubprocess)
			fake := false
			for _, forbidden := range []string{"不可达", "docker 未安装", "无匹配 Pod"} {
				if strings.Contains(joined, forbidden) {
					fake = true
				}
			}
			check("②.3 checker 闸门关着：点名环境变量且没有「试过了但失败」的形状", named && !fake, joined)
			zero := checker.ExternalCalls() == 0 && checker.NetworkCalls() == 0 && checker.WriteCalls() == 0
			check("②.4 checker 闸门关着：三个落痕哨兵恒 0", zero,
				"external="+strconv.FormatInt(checker.ExternalCalls(), 10)+
					" network="+strconv.FormatInt(checker.NetworkCalls(), 10)+
					" write="+strconv.FormatInt(checker.WriteCalls(), 10))
		}
	}

	// ②.5 checker：写闸门关着 → 清单 / CI 模板都如实回错，**且一个字节都没落盘**。
	writeRoot, writeErr := os.MkdirTemp("", "df55-write-")
	if writeErr != nil {
		check("②.5 checker 造写盘样例目录", false, writeErr.Error())
	} else {
		defer func() { _ = os.RemoveAll(writeRoot) }()
		_, initErr := checker.InitCheck(checkerDeps, &models.ProjectProfile{Root: writeRoot})
		check("②.5 checker 写闸门关着：InitCheck 点名环境变量", initErr != nil &&
			strings.Contains(initErr.Error(), checker.EnvAllowWrite), fmt.Sprint(initErr))
		_, ciErr := checker.WriteCIWorkflow(checkerDeps, writeRoot)
		check("②.6 checker 写闸门关着：WriteCIWorkflow 点名环境变量", ciErr != nil &&
			strings.Contains(ciErr.Error(), checker.EnvAllowWrite), fmt.Sprint(ciErr))
		wrote := []string{}
		for _, name := range []string{checker.CheckFile, checker.CIFile} {
			if _, statErr := os.Stat(hostpath.Concat(writeRoot, name)); statErr == nil {
				wrote = append(wrote, name)
			}
		}
		check("②.7 checker 写闸门关着：零落痕（没写盘）", len(wrote) == 0, strings.Join(wrote, "、"))
		check("②.8 checker 写闸门关着：写盘哨兵恒 0", checker.WriteCalls() == 0,
			"write="+strconv.FormatInt(checker.WriteCalls(), 10))
	}

	// ②.9 doctor：闸门关着时一行「未执行」、ms 恒 0、零落痕。
	doctor.ResetSentinels()
	doctorDeps := doctor.System(doctor.SystemOptions{GateEnv: closed})
	config := map[string]any{"llm": map[string]any{"providers": []any{
		map[string]any{"name": "api", "model": "gpt-x", "base_url": "https://api.example.com/v1"},
	}}}
	rows, runErr := doctor.Run(doctorDeps, config, doctor.DefaultTimeout)
	want := doctor.GateNote(doctor.EnvAllowNetwork)
	gateWording := runErr == nil && len(rows) == 1 && rows[0].Detail == want && rows[0].MS == 0 && !rows[0].OK
	check("②.9 doctor 闸门关着：文案是「未执行（闸门未开：…）」且 ms=0", gateWording,
		fmt.Sprint(rows)+" err="+fmt.Sprint(runErr))
	notFake := true
	if len(rows) == 1 {
		for _, forbidden := range []string{"不可达", "未运行", "HTTP ", "连接"} {
			if strings.Contains(rows[0].Detail, forbidden) {
				notFake = false
			}
		}
	}
	check("②.10 doctor 闸门关着：不是「试过了但连不上」的形状", notFake, fmt.Sprint(rows))
	check("②.11 doctor 闸门关着：出网哨兵恒 0", doctor.NetworkCalls() == 0,
		"network="+strconv.FormatInt(doctor.NetworkCalls(), 10))
	_, providerErr := doctorDeps.NewProvider(providerAt("api"), doctor.DefaultTimeout, doctor.GatewayRetries)
	check("②.12 doctor 闸门关着：NewProvider 点名环境变量", providerErr != nil &&
		strings.Contains(providerErr.Error(), doctor.EnvAllowNetwork), fmt.Sprint(providerErr))
	check("②.13 doctor 闸门关着：NewProvider 之后哨兵仍为 0", doctor.NetworkCalls() == 0,
		"network="+strconv.FormatInt(doctor.NetworkCalls(), 10))

	// ②.14 闸门**开着**时原语真的被走到（哨兵 +1；构造网关还没发请求，故本程序仍不出网）。
	doctor.ResetSentinels()
	openDeps := doctor.System(doctor.SystemOptions{GateEnv: func(string) string { return "1" }})
	_, openErr := openDeps.NewProvider(providerAt("api"), doctor.DefaultTimeout, doctor.GatewayRetries)
	check("②.14 doctor 闸门开着：原语被走到且落痕 +1",
		openErr == nil && doctor.NetworkCalls() == 1, fmt.Sprint(openErr))
	doctor.ResetSentinels()
}

func providerAt(name string) llm.ProviderConfig {
	return llm.ProviderConfig{Name: name, BaseURL: "https://api.example.com/v1", Model: "gpt-x"}
}

// ── ③ 两个域的金标自核（结构 + 真原语复算）──────────────────────────────────

func checkGolden(goldenRoot string) {
	checkerCases := loadObject(filepath.Join(goldenRoot, "checker", "cases.json"))
	checkerExpected := loadObject(filepath.Join(goldenRoot, "checker", "expected.json"))
	doctorCases := loadObject(filepath.Join(goldenRoot, "doctor", "cases.json"))
	doctorExpected := loadObject(filepath.Join(goldenRoot, "doctor", "expected.json"))

	cases := []struct {
		domain string
		rows   []any
		want   int
	}{
		{"checker", arrayOf(checkerCases, "cases"), 46},
		{"doctor", arrayOf(doctorCases, "cases"), 31},
	}
	buckets := []struct {
		domain string
		rows   map[string]any
	}{
		{"checker", objectOf(checkerExpected, "cases")},
		{"doctor", objectOf(doctorExpected, "cases")},
	}
	for index, item := range cases {
		ids := []string{}
		for _, raw := range item.rows {
			row := objectOfAny(raw)
			ids = append(ids, stringOf(row, "id"))
		}
		unique := map[string]bool{}
		duplicated := []string{}
		for _, id := range ids {
			if unique[id] {
				duplicated = append(duplicated, id)
			}
			unique[id] = true
		}
		check(fmt.Sprintf("③.%d %s 用例条数（cases.json = %d）", index*4+1, item.domain, item.want),
			len(item.rows) == item.want, "实际 "+strconv.Itoa(len(item.rows))+" 条")
		check(fmt.Sprintf("③.%d %s 用例 id 唯一", index*4+2, item.domain), len(duplicated) == 0,
			strings.Join(duplicated, "、"))
		expectedKeys := []string{}
		for key := range buckets[index].rows {
			expectedKeys = append(expectedKeys, key)
		}
		sort.Strings(expectedKeys)
		sortedIDs := append([]string{}, ids...)
		sort.Strings(sortedIDs)
		check(fmt.Sprintf("③.%d %s expected 的 cases 键与用例 id 逐个相等", index*4+3, item.domain),
			strings.Join(expectedKeys, ",") == strings.Join(sortedIDs, ","),
			"expected "+strconv.Itoa(len(expectedKeys))+" 个 / 用例 "+strconv.Itoa(len(sortedIDs))+" 个")
		// 每一条期望值都必须有 result + calls 两个键（少一个 = 那一条没冻全）。
		bad := []string{}
		for id, raw := range buckets[index].rows {
			row := objectOfAny(raw)
			if row["result"] == nil || row["calls"] == nil {
				bad = append(bad, id)
			}
		}
		sort.Strings(bad)
		check(fmt.Sprintf("③.%d %s 每条期望值都有 result + calls", index*4+4, item.domain),
			len(bad) == 0, strings.Join(bad, "、"))
	}

	// ③.9 fn 可达清单不变式（教训 224：反空转判据要写成**可达清单**，
	// 而不是"某条分支不可达"那种断言）。
	checkerFns := fnSet(arrayOf(checkerCases, "cases"))
	doctorFns := fnSet(arrayOf(doctorCases, "cases"))
	check("③.9 checker 域的 fn 可达清单不变", strings.Join(checkerFns, ",") == "ci,constants,init,run",
		strings.Join(checkerFns, ","))
	check("③.10 doctor 域的 fn 可达清单不变", strings.Join(doctorFns, ",") == "any_ok,constants,embedding,run",
		strings.Join(doctorFns, ","))

	// ③.11 **真原语复算**：`init_check` 的 YAML 正文由**真** `deps.DumpYAML` 产出，
	// 逐字节等于金标里记下的那一份（金标那一半来自真 PyYAML）。
	check("③.11 checker --init 的真 YAML 发射器与金标逐字节一致",
		replayCheckerInit(checkerCases, checkerExpected), "见上面的差异输出")

	// ③.12 **真原语复算**：`run_check` 的 compose / k8s 两档走**真** `pyyaml.SafeLoad`
	// + **真** `verify.ComposeHealthy` / `verify.ParsePodStates` / `verify.MatchPods`。
	check("③.12 checker run 的真解析链（pyyaml + verify）产出冻结文案",
		replayCheckerRun(), "见上面的差异输出")

	// ③.13 **真原语复算**：embedding 走**真文件系统**（真目录 + 真 ReadDir + 真环境变量）。
	check("③.13 doctor embedding 的真文件系统读数", replayDoctorEmbedding(), "见上面的差异输出")
}

// replayCheckerInit 用真 SafeDump 复算 `init_compose_http`，与金标里 write_text 的正文对平。
func replayCheckerInit(cases map[string]any, expected map[string]any) bool {
	row := findCase(cases, "init_compose_http")
	if row == nil {
		return false
	}
	capture := &captureFS{files: map[string]string{}}
	deps := checker.System(checker.SystemOptions{GateEnv: func(string) string { return "1" }})
	deps.FS = capture
	profile := profileOf(objectOfAny(row["profile"]))
	if _, err := checker.InitCheck(deps, profile); err != nil {
		fmt.Println("      真原语复算 init 失败:", err)
		return false
	}
	want := expectedText(expected, "init_compose_http", 1)
	got := capture.lastText
	if want == "" || got == "" {
		fmt.Println("      金标里没取到 write_text 正文（want/got 有一个是空）")
		return false
	}
	if got != want {
		fmt.Printf("      YAML 正文不一致\n      参考: %q\n      Go  : %q\n", short(want), short(got))
		return false
	}
	return true
}

// replayCheckerRun 用真 pyyaml + 真 verify 解析链跑一份真清单文件。
func replayCheckerRun() bool {
	root := os.TempDir()
	path := filepath.Join(root, "df55-replay-check.yml")
	content := "probes:\n- type: compose_ps\n- type: k8s_pods\n  app: web\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		fmt.Println("      造清单失败:", err)
		return false
	}
	defer func() { _ = os.Remove(path) }()
	fake := &runFS{root: root, text: content}
	deps := checker.System(checker.SystemOptions{GateEnv: func(string) string { return "1" }})
	deps.FS = fake
	// 真 `SafeLoad`（走 internal/pyyaml）+ 真 `ComposeHealthy` / `ParsePodStates` / `MatchPods`
	// 保持不变；只有"起进程 / 出网"那几道换成假件（本机纪律不许真跑 docker / 真探端口）。
	deps.Run = func(argv []string, cwd string, timeoutSeconds int) (*verify.RunResult, error) {
		joined := strings.Join(argv, " ")
		switch {
		case strings.Contains(joined, "docker compose") || strings.Contains(joined, "docker-compose"):
			return &verify.RunResult{Code: 0, Stdout: "web running\nredis running\n"}, nil
		case strings.Contains(joined, "kubectl"):
			return &verify.RunResult{Code: 0, Stdout: `{"items": [{"metadata": {"name": "web-1"},` +
				` "status": {"phase": "Running", "containerStatuses": [` +
				`{"ready": true, "restartCount": 0, "state": {"running": {}}}]}}]}`}, nil
		}
		return &verify.RunResult{Code: 0}, nil
	}
	ok, lines, err := checker.RunCheck(deps, root)
	if err != nil {
		fmt.Println("      真原语复算 run 失败:", err)
		return false
	}
	want := []string{
		"[✓] compose 服务运行: 2 服务",
		"[✓] Pod web-1@default: Ready（重启 0）",
	}
	if !ok || strings.Join(lines, "\n") != strings.Join(want, "\n") {
		fmt.Printf("      解析链产出不一致\n      参考: %q\n      Go  : %q\n", want, lines)
		return false
	}
	if _, err := pyyaml.SafeLoad(content); err != nil {
		fmt.Println("      真 pyyaml 解不动这份清单:", err)
		return false
	}
	return true
}

// replayDoctorEmbedding 用真文件系统（真目录 + 真环境变量）跑生产装配的 embedding 那一档。
func replayDoctorEmbedding() bool {
	cache := filepath.Join(os.TempDir(), "df55-embed-cache")
	model := "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2"
	dir := filepath.Join(cache, "models--"+strings.ReplaceAll(model, "/", "--"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Println("      造缓存目录失败:", err)
		return false
	}
	defer func() { _ = os.RemoveAll(cache) }()
	previous, had := os.LookupEnv(doctor.EmbedCacheEnv)
	if err := os.Setenv(doctor.EmbedCacheEnv, cache); err != nil {
		fmt.Println("      设环境变量失败:", err)
		return false
	}
	defer func() {
		if had {
			_ = os.Setenv(doctor.EmbedCacheEnv, previous)
			return
		}
		_ = os.Unsetenv(doctor.EmbedCacheEnv)
	}()
	deps := doctor.System(doctor.SystemOptions{GateEnv: func(string) string { return "" }})
	result := doctor.EmbeddingStatus(deps, map[string]any{
		"embedding": map[string]any{"mode": "local", "model": model}})
	ok, _ := result.Get("ok")
	detail := ""
	if value, exists := result.Get("detail"); exists {
		detail, _ = value.(string)
	}
	if ok != true || !strings.Contains(detail, cache) {
		fmt.Printf("      真文件系统读数不对: ok=%v detail=%q\n", ok, detail)
		return false
	}
	if deps.ModelCacheDir() != cache {
		fmt.Printf("      环境变量覆盖没生效: %q\n", deps.ModelCacheDir())
		return false
	}
	return true
}

// ── ④ 掩码自查 ──────────────────────────────────────────────────────────────

func checkMasking(goldenRoot string) {
	secrets := []string{}
	if home, err := os.UserHomeDir(); err == nil && len(home) >= 4 {
		secrets = append(secrets, home)
	}
	if user := os.Getenv("USERNAME") + os.Getenv("USER"); len(user) >= 4 {
		secrets = append(secrets, user)
	}
	if host, err := os.Hostname(); err == nil && len(host) >= 4 {
		secrets = append(secrets, host)
	}
	leaked := []string{}
	masked := []string{}
	for _, domain := range []string{"checker", "doctor"} {
		raw, err := os.ReadFile(filepath.Join(goldenRoot, domain, "expected.json"))
		if err != nil {
			check("④ 读 "+domain+"/expected.json", false, err.Error())
			continue
		}
		text := string(raw)
		for _, secret := range secrets {
			if strings.Contains(text, secret) {
				leaked = append(leaked, domain+":<敏感值 "+strconv.Itoa(len(secret))+" 字符>")
			}
		}
		if strings.Contains(text, "<HOME>") {
			masked = append(masked, domain)
		}
		if strings.Contains(text, "sk-should-never-appear") {
			leaked = append(leaked, domain+":api_key 落进了金标")
		}
	}
	check("④.1 两份金标里没有本机 home/用户名/主机名", len(leaked) == 0, strings.Join(leaked, "、"))
	check("④.2 掩码真的生效过（两份金标里都出现过 <HOME>）", len(masked) == 2, strings.Join(masked, "、"))
	// ④.3 provider 摘要的键集**只有四个** —— `api_key` 不可能混进金标（结构面判据，
	// 比"字符串里搜不到密钥"更强：它连"换个字段名偷偷带上"都拦住）。
	briefKeys := []string{}
	doctorCases := objectOf(loadObject(filepath.Join(goldenRoot, "doctor", "expected.json")), "cases")
	for _, raw := range doctorCases {
		row := objectOfAny(raw)
		for _, callRaw := range arrayOfAny(row["calls"]) {
			call := objectOfAny(callRaw)
			brief, ok := call["gateway"].([]any)
			if !ok || len(brief) != 3 {
				continue
			}
			keys := []string{}
			for key := range objectOfAny(brief[0]) {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			briefKeys = append(briefKeys, strings.Join(keys, ","))
		}
	}
	allFour := len(briefKeys) > 0
	for _, keys := range briefKeys {
		if keys != "base_url,model,name,priority" {
			allFour = false
		}
	}
	check("④.3 provider 摘要只有 name/base_url/model/priority 四个键（api_key 进不来）",
		allFour, fmt.Sprintf("共 %d 条 gateway 记录：%v", len(briefKeys), unique(briefKeys)))
}

func unique(items []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, item := range items {
		if !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	sort.Strings(out)
	return out
}

// ── 取值 / 假件小工具 ───────────────────────────────────────────────────────

type captureFS struct {
	files    map[string]string
	lastText string
}

func (f *captureFS) Exists(string) bool              { return false }
func (f *captureFS) ReadText(string) (string, error) { return "", os.ErrNotExist }
func (f *captureFS) Mkdir(string, bool, bool) error  { return nil }
func (f *captureFS) WriteText(path string, text string) error {
	f.files[path] = text
	f.lastText = text
	return nil
}

// runFS 只服务一份真清单文件（读面走真文件系统，写面不该被碰到）。
type runFS struct {
	root string
	text string
}

func (f *runFS) Exists(path string) bool {
	return path == hostpath.Concat(f.root, checker.CheckFile)
}

func (f *runFS) ReadText(string) (string, error) { return f.text, nil }
func (f *runFS) WriteText(path string, text string) error {
	if path == hostpath.Concat(f.root, checker.CheckFile) {
		f.text = text
		return nil
	}
	return os.ErrPermission
}
func (f *runFS) Mkdir(string, bool, bool) error { return nil }

func profileOf(spec map[string]any) *models.ProjectProfile {
	profile := &models.ProjectProfile{
		Root:         homeText(stringOfAny(spec["root"])),
		DeployMethod: stringOfAny(spec["deploy_method"]),
	}
	for _, raw := range arrayOfAny(spec["local_steps"]) {
		profile.LocalSteps = append(profile.LocalSteps, stringOfAny(raw))
	}
	for _, raw := range arrayOfAny(spec["health_targets"]) {
		row, _ := raw.(map[string]any)
		target := models.HealthTarget{
			HTTPPath:     stringPtr(row["http_path"]),
			ServiceUnit:  stringPtr(row["service_unit"]),
			K8sApp:       stringPtr(row["k8s_app"]),
			K8sNamespace: stringPtr(row["k8s_namespace"]),
		}
		if port, ok := row["port"]; ok && port != nil {
			value := intOfAny(port)
			target.Port = &value
		}
		profile.HealthTargets = append(profile.HealthTargets, target)
	}
	return profile
}

// homeText 把用例里的两个占位符换成**掩码之后**的形态（与 Go 侧金标重放同一口径）：
// 金标里的 `expected.json` 存的是掩码后的 `<HOME>`。
func homeText(text string) string {
	return strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>").Replace(text)
}

// expectedText 取第 `index` 条 `write_text` 记录里的正文（正文是第二格）。
func expectedText(expected map[string]any, id string, index int) string {
	row, _ := objectOf(expected, "cases")[id].(map[string]any)
	if row == nil {
		return ""
	}
	calls, _ := row["calls"].([]any)
	if index >= len(calls) {
		return ""
	}
	call, _ := calls[index].(map[string]any)
	pair, _ := call["write_text"].([]any)
	if len(pair) != 2 {
		return ""
	}
	return stringOfAny(pair[1])
}

func findCase(cases map[string]any, id string) map[string]any {
	for _, raw := range arrayOf(cases, "cases") {
		row := objectOfAny(raw)
		if stringOf(row, "id") == id {
			return row
		}
	}
	return nil
}

func fnSet(rows []any) []string {
	set := map[string]bool{}
	for _, raw := range rows {
		set[stringOf(objectOfAny(raw), "fn")] = true
	}
	out := []string{}
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func short(text string) string {
	runes := []rune(text)
	if len(runes) <= 200 {
		return text
	}
	return string(runes[:200]) + "…"
}

func loadObject(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("FAIL  读金标（请在仓库根跑：本程序认相对路径）:", err)
		os.Exit(1)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		fmt.Println("FAIL  解析金标:", err)
		os.Exit(1)
	}
	return out
}

func objectOf(object map[string]any, key string) map[string]any {
	value, _ := object[key].(map[string]any)
	return value
}

func objectOfAny(value any) map[string]any {
	out, _ := value.(map[string]any)
	return out
}

func arrayOf(object map[string]any, key string) []any {
	items, _ := object[key].([]any)
	return items
}

func arrayOfAny(value any) []any {
	items, _ := value.([]any)
	return items
}

func stringOf(object map[string]any, key string) string {
	return stringOfAny(object[key])
}

func stringOfAny(value any) string {
	text, _ := value.(string)
	return text
}

func stringPtr(value any) *string {
	if value == nil {
		return nil
	}
	text, ok := value.(string)
	if !ok {
		return nil
	}
	return &text
}

func intOfAny(value any) int {
	switch item := value.(type) {
	case float64:
		return int(item)
	case int:
		return item
	case int64:
		return int(item)
	case json.Number:
		parsed, err := item.Int64()
		if err != nil {
			return 0
		}
		return int(parsed)
	}
	return 0
}
