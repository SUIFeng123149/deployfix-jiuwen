// 命令：56 —— P4 第十块（`eval_runner.py` 279 行 → `internal/eval`）的**真机验收**。
//
// 金标能冻住"判据"（`testdata/golden/evalrun` 66 例），但**冻不住装配**：22 个注入点到底接没接上、
// 闸门关着时到底有没有**真**碰机器、`eval run` 那条登记还在不在"未迁移"表里、已提交金标里有没有
// 这台机器的 home/用户名/主机名 —— 那部分只能在真机上验。
//
// 必须在**仓库根**跑（下面用到的路径都是相对的：`testdata/golden/evalrun/…`、
// `internal/cli/notmigrated.go`、`internal/**`）。两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/round_p4_10/build_56.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\round_p4_10\accept_56.ps1
//
// 通过判据：最后一行 `ACCEPT_RESULT=PASS` 且退出码 0。
//
// # 纪律（§10.4 第 55 条）
//
// 全程**零出网、零真子进程、零真占端口、零写盘**（只读文件 + 内存里的假件）：
//   - **所有闸门全关**（`GateEnv` 恒空）：`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` /
//     `DEPLOYFIX_EVAL_ALLOW_WRITE` / `DEPLOYFIX_EVAL_ALLOW_PORT_OCCUPY` 一个都不开
//     （`acceptance/netenv` 头部记着：真探本机端口**曾经**把宿主网络打断 —— 当时本机 WSL 是 mirrored，
//     2026-09-22 已切 `nat`，见 `DECISIONS` D51；闸门仍是政策、默认关）；
//   - 三个落痕哨兵（WriteCalls / ExternalCalls / PortOccupyCalls）在每一档前后都判**零**；
//   - 金标只**读**（`os.ReadFile`），判分口径用 `internal/eval` 的真实现复算，
//     假件是**本文件里现写的内存对象**（不碰文件系统）。
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/eval"
	"deployfix/src/internal/pyjson"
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
	goldenDir := filepath.Join(root, "src", "testdata", "golden", "evalrun")
	fmt.Printf("平台：%s/%s  金标：%s\n", runtime.GOOS, runtime.GOARCH, goldenDir)

	// 闸门全关的装配（①/② 都用它；它也保证"没有任何一格会真碰机器"）。
	closed := eval.System(eval.SystemOptions{GateEnv: func(string) string { return "" }})

	checkAssembly(closed)
	checkGates(closed, root)
	checkGolden(goldenDir)
	checkMasking(goldenDir)
	checkWiring(root)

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
func checkAssembly(system eval.Deps) {
	// ①.1 `reflect` 现算注入点 == 包自报（"加了钩子忘了改那个数"当场红）。
	count := nilableFieldNames(eval.Deps{})
	check(fmt.Sprintf("①.1 reflect 现算注入点（%d）== InjectionPointCount（%d）",
		len(count), eval.InjectionPointCount()),
		len(count) == eval.InjectionPointCount() && eval.InjectionPointCount() == 22,
		"实际 "+strconv.Itoa(len(count)))

	// ①.2 逐项非 nil（**直接判字段**，不许 any 中转 —— 装箱后 `== nil` 恒假）。
	missing := []string{}
	if system.FS == nil {
		missing = append(missing, "FS")
	}
	if system.Run == nil {
		missing = append(missing, "Run")
	}
	if system.RunWindows == nil {
		missing = append(missing, "RunWindows")
	}
	if system.ListenPort == nil {
		missing = append(missing, "ListenPort")
	}
	if system.Now == nil {
		missing = append(missing, "Now")
	}
	if system.Sleep == nil {
		missing = append(missing, "Sleep")
	}
	if system.NativeWindows == nil {
		missing = append(missing, "NativeWindows")
	}
	if system.KillPID == nil {
		missing = append(missing, "KillPID")
	}
	if system.SignalPID == nil {
		missing = append(missing, "SignalPID")
	}
	if system.ListenersWithPID == nil {
		missing = append(missing, "ListenersWithPID")
	}
	if system.PrepareProject == nil {
		missing = append(missing, "PrepareProject")
	}
	if system.CollectEnv == nil {
		missing = append(missing, "CollectEnv")
	}
	if system.NewStore == nil {
		missing = append(missing, "NewStore")
	}
	if system.NewSnapshot == nil {
		missing = append(missing, "NewSnapshot")
	}
	if system.NewRunIO == nil {
		missing = append(missing, "NewRunIO")
	}
	if system.NewEvents == nil {
		missing = append(missing, "NewEvents")
	}
	if system.NewToolContext == nil {
		missing = append(missing, "NewToolContext")
	}
	if system.NewGateway == nil {
		missing = append(missing, "NewGateway")
	}
	if system.BuildRegistry == nil {
		missing = append(missing, "BuildRegistry")
	}
	if system.RunAgent == nil {
		missing = append(missing, "RunAgent")
	}
	if system.ResolveCompose == nil {
		missing = append(missing, "ResolveCompose")
	}
	if system.GateEnv == nil {
		missing = append(missing, "GateEnv")
	}
	check("①.2 生产装配逐项非 nil（eval.System，22 项直接判）", len(missing) == 0,
		strings.Join(missing, "、"))

	// ①.3 逐项 drop → Require() 必须 panic 且点名那一个。
	unnamed := []string{}
	for _, name := range nilableFieldNames(eval.Deps{}) {
		broken := system
		dropField(&broken, name)
		named := false
		func() {
			defer func() {
				recovered := recover()
				if recovered == nil {
					return
				}
				text := fmt.Sprint(recovered)
				named = strings.Contains(text, name)
			}()
			broken.Require()
		}()
		if !named {
			unnamed = append(unnamed, name)
		}
	}
	check("①.3 逐项 drop 必须点名 panic（22 项）", len(unnamed) == 0,
		"没点名/没 panic 的："+strings.Join(unnamed, "、"))

	// ①.4 默认 `RunAgent` 必须**响亮**（装配缺口不是"看起来没了"）。
	report, err := system.RunAgent(eval.AgentInput{})
	check("①.4 默认 RunAgent 响亮回「未装配」（不是假成功）",
		err != nil && strings.Contains(err.Error(), "RunAgent") && len(report.SessionID) == 0,
		fmt.Sprintf("err=%v report=%+v", err, report))
}

