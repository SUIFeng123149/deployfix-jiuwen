// 命令：p223 —— P2 第二十三块（`internal/deps`：依赖编排 compose 生成 / 起停 / 端口递增）
// 的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（闸门在不在原语上、生成的字节形状在真机上是不是同一份、
// 起停计划在 Windows 上会不会被路径词法改样）—— 那部分只能在真机上验。
//
// 这个程序做八件事（**全程零子进程、零出网、零写用户目录、零起容器、零跑 docker**；
// 只用 `os.MkdirTemp` 造的临时目录，而且闸门关着时**连它都不写**）：
//
//	① 新包的生产装配真的接上了（`System()` 不 panic）：7 项逐项非 nil，且与
//	   `InjectionPointCount()` 对账；
//	② **闸门常量逐字节相同**（子进程那道挂十二处；端口探测那道**就是** `internal/verify` 的
//	   那一个）+ 本层新增的写闸门名非空且与另外两道不同；
//	③ **闸门关着时零外部调用**：用**真生产装配**（GateEnv 全空）跑一条会触发全部三个原语的
//	   场景，断言三个落痕哨兵恒 0，且措辞是"这一步没做"（点名环境变量）——
//	   **不是**"依赖栈启动失败: …"那个形状；
//	④ **生成 compose 的字节形状**与**已提交金标**逐条对账：从 `cases.json` 取输入、Go 生成、
//	   与 `expected.json` 的 `result.text` **逐字节**比较（含多实例端口递增与 16 类齐发）；
//	⑤ 同一批用例的**端口递增表**（宿主端口 → 容器端口 + 服务名）打印出来并逐条核对；
//	⑥ **起停计划**与已提交金标对账（compose argv / 超时 / 就绪行；样例根**按平台造**，
//	   §10.4 第 123 条）；
//	⑦ `service_block` 的 16 类依赖块与已提交金标逐条对账；
//	⑧ 已提交的 deps 金标里**没有这台机器的** home / 用户名 / 主机名，且 `<HOME>` 真的出现过
//	   （掩码自查，§10.4 第 124 条）。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/k8senv"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/reuse"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/services"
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

// sampleRoot 是"验收程序自己造的样例路径"（**必须按平台造** —— §10.4 第 123 条：
// `/proj` 在 Windows 上会被宿主路径词法写成 `\proj`，于是 compose 的 argv 就变样了）。
func sampleRoot() string {
	if runtime.GOOS == "windows" {
		return `C:\proj`
	}
	return "/proj"
}

// goldenOutPath 是金标里那个样例落点（用来做"平台替换"）。
const goldenOutPath = "/proj/deployfix-deps.yml"

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	base := filepath.Join(root, "src", "testdata", "golden", "deps")
	cases := loadObject(filepath.Join(base, "cases.json"))
	expected := loadObject(filepath.Join(base, "expected.json"))

	fmt.Printf("平台：%s/%s  样例根：%s\n", runtime.GOOS, runtime.GOARCH, sampleRoot())
	checkAssembly()
	checkGateConstants()
	checkGateClosedZeroTouch()
	checkComposeBytesAgainstGolden(cases, expected)
	checkPortIncrementTable(cases, expected)
	checkStartStopPlanAgainstGolden(cases, expected)
	checkServiceBlocksAgainstGolden(cases, expected)
	checkMasking(base, expected)
	checkConstantsAgainstGolden(cases, expected)

	fmt.Println()
	if len(failures) == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	os.Exit(1)
}

func loadObject(path string) *pyjson.Object {
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("FAIL  读金标（请在仓库根跑：acceptance/p223 认相对路径）:", err)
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
	defer func() {
		if recovered := recover(); recovered != nil {
			check("① 生产装配 System() 不 panic", false, fmt.Sprint(recovered))
		}
	}()
	system := deps.System(deps.SystemOptions{GateEnv: func(string) string { return "" }})
	points := []struct {
		name  string
		value any
	}{
		{"FS", system.FS}, {"Run", system.Run},
		{"ResolveCompose", system.ResolveCompose}, {"PortReachable", system.PortReachable},
		{"Sleep", system.Sleep}, {"Monotonic", system.Monotonic}, {"GateEnv", system.GateEnv},
	}
	missing := []string{}
	for _, point := range points {
		if point.value == nil {
			missing = append(missing, point.name)
		}
	}
	check("① 生产装配 7 项逐项非 nil（缺："+strings.Join(missing, "、")+"）",
		len(missing) == 0, "有注入点没接上")
	check(fmt.Sprintf("① 注入点个数自报 %d == 单测列的 %d 项",
		deps.InjectionPointCount(), len(points)),
		deps.InjectionPointCount() == len(points), "InjectionPointCount 与装配项数不一致")
}

