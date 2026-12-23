// 命令：58 —— 第十一批 F 轨（CLI 侧会话装配 + 会话报告/回放渲染）的**真机验收**。
//
// 这一轨补的是"用户敲 `deployfix diagnose/up/ask/resume/report/replay` 之后那条路"里
// **判据层与 CLI 接线层之间**的那一段：
//
//	internal/agent/session.go        会话 id / 目录布局 / 续诊加载 / 收尾回收 / `ask` 进门
//	internal/ui/sessionreport.go     `report` 的会话报告文档（+ `_tokens_text` / `_patch_diff_summary`）
//	testdata/golden/{session,uireport}/  两个**新开**的金标域（`session` 25 例 / `uireport` 35 例）
//
// 金标能冻住"判据"，但**冻不住装配**：7 个会话注入点到底接没接上、闸门关着时到底有没有
// **真**碰盘、有没有偷偷新增一道闸门、已提交金标里有没有这台机器的 home/用户名/主机名、
// 报告与回放的**逐行输出**到底对不对 —— 那部分只能在真机上验。
//
// 必须在**仓库根**跑（下面用到的路径都是相对的：`testdata/golden/{session,uireport,ui}/…`、
// `internal/**`）。两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/round_batch11/F/build_58.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\round_batch11\F\accept_58.ps1
//
// 通过判据：最后一行 `ACCEPT_RESULT=PASS` 且退出码 0。
//
// # 纪律（§10.4 第 55 条）
//
// **零出网、零真子进程**；真写盘只有一处 —— ②.2 在 `os.MkdirTemp` 出来的临时目录里
// **真建一次会话目录**再删掉（"闸门开着时目录真的建出来"这条判据必须真跑一次，
// 否则它只是在读代码）；其余全是内存里的假件 + 只读金标。
// 所有闸门默认关（`GateEnv` 恒空），落痕哨兵每一档前后都判零。
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/gc"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/ui"
	"deployfix/src/internal/web"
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
	fmt.Printf("平台：%s/%s  仓库根：%s\n", runtime.GOOS, runtime.GOARCH, root)

	checkAssembly()
	checkGates(root)
	checkGolden(root)
	checkMasking(root)
	checkRendering(root)

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	os.Exit(1)
}

// ── ① 生产装配 ──────────────────────────────────────────────────────────────

func checkAssembly() {
	closed := agent.SessionSystem(agent.SessionOptions{GateEnv: func(string) string { return "" }})

	// ①.1 `reflect` 现算注入点 == 包自报（"加了钩子忘了改那个数"当场红）。
	names := funcFieldNames(reflect.TypeOf(agent.SessionDeps{}))
	check(fmt.Sprintf("①.1 reflect 现算会话注入点（%d）== SessionInjectionPointCount（%d）",
		len(names), agent.SessionInjectionPointCount()),
		len(names) == agent.SessionInjectionPointCount() && agent.SessionInjectionPointCount() == 7,
		"实际 "+strconv.Itoa(len(names))+"："+strings.Join(names, "、"))

	// ①.2 逐项非 nil（**直接判字段**，不许 any 中转 —— 装箱后 `== nil` 恒假）。
	missing := []string{}
	if closed.UUID == nil {
		missing = append(missing, "UUID")
	}
	if closed.MkdirAll == nil {
		missing = append(missing, "MkdirAll")
	}
	if closed.OpenStore == nil {
		missing = append(missing, "OpenStore")
	}
	if closed.WriteBGPIDs == nil {
		missing = append(missing, "WriteBGPIDs")
	}
	if closed.PruneSessions == nil {
		missing = append(missing, "PruneSessions")
	}
	if closed.Stat == nil {
		missing = append(missing, "Stat")
	}
	if closed.GateEnv == nil {
		missing = append(missing, "GateEnv")
	}
	check("①.2 生产装配逐项非 nil", len(missing) == 0, "缺："+strings.Join(missing, "、"))

	// ①.3 逐项 drop → 必须 panic 且**点名那一个**（用 reflect 逐个字段现算，不手抄表）。
	unnamed := []string{}
	for index := 0; index < reflect.TypeOf(agent.SessionDeps{}).NumField(); index++ {
		broken := closed
		field := reflect.ValueOf(&broken).Elem().Field(index)
		if field.Kind() != reflect.Func {
			continue
		}
		field.Set(reflect.Zero(field.Type()))
		name := reflect.TypeOf(agent.SessionDeps{}).Field(index).Name
		func() {
			defer func() {
				recovered := recover()
				if recovered == nil {
					unnamed = append(unnamed, name+"（没 panic）")
					return
				}
				message := fmt.Sprint(recovered)
				if !strings.Contains(message, name) {
					unnamed = append(unnamed, name+"（panic 没点名）")
				}
			}()
			broken.Require()
		}()
	}
	check("①.3 逐项 drop 必须 panic 且点名", len(unnamed) == 0, strings.Join(unnamed, "、"))

	// ①.4 会话装配自检（与 `session_assembly_test.go` 同一份清单）。
	check("①.4 agent.SessionSmoke()", agent.SessionSmoke() == nil, "见上一条")

	// ①.5 `internal/ui` 的注入面**没被动**（本轨只往里加纯函数：没有新原语 ⇒ 不改它）。
	check(fmt.Sprintf("①.5 internal/ui 注入点仍是 %d（本轨不新增原语）", ui.InjectionPointCount),
		ui.InjectionPointCount == 5, strconv.Itoa(ui.InjectionPointCount))

	// ①.6 Agent 主循环那张表也没被动（19 个）。
	check("①.6 agent.InjectionPointCount() 仍是 19（本轨不动主循环）",
		agent.InjectionPointCount() == 19, strconv.Itoa(agent.InjectionPointCount()))
}

func funcFieldNames(typ reflect.Type) []string {
	out := []string{}
	for index := 0; index < typ.NumField(); index++ {
		if typ.Field(index).Type.Kind() == reflect.Func {
			out = append(out, typ.Field(index).Name)
		}
	}
	return out
}

// ── ② 闸门 ──────────────────────────────────────────────────────────────────