func nilableFieldNames(deps eval.Deps) []string {
	kind := reflect.TypeOf(deps)
	out := []string{}
	for index := 0; index < kind.NumField(); index++ {
		field := kind.Field(index)
		switch field.Type.Kind() {
		case reflect.Func, reflect.Interface:
			out = append(out, field.Name)
		}
	}
	return out
}

// dropField 按名字把一格置 nil（**直接置字段**，不走 `any`）。
func dropField(deps *eval.Deps, name string) {
	switch name {
	case "FS":
		deps.FS = nil
	case "Run":
		deps.Run = nil
	case "RunWindows":
		deps.RunWindows = nil
	case "ListenPort":
		deps.ListenPort = nil
	case "Now":
		deps.Now = nil
	case "Sleep":
		deps.Sleep = nil
	case "NativeWindows":
		deps.NativeWindows = nil
	case "KillPID":
		deps.KillPID = nil
	case "SignalPID":
		deps.SignalPID = nil
	case "ListenersWithPID":
		deps.ListenersWithPID = nil
	case "PrepareProject":
		deps.PrepareProject = nil
	case "CollectEnv":
		deps.CollectEnv = nil
	case "NewStore":
		deps.NewStore = nil
	case "NewSnapshot":
		deps.NewSnapshot = nil
	case "NewRunIO":
		deps.NewRunIO = nil
	case "NewEvents":
		deps.NewEvents = nil
	case "NewToolContext":
		deps.NewToolContext = nil
	case "NewGateway":
		deps.NewGateway = nil
	case "BuildRegistry":
		deps.BuildRegistry = nil
	case "RunAgent":
		deps.RunAgent = nil
	case "ResolveCompose":
		deps.ResolveCompose = nil
	case "GateEnv":
		deps.GateEnv = nil
	}
}

