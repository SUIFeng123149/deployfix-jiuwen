// 命令：50 —— P5（`setup_wizard.py` 整模块迁移 + `deployfix setup` 命令体接线）的**真机验收**。
//
// 金标能冻住"判据"（`testdata/golden/setupwizard` 96 例），但**冻不住装配**：
// `deployfix setup` 的命令体到底接没接上、闸门关着时到底有没有**真**碰机器、
// `--json` 那一屏在真机上是不是这份形状、`setup` 到底还在不在"未迁移"表里 ——
// 那部分只能在真机上验。
//
// 必须在**仓库根**跑（下面用到的路径是相对的：`testdata/golden/setupwizard/…`、
// `internal/setupwizard/*.go`）。两平台都要跑，缺一个不算验收：
//
//	bash    /mnt/d/.new_project/_scratch/round_p5_1/accept_50_linux.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\round_p5_1\accept_50_windows.ps1
//
// 通过判据：最后一行 `ACCEPT_RESULT=PASS` 且退出码 0。`WARN` 不计入失败，但每条都带理由。
//
// # 纪律（`docs/dev/go-architecture.md` §10.4 第 55 条 / `run_all_acceptance.sh` 的文件头）
//
// 全程**零出网、零起容器、零真执行安装命令、零改用户目录**：
//   - **所有闸门全关**（`GateEnv` 恒空）：`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` /
//     `DEPLOYFIX_SETUPWIZARD_ALLOW_WRITE` / `DEPLOYFIX_CAPS_ALLOW_CONTAINER` /
//     `DEPLOYFIX_SELFCHECK_ALLOW_*` 一个都不开（`acceptance/netenv` 头部记着：真探本机
//     端口 / 真 `docker info` **曾经**把宿主网络打断 —— 当时本机 WSL 是 mirrored，见 `DECISIONS` D51）；
//   - 数据目录与配置文件 = `os.MkdirTemp` 造的临时目录（`config.WriteDefaultConfig` 写一份
//     默认配置，**不碰** `~/.deployfix`）；收尾整目录删除；
//   - 交互面**只喂假回答**（`SetupPrompt` 回一行文本），**不做真终端问答**；
//   - 两个落痕哨兵（`ExternalCalls` / `WriteCalls`）在每一档前后都判**零**。
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/cli"
	"deployfix/src/internal/config"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/setupwizard"
)

// version 与 `acceptance/32` 同口径（引擎版本由启动处给；Go 侧没有模块级常量）。
const version = "0.56.55"

var failures []string
var warnings []string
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

func warn(name, detail string) {
	warnings = append(warnings, name)
	fmt.Printf("WARN  %s —— %s\n", name, detail)
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	fmt.Printf("平台：%s/%s  仓库根：%s\n", runtime.GOOS, runtime.GOARCH, root)

	harness, err := newHarness()
	if err != nil {
		fmt.Println("FAIL  造临时环境:", err)
		os.Exit(1)
	}
	defer harness.cleanup()

	checkAssembly(harness)
	checkPlanReadOnly(harness)
	checkGatesAreLoud(harness)
	checkCLIWiring(harness)
	checkGoldenAndSource(harness, root)

	fmt.Println()
	if len(warnings) > 0 {
		fmt.Printf("WARN 项数：%d（不计入失败，逐条带理由，见上）\n", len(warnings))
	}
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	for _, name := range failures {
		fmt.Println("  -", name)
	}
	os.Exit(1)
}

// ── 临时环境 + 生产装配 ─────────────────────────────────────────────────────

type harness struct {
	home       string
	configFile string
	cliDeps    cli.Deps
	wizardDeps setupwizard.Deps
}

// emptyEnv 是所有闸门的"读环境"：恒空 = **全关着**（一次真进程 / 一次真写盘都不许发生）。
func emptyEnv(string) string { return "" }