// ── ② 闸门常量 ──────────────────────────────────────────────────────────────

func checkGateConstants() {
	pairs := []struct {
		what string
		got  string
		want string
	}{
		{"verify", deps.EnvAllowSubprocess, verify.EnvAllowSubprocess},
		{"selfcheck", deps.EnvAllowSubprocess, selfcheck.EnvAllowSubprocess},
		{"k8senv", deps.EnvAllowSubprocess, k8senv.EnvAllowSubprocess},
		{"compose", deps.EnvAllowSubprocess, compose.EnvAllowSubprocess},
		{"intake", deps.EnvAllowSubprocess, intake.EnvAllowSubprocess},
		{"reuse", deps.EnvAllowSubprocess, reuse.EnvAllowSubprocess},
		{"envfp", deps.EnvAllowSubprocess, envfingerprint.EnvAllowSubprocess},
		{"sandbox", deps.EnvAllowSubprocess, sandbox.EnvAllowSubprocess},
		{"tools", deps.EnvAllowSubprocess, tools.EnvAllowSubprocess},
		{"network=verify", deps.EnvAllowNetwork, verify.EnvAllowNetwork},
	}
	bad := []string{}
	for _, pair := range pairs {
		if pair.got != pair.want {
			bad = append(bad, pair.what)
		}
	}
	check("② 闸门常量逐字节相同（10 处比较；不一致："+strings.Join(bad, "、")+"）",
		len(bad) == 0, "闸门名漂了")
	check("② 本层新增的写闸门非空且与另外两道不同",
		deps.EnvAllowWrite != "" && deps.EnvAllowWrite != deps.EnvAllowSubprocess &&
			deps.EnvAllowWrite != deps.EnvAllowNetwork,
		fmt.Sprintf("写闸门=%q", deps.EnvAllowWrite))
}

// ── ③ 闸门关着时零外部调用 ──────────────────────────────────────────────────