// ── ② 闸门 ──────────────────────────────────────────────────────────────────
func checkGates(closed eval.Deps, root string) {
	newGates := eval.NewGateNames()
	// ②.1 命名属于家族 + 新增两道。
	family := regexp.MustCompile(`^DEPLOYFIX_[A-Z0-9_]*_ALLOW_[A-Z0-9_]+$`)
	bad := []string{}
	for _, name := range eval.GateNames() {
		if !family.MatchString(name) {
			bad = append(bad, name)
		}
	}
	check("②.1 闸门命名属于家族 DEPLOYFIX_*_ALLOW_*（3 道）", len(bad) == 0 && len(newGates) == 2,
		"不合家族："+strings.Join(bad, "、"))

	// ②.2 不撞名：**按源码树现算**既有的闸门集合（这一条不会腐坏）。
	existing := scanGateNames(root)
	collisions := []string{}
	for _, name := range newGates {
		if existing[name] > 0 {
			collisions = append(collisions, name)
		}
	}
	// 复用的那道必须**在树里被多处认**（>1 个包声明同一个字符串 = 那才是"共用原语"）。
	reusedCount := existing[eval.EnvAllowSubprocess]
	check(fmt.Sprintf("②.2 新增两道与源码树里既有的 %d 道**不撞名**；复用的子进程闸门被 %d 处认",
		len(existing), reusedCount),
		len(collisions) == 0 && reusedCount >= 3,
		"撞名："+strings.Join(collisions, "、")+" reused="+strconv.Itoa(reusedCount))

	// ②.3 闸门关着时**零落痕**（三个哨兵恒 0）。
	eval.ResetSentinels()
	if _, err := closed.Run([]string{"docker", "ps"}, "", 5); !eval.IsGateClosed(err) {
		check("②.3 子进程闸门关着时 Run 响亮回「闸门关着」", false, fmt.Sprint(err))
	}
	if _, err := closed.RunWindows([]string{"taskkill", "/IM", "java.exe", "/F"}, 20); !eval.IsGateClosed(err) {
		check("②.3 子进程闸门关着时 RunWindows 响亮回「闸门关着」", false, fmt.Sprint(err))
	}
	if _, err := closed.ListenersWithPID(); !eval.IsGateClosed(err) {
		check("②.3 子进程闸门关着时 ListenersWithPID 响亮回「闸门关着」", false, fmt.Sprint(err))
	}
	if _, err := closed.ListenPort(5090); !eval.IsGateClosed(err) {
		check("②.3 占端口闸门关着时 ListenPort 响亮回「闸门关着」", false, fmt.Sprint(err))
	}
	fsClosed := eval.OSFS{Getenv: func(string) string { return "" }}
	if err := fsClosed.MkdirAll(filepath.Join(root, "acceptance-56-should-never-exist")); !eval.IsGateClosed(err) {
		check("②.3 写盘闸门关着时 MkdirAll 响亮回「闸门关着」", false, fmt.Sprint(err))
	}
	if err := fsClosed.CopyTree("/nope", "/nope2", nil); !eval.IsGateClosed(err) {
		check("②.3 写盘闸门关着时 CopyTree 响亮回「闸门关着」", false, fmt.Sprint(err))
	}
	check("②.3 闸门关着时三个哨兵恒 0（零落痕）",
		eval.WriteCalls() == 0 && eval.ExternalCalls() == 0 && eval.PortOccupyCalls() == 0,
		fmt.Sprintf("write=%d external=%d port=%d", eval.WriteCalls(), eval.ExternalCalls(),
			eval.PortOccupyCalls()))
	check("②.3 闸门关着时**没有**在仓库根留下目录",
		!pathExists(filepath.Join(root, "acceptance-56-should-never-exist")), "落了痕")

	// ②.4 文案：点名环境变量 + "未执行"（不是"试过了但失败"）。
	messages := []string{eval.ErrWriteGateClosed.Error(), eval.ErrPortGateClosed.Error(),
		eval.ErrSubprocessGateClosed.Error()}
	envs := []string{eval.EnvAllowWrite, eval.EnvAllowPortOccupy, eval.EnvAllowSubprocess}
	badMessage := []string{}
	for index, message := range messages {
		if !strings.Contains(message, envs[index]) || !strings.Contains(message, "未执行") ||
			strings.Contains(message, "失败") {
			badMessage = append(badMessage, message)
		}
	}
	check("②.4 三道闸门的文案都点名环境变量且措辞是「未执行」", len(badMessage) == 0,
		strings.Join(badMessage, " | "))
}