func newHarness() (*harness, error) {
	home, err := os.MkdirTemp("", "accept50-")
	if err != nil {
		return nil, err
	}
	h := &harness{home: home, configFile: filepath.Join(home, "config.toml")}
	if _, err := config.WriteDefaultConfig(h.configFile, true); err != nil {
		return nil, fmt.Errorf("写默认配置失败: %w", err)
	}
	// 生产装配（与 `cmd/deployfix` 同一条路）：`internal/cli.System` 自己会把
	// `internal/setupwizard.System(...)` 的 deps 接上（三条注入点）。
	h.cliDeps = cli.System(cli.SystemOptions{
		Version: version, ProgName: "deployfix", Home: home, ConfigFile: h.configFile,
		Environ: emptyEnv, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{},
	})
	h.wizardDeps = setupwizard.System(setupwizard.SystemOptions{
		Version: version, Home: home, ConfigFile: h.configFile, GateEnv: emptyEnv,
	})
	return h, nil
}

func (h *harness) cleanup() {
	// 收尾：临时家目录整个删掉（**用户目录一个字节都没碰**）。
	_ = os.RemoveAll(h.home)
}

func (h *harness) configBytes() string {
	raw, err := os.ReadFile(h.configFile)
	if err != nil {
		return "<读不到：" + err.Error() + ">"
	}
	return string(raw)
}

// cliRun 跑一条命令，回 (退出码, stdout, stderr)。
func cliRun(deps cli.Deps, argv ...string) (int, string, string) {
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	deps.Stdout, deps.Stderr = stdout, stderr
	code := cli.Run(deps, argv)
	return code, stdout.String(), stderr.String()
}

// ── ① 装配面（结构即规格：按 `Deps` 的函数字段现算，不手抄清单）────────────────

// funcFields 按 `reflect` 取一个 `Deps` 里**每一个函数字段**的（名字, 值）。
//
// 为什么不手抄一张表：手抄的清单会在下次加钩子时静默过期（`docs/dev/go-architecture.md`
// §10.4 第 78 条）—— `internal/cli` 已经吃过一次（9 项的表停在 9，包涨到 15）。
func funcFields(deps any) []struct {
	Name  string
	Value any
} {
	value := reflect.ValueOf(deps)
	typ := value.Type()
	out := []struct {
		Name  string
		Value any
	}{}
	for index := 0; index < typ.NumField(); index++ {
		field := typ.Field(index)
		if field.Type.Kind() != reflect.Func {
			continue
		}
		out = append(out, struct {
			Name  string
			Value any
		}{field.Name, value.Field(index).Interface()})
	}
	return out
}

func checkAssembly(h *harness) {
	// ①.1 `setupwizard.System(...)` 的函数字段数 == 包自报的注入点数（两处都是写死的锚）。
	fields := funcFields(h.wizardDeps)
	check("①.1 setupwizard 装配：函数字段数 == InjectionPointCount",
		len(fields) == setupwizard.InjectionPointCount,
		fmt.Sprintf("字段 %d 个、包自报 %d 个", len(fields), setupwizard.InjectionPointCount))
	if len(fields) == 0 {
		check("①.2 setupwizard 装配逐项非 nil", false, "一个函数字段都没数到（reflect 用错了？）")
		return
	}
	// ①.2 逐项非 nil（**真判据**：`assemblyguard.InjectionMissing` 走 reflect.IsNil ——
	// 装箱进 `any` 之后 `== nil` 恒假，§10.4 第 69 条）。
	missing := []string{}
	for _, field := range fields {
		if assemblyguard.InjectionMissing(field.Value) {
			missing = append(missing, field.Name)
		}
	}
	check("①.2 setupwizard 装配逐项非 nil", len(missing) == 0, strings.Join(missing, "、"))

	// ①.3 `cli.Deps` 的三条开箱向导钩子都接上了（用户敲 `deployfix setup` 的前提）。
	points := cli.InjectionPoints()
	for _, name := range []string{"SetupRun", "SetupInteractive", "SetupPrompt"} {
		found := false
		broken := false
		for _, point := range points {
			if point.Name != name {
				continue
			}
			found = true
			broken = point.Missing(h.cliDeps)
		}
		check("①.3 cli.Deps."+name+" 在清单里且已接上", found && !broken,
			fmt.Sprintf("清单里有=%v、缺=%v", found, broken))
	}
	// ①.4 三个结果类型的 `to_dict()` 键序（客户端壳按字段名读；键序进契约）。
	check("①.4 ProvisionPlan.to_dict 的 8 键键序",
		strings.Join(fieldKeys(setupwizard.ProvisionPlan{}.ToObject()), ",") ==
			"backend,title,os,command,needs_elevation,available,licensing,detail",
		strings.Join(fieldKeys(setupwizard.ProvisionPlan{}.ToObject()), ","))
	step := setupwizard.StepResult{Key: "llm", Status: "ok", Title: "LLM", Detail: "d"}
	check("①.4 StepResult.to_dict 的 7 键键序（无 extra 时**不出现** extra）",
		strings.Join(fieldKeys(step.ToObject()), ",") ==
			"key,status,title,detail,actions,applied,changed",
		strings.Join(fieldKeys(step.ToObject()), ","))
	result := &setupwizard.SetupResult{ConfigPath: "<cfg>"}
	check("①.4 SetupResult.to_dict 的 4 键键序",
		strings.Join(fieldKeys(result.ToObject()), ",") == "steps,config_path,blocked,next",
		strings.Join(fieldKeys(result.ToObject()), ","))
}