func checkGates(root string) {
	// ②.1 闸门全关：一次都不碰盘、措辞是"这一步没做"（点名环境变量）。
	home, err := os.MkdirTemp("", "df-acc58-")
	if err != nil {
		check("②.1 闸门全关时零落痕", false, "临时目录建不出来："+err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(home) }()
	closed := agent.SessionSystem(agent.SessionOptions{GateEnv: func(string) string { return "" }})
	agent.ResetSentinels()
	_, startErr := agent.StartSession(closed, home, "")
	_, _, writes := agent.ProbeWriteSentinels()
	dirs := listDirs(filepath.Join(home, "sessions"))
	check("②.1 闸门全关：回 GatesClosedError + 点名写闸门 + 写哨兵 0 + 目录没被建",
		startErr != nil && strings.Contains(startErr.Error(), agent.EnvAllowWrite) &&
			writes == 0 && len(dirs) == 0,
		fmt.Sprintf("err=%v writes=%d dirs=%v", startErr, writes, dirs))

	// ②.2 闸门开着：目录**真的**建出来（独立复核 `os.Stat`）。
	open := agent.SessionSystem(agent.SessionOptions{
		GateEnv: func(name string) string {
			if name == agent.EnvAllowWrite {
				return "1"
			}
			return ""
		},
	})
	boot, openErr := agent.StartSession(open, home, "")
	info, statErr := os.Stat(boot.Dir)
	check("②.2 闸门开着：会话目录真的建出来（独立复核 os.Stat）",
		openErr == nil && statErr == nil && info.IsDir() &&
			filepath.Base(boot.Dir) == boot.ID && strings.HasPrefix(boot.ID, agent.SessionIDPrefix),
		fmt.Sprintf("err=%v stat=%v dir=%q", openErr, statErr, boot.Dir))

	// ②.3 **本轨不许新增闸门名**：新文件里出现的 `DEPLOYFIX_*` 必须都在既有闸门名册里。
	known := collectGateNames(root)
	check("②.3 全树闸门名册收得到（>20 个）", len(known) > 20, strconv.Itoa(len(known)))
	newNames := []string{}
	for _, rel := range []string{
		filepath.Join("src", "internal", "agent", "session.go"),
		filepath.Join("src", "internal", "ui", "sessionreport.go"),
	} {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			newNames = append(newNames, rel+"（读不到）")
			continue
		}
		for _, name := range gateNameRe.FindAllString(string(data), -1) {
			if !known[name] {
				newNames = append(newNames, rel+" → "+name)
			}
		}
	}
	check("②.3 本轨两个新文件里没有新闸门名（复用 EnvAllowWrite）",
		len(newNames) == 0, strings.Join(newNames, "、"))

	// ②.4 `internal/ui` 的新文件里 `DEPLOYFIX_` 字面量 0 处（本层没有原语 ⇒ 没有闸门）。
	uiData, err := os.ReadFile(filepath.Join(root, "src", "internal", "ui", "sessionreport.go"))
	uiHits := gateNameRe.FindAllString(string(uiData), -1)
	check("②.4 internal/ui/sessionreport.go 里 DEPLOYFIX_ 字面量 0 处",
		err == nil && len(uiHits) == 0, fmt.Sprint(uiHits))
}

var gateNameRe = regexp.MustCompile(`DEPLOYFIX_[A-Z0-9_]+`)

// collectGateNames 扫全树（`internal/**` 的 .go）收出既有闸门名册。
func collectGateNames(root string) map[string]bool {
	out := map[string]bool{}
	_ = filepath.WalkDir(filepath.Join(root, "src", "internal"), func(path string, entry os.DirEntry,
		err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		for _, name := range gateNameRe.FindAllString(string(data), -1) {
			out[name] = true
		}
		return nil
	})
	return out
}

func listDirs(path string) []string {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil
	}
	out := []string{}
	for _, entry := range entries {
		out = append(out, entry.Name())
	}
	sort.Strings(out)
	return out
}

// ── ③ 金标对账 ──────────────────────────────────────────────────────────────

func checkGolden(root string) {
	sessionCases, sessionExpected := loadDomain(root, "session")
	reportCases, reportExpected := loadDomain(root, "uireport")

	// ③.1 条数 + cases↔expected 逐条配对（少一条 / 多一条都红）。
	check("③.1 session 域 25 例、cases↔expected 逐条配对",
		len(sessionCases) == 25 && sameIDs(sessionCases, sessionExpected),
		fmt.Sprintf("cases=%d expected=%d", len(sessionCases), len(sessionExpected)))
	check("③.1 uireport 域 35 例、cases↔expected 逐条配对",
		len(reportCases) == 35 && sameIDs(reportCases, reportExpected),
		fmt.Sprintf("cases=%d expected=%d", len(reportCases), len(reportExpected)))

	// ③.2 session 域：逐条用 Go 复算 `result` 并逐字节比（**红了要说清红在哪一格**）。
	bad := []string{}
	for id, want := range sessionExpected {
		caseObj, ok := sessionCases[id]
		if !ok {
			bad = append(bad, id+"（cases 里没有）")
			continue
		}
		got := sessionResult(caseObj)
		normalized, _ := normalizeHomePaths(want)
		if diff := firstValueDiff("", normalized, got); diff != "" {
			bad = append(bad, id+" → "+diff)
		}
	}
	check(fmt.Sprintf("③.2 session 域逐条复算（%d 条）", len(sessionCases)),
		len(bad) == 0, "不一致：\n    "+strings.Join(bad, "\n    "))

	// ③.3 uireport 域：逐条复算 `result`（与 ③.2 **同一条口径**，两半一起覆盖）。
	bad = []string{}
	for id, want := range reportExpected {
		caseObj, ok := reportCases[id]
		if !ok {
			bad = append(bad, id+"（cases 里没有）")
			continue
		}
		got := reportResult(caseObj)
		normalized, _ := normalizeHomePaths(want)
		if diff := firstValueDiff("", normalized, got); diff != "" {
			bad = append(bad, id+" → "+diff)
		}
	}
	check(fmt.Sprintf("③.3 uireport 域逐条复算（%d 条）", len(reportCases)),
		len(bad) == 0, "不一致："+strings.Join(bad, "、"))

	// ③.4 **两侧同形**（防漂移）：会话目录布局只允许一份语义 ——
	// `internal/web` 的 `Workers` 三个访问器与 `internal/agent` 的三个函数必须逐字节相同。
	home := "/srv/acc58-home"
	workers := web.NewWorkers(home)
	same := agent.SessionsDirOf(home) == workers.SessionsDir() &&
		agent.SessionDirOf(home, "s0123456789") == workers.SessionDir("s0123456789") &&
		agent.SessionDBOf(home) == workers.DBPath()
	check("③.4 agent 的目录布局 == web.Workers 的三个访问器（两处实现必须同形）", same,
		fmt.Sprintf("agent=%q/%q/%q web=%q/%q/%q", agent.SessionsDirOf(home),
			agent.SessionDirOf(home, "s0123456789"), agent.SessionDBOf(home),
			workers.SessionsDir(), workers.SessionDir("s0123456789"), workers.DBPath()))

	// ③.5 **同一条起会话路径**：CLI 侧交给 `web` 的会话 id 会被逐字用上（不另生成一个）。
	workers.Runner = func(*web.LiveSession) *pyjson.Object { return pyjson.NewObject() }
	worker, err := workers.SpawnAgentWorker("s0123456789", "/srv/demo", "")
	check("③.5 web.SpawnAgentWorker 逐字用调用方给的会话 id（CLI 与 Web 同一条路）",
		err == nil && worker != nil && worker.SessionID() == "s0123456789",
		fmt.Sprintf("err=%v", err))

	// ③.6 会话 id 形状：`s` + 10 位十六进制（`uuid4().hex[:10]`）。
	shape := regexp.MustCompile(`^s[0-9a-f]{10}$`)
	check("③.6 会话 id 形状 s+10hex",
		agent.NewSessionID("0123456789abcdef0123456789abcdef") == "s0123456789" &&
			shape.MatchString(agent.NewSessionID("aabbccddeeff00112233445566778899")) &&
			agent.NewSessionID("abc") == "sabc",
		agent.NewSessionID("0123456789abcdef0123456789abcdef"))

	// ③.7 宿主路径归一的**登记表对账**（两个方向都要红；见 `hostPathFields` 的说明）。
	checkHostPathLedger(sessionExpected, reportExpected)
}