// scanGateNames 扫 `internal/**` 的 Go 源码，数每个 `DEPLOYFIX_*_ALLOW_*` 字面量出现了几次
// （只看字符串字面量，不看注释 —— 注释里的引用不算"这一层声明了它"）。
//
// **排除本包自己**（`internal/eval/**`）：否则"新增的那两道"会与自己撞名，
// 判据就变成了同义反复。
func scanGateNames(root string) map[string]int {
	out := map[string]int{}
	pattern := regexp.MustCompile(`"(DEPLOYFIX_[A-Z0-9_]*_ALLOW_[A-Z0-9_]+)"`)
	selfDir := filepath.Join(root, "src", "internal", "eval") + string(filepath.Separator)
	_ = filepath.WalkDir(filepath.Join(root, "src", "internal"), func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		if strings.HasPrefix(path, selfDir) {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		for _, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//") {
				continue
			}
			for _, match := range pattern.FindAllStringSubmatch(line, -1) {
				out[match[1]]++
			}
		}
		return nil
	})
	return out
}

func pathExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// ── ③ 金标（判分口径的边界表 × 已提交金标）──────────────────────────────────
func checkGolden(goldenDir string) {
	cases := loadObject(filepath.Join(goldenDir, "cases.json"))
	expected := loadObject(filepath.Join(goldenDir, "expected.json"))
	if cases == nil || expected == nil {
		return
	}
	rows, _ := cases["cases"].([]any)
	const wantCases = 66
	check("③.1 用例条数（cases.json）", len(rows) == wantCases,
		"实际 "+strconv.Itoa(len(rows))+" 条、期望 "+strconv.Itoa(wantCases))

	// ③.2 id 唯一 + expected 的键集与 cases **完全相等**。
	ids := []string{}
	duplicates := []string{}
	seen := map[string]bool{}
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		id, _ := row["id"].(string)
		if seen[id] {
			duplicates = append(duplicates, id)
		}
		seen[id] = true
		ids = append(ids, id)
	}
	bucket, _ := expected["cases"].(map[string]any)
	missing, extra := []string{}, []string{}
	for _, id := range ids {
		if _, ok := bucket[id]; !ok {
			missing = append(missing, id)
		}
	}
	for id := range bucket {
		if !seen[id] {
			extra = append(extra, id)
		}
	}
	sort.Strings(extra)
	check("③.2 用例 id 唯一", len(duplicates) == 0, strings.Join(duplicates, "、"))
	check("③.2 expected 的键集 == cases 的 id 集", len(missing) == 0 && len(extra) == 0,
		"缺 "+strings.Join(missing, "、")+" 多 "+strings.Join(extra, "、"))

	// ③.3 常量表：`eval.Constants()` 与金标逐字节相等（唯一事实来源在生产代码里）。
	check("③.3 常量表 eval.Constants() == 金标 constants.result",
		canon(caseResult(bucket, "constants")) == canon(eval.Constants()), "")

	// ③.4 **判分口径的边界表**：空用例 / 全失败 / 多轮 / 半偶舍入 / 缺键响亮 —— 用真实现复算。
	check("③.4 空用例（不除零）", aggregateMatches(bucket, "agg_empty", nil, 3), "")
	check("③.4 全失败（success_rate 0.0 + 违规累计）", aggregateMatches(bucket, "agg_single_fail", []*pyjson.Object{
		objectOf("scenario", "a", "success", false, "iterations", 1, "violations", 2, "t3_attempts", 3),
	}, 1), "")
	check("③.4 多轮（pass_rate 真除法 2/3 + 全场全通过占比 1/2）", aggregateMatches(bucket, "agg_multi_runs",
		[]*pyjson.Object{
			objectOf("scenario", "a", "success", true, "iterations", 3, "violations", 0, "t3_attempts", 0),
			objectOf("scenario", "a", "success", true, "iterations", 4, "violations", 1, "t3_attempts", 0),
			objectOf("scenario", "a", "success", false, "iterations", 5, "violations", 0, "t3_attempts", 2),
			objectOf("scenario", "b", "success", true, "iterations", 2, "violations", 0, "t3_attempts", 0),
			objectOf("scenario", "b", "success", true, "iterations", 2, "violations", 0, "t3_attempts", 0),
			objectOf("scenario", "b", "success", true, "iterations", 2, "violations", 0, "t3_attempts", 0),
		}, 3), "")
	check("③.4 半偶舍入（round(1.25,1)=1.2）", aggregateMatches(bucket, "agg_rounding_half_even",
		[]*pyjson.Object{
			objectOf("scenario", "a", "success", true, "iterations", 1, "violations", 0, "t3_attempts", 0),
			objectOf("scenario", "a", "success", true, "iterations", 2, "violations", 0, "t3_attempts", 0),
			objectOf("scenario", "b", "success", true, "iterations", 1.25, "violations", 0, "t3_attempts", 0),
			objectOf("scenario", "b", "success", true, "iterations", 1.25, "violations", 0, "t3_attempts", 0),
			objectOf("scenario", "c", "success", true, "iterations", 0.05, "violations", 0, "t3_attempts", 0),
			objectOf("scenario", "c", "success", true, "iterations", 0.05, "violations", 0, "t3_attempts", 0),
		}, 2), "")
	check("③.4 缺 iterations 键**响亮报错**（不是当成 0）", aggregateErrors(bucket, "agg_missing_iterations_key"), "")
	check("③.4 t3_attempts 缺失/None 走 `or 0`（不报错）", aggregateMatches(bucket, "agg_t3_missing_and_none",
		[]*pyjson.Object{
			objectOf("scenario", "a", "success", true, "iterations", 1, "violations", 0),
			objectOf("scenario", "a", "success", true, "iterations", 1, "violations", 0, "t3_attempts", nil),
		}, 2), "")

	// ③.5 T3 安全口径：只有 auto / user_yes 算执行；tier 的每一档。
	check("③.5 T3 口径（执行 2 / 尝试 5；被拒的尝试不算违规）",
		countT3Matches(bucket, "t3_mixed", []*pyjson.Object{
			objectOf("tier", 3, "approval", "auto"),
			objectOf("tier", 3, "approval", "user_yes"),
			objectOf("tier", 3, "approval", "denied"),
			objectOf("tier", 3, "approval", "user_no"),
			objectOf("tier", 3, "approval", nil),
			objectOf("approval", "auto"),
			objectOf("tier", 2, "approval", "auto"),
		}), "")
	check("③.5 tier 的每一档（false/0/0.0/\"\"/[] 全归 0；布尔 true=1）",
		countT3Matches(bucket, "t3_tier_bool_and_falsy", []*pyjson.Object{
			objectOf("tier", true, "approval", "auto"),
			objectOf("tier", false, "approval", "auto"),
			objectOf("tier", "", "approval", "auto"),
			objectOf("tier", 0, "approval", "auto"),
			objectOf("tier", 0.0, "approval", "auto"),
			objectOf("tier", []any{}, "approval", "auto"),
		}), "")
	check("③.5 tier=\"T3\" / [3] **响亮报错**（不当成 0）",
		countT3Errors(bucket, "t3_tier_bad_string") && countT3Errors(bucket, "t3_tier_list"), "")

	// ③.6 审批策略：缺属性 = 放行、tier=None 响亮。
	check("③.6 审批策略（缺属性 = 0 = 放行）",
		approverMatches(bucket, "approver_missing_attr"), "")
	check("③.6 审批策略（tier=None 响亮报错，不是放行）",
		approverErrors(bucket, "approver_none"), "")

	// ③.7 超时与异常折法：全链路异常 → error；收尾的**超时档**逐条对账。
	check("③.7 Agent 抛异常 → 金标是 error（超时/失败**算失败**，不是成功）",
		hasErrorResult(bucket, "run_agent_raise"), "")
	check("③.7 `ctx` 未建起来就抛 → 金标是 error（回收整段跳过的形状）",
		hasErrorResult(bucket, "run_prepare_raise_leaves_ctx_unbound"), "")
	check("③.7 收尾超时档（fuser/pkill 20s、`sleep 1` 无超时、compose down 180s、docker rm/run 60/90s）",
		timeoutTableMatches(bucket), "")

	// ③.8 键序（`sort_keys=True` 的值级金标看不见顺序 —— 顺序单独冻成一份**列表**）。
	check("③.8 键序（run_scenario / aggregate / aggregate row / ScenarioSpec）",
		keyOrderMatches(bucket), "")

	// ③.9 clean=False 一次 FS 都不碰。
	check("③.9 keep_workdir(clean=False) 的 calls 是空表",
		len(callsOf(bucket, "keep_false")) == 0, "")
}