// ── ② 计划生成（真机面第一档：纯只读那一屏）──────────────────────────────────

func checkPlanReadOnly(h *harness) {
	before := h.configBytes()
	setupwizard.ResetSentinels()

	// `deployfix setup --yes --json` = 客户端壳首启那一档（纯只读 + 机器可读）。
	prompted := false
	deps := h.cliDeps
	deps.SetupPrompt = func(string, io.Writer) string { prompted = true; return "" }
	code, stdout, stderr := cliRun(deps, "setup", "--yes", "--json")
	check("②.1 `setup --yes --json` 退出码 0（机器可读那一档恒 0）", code == cli.ExitOK,
		fmt.Sprintf("code=%d stderr=%q", code, stderr))
	check("②.2 只读那一档**不提问**", !prompted, "`--yes` 竟然调了 SetupPrompt")

	decoded, err := pyjson.DecodeObject([]byte(stdout))
	if err != nil {
		check("②.3 `--json` 的输出是一份 JSON", false, err.Error()+"｜"+firstLines(stdout, 3))
		return
	}
	check("②.3 `--json` 的键序是 steps/config_path/blocked/next",
		strings.Join(fieldKeys(decoded), ",") == "steps,config_path,blocked,next",
		strings.Join(fieldKeys(decoded), ","))

	steps := objectList(decoded, "steps")
	stepKeys := []string{}
	for _, step := range steps {
		stepKeys = append(stepKeys, stringField(step, "key"))
	}
	check("②.4 三步齐、顺序是 llm/container/selfcheck（`--no-selfcheck` 之外的默认）",
		strings.Join(stepKeys, ",") == "llm,container,selfcheck", strings.Join(stepKeys, ","))
	check("②.5 config_path 就是 CLI 那一个配置文件（读 A 写 B 是最难查的错）",
		stringField(decoded, "config_path") == h.configFile, stringField(decoded, "config_path"))
	// 闸门全关 ⇒ 能力表的两条探测都不许发生：容器后端必然"没检测到"，
	// LLM 必然"没有任何可用 provider" ⇒ 有阻断项（这句话是**判据**，不是观察）。
	check("②.6 闸门全关 ⇒ blocked=true（LLM 那一档必然阻断）",
		boolField(decoded, "blocked"), "blocked 应当是 true")

	// ②.7 零副作用：闸门关着时**一次子进程、一次写盘、一个字节的用户文件改动都没有**。
	check("②.7 零落痕（外部调用 0 / 写盘 0）",
		setupwizard.ExternalCalls() == 0 && setupwizard.WriteCalls() == 0,
		fmt.Sprintf("external=%d write=%d", setupwizard.ExternalCalls(), setupwizard.WriteCalls()))
	check("②.8 配置文件一个字节没动", h.configBytes() == before, "配置文件被改了")

	// ②.9 `--no-selfcheck` ⇒ 只剩两步（`--json` 那条路也要跟着变）。
	code, stdout, _ = cliRun(deps, "setup", "--yes", "--json", "--no-selfcheck")
	decoded, err = pyjson.DecodeObject([]byte(stdout))
	stepKeys = []string{}
	if err == nil {
		for _, step := range objectList(decoded, "steps") {
			stepKeys = append(stepKeys, stringField(step, "key"))
		}
	}
	check("②.9 `--no-selfcheck` ⇒ 只剩 llm/container 两步（退出码仍 0）",
		code == cli.ExitOK && strings.Join(stepKeys, ",") == "llm,container",
		fmt.Sprintf("code=%d steps=%v err=%v", code, stepKeys, err))
}