// checkHostPathLedger 把"归一动了哪几格"与登记表逐条对账。
//
//   - **POSIX**：归一必须**恒等**（金标就是 POSIX 形态）—— 有一条被动过就说明金标被
//     用 Windows 形态重新生成过（那会让 Linux 侧与 `regen --check` 一起红）；
//   - **Windows**：被改动的字段集合必须**恰好等于**登记表（少登记 = "改了却没登记"，
//     多登记/写错名 = "登记了却没改动" —— 两个方向都当场红）；
//   - 登记表里出现的用例必须在金标里存在（写错用例名也红）。
func checkHostPathLedger(expectedSets ...map[string]any) {
	platform := "POSIX"
	if filepath.Separator != '/' {
		platform = "Windows"
	}
	stale := []string{}
	leaked := []string{}
	ledger := []string{}
	for _, bucket := range expectedSets {
		for id, raw := range bucket {
			_, changed := normalizeHomePaths(raw)
			fields, registered := hostPathFields[id]
			if !registered {
				if len(changed) != 0 {
					leaked = append(leaked, id+" → "+strings.Join(changed, "、"))
				}
				continue
			}
			ledger = append(ledger, id)
			if filepath.Separator == '/' {
				if len(changed) != 0 {
					leaked = append(leaked, id+"（POSIX 上不该被改动）→ "+strings.Join(changed, "、"))
				}
				continue
			}
			if !sameStringSet(fields, changed) {
				stale = append(stale, fmt.Sprintf("%s：登记 %v / 实际改动 %v",
					id, fields, changed))
			}
		}
	}
	missing := []string{}
	for id := range hostPathFields {
		found := false
		for _, name := range ledger {
			if name == id {
				found = true
				break
			}
		}
		if !found {
			missing = append(missing, id)
		}
	}
	sort.Strings(leaked)
	sort.Strings(stale)
	sort.Strings(missing)
	detail := fmt.Sprintf("平台=%s 登记 %d 条", platform, len(hostPathFields))
	if len(leaked) > 0 {
		detail += "；**改了但没登记**：" + strings.Join(leaked, "、")
	}
	if len(stale) > 0 {
		detail += "；**登记与实际不符**：" + strings.Join(stale, "、")
	}
	if len(missing) > 0 {
		detail += "；**登记表里的用例不存在**：" + strings.Join(missing, "、")
	}
	check(fmt.Sprintf("③.7 宿主路径归一登记表对账（%s：只动 <HOME> token，且逐条登记）", platform),
		len(leaked) == 0 && len(stale) == 0 && len(missing) == 0 && len(hostPathFields) == 8,
		detail)
}

// loadDomain 读一个单组金标域（`cases` 数组 + `expected.cases` 映射）。
//
// ⚠ **不用 `golden.Load`**（教训 227）：它按 `runtime.Caller` 定位 `testdata/`，
// 交叉编译出来的 exe 换台机器就找不到；验收程序一律认**运行时相对路径**。
func loadDomain(root string, domain string) (map[string]*pyjson.Object, map[string]any) {
	cases := map[string]*pyjson.Object{}
	expected := map[string]any{}
	casesPath := filepath.Join(root, "src", "testdata", "golden", domain, "cases.json")
	expectedPath := filepath.Join(root, "src", "testdata", "golden", domain, "expected.json")
	casesObj := readJSON(casesPath)
	expectedObj := readJSON(expectedPath)
	if casesObj == nil || expectedObj == nil {
		return cases, expected
	}
	home := objStr(casesObj, "home")
	for _, raw := range objArr(casesObj, "cases") {
		item := objOf(raw)
		if item == nil {
			continue
		}
		out := pyjson.NewObject()
		for _, field := range item.Fields() {
			key := field.Key
			if expanded, ok := expandHome(field.Key, home).(string); ok {
				key = expanded
			}
			out.Set(key, expandHome(field.Value, home))
		}
		cases[objStr(out, "id")] = out
	}
	bucket := objOf(objValue(expectedObj, "cases"))
	if bucket == nil {
		return cases, expected
	}
	for _, field := range bucket.Fields() {
		row := objOf(field.Value)
		if row == nil {
			continue
		}
		expected[field.Key] = objValue(row, "result")
	}
	return cases, expected
}

func sameIDs(cases map[string]*pyjson.Object, expected map[string]any) bool {
	if len(cases) != len(expected) {
		return false
	}
	for id := range cases {
		if _, ok := expected[id]; !ok {
			return false
		}
	}
	return true
}

func readJSON(path string) *pyjson.Object {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	value, err := pyjson.Decode(data)
	if err != nil {
		return nil
	}
	return objOf(value)
}