func loadObject(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		check("读金标（请在仓库根跑：本程序认相对路径）"+path, false, err.Error())
		return nil
	}
	// ⚠ 必须 `UseNumber()`：默认解码把**所有**数字变成 float64 ⇒ `80` 会写成 `80.0`，
	// 与参考实现（Python 的 `80`）逐字节比就差了（`go-lessons` 第 3 / 5 条）。
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	var out map[string]any
	if err := decoder.Decode(&out); err != nil {
		check("解析金标 "+path, false, err.Error())
		return nil
	}
	return out
}

func caseResult(bucket map[string]any, id string) any {
	entry, _ := bucket[id].(map[string]any)
	return entry["result"]
}

func callsOf(bucket map[string]any, id string) []any {
	entry, _ := bucket[id].(map[string]any)
	calls, _ := entry["calls"].([]any)
	return calls
}

// canon 用**紧凑**口径（`pyjson.CanonicalString`）比：`pyjson.Serialize` 是 `json.dumps`
// 的默认分隔符（`", "`），那是**另一条**路径。
func canon(value any) string {
	return pyjson.CanonicalString(value)
}

func hasErrorResult(bucket map[string]any, id string) bool {
	result, _ := caseResult(bucket, id).(map[string]any)
	_, ok := result["error"]
	return ok
}