// ── ③ 闸门关着时如实回错（真机面第二档）──────────────────────────────────────

func checkGatesAreLoud(h *harness) {
	// ③.1 子进程闸门：真执行安装命令那一步**响亮回错**、点名环境变量、零落痕。
	setupwizard.ResetSentinels()
	ok, message := setupwizard.Provision(h.wizardDeps, map[string]any{}, "podman", "", nil)
	check("③.1 子进程闸门关着 ⇒ `Provision` 响亮回错并点名闸门",
		!ok && strings.Contains(message, "执行失败") &&
			strings.Contains(message, setupwizard.EnvAllowSubprocess),
		fmt.Sprintf("ok=%v message=%q", ok, message))
	check("③.1 子进程闸门关着 ⇒ 零落痕", setupwizard.ExternalCalls() == 0,
		fmt.Sprintf("external=%d", setupwizard.ExternalCalls()))

	// ③.1b 没有配方的后端 ⇒ 如实说"没有安装配方"（**不是**静默成功、也不是"试过了但失败"）。
	ok, message = setupwizard.Provision(h.wizardDeps, map[string]any{}, "nope-backend", "", nil)
	check("③.1b 没有安装配方 ⇒ 如实回错",
		!ok && strings.Contains(message, "没有 nope-backend 的安装配方"),
		fmt.Sprintf("ok=%v message=%q", ok, message))

	// ③.2 写盘闸门：交互档粘一个 key ⇒ **写不进用户配置**，原因点名闸门；配置与 `.bak` 都不动。
	before := h.configBytes()
	setupwizard.ResetSentinels()
	prompts := []string{}
	deps := h.cliDeps
	deps.SetupInteractive = func() bool { return true }
	deps.SetupPrompt = func(prompt string, out io.Writer) string {
		prompts = append(prompts, prompt)
		return "sk-should-not-land"
	}
	_, stdout, _ := cliRun(deps, "setup")
	check("③.2 写盘闸门关着 ⇒ 向导如实报告「写入配置失败」并点名闸门",
		strings.Contains(stdout, "写入配置失败") &&
			strings.Contains(stdout, setupwizard.EnvAllowWrite),
		firstLines(stdout, 6))
	check("③.2 写盘闸门关着 ⇒ 配置文件一个字节没动、`.bak` 都没出现",
		h.configBytes() == before && !fileExists(h.configFile+".bak"), "配置文件被改了")
	check("③.2 写盘闸门关着 ⇒ 零落痕",
		setupwizard.ExternalCalls() == 0 && setupwizard.WriteCalls() == 0,
		fmt.Sprintf("external=%d write=%d", setupwizard.ExternalCalls(), setupwizard.WriteCalls()))
	check("③.2 交互档**真的提问了**（否则上面那条「零副作用」可能只是没走到）",
		len(prompts) > 0, fmt.Sprintf("prompts=%v", prompts))

	// ③.3 容器环境探测闸门：复用 `capabilities` 那道，同样响亮 + 零落痕。
	setupwizard.ResetSentinels()
	_, err := h.wizardDeps.DesktopPath()
	check("③.3 容器探测闸门关着 ⇒ DesktopPath 如实回错并点名它复用的那道闸门",
		err != nil && strings.Contains(err.Error(), "DEPLOYFIX_CAPS_ALLOW_CONTAINER"),
		fmt.Sprintf("%v", err))
	check("③.3 容器探测闸门关着 ⇒ 零落痕", setupwizard.ExternalCalls() == 0,
		fmt.Sprintf("external=%d", setupwizard.ExternalCalls()))
}

// ── ④ CLI 命令体真的接了（不是"未迁移"）──────────────────────────────────────