func checkGateClosedZeroTouch() {
	deps.ResetSentinels()
	system := deps.System(deps.SystemOptions{GateEnv: func(string) string { return "" }})
	root, err := os.MkdirTemp("", "p223-accept-")
	if err != nil {
		check("③ 造临时目录", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(root) }()

	// 三个生产原语各自也要被闸住。
	_, runErr := system.Run([]string{"docker", "compose", "version"}, 20)
	reachable := system.PortReachable(6379, 2)
	writeErr := system.FS.WriteText(filepath.Join(root, deps.DepsFileName), "services: {}\n")
	mkdirErr := system.FS.MkdirAll(filepath.Join(root, "ops"))

	check("③ 子进程原语如实回错并点名闸门",
		runErr != nil && strings.Contains(runErr.Error(), deps.EnvAllowSubprocess),
		fmt.Sprintf("err=%v", runErr))
	check("③ 端口探测原语不发起连接", !reachable, "回了 true")
	check("③ 写盘原语如实回错并点名闸门",
		writeErr != nil && strings.Contains(writeErr.Error(), deps.EnvAllowWrite) &&
			mkdirErr != nil,
		fmt.Sprintf("writeErr=%v mkdirErr=%v", writeErr, mkdirErr))
	entries, _ := os.ReadDir(root)
	check("③ 写闸门关着时一个字节都没落盘", len(entries) == 0,
		fmt.Sprintf("临时目录里有 %d 个条目", len(entries)))

	ready, err := deps.EnsureDeps(system,
		[]deps.Dependency{{Kind: "redis", Port: 6379}, {Kind: "mysql", Port: 3306}}, root)
	joined := strings.Join(ready, "\n")
	check("③ EnsureDeps 没冒泡错误（闸门关着要如实回答，不是崩）", err == nil,
		fmt.Sprint(err))
	check("③ EnsureDeps 的措辞点名子进程闸门并说「未执行」",
		strings.Contains(joined, deps.EnvAllowSubprocess) && strings.Contains(joined, "未执行"),
		joined)
	check("③ EnsureDeps 没落进「启动失败 / 等待超时」的形状",
		!strings.Contains(joined, "依赖栈启动失败") && !strings.Contains(joined, "等待超时"),
		joined)
	entries, _ = os.ReadDir(root)
	check("③ EnsureDeps 在闸门关着时没生成 deployfix-deps.yml", len(entries) == 0,
		fmt.Sprintf("临时目录里有 %d 个条目", len(entries)))

	text, err := deps.DownDeps(system, root)
	check("③ DownDeps 对「没有 compose 文件」如实回答",
		err == nil && strings.Contains(text, deps.DepsFileName), fmt.Sprintf("%q err=%v", text, err))

	check("③ 落痕哨兵恒 0（进程 / 端口 / 写盘）",
		deps.ExternalCalls() == 0 && deps.NetworkCalls() == 0 && deps.WriteCalls() == 0,
		fmt.Sprintf("external=%d network=%d write=%d",
			deps.ExternalCalls(), deps.NetworkCalls(), deps.WriteCalls()))
}

// ── ④ 生成 compose 的字节形状与金标逐条对账 ─────────────────────────────────

func checkComposeBytesAgainstGolden(cases, expected *pyjson.Object) {
	ids := []string{"gen_empty", "gen_single_mysql", "gen_mysql_two_instances",
		"gen_mysql_three_instances", "gen_kafka_two_instances", "gen_all_sixteen",
		"gen_multi_port_services", "gen_tricky_strings", "gen_long_value_folding",
		"gen_quote_variants", "gen_unicode", "gen_out_in_subdir"}
	bad := []string{}
	for _, id := range ids {
		c := goldenCase(cases, id)
		want := goldenResult(expected, id)
		if c == nil || want == nil {
			bad = append(bad, id+"（金标缺失）")
			continue
		}
		fake := newFakeFS()
		text, err := deps.GenerateDepsCompose(fake.deps(), dependencyList(c, "deps"),
			golden.Str(c, "out"))
		if err != nil {
			bad = append(bad, id+"（报错: "+err.Error()+"）")
			continue
		}
		wantText := golden.Str(want, "text")
		if text != wantText {
			bad = append(bad, fmt.Sprintf("%s（%d 字节 != 金标 %d 字节）",
				id, len(text), len(wantText)))
		}
	}
	check(fmt.Sprintf("④ 生成 compose 的字节形状与已提交金标逐字节一致（%d 条用例）", len(ids)),
		len(bad) == 0, strings.Join(bad, "；"))
}

// ── ⑤ 端口递增表 ────────────────────────────────────────────────────────────

func checkPortIncrementTable(cases, expected *pyjson.Object) {
	ids := []string{"gen_mysql_three_instances", "gen_kafka_two_instances",
		"gen_multi_port_services", "gen_all_sixteen"}
	rows := []string{}
	bad := []string{}
	for _, id := range ids {
		c := goldenCase(cases, id)
		want := goldenResult(expected, id)
		if c == nil || want == nil {
			bad = append(bad, id+"（金标缺失）")
			continue
		}
		fake := newFakeFS()
		text, err := deps.GenerateDepsCompose(fake.deps(), dependencyList(c, "deps"),
			golden.Str(c, "out"))
		if err != nil {
			bad = append(bad, id+"（报错: "+err.Error()+"）")
			continue
		}
		order := golden.StrList(want, "service_order")
		got := portMappingTable(text)
		wantTable := portMappingTable(golden.Str(want, "text"))
		if strings.Join(got, "|") != strings.Join(wantTable, "|") {
			bad = append(bad, id)
		}
		rows = append(rows, fmt.Sprintf("    %-24s 服务序 %v；端口 %v", id, order, got))
	}
	check("⑤ 端口递增表与金标逐条一致（宿主端口 + 容器端口 + 服务名顺序）",
		len(bad) == 0, strings.Join(bad, "；"))
	for _, row := range rows {
		fmt.Println(row)
	}
}

// portMappingTable 从落盘的 compose 文本里抽"服务名 + 端口映射"表。
//
// 只认 `ports:` 下面**缩进 4** 的那些 `- 宿主:容器`（`healthcheck.test` 的 `- CMD` 在缩进 6，
// 不会被算进来 —— 探测命令里也有冒号，早先那版把它们当成端口了）。
func portMappingTable(text string) []string {
	out := []string{}
	current := ""
	inPorts := false
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "    ") && !strings.HasPrefix(line, "     "):
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "- ") {
				if inPorts && current != "" {
					out = append(out, current+"="+strings.TrimPrefix(trimmed, "- "))
				}
				continue
			}
			inPorts = trimmed == "ports:"
		case strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "    "):
			current = strings.TrimSuffix(strings.TrimSpace(line), ":")
			inPorts = false
		}
	}
	sort.Strings(out)
	return out
}