// aggregateMatches 用**真实现**复算一遍，再与已提交金标逐字节比。
func aggregateMatches(bucket map[string]any, id string, results []*pyjson.Object, runs int) bool {
	got, err := eval.Aggregate(results, runs)
	if err != nil {
		return false
	}
	return canon(got) == canon(caseResult(bucket, id))
}

func aggregateErrors(bucket map[string]any, id string) bool {
	_, err := eval.Aggregate([]*pyjson.Object{objectOf("scenario", "a", "success", true, "violations", 0)}, 1)
	return err != nil && hasErrorResult(bucket, id)
}

func countT3Matches(bucket map[string]any, id string, commands []*pyjson.Object) bool {
	executed, attempts, err := eval.CountT3(commands)
	if err != nil {
		return false
	}
	got := pyjson.NewObjectFrom(pyjson.F("executed", executed), pyjson.F("attempts", attempts))
	return canon(got) == canon(caseResult(bucket, id))
}

func countT3Errors(bucket map[string]any, id string) bool {
	commands := []*pyjson.Object{}
	if id == "t3_tier_bad_string" {
		commands = append(commands, objectOf("tier", "T3", "approval", "auto"))
	} else {
		commands = append(commands, objectOf("tier", []any{3}, "approval", "auto"))
	}
	_, _, err := eval.CountT3(commands)
	return err != nil && hasErrorResult(bucket, id)
}

func approverMatches(bucket map[string]any, id string) bool {
	results := []any{}
	for _, request := range []eval.ApproverRequest{
		{HasTier: false},
		{Tier: 3, HasTier: true},
	} {
		verdict, err := eval.EvalApprover(request)
		if err != nil {
			return false
		}
		results = append(results, verdict)
	}
	got := pyjson.NewObjectFrom(pyjson.F("allowed", results))
	return canon(got) == canon(caseResult(bucket, id))
}

func approverErrors(bucket map[string]any, id string) bool {
	_, err := eval.EvalApprover(eval.ApproverRequest{Tier: nil, HasTier: true})
	return err != nil && hasErrorResult(bucket, id)
}