func checkCLIWiring(h *harness) {
	implemented := map[string]bool{}
	for _, path := range cli.ImplementedCommands() {
		implemented[path] = true
	}
	if !implemented["setup"] {
		check("④.1 `setup` 在已实现清单里", false, "还在「未迁移」档？")
	} else {
		check("④.1 `setup` 在已实现清单里", true, "")
	}
	module, _, registered := cli.ResolveNotMigrated("setup")
	check("④.2 `setup` **不在**未迁移登记里（销账，不是「半跑」）", !registered, module)

	// ④.3 `setup --help` 照常可用（帮助是纯规格，一条命令都不需要那一层实现）。
	code, stdout, _ := cliRun(h.cliDeps, "setup", "--help")
	check("④.3 `setup --help` 退出码 0 + 有用法行",
		code == cli.ExitOK && strings.Contains(stdout, "Usage: "), fmt.Sprintf("code=%d", code))

	// ④.4 阻断 ⇒ 退出码 **1（业务失败）**，而不是 3（"这一步没做"）。
	code, stdout, stderr := cliRun(h.cliDeps, "setup", "--yes")
	check("④.4 有阻断项 ⇒ 退出码 1（业务失败）且**不是** 3（未迁移）",
		code == cli.ExitBusiness && code != cli.ExitNotMigrated,
		fmt.Sprintf("code=%d stderr=%q", code, stderr))
	check("④.5 阻断那一条的文案是参考实现那句",
		strings.Contains(stdout, "存在阻断项：按上面的动作补齐后重跑 deployfix setup"),
		firstLines(stdout, 4))
	check("④.6 人读那一档有面板 + 三步逐行",
		strings.Contains(stdout, "妙手（DeployFix）开箱向导") &&
			strings.Contains(stdout, "1. LLM — ") &&
			strings.Contains(stdout, "3. 部署前自检 — "), firstLines(stdout, 8))
	check("④.7 **不许**出现「这一步没做」（那是未迁移的形状）",
		!strings.Contains(stdout+stderr, "这一步没做"), firstLines(stdout, 3))

	// ④.8 `--backend` 逐字进 `_setup_provision`（`backend_override or backend_key`）。
	// 这里只判"转下去了"：真装那一步在 ③.1 已经被闸门如实拦住。
	check("④.8 `--backend` 是合法 flag 且被接受（用法错误会是退出码 2）",
		func() bool {
			code, _, _ := cliRun(h.cliDeps, "setup", "--yes", "--backend", "podman", "--json")
			return code == cli.ExitOK
		}(), "带 --backend 的只读调用应当也是 0")
}

// ── ⑤ 金标与源码面 ───────────────────────────────────────────────────────────