// ── ⑥ 起停计划与金标对账 ────────────────────────────────────────────────────

func checkStartStopPlanAgainstGolden(cases, expected *pyjson.Object) {
	ids := []string{"ed_no_deps", "ed_all_remote", "ed_ok_single", "ed_port_never_ready",
		"ed_up_failure", "ed_two_deps", "ed_mixed_local_remote", "ed_standalone_compose",
		"ed_up_stderr_truncated"}
	bad := []string{}
	rows := []string{}
	for _, id := range ids {
		c := goldenCase(cases, id)
		want := goldenResult(expected, id)
		if c == nil || want == nil {
			bad = append(bad, id+"（金标缺失）")
			continue
		}
		fake := newFakeFS()
		seedFake(fake, c)
		root := sampleRoot()
		ready, err := deps.EnsureDeps(fake.deps(), dependencyList(c, "deps"), root)
		if err != nil {
			bad = append(bad, id+"（报错: "+err.Error()+"）")
			continue
		}
		got := []string{}
		for _, line := range ready {
			got = append(got, line)
		}
		wantReady := golden.StrList(want, "ready")
		if strings.Join(got, "|") != strings.Join(wantReady, "|") {
			bad = append(bad, fmt.Sprintf("%s（就绪行 %v != 金标 %v）", id, got, wantReady))
			continue
		}
		// argv：把金标里那个 `/proj/...` 换成**平台形状**的样例落点再比。
		record := goldenRunRecord(expected, id)
		if record != nil {
			wantArgv := swapSample(golden.StrList(record, "run"))
			if strings.Join(wantArgv, " ") != strings.Join(fake.lastRunArgv, " ") {
				bad = append(bad, fmt.Sprintf("%s（argv %v != %v）", id, fake.lastRunArgv, wantArgv))
				continue
			}
			if wantTimeout := int(golden.Int(record, "timeout")); wantTimeout != fake.lastRunTimeout {
				bad = append(bad, fmt.Sprintf("%s（超时 %d != 金标 %d）", id,
					fake.lastRunTimeout, wantTimeout))
				continue
			}
			if fake.lastResolveArgv == nil {
				bad = append(bad, id+"（没走 resolve_compose）")
				continue
			}
			rows = append(rows, fmt.Sprintf("    %-24s %v  超时=%d", id, fake.lastRunArgv,
				fake.lastRunTimeout))
		} else {
			rows = append(rows, fmt.Sprintf("    %-24s （没有起子进程）→ %v", id, got))
		}
	}
	// 下线计划。
	for _, id := range []string{"dd_ok", "dd_failure", "dd_stderr_truncated"} {
		c := goldenCase(cases, id)
		want := goldenResult(expected, id)
		if c == nil || want == nil {
			bad = append(bad, id+"（金标缺失）")
			continue
		}
		fake := newFakeFS()
		seedFake(fake, c)
		text, err := deps.DownDeps(fake.deps(), sampleRoot())
		if err != nil {
			bad = append(bad, id+"（报错: "+err.Error()+"）")
			continue
		}
		if text != golden.Str(want, "text") {
			bad = append(bad, fmt.Sprintf("%s（%q != 金标 %q）", id, text, golden.Str(want, "text")))
			continue
		}
		record := goldenRunRecord(expected, id)
		if record != nil {
			wantArgv := swapSample(golden.StrList(record, "run"))
			if strings.Join(wantArgv, " ") != strings.Join(fake.lastRunArgv, " ") {
				bad = append(bad, fmt.Sprintf("%s（argv %v != %v）", id, fake.lastRunArgv, wantArgv))
				continue
			}
		}
		rows = append(rows, fmt.Sprintf("    %-24s %v  → %s", id, fake.lastRunArgv, text))
	}
	check("⑥ 起停计划（argv + 超时 + 就绪行 + 下线文案）与已提交金标逐条一致",
		len(bad) == 0, strings.Join(bad, "；"))
	for _, row := range rows {
		fmt.Println(row)
	}
}

// ── ⑦ 16 类依赖块与金标对账 ─────────────────────────────────────────────────