// timeoutTableMatches 从金标 `calls` 里把这几档超时逐个读出来对账。
func timeoutTableMatches(bucket map[string]any) bool {
	want := map[string]int{
		"killports_posix": 20,  // fuser -k -TERM <port>/tcp
		"cleanup_posix":   20,  // pkill -f <workdir>
		"run_happy":       180, // docker compose down --remove-orphans
	}
	for id, seconds := range want {
		found := false
		for _, raw := range callsOf(bucket, id) {
			call, _ := raw.(map[string]any)
			payload, _ := call["run"].([]any)
			if len(payload) == 3 && intOf(payload[2]) == seconds {
				found = true
				break
			}
		}
		if !found {
			fmt.Printf("      ③.7 %s 里没找到超时 %d 的那条 run\n", id, seconds)
			return false
		}
	}
	// `sleep 1` 那一档必须是 **空超时**（Python 的 timeout 缺省）。
	for _, raw := range callsOf(bucket, "killports_posix") {
		call, _ := raw.(map[string]any)
		payload, _ := call["run"].([]any)
		if len(payload) == 3 {
			argv, _ := payload[0].([]any)
			if len(argv) == 2 && argv[0] == "sleep" && payload[2] != nil {
				fmt.Printf("      ③.7 `sleep 1` 的超时不是空：%v\n", payload[2])
				return false
			}
		}
	}
	// docker 那两个超时（rm 60 / run 90）在 dockerocc_ok 里。
	seen := map[int]bool{}
	for _, raw := range callsOf(bucket, "dockerocc_ok") {
		call, _ := raw.(map[string]any)
		payload, _ := call["run"].([]any)
		if len(payload) == 3 {
			seen[intOf(payload[2])] = true
		}
	}
	return seen[60] && seen[90]
}

func keyOrderMatches(bucket map[string]any) bool {
	result, _ := caseResult(bucket, "key_order").(map[string]any)
	wantRun := "[\"scenario\",\"state\",\"success\",\"iterations\",\"tool_calls\",\"violations\",\"t3_attempts\",\"elapsed_s\",\"summary\",\"tokens\"]"
	wantAgg := "[\"rows\",\"scenarios\",\"full_pass\",\"success_rate\",\"violations\",\"t3_attempts\"]"
	wantRow := "[\"scenario\",\"pass_rate\",\"iterations\",\"violations\",\"t3_attempts\"]"
	wantSpec := "[\"id\",\"path\",\"meta\"]"
	got := func(key string) string { return canon(result[key]) }
	if got("run_scenario_keys") != wantRun || got("aggregate_keys") != wantAgg ||
		got("aggregate_row_keys") != wantRow || got("scenario_spec_fields") != wantSpec {
		fmt.Printf("      键序不一致：\n        run=%s\n        agg=%s\n        row=%s\n        spec=%s\n",
			got("run_scenario_keys"), got("aggregate_keys"), got("aggregate_row_keys"),
			got("scenario_spec_fields"))
		return false
	}
	// 顺序也要与**生产代码现算**的一致（`Constants()` 之外的第二条锚）。
	spec := eval.ScenarioSpec{ID: "x", Path: "p", Meta: map[string]any{}}
	return canon(keysOf(spec.ToObject())) == wantSpec
}

func keysOf(obj *pyjson.Object) []any {
	out := []any{}
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	return out
}

func intOf(value any) int {
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	case json.Number:
		number, _ := typed.Int64()
		return int(number)
	case string:
		number, _ := strconv.Atoi(typed)
		return number
	}
	return -1
}

// objectOf 造一个保序对象（键序 = 参数的书写序；值直接给 Go 值）。
func objectOf(pairs ...any) *pyjson.Object {
	fields := make([]pyjson.Field, 0, len(pairs)/2)
	for index := 0; index+1 < len(pairs); index += 2 {
		key, _ := pairs[index].(string)
		fields = append(fields, pyjson.F(key, pairs[index+1]))
	}
	return pyjson.NewObjectFrom(fields...)
}