func checkGoldenAndSource(h *harness, root string) {
	dir := filepath.Join(root, "src", "testdata", "golden", "setupwizard")
	cases := loadJSON(filepath.Join(dir, "cases.json"))
	expected := loadJSON(filepath.Join(dir, "expected.json"))
	if cases == nil || expected == nil {
		check("⑤.1 金标域可读（cases.json + expected.json）", false, "读不到 "+dir)
		return
	}
	rawCases, _ := cases["cases"].([]any)
	ids := []string{}
	seen := map[string]int{}
	for _, raw := range rawCases {
		row, _ := raw.(map[string]any)
		id, _ := row["id"].(string)
		ids = append(ids, id)
		seen[id]++
	}
	duplicated := []string{}
	for id, count := range seen {
		if count > 1 || id == "" {
			duplicated = append(duplicated, id)
		}
	}
	check("⑤.1 用例 id **唯一且非空**", len(duplicated) == 0, strings.Join(duplicated, "、"))
	bucket, _ := expected["cases"].(map[string]any)
	missing := []string{}
	for id := range seen {
		if _, ok := bucket[id]; !ok {
			missing = append(missing, id)
		}
	}
	extra := []string{}
	for id := range bucket {
		if _, ok := seen[id]; !ok {
			extra = append(extra, id)
		}
	}
	check("⑤.2 `expected` 的键与 `cases` 的 id **逐个相等**（不多不少）",
		len(missing) == 0 && len(extra) == 0,
		fmt.Sprintf("缺 %v、多 %v", missing, extra))
	check("⑤.3 用例条数 == 97", len(ids) == 97, fmt.Sprintf("实际 %d", len(ids)))

	// ⑤.4 闸门只许声明在 `gates.go`、只许挂在 `system.go` 的生产原语上：
	// 判据文件里的 `DEPLOYFIX_` **字符串字面量**一个都不许有（注释里提到不算）。
	for _, name := range []string{"setupwizard.go", "system.go"} {
		offenders := stringLiterals(filepath.Join(root, "src", "internal", "setupwizard", name), "DEPLOYFIX_")
		check("⑤.4 internal/setupwizard/"+name+" 里没有 `DEPLOYFIX_` 裸字面量",
			len(offenders) == 0, strings.Join(offenders, "、"))
	}
	// ⑤.5 阳性对照：`gates.go` **必须**声明那两道（否则 ⑤.4 可能只是"整个包都没提闸门"）。
	gates := stringLiterals(filepath.Join(root, "src", "internal", "setupwizard", "gates.go"), "DEPLOYFIX_")
	joined := strings.Join(gates, "、")
	check("⑤.5 阳性对照：gates.go 里声明了两道闸门（写盘本层新增 + 子进程复用）",
		strings.Contains(joined, setupwizard.EnvAllowWrite) &&
			strings.Contains(joined, setupwizard.EnvAllowSubprocess), joined)

	// ⑤.6 `internal/cli/notmigrated.go` 里**不再**有 `setup` 那条登记（销账要看得见）。
	notMigratedSource, err := os.ReadFile(filepath.Join(root, "src", "internal", "cli", "notmigrated.go"))
	if err != nil {
		check("⑤.6 读 internal/cli/notmigrated.go", false, err.Error())
	} else {
		text := string(notMigratedSource)
		check("⑤.6 `notmigrated.go` 里没有 `\"setup\": {` 那条登记",
			!strings.Contains(text, "\"setup\": {"), "旧登记还在？")
	}

	warn("真执行安装命令 / 真交互粘贴 key **没跑**（闸门全关 + 不碰真终端）",
		"本机纪律：`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` / `DEPLOYFIX_SETUPWIZARD_ALLOW_WRITE` "+
			"/ `DEPLOYFIX_CAPS_ALLOW_CONTAINER` 一律不开（`run_all_acceptance.sh` 的文件头写着"+
			"为什么）。上面判的是**闸门关着时如实回错 + 零落痕**；真装那一步留给用户主动跑。")
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func loadJSON(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

func fieldKeys(obj *pyjson.Object) []string {
	out := []string{}
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	return out
}

func objectList(obj *pyjson.Object, key string) []*pyjson.Object {
	value, _ := obj.Get(key)
	items, _ := value.([]any)
	out := []*pyjson.Object{}
	for _, item := range items {
		if entry, ok := item.(*pyjson.Object); ok {
			out = append(out, entry)
		}
	}
	return out
}

func stringField(obj *pyjson.Object, key string) string {
	value, _ := obj.Get(key)
	text, _ := value.(string)
	return text
}

func boolField(obj *pyjson.Object, key string) bool {
	value, _ := obj.Get(key)
	flag, _ := value.(bool)
	return flag
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func firstLines(text string, count int) string {
	lines := strings.Split(text, "\n")
	if len(lines) > count {
		lines = lines[:count]
	}
	return strings.Join(lines, "|")
}

// stringLiterals 扫一个 Go 源文件里的**字符串字面量**，回含 needle 的那些
// （口径与 `acceptance/40` ⑫.7 / `internal/cli` 的源码守卫一致：注释里提到不算）。
func stringLiterals(path string, needle string) []string {
	source, err := os.ReadFile(path)
	if err != nil {
		return []string{"<读不到：" + err.Error() + ">"}
	}
	parsed, err := parser.ParseFile(token.NewFileSet(), path, source, 0)
	if err != nil {
		return []string{"<解析失败：" + err.Error() + ">"}
	}
	offenders := []string{}
	ast.Inspect(parsed, func(node ast.Node) bool {
		literal, ok := node.(*ast.BasicLit)
		if ok && literal.Kind == token.STRING && strings.Contains(literal.Value, needle) {
			offenders = append(offenders, literal.Value)
		}
		return true
	})
	return offenders
}