func checkServiceBlocksAgainstGolden(cases, expected *pyjson.Object) {
	kinds := deps.DepKinds
	bad := []string{}
	seen := map[string]bool{}
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		if c == nil || golden.Str(c, "fn") != "service_block" {
			continue
		}
		id := golden.Str(c, "id")
		seen[golden.Str(c, "kind")] = true
		want := goldenResult(expected, id)
		if want == nil {
			bad = append(bad, id+"（金标缺失）")
			continue
		}
		var hostBase *int
		if golden.Has(c, "host_base") && golden.Value(c, "host_base") != nil {
			value := int(golden.Int(c, "host_base"))
			hostBase = &value
		}
		name := golden.Str(c, "kind")
		if golden.Has(c, "service_name") {
			name = golden.Str(c, "service_name")
		}
		block, err := deps.ServiceBlock(golden.Str(c, "kind"),
			dependencyOf(golden.Obj(golden.Value(c, "dep"))), name, hostBase)
		if err != nil {
			// 金标里那两条是 `<EXC>`（未捕获异常的对位），由下面单独钉。
			if golden.Has(want, "error") {
				continue
			}
			bad = append(bad, id+"（报错: "+err.Error()+"）")
			continue
		}
		if pyjson.CanonicalString(block) != pyjson.CanonicalString(golden.Value(want, "block")) {
			bad = append(bad, id)
		}
	}
	missing := []string{}
	for _, kind := range kinds {
		if !seen[kind] {
			missing = append(missing, kind)
		}
	}
	check(fmt.Sprintf("⑦ service_block 的 %d 类依赖块与已提交金标逐条一致（缺：%s）",
		len(kinds), strings.Join(missing, "、")),
		len(bad) == 0 && len(missing) == 0, strings.Join(bad, "；"))
	// 两条"未捕获异常"的对位：响亮报错，不返回空壳块。
	if _, err := deps.ServiceBlock("nope", deps.Dependency{Kind: "nope"}, "nope", nil); err == nil {
		check("⑦ 未知依赖类型响亮报错", false, "没有报错")
	} else {
		check("⑦ 未知依赖类型响亮报错并点名 kind", strings.Contains(err.Error(), "nope"),
			err.Error())
	}
	if _, err := deps.ServiceBlock("nginx", deps.Dependency{Kind: "nginx"}, "nginx", nil); err == nil {
		check("⑦ dep=False 组件响亮报错", false, "没有报错")
	} else {
		check("⑦ dep=False 组件响亮报错并点名 kind（不返回空壳块）",
			strings.Contains(err.Error(), "nginx"), err.Error())
	}
	// 镜像与端口来自 `internal/services`（单一事实来源）。
	drifted := []string{}
	for _, kind := range kinds {
		spec := services.ServiceSpecFor(kind)
		block, err := deps.ServiceBlock(kind, deps.Dependency{Kind: kind}, kind, nil)
		if err != nil || spec == nil {
			drifted = append(drifted, kind)
			continue
		}
		image, _ := block.Get("image")
		if image != spec.Image {
			drifted = append(drifted, kind)
		}
	}
	check("⑦ 镜像来自 services 注册表（与脚手架同一份事实来源）", len(drifted) == 0,
		strings.Join(drifted, "、"))
}

// ── ⑧ 掩码自查 + 常量表 ─────────────────────────────────────────────────────

func checkMasking(base string, expected *pyjson.Object) {
	raw, err := os.ReadFile(filepath.Join(base, "expected.json"))
	if err != nil {
		check("⑧ 读金标原文", false, err.Error())
		return
	}
	text := string(raw)
	sensitive := []string{}
	if home, err := os.UserHomeDir(); err == nil && len(home) >= 3 {
		sensitive = append(sensitive, home)
	}
	for _, item := range []string{os.Getenv("USERNAME"), os.Getenv("USER"), os.Getenv("COMPUTERNAME"),
		os.Getenv("HOSTNAME")} {
		if len(item) >= 3 {
			sensitive = append(sensitive, item)
		}
	}
	leaked := []string{}
	for _, needle := range sensitive {
		if strings.Contains(text, needle) {
			leaked = append(leaked, fmt.Sprintf("<%d 字符>", len(needle)))
		}
	}
	check("⑧ 已提交金标里没有这台机器的 home / 用户名 / 主机名（掩码自查）", len(leaked) == 0,
		strings.Join(leaked, "、"))
	check("⑧ 金标里 <HOME> 真的出现过（掩码被真值喂过）", strings.Contains(text, "<HOME>"),
		"没有 <HOME>")
	_ = expected
}