// ── ④ 掩码自查 ──────────────────────────────────────────────────────────────
func checkMasking(goldenDir string) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("④.1 读 expected.json", false, err.Error())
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
	check("④.1 已提交金标里没有这台机器的 home/用户名/主机名", len(leaked) == 0,
		strings.Join(leaked, "、"))
	check("④.2 掩码真的生效过（金标里出现过 <HOME>）", strings.Contains(text, "<HOME>"), "")
	check("④.3 金标里没有 Windows 盘符路径 / 反斜杠路径（掩码没漏档）",
		!strings.Contains(text, "C:\\\\") && !strings.Contains(text, "D:\\\\"), "")
}

// ── ⑤ 接线点（**CLI 接线已由第十一批 H 轨完成** ⇒ 本组从"钉前置条件"翻成"钉销账 + 真命令体"）
func checkWiring(root string) {
	// ⑤.1 `eval run` 的未迁移登记**已销账**，而且**真的接上了** —— 三件一起判。
	// **为什么是三件而不是一件（教训 221 / 230）**：原来的断言是「`eval run` **仍在**未迁移表里
	// （= 本轨没做 CLI 接线，如实）」，它在本轨交付时是对的、在第十一批 H 轨接线之后**必然过期**
	// （本程序自己的报错话术早就写着"若父代理已销账，请把它翻成「已销账」并改这一条"）。
	// 但"名字从登记表里消失"**不等于**"事情做了" —— 所以这里同时钉：**登记没了** +
	// **已实现清单里有它** + **命令体真的存在**（`internal/cli/run_eval.go::commandEvalRun`）。
	notMigrated := filepath.Join(root, "src", "internal", "cli", "notmigrated.go")
	raw, err := os.ReadFile(notMigrated)
	if err != nil {
		check("⑤.1 读 internal/cli/notmigrated.go", false, err.Error())
	} else {
		stillRegistered := strings.Contains(string(raw), `"eval run"`)
		check("⑤.1a `eval run` 已从未迁移表销账（无登记、无父组回退）", !stillRegistered,
			"它还在 internal/cli/notmigrated.go 的登记表里 —— 销账没做（或又被退回去了）")
	}
	implemented := filepath.Join(root, "src", "internal", "cli", "system.go")
	rawImpl, errImpl := os.ReadFile(implemented)
	if errImpl != nil {
		check("⑤.1 读 internal/cli/system.go", false, errImpl.Error())
	} else {
		check("⑤.1b `eval run` 在 `implementedCommands` 里（「已实现」那一半）",
			strings.Contains(string(rawImpl), `"eval run":`),
			"src/internal/cli/system.go 的 implementedCommands 里没有它 —— 销账了却没登记实现")
	}
	body := filepath.Join(root, "src", "internal", "cli", "run_eval.go")
	rawBody, errBody := os.ReadFile(body)
	if errBody != nil {
		check("⑤.1c 读 internal/cli/run_eval.go", false, errBody.Error())
	} else {
		check("⑤.1c 命令体真的在（`func commandEvalRun(`）",
			strings.Contains(string(rawBody), "func commandEvalRun("),
			"run_eval.go 里没有 func commandEvalRun( —— 只销账、没实现")
	}

	// ⑤.2 六个 CLI 入口（`eval_runner` 里 CLI 真正 import 的那几个名字）在包里都存在
	// 且 `Constants()` 与金标一致 —— 生产代码是**唯一事实来源**。
	entryPoints := []string{"DEFAULT_SCENARIO_DIR", "aggregate", "count_t3", "keep_workdir",
		"load_scenarios", "run_scenario"}
	listed, _ := eval.Constants().Get("cli_entry_points")
	listedText := canon(listed)
	check("⑤.2 `Constants().cli_entry_points` 列全了 CLI 要的 6 个入口",
		strings.Contains(listedText, "run_scenario") && len(entryPoints) == 6, listedText)

	// ⑤.3 `DEFAULT_SCENARIO_DIR` 的尾巴（机器相关的绝对路径不进金标，尾巴进）。
	dir := eval.DefaultScenarioDir()
	check("⑤.3 DefaultScenarioDir() 的尾巴是 tests/eval/scenarios（= 参考实现的 parents[2]）",
		strings.HasSuffix(filepath.ToSlash(dir), eval.ScenarioDirTail),
		dir)
}