// expandHome 是参考侧掩码的 Go 侧对位（`<LIVE_HOME>` / `<REAL_HOME>` / 本域 home → `<HOME>`），
// 顺带展开 `{"repeat": 单元, "times": n, "prefix": …, "suffix": …}` 那个长串约定。
func expandHome(value any, home string) any {
	switch item := value.(type) {
	case string:
		return maskHomeText(item, home)
	case *pyjson.Object:
		if text, ok := repeatText(item); ok {
			return maskHomeText(text, home)
		}
		out := pyjson.NewObject()
		for _, field := range item.Fields() {
			// **键也要展开**：假文件系统的键就是路径（`fs.files` 的键必须与
			// `agent.TranscriptPath(session_dir)` 算出来的那一份逐字节相同）。
			key := field.Key
			if expanded, ok := expandHome(field.Key, home).(string); ok {
				key = expanded
			}
			out.Set(key, expandHome(field.Value, home))
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, elem := range item {
			out = append(out, expandHome(elem, home))
		}
		return out
	default:
		return value
	}
}

// repeatText 复刻金标用例的长串约定（与各域 `regen.py` 的 `live_expand` 同一口径）。
func repeatText(obj *pyjson.Object) (string, bool) {
	if obj == nil {
		return "", false
	}
	if _, ok := obj.Get("repeat"); !ok {
		return "", false
	}
	unit := objStr(obj, "repeat")
	times := int(objInt(obj, "times"))
	prefix, suffix := "", ""
	if _, ok := obj.Get("prefix"); ok {
		prefix = objStr(obj, "prefix")
	}
	if _, ok := obj.Get("suffix"); ok {
		suffix = objStr(obj, "suffix")
	}
	return prefix + strings.Repeat(unit, times) + suffix, true
}

// expandHomeObj 是 `expandHome` 的对象档（就地展开一个对象）。
func expandHomeObj(obj *pyjson.Object, home string) *pyjson.Object {
	if expanded, ok := expandHome(obj, home).(*pyjson.Object); ok {
		return expanded
	}
	return pyjson.NewObject()
}

func maskHomeText(text string, home string) string {
	out := strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>").Replace(text)
	for _, needle := range []string{home, realHome()} {
		if needle != "" {
			out = strings.ReplaceAll(out, needle, "<HOME>")
		}
	}
	// 非 POSIX 宿主：参考侧写下的 `<HOME>/sessions/...` 在 Windows 上是 `\` 分隔。
	if filepath.Separator != '/' && strings.HasPrefix(out, "<HOME>") {
		out = strings.ReplaceAll(out, "/", string(filepath.Separator))
	}
	return out
}

func realHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// ── 跨平台比较口径：**逐条登记**的"宿主路径"归一（不是"忽略差异"）──────────────────
//
// 为什么需要：`expected.json` 由 `regen.py` 在 **Linux** 上生成 ⇒ 里面的路径是 POSIX 形态；
// 而产品（`agent.SessionDirOf` / `agent.TranscriptPath` / `ui.SessionReport` 回显的
// `project_root`）与**参考实现**（`pathlib.Path`）都按**宿主语义**给路径
// （`str(Path("/home/x") / "sessions")` 在 Windows 上是 `\home\x\sessions`）
// ⇒ 两侧在 Windows 上**只差分隔符**。这与 `acceptance/40::hostPath()` 是同一条先例
// （"复刻参考实现在当前平台上 `str(Path(posix))` 的结果 —— 只有分隔符那一处差别"）。
//
// **为什么逐条登记 + 只换 `<HOME>` 路径 token，而不是全局把 `/` 换成 `\`**：
// 报告正文与面板里本来就有**非路径**的 `/`（`deployfix kb case 查看`、`~/.deployfix/sessions/s1/`、
// markdown 表格分隔），全局替换会把它们一起改掉 —— 那才是把判据放宽成"两边都接受"。
// 这里的口径是：① 只动 **`<HOME>` 开头**的路径 token；② **改动了哪几格必须与登记表逐条相等**
// （少登记 → ③.7 红（"改了但没登记"）；多登记 → ③.7 也红（"登记了却没改动"））；
// ③ 归一之后的比较仍然是**逐字节**的（`firstValueDiff`），一个字都没放宽。
//
// **字段路径的口径**（与 `normalizeHomePathsAt` 的累加器逐字一致）：
// `a.b` = 对象的键；`a[]` = 列表的**每一个元素**（不带下标 —— 元素个数变了登记表不用改，
// 但"这一层是列表"必须写出来）；两层列表就是 `a[][]`（例：`write_bg_pids[][]` =
// `[[目录, [pid…]]]` 里**每一个**字符串元素）。
//
// POSIX 上这条归一必须**恒等**（金标就是 POSIX 形态）—— ③.7 会当场钉住这一点。
var hostPathFields = map[string][]string{
	// `diagnose` 三例：`session_dir` / `db_path` / `mkdir` / 收尾两条的目录实参。
	"diagnose_fresh": {"db_path", "mkdir[]", "prune_sessions[][]", "session_dir",
		"write_bg_pids[][]"},
	"diagnose_resume": {"db_path", "mkdir[]", "prune_sessions[][]", "session_dir",
		"write_bg_pids[][]"},
	"diagnose_bringup_mission": {"db_path", "mkdir[]", "prune_sessions[][]", "session_dir",
		"write_bg_pids[][]"},
	// `replay` 四例：轨迹路径与会话目录。
	"replay_missing_transcript":  {"transcript_path"},
	"replay_present_transcript":  {"replay.session_dir", "transcript_path"},
	"replay_trailing_slash_home": {"transcript_path"},
	"replay_real_home_masked":    {"transcript_path"},
	// `report` 一例：报告正文里的 `project_root` 回显（正文其余部分一个字都不许动）。
	"session_report_real_home_masked": {"markdown"},
}

// homePathTokenRe 认"`<HOME>` 开头、到空白 / 引号 / 反引号 / 竖线为止的那一段"—— 那就是路径 token。
// 正文里其它 `/`（文案、表格、`~/.deployfix/...`）**不进正则**，一个字都不动。
var homePathTokenRe = regexp.MustCompile("(<HOME>[^\\s`|\"'\\\\]*)")

// normalizeHomePaths 把值里 `<HOME>` 路径 token 的分隔符换成宿主形态；
// 返回（归一后的值, **真正被改动的字段路径集合**——登记表按它逐条对账）。
func normalizeHomePaths(value any) (any, []string) {
	changed := map[string]bool{}
	out := normalizeHomePathsAt(value, "", changed)
	names := make([]string, 0, len(changed))
	for name := range changed {
		names = append(names, name)
	}
	sort.Strings(names)
	return out, names
}

func normalizeHomePathsAt(value any, path string, changed map[string]bool) any {
	switch item := value.(type) {
	case string:
		// POSIX 上恒等（金标就是 POSIX 形态）；Windows 上只换 `<HOME>` token 里的分隔符。
		fixed := item
		if filepath.Separator != '/' {
			fixed = homePathTokenRe.ReplaceAllStringFunc(item, func(token string) string {
				return strings.ReplaceAll(token, "/", string(filepath.Separator))
			})
		}
		if fixed != item {
			changed[path] = true
		}
		return fixed
	case *pyjson.Object:
		out := pyjson.NewObject()
		for _, field := range item.Fields() {
			out.Set(field.Key, normalizeHomePathsAt(field.Value, joinField(path, field.Key), changed))
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, elem := range item {
			out = append(out, normalizeHomePathsAt(elem, path+"[]", changed))
		}
		return out
	default:
		return value
	}
}

func joinField(path string, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// sameStringSet 比两个字符串集合（顺序无关）。
func sameStringSet(left []string, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	seen := map[string]int{}
	for _, item := range left {
		seen[item]++
	}
	for _, item := range right {
		seen[item]--
	}
	for _, count := range seen {
		if count != 0 {
			return false
		}
	}
	return true
}

func canonical(value any) string { return pyjson.CanonicalString(value) }

// firstValueDiff 逐字段找**第一处**不同，并把"是哪一格、两侧各是什么"写出来。
//
// 为什么要有它：只报用例名的失败**说不出红的是什么**（"判据红了却不说红在哪"是这个仓库
// 反复记过的形状）—— 尤其跨平台差异，字段级的两侧原文才是可判读的证据。
func firstValueDiff(path string, want any, got any) string {
	switch wantTyped := want.(type) {
	case *pyjson.Object:
		gotObj, ok := got.(*pyjson.Object)
		if !ok {
			return fmt.Sprintf("字段 %s：参考是对象、Go 是 %T", fieldPath(path), got)
		}
		for _, field := range wantTyped.Fields() {
			other, present := gotObj.Get(field.Key)
			if !present {
				return fmt.Sprintf("字段 %s：Go 里没有这一格", fieldPath(path+"."+field.Key))
			}
			if diff := firstValueDiff(path+"."+field.Key, field.Value, other); diff != "" {
				return diff
			}
		}
		if gotObj.Len() != wantTyped.Len() {
			return fmt.Sprintf("字段 %s：键的个数不同（参考 %d / Go %d）",
				fieldPath(path), wantTyped.Len(), gotObj.Len())
		}
		return ""
	case []any:
		gotList, ok := got.([]any)
		if !ok {
			return fmt.Sprintf("字段 %s：参考是列表、Go 是 %T", fieldPath(path), got)
		}
		if len(gotList) != len(wantTyped) {
			return fmt.Sprintf("字段 %s：长度不同（参考 %d / Go %d）",
				fieldPath(path), len(wantTyped), len(gotList))
		}
		for index := range wantTyped {
			if diff := firstValueDiff(fmt.Sprintf("%s[%d]", path, index),
				wantTyped[index], gotList[index]); diff != "" {
				return diff
			}
		}
		return ""
	default:
		if canonical(want) != canonical(got) {
			return fmt.Sprintf("字段 %s 不同\n      参考: %s\n      Go  : %s", fieldPath(path),
				truncateRunes(canonical(want), 240), truncateRunes(canonical(got), 240))
		}
		return ""
	}
}

func fieldPath(path string) string {
	if path == "" {
		return "<顶层>"
	}
	return strings.TrimPrefix(path, ".")
}

func objOf(value any) *pyjson.Object {
	if obj, ok := value.(*pyjson.Object); ok {
		return obj
	}
	return nil
}

func objValue(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

func objStr(obj *pyjson.Object, key string) string {
	value := objValue(obj, key)
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func objBool(obj *pyjson.Object, key string) bool {
	value := objValue(obj, key)
	if flag, ok := value.(bool); ok {
		return flag
	}
	return false
}

func objInt(obj *pyjson.Object, key string) int64 {
	value := objValue(obj, key)
	switch typed := value.(type) {
	case interface{ Int64() (int64, error) }:
		if number, err := typed.Int64(); err == nil {
			return number
		}
	}
	return 0
}

func objArr(obj *pyjson.Object, key string) []any {
	if items, ok := objValue(obj, key).([]any); ok {
		return items
	}
	return nil
}

// ── ③ 的两个复算器（与 `session_golden_test.go` / `uireport_golden_test.go` 同一口径）──

func sessionResult(c *pyjson.Object) any {
	switch fn := objStr(c, "fn"); fn {
	case "constants":
		return agent.SessionConstants()
	case "session_id":
		return pyjson.NewObjectFrom(pyjson.F("id", agent.NewSessionID(objStr(c, "uuid_hex"))))
	case "replay_entry":
		sessionID := objStr(c, "session_id")
		dir := agent.SessionDirOf(appDirOf(c), sessionID)
		deps := agent.SessionDeps{Stat: func(string) (bool, bool) { return objBool(c, "transcript"), false }}
		out := pyjson.NewObject()
		lines := []any{}
		var replay, exit any
		if agent.TranscriptMissing(deps, dir) {
			lines = append(lines, agent.MissingTranscriptLine(sessionID))
			exit = 1
		} else {
			replay = pyjson.NewObjectFrom(pyjson.F("session_dir", dir), pyjson.F("fast", true))
		}
		out.Set("lines", lines)
		out.Set("exit", exit)
		out.Set("replay", replay)
		out.Set("transcript_path", agent.TranscriptPath(dir))
		return out
	case "resume":
		sessionID := objStr(c, "session_id")
		row := objOf(objValue(c, "row"))
		out := pyjson.NewObject()
		lines := []any{}
		var diagnose, exit any
		if row == nil {
			lines = append(lines, agent.MissingSessionLine(sessionID))
			exit = 1
		} else {
			line, err := agent.ResumeLine(sessionID, row)
			if err != nil {
				return pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
			}
			lines = append(lines, line)
			diagnose = pyjson.NewObjectFrom(
				pyjson.F("location", objStr(row, "project_root")),
				pyjson.F("yes", objBool(c, "yes")),
				pyjson.F("mission", ""),
				pyjson.F("resume_of_id", objStr(row, "id")),
				pyjson.F("resume_of_state", objStr(row, "state")))
		}
		out.Set("lines", lines)
		out.Set("exit", exit)
		out.Set("diagnose", diagnose)
		return out
	case "ask":
		location := objStr(c, "location")
		decision := intake.IntentDecision{
			Intent:        objStr(c, "intent"),
			Note:          objStr(c, "note"),
			Confidence:    objStr(c, "confidence"),
			DegradeReason: objStr(c, "degrade_reason"),
		}
		if location != "" {
			decision.Location = &location
		}
		entry := agent.AskEntryLines(decision, objStr(c, "project"),
			func(string) bool { return objBool(c, "looks_like") },
			objStr(c, "scaffold"), objStr(c, "prompt"))
		lines := make([]any, 0, len(entry.Lines))
		for _, line := range entry.Lines {
			lines = append(lines, line)
		}
		var exit any
		if entry.Stop {
			exit = 1
		}
		return pyjson.NewObjectFrom(
			pyjson.F("lines", lines), pyjson.F("stop", entry.Stop), pyjson.F("exit", exit),
			pyjson.F("location", entry.Location), pyjson.F("branch", entry.Branch),
			pyjson.F("mission", entry.Mission))
	case "diagnose":
		return sessionDiagnoseResult(c)
	}
	return pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
}

func appDirOf(c *pyjson.Object) string {
	if value := objStr(c, "app_dir"); value != "" {
		return value
	}
	return "<HOME>"
}

func sessionDiagnoseResult(c *pyjson.Object) any {
	row := objOf(objValue(c, "row"))
	resumeID := ""
	if row != nil {
		resumeID = objStr(row, "id")
	}
	created := []any{}
	wrote := []any{}
	pruned := []any{}
	deps := agent.SessionDeps{
		UUID:     func() string { return objStr(c, "uuid_hex") },
		MkdirAll: func(path string) error { created = append(created, path); return nil },
		OpenStore: func(string) (agent.SessionStore, error) {
			return acc58Store{record: row}, nil
		},
		WriteBGPIDs: func(sessionDir string, pids []int) {
			wrote = append(wrote, []any{sessionDir, intsToAny(pids)})
		},
		PruneSessions: func(_ gc.SessionLister, sessionsDir string, keep, maxAgeDays int,
			_ time.Time) []string {
			pruned = append(pruned, []any{sessionsDir, keep, maxAgeDays})
			return nil
		},
		Stat:    func(string) (bool, bool) { return false, false },
		GateEnv: func(string) string { return "" },
	}
	boot, err := agent.StartSession(deps, "<HOME>", resumeID)
	if err != nil {
		return pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
	}
	agent.FinalizeSession(deps, boot, intsOf(objArr(c, "pids")), acc58Lister{}, time.Unix(0, 0))
	return pyjson.NewObjectFrom(
		pyjson.F("session_id", boot.ID),
		pyjson.F("session_dir", boot.Dir),
		pyjson.F("db_path", boot.DBPath),
		pyjson.F("mkdir", created),
		pyjson.F("resumed", boot.Resumed),
		pyjson.F("write_bg_pids", wrote),
		pyjson.F("prune_sessions", pruned))
}

type acc58Store struct{ record *pyjson.Object }

func (s acc58Store) Get(string) (*pyjson.Object, error)        { return s.record, nil }
func (s acc58Store) Commands(string) ([]*pyjson.Object, error) { return nil, nil }
func (s acc58Store) Patches(string) ([]*pyjson.Object, error)  { return nil, nil }
func (s acc58Store) Close() error                              { return nil }

// acc58Lister 是收尾回收要的会话库面（假件：只用来证明 `PruneSessions` 被调到）。
type acc58Lister struct{}

func (acc58Lister) List(int) ([]*pyjson.Object, error) { return nil, nil }

func (acc58Lister) Delete(string) error { return nil }

func intsOf(items []any) []int {
	out := make([]int, 0, len(items))
	for _, item := range items {
		switch typed := item.(type) {
		case interface{ Int64() (int64, error) }:
			if number, err := typed.Int64(); err == nil {
				out = append(out, int(number))
			}
		case string:
			if number, err := strconv.Atoi(typed); err == nil {
				out = append(out, number)
			}
		}
	}
	return out
}

func intsToAny(items []int) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func reportResult(c *pyjson.Object) any {
	switch fn := objStr(c, "fn"); fn {
	case "tokens_text":
		return pyjson.NewObjectFrom(pyjson.F("text", ui.TokensText(objValue(c, "raw"))))
	case "patch_diff_summary":
		return pyjson.NewObjectFrom(pyjson.F("text", ui.PatchDiffSummary(objStr(c, "diff"))))
	case "session_report":
		markdown, err := ui.SessionReport(reportInput(c))
		if err != nil {
			return pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
		}
		return pyjson.NewObjectFrom(pyjson.F("markdown", markdown))
	}
	return pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
}

func reportInput(c *pyjson.Object) ui.SessionReportInput {
	sessionID := objStr(c, "session_id")
	if sessionID == "" {
		sessionID = "s-report-1"
	}
	input := ui.SessionReportInput{SessionID: sessionID, Record: objOf(objValue(c, "record"))}
	realDB := objBool(c, "use_real_db")
	for _, raw := range objArr(c, "command_rows") {
		row, _ := raw.([]any)
		if len(row) != 5 {
			continue
		}
		argv := row[0]
		if realDB {
			argv = jsonTextOf(row[0])
		}
		input.Commands = append(input.Commands, pyjson.NewObjectFrom(
			pyjson.F("argv", argv), pyjson.F("tier", row[1]), pyjson.F("approval", row[2]),
			pyjson.F("exit_code", row[3]), pyjson.F("ts", row[4])))
	}
	for _, raw := range objArr(c, "patch_rows") {
		row, _ := raw.([]any)
		if len(row) != 4 {
			continue
		}
		input.Patches = append(input.Patches, pyjson.NewObjectFrom(
			pyjson.F("path", row[0]), pyjson.F("approved", row[1]),
			pyjson.F("diff", row[2]), pyjson.F("ts", row[3])))
	}
	if spec := objOf(objValue(c, "diff_stat")); spec != nil {
		if !objBool(spec, "raise") && objInt(spec, "returncode") == 0 {
			input.DiffStat = strings.TrimSpace(objStr(spec, "stdout"))
		}
	}
	if kb := objOf(objValue(c, "kb_case")); kb != nil && objStr(kb, "session_id") == sessionID {
		input.Case = &ui.ReportCase{
			ID:        objStr(kb, "id"),
			Status:    objStr(kb, "status"),
			RootCause: objStr(kb, "root_cause"),
		}
	}
	return input
}

// jsonTextOf 复刻 `json.dumps(list)`（只服务 ASCII 实参 —— 用例里只有 `["git", "status"]`）。
func jsonTextOf(value any) any {
	items, ok := value.([]any)
	if !ok {
		return value
	}
	parts := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			return value
		}
		parts = append(parts, strconv.Quote(text))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// ── ④ 掩码自查 ──────────────────────────────────────────────────────────────

func checkMasking(root string) {
	sensitive := []string{realHome()}
	if user := os.Getenv("USER"); user != "" {
		sensitive = append(sensitive, user)
	}
	if user := os.Getenv("USERNAME"); user != "" {
		sensitive = append(sensitive, user)
	}
	if host, err := os.Hostname(); err == nil && host != "" {
		sensitive = append(sensitive, host)
	}

	for _, domain := range []string{"session", "uireport"} {
		expectedPath := filepath.Join(root, "src", "testdata", "golden", domain, "expected.json")
		casesPath := filepath.Join(root, "src", "testdata", "golden", domain, "cases.json")
		expected, err := os.ReadFile(expectedPath)
		cases, casesErr := os.ReadFile(casesPath)
		text := string(expected)
		check(fmt.Sprintf("④.1 %s/expected.json 里出现过 <HOME>（掩码被真值喂过）", domain),
			err == nil && strings.Contains(text, "<HOME>"),
			fmt.Sprintf("err=%v", err))
		leaked := []string{}
		for _, needle := range sensitive {
			if needle != "" && len(needle) >= 3 && strings.Contains(text, needle) {
				leaked = append(leaked, "<敏感值 "+strconv.Itoa(len(needle))+" 字符>")
			}
		}
		check(fmt.Sprintf("④.2 %s/expected.json 里没有这台机器的 home/用户名/主机名", domain),
			len(leaked) == 0, strings.Join(leaked, "、"))
		check(fmt.Sprintf("④.3 %s/cases.json 里只有占位符、没有真 home", domain),
			casesErr == nil && !strings.Contains(string(cases), realHome()),
			fmt.Sprintf("err=%v", casesErr))
	}
}

// ── ⑤ 报告渲染与回放的**逐行输出**对账 ────────────────────────────────────────

func checkRendering(root string) {
	// ⑤.1 报告正文逐行比（`uireport` 的 full 那一条：四段齐全）。
	//
	// **为什么 ⑤ 在 Windows 上本来就有意义（不用像 ③ 那样做宿主路径归一）**：这两条用例的
	// `project_root` 是 `/srv/demo`（不是 `<HOME>` 基），产品与参考实现给的都是同一个字面量
	// ⇒ 逐行比在两平台都成立。唯一带 `<HOME>` 路径的那条（`session_report_real_home_masked`）
	// 由 ③.3 + ③.7 按登记表覆盖。
	cases, _ := loadDomain(root, "uireport")
	expectedRaw := readJSON(filepath.Join(root, "src", "testdata", "golden", "uireport", "expected.json"))
	bucket := objOf(objValue(expectedRaw, "cases"))
	for _, id := range []string{"session_report_full", "session_report_real_db_argv_text"} {
		caseObj := cases[id]
		row := objOf(objValue(bucket, id))
		if caseObj == nil || row == nil {
			check("⑤ 报告逐行对账（"+id+"）", false, "金标缺这一条")
			continue
		}
		want := objStr(objOf(objValue(row, "result")), "markdown")
		got, err := ui.SessionReport(reportInput(caseObj))
		check("⑤ 报告逐行对账（"+id+"）", err == nil && got == want,
			firstLineDiff(want, got, err))
	}

	// ⑤.2 回放逐行对账：直接读 **`ui` 域**已冻住的期望输出（`render_cases/replay_full_sequence`）。
	uiCases := readJSON(filepath.Join(root, "src", "testdata", "golden", "ui", "cases.json"))
	uiExpected := readJSON(filepath.Join(root, "src", "testdata", "golden", "ui", "expected.json"))
	uiHome := objStr(uiCases, "home")
	replayCase := findUICase(objArr(uiCases, "render_cases"), "replay_full_sequence", uiHome)
	replayRow := objOf(objValue(objOf(objValue(uiExpected, "render_cases")), "replay_full_sequence"))
	if replayCase == nil || replayRow == nil {
		check("⑤.2 回放逐行对账", false, "ui 域里没有 replay_full_sequence")
		check("⑤.3 回放每条记录都睡（教训 228）", false, "同上")
		check("⑤.4 fast=true 一次都不睡", false, "同上")
		check("⑤.5 报告面板逐行对账", false, "同上")
		return
	}
	wantLines, wantSleeps := uiReplayExpected(replayRow)
	fixture := expandHomeObj(objOf(objValue(replayCase, "fs")), uiHome)
	sessionDir := maskHomeText(objStr(replayCase, "session_dir"), uiHome)
	sleeps := 0
	printer := &recPrinter{}
	replayDeps := ui.Deps{
		TargetEncoding: func(string) string { return "utf-8" },
		CanEncode:      func(string, string) bool { return true },
		ReadFile:       fileReader(fixture),
		Sleep:          func(float64) { sleeps++ },
		Stdout:         func() io.Writer { return io.Discard },
	}
	shown, err := ui.ReplayTranscript(replayDeps, ui.MakeConsole(replayDeps, printer),
		sessionDir, false)
	check(fmt.Sprintf("⑤.2 回放逐行对账（回放 %d 条记录 / %d 行输出）", shown, len(wantLines)),
		err == nil && shown > 0 && sameLines(wantLines, printer.lines),
		firstLineDiff(strings.Join(wantLines, "\n"), strings.Join(printer.lines, "\n"), err))
	check(fmt.Sprintf("⑤.3 回放每条记录都睡一次（教训 228：睡不许放在分支里）sleeps=%d", sleeps),
		sleeps == len(wantSleeps) && len(wantSleeps) == shown,
		fmt.Sprintf("want=%d got=%d shown=%d", len(wantSleeps), sleeps, shown))

	sleepsFast := 0
	fastDeps := replayDeps
	fastDeps.Sleep = func(float64) { sleepsFast++ }
	fastPrinter := &recPrinter{}
	if _, err := ui.ReplayTranscript(fastDeps, ui.MakeConsole(fastDeps, fastPrinter),
		sessionDir, true); err != nil {
		check("⑤.4 fast=true 一次都不睡", false, err.Error())
	} else {
		check("⑤.4 fast=true 一次都不睡", sleepsFast == 0 &&
			len(fastPrinter.lines) == len(wantLines), strconv.Itoa(sleepsFast))
	}

	// ⑤.5 报告面板逐行对账（`ui` 域已冻住的那一份 panel：正文逐行 + 标题 + 边框色）。
	panelCase := findUICase(objArr(uiCases, "render_cases"), "render_report_harvest", uiHome)
	panelRow := objOf(objValue(objOf(objValue(uiExpected, "render_cases")), "render_report_harvest"))
	if panelCase == nil || panelRow == nil {
		check("⑤.5 报告面板逐行对账", false, "ui 域里没有 render_report_harvest")
		return
	}
	wantPanel := objOf(firstCallValue(panelRow, "panel"))
	recorder := &recPrinter{}
	console := ui.MakeConsole(replayDeps, recorder)
	if err := ui.RenderReport(console, acc58Report(objOf(objValue(panelCase, "report")))); err != nil {
		check("⑤.5 报告面板逐行对账", false, err.Error())
		return
	}
	gotPanel := recorder.panel
	check("⑤.5 报告面板逐行对账（正文 / 标题 / 边框色）",
		gotPanel != nil && wantPanel != nil &&
			gotPanel.Title == objStr(wantPanel, "title") &&
			gotPanel.BorderStyle == objStr(wantPanel, "border_style") &&
			sameLines(splitLines(objStr(wantPanel, "body")), splitLines(gotPanel.Body)),
		firstLineDiff(objStr(wantPanel, "body"), panelBody(gotPanel), nil))
}

// recPrinter 是 `ui.Printer` 的记账假件（只记行；`PrintPanel` 记整个面板）。
type recPrinter struct {
	lines []string
	panel *ui.Panel
}

func (p *recPrinter) Print(markup string) error { p.lines = append(p.lines, markup); return nil }

func (p *recPrinter) PrintNoMarkup(text string) error {
	p.lines = append(p.lines, text)
	return nil
}

func (p *recPrinter) PrintPanel(panel ui.Panel) error {
	copied := panel
	p.panel = &copied
	return nil
}

func (p *recPrinter) PrintJSON(data string) error { p.lines = append(p.lines, data); return nil }

func (p *recPrinter) Input(string) (string, error) { return "", ui.ErrEOF }

func panelBody(panel *ui.Panel) string {
	if panel == nil {
		return ""
	}
	return panel.Body
}

// uiReplayExpected 从 `ui` 域的期望里取出"打出来的行"与"睡了几次"。
func uiReplayExpected(row *pyjson.Object) ([]string, []any) {
	lines := []string{}
	sleeps := []any{}
	for _, raw := range objArr(row, "calls") {
		call := objOf(raw)
		if call == nil {
			continue
		}
		if text, ok := objValue(call, "print").(string); ok {
			lines = append(lines, text)
		}
		if _, ok := call.Get("sleep"); ok {
			sleeps = append(sleeps, objValue(call, "sleep"))
		}
	}
	return lines, sleeps
}

// firstCallValue 取第一条带这个键的调用的**值**（`{"panel": {...}}` → 那个面板对象）。
func firstCallValue(row *pyjson.Object, key string) any {
	for _, raw := range objArr(row, "calls") {
		call := objOf(raw)
		if call == nil {
			continue
		}
		if value, ok := call.Get(key); ok {
			return value
		}
	}
	return nil
}

func findUICase(rows []any, id string, home string) *pyjson.Object {
	for _, raw := range rows {
		item := objOf(raw)
		if item == nil || objStr(item, "id") != id {
			continue
		}
		out := pyjson.NewObject()
		for _, field := range item.Fields() {
			key := field.Key
			if expanded, ok := expandHome(field.Key, home).(string); ok {
				key = expanded
			}
			out.Set(key, expandHome(field.Value, home))
		}
		return out
	}
	return nil
}

// fileReader 从金标用例的 `fs.files` 造一个只读原语（路径按 `/` 归一后再查表）。
func fileReader(fs *pyjson.Object) func(string) ([]byte, error) {
	files := map[string]string{}
	if fs != nil {
		if table := objOf(objValue(fs, "files")); table != nil {
			for _, field := range table.Fields() {
				if text, ok := field.Value.(string); ok {
					files[strings.ReplaceAll(field.Key, `\`, "/")] = text
				}
			}
		}
	}
	return func(path string) ([]byte, error) {
		key := strings.ReplaceAll(path, `\`, "/")
		if text, ok := files[key]; ok {
			return []byte(text), nil
		}
		return nil, os.ErrNotExist
	}
}

func acc58Report(spec *pyjson.Object) agent.Report {
	if spec == nil {
		spec = pyjson.NewObject()
	}
	calls := []string{}
	for _, raw := range objArr(spec, "tool_calls") {
		if text, ok := raw.(string); ok {
			calls = append(calls, text)
		}
	}
	return agent.Report{
		SessionID:  objStr(spec, "session_id"),
		FinalState: agent.State(objStr(spec, "final_state")),
		Summary:    objStr(spec, "summary"),
		Iterations: int(objInt(spec, "iterations")),
		ToolCalls:  calls,
		Usage:      objOf(objValue(spec, "usage")),
	}
}

// ⑤ 的三个小工具：逐行比 / 首处不同（**报告与回放的对账都要能指出是哪一行**）。
func splitLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func sameLines(want []string, got []string) bool {
	if len(want) != len(got) {
		return false
	}
	for index := range want {
		if want[index] != got[index] {
			return false
		}
	}
	return true
}

func firstLineDiff(want string, got string, err error) string {
	if err != nil {
		return "err=" + err.Error()
	}
	wantLines, gotLines := splitLines(want), splitLines(got)
	for index := 0; index < len(wantLines) || index < len(gotLines); index++ {
		wantLine, gotLine := "<缺失>", "<缺失>"
		if index < len(wantLines) {
			wantLine = wantLines[index]
		}
		if index < len(gotLines) {
			gotLine = gotLines[index]
		}
		if wantLine != gotLine {
			return fmt.Sprintf("第 %d 行不同\n  参考: %q\n  Go  : %q", index+1,
				truncateRunes(wantLine, 120), truncateRunes(gotLine, 120))
		}
	}
	return "逐行一致"
}

func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