func checkConstantsAgainstGolden(cases, expected *pyjson.Object) {
	want := goldenResult(expected, "constants")
	if want == nil {
		check("⑧ 常量表与金标一致", false, "金标里没有 constants")
		return
	}
	got := deps.Constants()
	if pyjson.CanonicalString(got) != pyjson.CanonicalString(want) {
		check("⑧ 常量表（DEP_KINDS / JDBC_KIND / _URL_PORTS / LOCAL_SUBDIRS / DEP_KEYS）与金标一致",
			false, "不一致")
		return
	}
	check("⑧ 常量表与金标一致", true, "")
	// 顺序也是契约（`CanonicalString` 会抹平键序 → 单独核一遍数组长度与首项）。
	kinds, _ := got.Get("DEP_KINDS")
	items, _ := kinds.([]any)
	check(fmt.Sprintf("⑧ DEP_KINDS 有 %d 类（16 类依赖）", len(items)), len(items) == 16,
		strconv.Itoa(len(items)))
	_ = cases
}

// ── 假件（**不读真盘、不写真盘、不起进程**）──────────────────────────────────

type fakeFS struct {
	files   map[string]string
	dirs    map[string]bool
	ports   map[string][]bool
	portHit map[string]int
	runs    map[string]fakeRun
	runFail bool

	lastRunArgv     []string
	lastRunTimeout  int
	lastResolveArgv []string
	resolve         []string
	clock           float64
}

type fakeRun struct {
	code   int
	stderr string
}

func newFakeFS() *fakeFS {
	return &fakeFS{files: map[string]string{}, dirs: map[string]bool{},
		ports: map[string][]bool{}, portHit: map[string]int{}, runs: map[string]fakeRun{}}
}

func (f *fakeFS) Rglob(string, string) []string { return nil }
func (f *fakeFS) IsFile(path string) bool {
	_, present := f.files[path]
	return present
}
func (f *fakeFS) IsDir(path string) bool { return f.dirs[path] }
func (f *fakeFS) Exists(path string) bool {
	_, present := f.files[path]
	return present || f.dirs[path]
}
func (f *fakeFS) ReadText(path string) (string, error) {
	text, present := f.files[path]
	if !present {
		return "", os.ErrNotExist
	}
	return text, nil
}
func (f *fakeFS) WriteText(path string, text string) error {
	f.files[path] = text
	return nil
}
func (f *fakeFS) MkdirAll(path string) error { f.dirs[path] = true; return nil }

func (f *fakeFS) deps() deps.Deps {
	resolve := f.resolve
	if len(resolve) == 0 {
		resolve = []string{"docker", "compose"}
	}
	return deps.Deps{
		FS: f,
		Run: func(argv []string, timeoutSeconds int) (*deps.RunResult, error) {
			f.lastRunArgv = append([]string{}, argv...)
			f.lastRunTimeout = timeoutSeconds
			if f.runFail {
				return nil, os.ErrPermission
			}
			key := strings.Join(argv, " ")
			spec, present := f.runs[key]
			if !present {
				return &deps.RunResult{Code: 0}, nil
			}
			return &deps.RunResult{Code: spec.code, Stderr: spec.stderr}, nil
		},
		ResolveCompose: func() []string {
			f.lastResolveArgv = append([]string{}, resolve...)
			return append([]string{}, resolve...)
		},
		PortReachable: func(port int, timeoutSeconds float64) bool {
			key := strconv.Itoa(port)
			sequence := f.ports[key]
			if len(sequence) == 0 {
				sequence = []bool{false}
			}
			index := f.portHit[key]
			f.portHit[key] = index + 1
			if index >= len(sequence) {
				index = len(sequence) - 1
			}
			return sequence[index]
		},
		Sleep:     func(seconds float64) { f.clock += seconds },
		Monotonic: func() float64 { return f.clock },
		GateEnv:   func(string) string { return "1" },
	}
}

// seedFake 按金标用例声明喂假件（只喂"起停计划"用得到的那几样）。
//
// **样例路径按平台造**（§10.4 第 123 条）：金标里写的是 `/proj/...`，而 Windows 上
// `ComposePathFor("C:\\proj")` 给的是 `C:\proj\deployfix-deps.yml` ——
// 同一个"验收程序自己造的样例路径"没跟着平台走，`runs` 就查不中（假红）。
func seedFake(f *fakeFS, c *pyjson.Object) {
	if fsTable := golden.Obj(golden.Value(c, "fs")); fsTable != nil {
		if files := golden.Obj(golden.Value(fsTable, "files")); files != nil {
			for _, field := range files.Fields() {
				f.files[swapSampleText(field.Key)] = stringValue(field.Value)
			}
		}
		for _, raw := range golden.Arr(fsTable, "dirs") {
			f.dirs[swapSampleText(stringValue(raw))] = true
		}
	}
	if values := golden.StrList(c, "resolve"); len(values) > 0 {
		f.resolve = values
	}
	if table := golden.Obj(golden.Value(c, "runs")); table != nil {
		for _, field := range table.Fields() {
			row := golden.Obj(field.Value)
			f.runs[swapSampleText(field.Key)] = fakeRun{code: int(golden.Int(row, "rc")),
				stderr: golden.Str(row, "stderr")}
		}
	}
	for _, raw := range golden.Arr(c, "run_raise") {
		_ = raw
		f.runFail = true
	}
	if table := golden.Obj(golden.Value(c, "ports")); table != nil {
		for _, field := range table.Fields() {
			sequence := []bool{}
			for _, raw := range golden.Arr(pyjson.NewObjectFrom(pyjson.F("v", field.Value)), "v") {
				value, _ := raw.(bool)
				sequence = append(sequence, value)
			}
			f.ports[field.Key] = sequence
		}
	}
}

// swapSampleText 把金标里的样例根 `/proj` 换成**平台形状**的那一个。
func swapSampleText(text string) string {
	out := strings.ReplaceAll(text, goldenOutPath, deps.ComposePathFor(sampleRoot()))
	return strings.ReplaceAll(out, "/proj", sampleRoot())
}

func stringValue(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// ── 金标取值助手 ────────────────────────────────────────────────────────────

func goldenCase(cases *pyjson.Object, id string) *pyjson.Object {
	for _, raw := range golden.Arr(cases, "cases") {
		row := golden.Obj(raw)
		if row != nil && golden.Str(row, "id") == id {
			return row
		}
	}
	return nil
}

// goldenResult 是 `expected.json.cases[id].result`。
func goldenResult(expected *pyjson.Object, id string) *pyjson.Object {
	row := goldenRow(expected, id)
	if row == nil {
		return nil
	}
	return golden.Obj(golden.Value(row, "result"))
}

// goldenRow 是 `expected.json.cases[id]`（含 `result` 与 `calls`）。
func goldenRow(expected *pyjson.Object, id string) *pyjson.Object {
	cases := golden.Obj(golden.Value(expected, "cases"))
	if cases == nil {
		return nil
	}
	return golden.Obj(golden.Value(cases, id))
}

// goldenRunRecord 从金标用例的 `calls` 里取那条 `run` 记录（没有 → nil）。
func goldenRunRecord(expected *pyjson.Object, id string) *pyjson.Object {
	row := goldenRow(expected, id)
	if row == nil {
		return nil
	}
	for _, raw := range golden.Arr(row, "calls") {
		call := golden.Obj(raw)
		if call != nil && golden.Has(call, "run") {
			return call
		}
	}
	return nil
}

// swapSample 把金标里那个 `/proj/...` 换成**平台形状**的样例落点（§10.4 第 123 条）。
func swapSample(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, strings.ReplaceAll(item, goldenOutPath, deps.ComposePathFor(sampleRoot())))
	}
	return out
}

func dependencyOf(row *pyjson.Object) deps.Dependency {
	if row == nil {
		return deps.Dependency{}
	}
	return deps.Dependency{
		Kind: golden.Str(row, "kind"), Port: int(golden.Int(row, "port")),
		Database: golden.Str(row, "database"), User: golden.Str(row, "user"),
		Password: golden.Str(row, "password"), Version: golden.Str(row, "version"),
		Source: golden.Str(row, "source"), Host: golden.Str(row, "host"),
	}
}

func dependencyList(c *pyjson.Object, key string) []deps.Dependency {
	out := []deps.Dependency{}
	for _, raw := range golden.Arr(c, key) {
		out = append(out, dependencyOf(golden.Obj(raw)))
	}
	return out
}
