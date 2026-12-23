// acceptance/60 —— **第十一批 · H 轨的真机验收**（CLI 命令体装配：26 条"判据层已迁完、
// 只差接线"的命令）。
//
// 跑法（**必须在仓库根**：本程序按相对路径读源码与 `testdata/`）：
//
//	cd /mnt/d/.new_project/deployfix && go run ./acceptance/60
//	（两平台：Linux 侧同源跑 + `GOOS=windows go build ./acceptance/60` 交叉编译 rc=0）
//
// 四组判据（每一组都**现算**，不靠人记）：
//
//	① **注入面三方对账**：`reflect` 现算 `Deps` 的函数字段数 == `injectionPoints` 条数
//	   == `InjectionPointCount()`；且**逐项 drop → `Require()` 当场点名那一个**。
//	   （第十批之前这里是"三份清单"，腐坏得没声音 —— 这条判据是那一课的直接产物。）
//	② **覆盖账本**：命令树的**每一条**都恰好落在"已实现"或"未迁移登记"一边；
//	   两个桶不重叠、不残留过期条目；且 `已实现 + 未迁移 == 有命令体的命令`全体
//	   （**分片对账**：问的是关系，不是"未迁移还有几条"——见 ②.4 的注释）。
//	③ **新接的命令逐条真跑**（注入钩子 + 断言退出码 + stdout 关键行）——
//	   这一组是"接线真的通了"的唯一证据：金标冻判据、**冻不住装配**。
//	④ **未迁移的那些仍然一个钩子都不碰**：计数钩子跑它们，`touched` 必须为空、
//	   stdout 必须为空、退出码必须是 `ExitNotMigrated`（3）且文案点名模块；
//	   受检集合空着时**如实 WARN**（不是 PASS —— 一空就跑绿同样是假绿）。
//
// 一处**如实说明**：本程序**不读** `testdata/golden/**`（`go-lessons` 第 227 条：
// 验收程序认**运行时相对路径**，别用编译期路径）—— 这一轨的判据全在"装配 + 账本"上，
// 金标域（`checker` / `evalrun` / `gc` / `diag` / `selfcheck` / `winservice` /
// `connections` / `kb` / `toolchain` / `deps`）的对账在各自的金标重放里。
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/checker"
	"deployfix/src/internal/cli"
	"deployfix/src/internal/clientshell"
	"deployfix/src/internal/connections"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/diag"
	"deployfix/src/internal/doctor"
	"deployfix/src/internal/engine"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/eval"
	"deployfix/src/internal/install"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/release"
	"deployfix/src/internal/remote"
	"deployfix/src/internal/secrets"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/setupwizard"
	"deployfix/src/internal/toolchain"
	"deployfix/src/internal/ui"
	"deployfix/src/internal/winservice"
)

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
	fmt.Printf("平台：%s/%s  包目录：internal/cli\n", runtime.GOOS, runtime.GOARCH)
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	fmt.Printf("工作目录（**必须是仓库根**）：%s\n", root)
	if _, err := os.Stat(filepath.Join(root, "src", "internal", "cli", "cli.go")); err != nil {
		fmt.Println("FAIL  不在仓库根跑（找不到 internal/cli/cli.go）：", err)
		os.Exit(1)
	}

	checkInjectionSurface()
	checkCoverageLedger()
	checkWiredCommandsRun()
	checkNotMigratedUntouched()

	fmt.Println()
	if len(warnings) > 0 {
		fmt.Printf("WARN 项数：%d（不计入失败，逐条带理由，见上）\n", len(warnings))
	}
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）：%s\n", len(failures), strings.Join(failures, "、"))
	os.Exit(1)
}

// ── ① 注入面：三方对账 + 逐项 drop 点名 ─────────────────────────────────────

func checkInjectionSurface() {
	typ := reflect.TypeOf(cli.Deps{})
	funcFields := []string{}
	for index := 0; index < typ.NumField(); index++ {
		field := typ.Field(index)
		if field.Type.Kind() == reflect.Func {
			funcFields = append(funcFields, field.Name)
		}
	}
	points := cli.InjectionPoints()
	check("①.1 reflect 现算 `Deps` 的函数字段数 > 0", len(funcFields) > 0,
		fmt.Sprintf("%d", len(funcFields)))
	check("①.2 函数字段数 == 注入点清单条数 == `InjectionPointCount()`",
		len(funcFields) == len(points) && len(points) == cli.InjectionPointCount(),
		fmt.Sprintf("字段 %d / 清单 %d / 自报 %d",
			len(funcFields), len(points), cli.InjectionPointCount()))
	known := map[string]bool{}
	for _, point := range points {
		known[point.Name] = true
	}
	missing := []string{}
	for _, name := range funcFields {
		if !known[name] {
			missing = append(missing, name)
		}
	}
	check("①.3 清单里的名字逐字等于字段名（一个都不漏）", len(missing) == 0,
		strings.Join(missing, "、"))

	// 逐项 drop → 必须 panic 且**点名那一个**（走唯一清单的 `Drop`）。
	base := productionDeps()
	bad := []string{}
	for _, point := range points {
		func() {
			broken := base
			point.Drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					bad = append(bad, point.Name+"（没 panic）")
					return
				}
				message := fmt.Sprint(recovered)
				if !strings.Contains(message, point.Name) {
					bad = append(bad, point.Name+"（panic 没点名）")
				}
			}()
			broken.Require()
		}()
	}
	check(fmt.Sprintf("①.4 逐项 drop %d 个必须当场点名 panic", len(points)), len(bad) == 0,
		strings.Join(bad, "、"))
}

// productionDeps 造一份**生产装配**（`cli.System`），所有钩子齐全。
//
// 家目录用临时目录（不碰真机器）；`Environ` 回空串 ⇒ 所有闸门**默认关着**
// （这一档仍然要走完全部判据：闸门关着的文案是"未执行"，不是"失败"）。
func productionDeps() cli.Deps {
	home, err := os.MkdirTemp("", "df-cli-")
	if err != nil {
		panic(err)
	}
	return cli.System(cli.SystemOptions{
		Version: "0.56.55", ProgName: "deployfix", Home: home,
		ConfigFile: filepath.Join(home, "config.toml"),
		Environ:    func(string) string { return "" },
		Stdout:     &bytes.Buffer{}, Stderr: &bytes.Buffer{},
		ConnectionsEnv: map[string]string{"DEPLOYFIX_HOME": home},
	})
}

// ── ② 覆盖账本 ──────────────────────────────────────────────────────────────

func checkCoverageLedger() {
	paths := cli.CommandPaths()
	check("②.1 命令树非空（否则这条守卫会假绿）", len(paths) > 0,
		fmt.Sprintf("%d 条", len(paths)))

	implemented := map[string]bool{}
	for _, path := range cli.ImplementedCommands() {
		implemented[path] = true
	}
	registered := map[string]bool{}
	for _, path := range cli.NotMigratedCommands() {
		registered[path] = true
	}
	unowned := []string{}
	both := []string{}
	// 回退登记（`kb search` → `kb`）与**精确登记**分得开：前者只用来回答"运行时那条文案从哪来"，
	// 记账必须是精确的（下面 ②.2b）。
	loose := []string{}
	for _, path := range paths {
		inImplemented := implemented[path]
		_, _, inRegistered := cli.ResolveNotMigrated(path)
		if !inImplemented && !inRegistered && cli.CommandHasOwnBody(path) {
			unowned = append(unowned, path)
		}
		if inImplemented && registered[path] {
			both = append(both, path)
		}
		if !inImplemented && cli.CommandHasOwnBody(path) && !registered[path] {
			loose = append(loose, path)
		}
	}
	check("②.2 每条有命令体的命令都恰好落在一边", len(unowned) == 0 && len(both) == 0,
		"无归属："+strings.Join(unowned, "、")+"／两边都占："+strings.Join(both, "、"))
	// ⚠ 这一条是第十一批 H 轨的**反证发现的缺口**（见 docs_section ⑦）：只靠父组回退的登记
	// 会让"把一条命令从已实现清单里删掉"静默通过（父组的模块名还是错的）。
	check("②.2b 有命令体的命令必须**精确**登记（不许只靠父组回退）", len(loose) == 0,
		strings.Join(loose, "、"))

	stale := []string{}
	known := map[string]bool{}
	for _, path := range paths {
		known[path] = true
	}
	for _, path := range cli.NotMigratedCommands() {
		if !known[path] {
			stale = append(stale, path)
		}
	}
	for _, path := range cli.ImplementedCommands() {
		if !known[path] {
			stale = append(stale, path)
		}
	}
	check("②.3 两张清单里没有过期条目（都在命令树里）", len(stale) == 0,
		strings.Join(stale, "、"))

	// ②.4 —— **分片对账（关系），不钉"未迁移还有几条"这个数**。
	//
	// ⚠ 这一条原先是「未迁移里有命令体的条数 ≥ 14」这个**下限**。它在**第十二批必然过期**：
	// 第十二批把命令体接完了（`implementedCommands` 49 → 56、`notMigrated` 8 → 1，只剩
	// `ask`）⇒ 那个数**合法地**掉到 1，判据红成「只有 1 条（下限 14）」。
	// 这跟上一个批次刚修过的 `acceptance/56` ⑤.1 是**同一个毛病**（原断言"`eval run` 仍在
	// 未迁移表里"在接线后必然过期）：**下限型判据会把"还没接"钉成永久判据，
	// 于是每推进一批就要有人来改一次数字**——那不是判据，是台账。
	// 所以这里**不再问"未迁移还有几条"**（也从 14 改成 1 那种"换个数字继续钉"里跳出来），
	// 改成问两个**关系**（两边都是现算的分片，与条数无关）：
	//
	//	① `已实现 + 未迁移 == 有命令体的命令`**全体**（不重不漏、也没有第三桶）；
	//	② 两张清单里的**每一条都真的有命令体**。
	//
	// 这两条才是原来那个下限想防的东西——**"登记表塌了，守卫会假绿"**。塌法有两种，
	// 都不是"条数变少"：
	//   - 账本里出现**没有命令体**的条目：`runCommand` 只在**有体**的命令上分派
	//     （`cli.go::CommandHasOwnBody` 的注释）⇒ 那条登记一辈子不会被读，
	//     ④ 组的受检集合也不再等于未迁移表全体 ⇒ ④ 变成一张**没人判的表**；
	//   - 有命令体的命令**两边都不在**：②.2 已从"逐条"那一侧拦下，这里是它的**总数**复核。
	//
	// 至于"未迁移只剩 `ask`"这件事**本身**，判据在 ④ 组（真跑：退出码 3 + 点名模块 +
	// 一个注入点都不碰）+ ②.3（清单一律在命令树里）。`ask` 缺的是什么，登记原文在
	// `internal/cli/notmigrated.go`（`"ask": {…}`）：**不是判据层缺东西** ——
	// 意图判定 / 路径判定 / 部署要求 / 确认卡都已迁（`internal/intake` +
	// `internal/web/ask.go` 13 条分支 + `agent.AskEntryLines`），缺的是**两块交互原语**：
	// ① **带 EOF 语义的读行原语**（`typer.prompt` 的 `EOFError` 对位 —— Go 侧那口读行把
	// EOF 折成空串，硬接会在管道/CI 里把 EOF 当成"再问一次"**死循环**）；
	// ② **不回显读一行**（模板密值参数 `param.secret=True`；也是 `remote secret set`
	// 交互档的同一处缺口）。
	// ⚠ **有意不写成"未迁移必须恰好是 {ask}"**：那样下一次销账（两块原语补上、`ask` 迁完）
	// 又要把同一个坑挪给下一个人 —— 与"把 14 改成 1"是同一种错。
	ownBodyPaths := []string{}
	for _, path := range paths {
		if cli.CommandHasOwnBody(path) {
			ownBodyPaths = append(ownBodyPaths, path)
		}
	}
	deadLedger := []string{}
	for _, path := range cli.NotMigratedCommands() {
		if !cli.CommandHasOwnBody(path) {
			deadLedger = append(deadLedger, "未迁移:"+path)
		}
	}
	for _, path := range cli.ImplementedCommands() {
		if !cli.CommandHasOwnBody(path) {
			deadLedger = append(deadLedger, "已实现:"+path)
		}
	}
	accounted := len(cli.ImplementedCommands()) + len(cli.NotMigratedCommands())
	registeredOwnBody := 0
	for _, path := range cli.NotMigratedCommands() {
		if cli.CommandHasOwnBody(path) {
			registeredOwnBody++
		}
	}
	fmt.Printf("      账本：命令 %d 条（有命令体的 %d 条）= 已实现 %d + 未迁移 %d"+
		"（未迁移里有命令体 %d —— ④ 组的受检集合）\n",
		len(paths), len(ownBodyPaths), len(cli.ImplementedCommands()),
		len(cli.NotMigratedCommands()), registeredOwnBody)
	check("②.4 已实现 + 未迁移 == 有命令体的命令全体，且每一条都有命令体（分片对账，不钉条数）",
		accounted == len(ownBodyPaths) && len(deadLedger) == 0,
		fmt.Sprintf("有命令体 %d 条 ≠ 已实现 %d + 未迁移 %d；无命令体的账本条目：%s",
			len(ownBodyPaths), len(cli.ImplementedCommands()),
			len(cli.NotMigratedCommands()), strings.Join(deadLedger, "、")))
	check("②.5 已实现清单里有本批的 28 条（23 条主线 + G 交付后的 5 条 kb*）",
		len(cli.ImplementedCommands()) >= 43,
		fmt.Sprintf("已实现 %d 条（下限 43）", len(cli.ImplementedCommands())))
}

// ── ③ 新接的 23 条：逐条**真跑**（注入钩子 + 退出码 + stdout 关键行）────────────

// countingDeps 是"只计数"的一套注入点（④ 组与 ③ 组的底座）。
func countingDeps(touched *[]string) cli.Deps {
	note := func(name string) { *touched = append(*touched, name) }
	return cli.Deps{
		Version: "0.56.55", ProgName: "deployfix", Width: 80,
		Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{},
		LoadConfig:       func() (map[string]any, error) { note("LoadConfig"); return map[string]any{}, nil },
		SettingsSnapshot: func() map[string]any { note("SettingsSnapshot"); return map[string]any{} },
		SettingsApply:    func([]any) (map[string]any, error) { note("SettingsApply"); return map[string]any{}, nil },
		Templates:        func() ([]any, error) { note("Templates"); return nil, nil },
		ToolList:         func(map[string]any) ([]any, error) { note("ToolList"); return nil, nil },
		ToolImage:        func(string) (string, bool) { note("ToolImage"); return "", false },
		ToolsDir:         func(map[string]any) string { note("ToolsDir"); return "" },
		ListRemotes:      func() ([]any, error) { note("ListRemotes"); return nil, nil },
		Sessions:         func(int) ([]any, error) { note("Sessions"); return nil, nil },
		EngineStart: func(map[string]any, string, int, float64) (*engine.Info, error) {
			note("EngineStart")
			return nil, nil
		},
		EngineStop:      func(map[string]any, float64) (bool, error) { note("EngineStop"); return false, nil },
		EngineStatus:    func(map[string]any) (*engine.Info, error) { note("EngineStatus"); return nil, nil },
		EngineTokenPath: func(map[string]any) string { note("EngineTokenPath"); return "" },
		EngineServe:     func(string, int) error { note("EngineServe"); return nil },
		PickFolder:      func([]string, io.Writer) int { note("PickFolder"); return 0 },
		SetupRun: func(setupwizard.RunSetupOptions) (*setupwizard.SetupResult, error) {
			note("SetupRun")
			return &setupwizard.SetupResult{}, nil
		},
		SetupInteractive: func() bool { note("SetupInteractive"); return false },
		SetupPrompt:      func(string, io.Writer) string { note("SetupPrompt"); return "" },
		DoctorRun: func(doctor.CommandOptions) (doctor.CommandResult, error) {
			note("DoctorRun")
			return doctor.CommandResult{}, nil
		},
		InitConfig: func(bool) (string, error) { note("InitConfig"); return "", nil },
		ConfigUserValues: func() (map[string]any, bool, error) {
			note("ConfigUserValues")
			return nil, false, nil
		},
		CheckRun: func(checker.CommandOptions) (checker.CommandResult, error) {
			note("CheckRun")
			return checker.CommandResult{}, nil
		},
		EvalScenarios: func(string) ([]eval.ScenarioSpec, error) { note("EvalScenarios"); return nil, nil },
		EvalRunScenario: func(eval.ScenarioSpec, map[string]any, string, bool) (*pyjson.Object, error) {
			note("EvalRunScenario")
			return nil, nil
		},
		EvalAggregate: func([]*pyjson.Object, int) (*pyjson.Object, error) {
			note("EvalAggregate")
			return nil, nil
		},
		EvalKeepWorkdir: func(string, bool) error { note("EvalKeepWorkdir"); return nil },
		EvalWorkdirBase: func() string { note("EvalWorkdirBase"); return "" },
		EvalSleep:       func(float64) { note("EvalSleep") },
		GCToolsRemove:   func() ([]string, error) { note("GCToolsRemove"); return nil, nil },
		GCPruneSessions: func(int, int) ([]string, error) { note("GCPruneSessions"); return nil, nil },
		GCPruneOrphans:  func() ([]string, error) { note("GCPruneOrphans"); return nil, nil },
		GCStalePIDs:     func() (map[string][]int, error) { note("GCStalePIDs"); return nil, nil },
		GCKillPIDs:      func(string, []int) map[int]bool { note("GCKillPIDs"); return nil },
		DiagCollect:     func(diag.CollectOptions) *diag.Bundle { note("DiagCollect"); return diag.NewBundle() },
		DiagWrite:       func(*diag.Bundle, string) (string, error) { note("DiagWrite"); return "", nil },
		PrepareProject: func(string, *string) (*models.ProjectProfile, error) {
			note("PrepareProject")
			profile := models.NewProjectProfile("")
			return &profile, nil
		},
		// v0.56.156（注入点 120）：`up demo` 的魔法值解析。假件回空串 = 「不是样例关键词」，
		// 于是这些只计数的命令照旧把参数当路径 —— 一个文件都不会往磁盘上写。
		DemoProject: func(string) (string, error) { note("DemoProject"); return "", nil },
		CollectEnv: func() *envfingerprint.Fingerprint {
			note("CollectEnv")
			return &envfingerprint.Fingerprint{}
		},
		SelfcheckComposeFacts: func(string) ([]int, []string) { note("SelfcheckComposeFacts"); return nil, nil },
		ReadProjectMeta:       func(string) *pyjson.Object { note("ReadProjectMeta"); return pyjson.NewObject() },
		SelfcheckRun: func(selfcheck.Options) *selfcheck.Report {
			note("SelfcheckRun")
			return &selfcheck.Report{}
		},
		ToolSpec:     func(string) (*toolchain.Spec, bool) { note("ToolSpec"); return nil, false },
		ToolKeys:     func() []string { note("ToolKeys"); return nil },
		ToolVersions: func(*toolchain.Spec) []string { note("ToolVersions"); return nil },
		ToolInstall: func(*toolchain.Spec, map[string]any, toolchain.InstallOptions) (string, error) {
			note("ToolInstall")
			return "", nil
		},
		ToolRemove: func(string, map[string]any) (bool, error) { note("ToolRemove"); return false, nil },
		DepsDetect: func(string, string, string) ([]deps.Dependency, error) {
			note("DepsDetect")
			return nil, nil
		},
		DepsEnsure: func([]deps.Dependency, string) ([]string, error) { note("DepsEnsure"); return nil, nil },
		DepsDown:   func(string) (string, error) { note("DepsDown"); return "", nil },
		KBSearch: func(map[string]any, string, int) (*kb.SearchResult, error) {
			note("KBSearch")
			return nil, nil
		},
		KBCases: func(map[string]any, string) ([]*kb.FixCase, error) { note("KBCases"); return nil, nil },
		// 第十一批追加（G 轨交付 KB 写面之后）：`kb` 写面/出网面的 8 条钩子。
		// ⚠ 这一份是**第三处手拼 Deps**（前两处：`internal/cli/notmigrated_test.go` 与
		// `acceptance/32`）—— 加钩子时三处都要长；漏了它**当场** panic 点名（本轨实测过一次）。
		KBSetCaseStatus: func(map[string]any, string, string) (bool, error) {
			note("KBSetCaseStatus")
			return false, nil
		},
		KBAddVote: func(map[string]any, string, int) (int, bool, error) {
			note("KBAddVote")
			return 0, false, nil
		},
		KBDropDocs: func(map[string]any, string) (int, error) { note("KBDropDocs"); return 0, nil },
		KBReindexState: func(map[string]any) (bool, string, error) {
			note("KBReindexState")
			return false, "", nil
		},
		KBReindex: func(map[string]any) (int, error) { note("KBReindex"); return 0, nil },
		KBIngest: func(map[string]any, []string, string, int) ([]kb.KBDoc, []string, error) {
			note("KBIngest")
			return nil, nil, nil
		},
		KBIndexDocs: func(map[string]any, []kb.KBDoc) (int, error) {
			note("KBIndexDocs")
			return 0, nil
		},
		KBGithubToken: func(map[string]any) string { note("KBGithubToken"); return "" },
		AgentStdio:    func(map[string]any) int { note("AgentStdio"); return 0 },
		ServicePlan: func(string, string, string, string) winservice.ServicePlan {
			note("ServicePlan")
			return winservice.ServicePlan{}
		},
		ServicePlanUninstall: func(string) winservice.ServicePlan {
			note("ServicePlanUninstall")
			return winservice.ServicePlan{}
		},
		ServiceApply: func(winservice.ServicePlan, bool) winservice.ServiceResult {
			note("ServiceApply")
			return winservice.ServiceResult{}
		},
		ServiceDescribe: func() *pyjson.Object { note("ServiceDescribe"); return pyjson.NewObject() },
		ServiceStatus:   func(string) *pyjson.Object { note("ServiceStatus"); return pyjson.NewObject() },
		Confirm:         func(string, bool) (bool, error) { note("Confirm"); return true, nil },
		RemoteAdd: func(string, connections.AddOptions) (connections.Entry, error) {
			note("RemoteAdd")
			return connections.NewEntry(), nil
		},
		RemoteGet: func(string) (connections.Entry, error) {
			note("RemoteGet")
			return connections.NewEntry(), nil
		},
		RemoteRemove:  func(string) (bool, error) { note("RemoteRemove"); return false, nil },
		RemoteEntries: func() ([]connections.Entry, error) { note("RemoteEntries"); return nil, nil },
		RemoteHealth: func(connections.Entry, int) (connections.HealthResult, error) {
			note("RemoteHealth")
			return connections.HealthResult{}, nil
		},
		RemoteCheckAll: func(int) ([]connections.HealthResult, error) {
			note("RemoteCheckAll")
			return nil, nil
		},
		RemoteUpdateProbe: func(string, remote.ProbeResult) error { note("RemoteUpdateProbe"); return nil },
		RemoteCapabilities: func(bool, int, []string) (connections.MergedCapabilities, error) {
			note("RemoteCapabilities")
			return connections.NewMergedCapabilities(), nil
		},

		// ── 第十二批新增的 38 个钩子（S 轨 + S2 轨把命令体接完之后）────────────────────
		//
		// 为什么必须补：`internal/cli.Run` 对**每一条已实现命令**都先 `deps.Require()`
		// （`run.go:22-26`）⇒ 这一份手搓 `Deps` 少一个钩子就**当场 panic 点名**
		// （第十二批真炸过一次：`RESULT 60 rc=2`，panic 一次点名这 38 个名字）。
		// ③ 组**没有**这些命令的用例，但"少一个就 panic"这条判据与用例无关。
		//
		// 取值口径（逐条照 `internal/cli` 的命令体与 `system_*.go` 的生产实现挑，
		// **一个都不许让命令报假的成功**——四类，一类一句话）：
		//
		//	甲 **读面/计数面**：回"这一档没有配置"的空值（nil / "" / false）——
		//	   命令体各自都有"没有 / 未找到 / 未执行"那一档的响亮分支；
		//	乙 **写面/动作面**：**回 `notWired` 错误** —— 零值会被命令体打成
		//	   「✓ 已存入凭据库 / ✓ 已导出 / ✓ 安装完成」，那正是本文件通篇在防的假成功；
		//	丙 **返回退出码的钩子**：回 `cli.ExitNotMigrated`（3 = "这一步没做"），**不是** 0；
		//	丁 **指针类**：命令体**有**"没回结果 ⇒ 非 0"那一档的给 nil（让它走那一档），
		//	   **没有**那一档的（`ClientPlanInstall`）回 乙；纯值结构体照零值（它们的
		//	   `OK()` / `Ok()` 为假 ⇒ 命令体本来就走非 0 那一支）。

		// ── 第十二批 · S 轨：`report` / `replay` / `rollback`（甲 + 乙）──────────────
		SessionGet: func(string) (*pyjson.Object, error) { note("SessionGet"); return nil, nil },
		SessionCommands: func(string) ([]*pyjson.Object, error) {
			note("SessionCommands")
			return nil, nil
		},
		SessionPatches: func(string) ([]*pyjson.Object, error) {
			note("SessionPatches")
			return nil, nil
		},
		SessionDir:       func(string) string { note("SessionDir"); return "" },
		TranscriptIsFile: func(string) bool { note("TranscriptIsFile"); return false },
		ReplayRun:        func(string, bool) (int, error) { note("ReplayRun"); return 0, nil },
		GitDiffStat:      func(string) (string, error) { note("GitDiffStat"); return "", nil },
		ReportCase:       func(string) (*ui.ReportCase, error) { note("ReportCase"); return nil, nil },
		WriteUserFile: func(string, string) error {
			note("WriteUserFile")
			return notWired("写用户文件（`report --out` 的落盘）")
		},
		RollbackRun: func(string, string, string) ([]string, error) {
			// `(nil, nil)` 会让 `rollback` 一行不打、**退出码 0** —— 那是"假装回滚成功"。
			note("RollbackRun")
			return nil, notWired("回滚（快照恢复 + 按部署方式下线）")
		},

		// ── 第十二批 · S 轨下半：`remote secret` / `remote doctor` / `remote deploy` ────
		RemoteSecretStatus: func(connections.Entry) map[string]any {
			note("RemoteSecretStatus")
			return nil
		},
		RemoteKeychainPurge: func(string) bool { note("RemoteKeychainPurge"); return false },
		RemoteEnablePasswordCredential: func(string) (connections.Entry, error) {
			note("RemoteEnablePasswordCredential")
			return connections.NewEntry(),
				notWired("补 keychain 引用（`remote secret set` 的第一步，会真改登记表）")
		},
		RemoteSetSecret: func(string, string) (secrets.Backend, error) {
			note("RemoteSetSecret")
			return secrets.Backend{}, notWired("写凭据库（`remote secret set`）")
		},
		EnvValue:         func(string) string { note("EnvValue"); return "" },
		ReadStdin:        func() string { note("ReadStdin"); return "" },
		RemoteKeychain:   func() secrets.KeychainEnv { note("RemoteKeychain"); return secrets.KeychainEnv{} },
		WhichCommand:     func(string) string { note("WhichCommand"); return "" },
		EngineBundlePath: func() (string, bool) { note("EngineBundlePath"); return "", false },
		RemoteDeploy: func(connections.Entry, connections.DeployOptions) connections.RemoteDeployResult {
			note("RemoteDeploy")
			// 零值：`State != "DONE"` ⇒ `OK()` 为假 ⇒ 命令体回 1（**不**声称部署成功）。
			return connections.RemoteDeployResult{}
		},

		// ── 第十二批 · S2 轨：`diagnose` / `up` / `resume`（丙 + 乙 + 甲）────────────
		AgentSessionStart: func(string) (agent.SessionBoot, error) {
			// 它是**动作**钩子（建会话目录 + 挂写闸门 + 续诊读记录）⇒ 乙。
			note("AgentSessionStart")
			return agent.SessionBoot{}, notWired("起会话（建会话目录 + 续诊读记录）")
		},
		AgentSessionRun: func(cli.AgentSessionRunOptions) int {
			note("AgentSessionRun")
			// 丙：3 = 「这一步没做」。回 0 会让 `diagnose` / `up` **假装会话跑完了**。
			return cli.ExitNotMigrated
		},
		DeployOptionsNormalize: func(*pyjson.Object) (*pyjson.Object, error) {
			note("DeployOptionsNormalize")
			// 空对象 = "什么都没指定"（`intake.IsEmpty` 为真）—— 与生产"两个 flag 都没给"同档。
			return pyjson.NewObject(), nil
		},
		DeployOptionsSuggest: func(string) *pyjson.Object {
			note("DeployOptionsSuggest")
			return pyjson.NewObject()
		},
		DeployOptionsPortInUse: func(int) bool { note("DeployOptionsPortInUse"); return false },
		DeployReuse:            func(*pyjson.Object, string) string { note("DeployReuse"); return "" },

		// ── 第十二批 · S2 轨：`client` / `update` / `install-client` / `uninstall-client` ──
		ClientShellRun: func(clientshell.ShellOptions,
			clientshell.RunOptions) (*clientshell.Session, error) {
			note("ClientShellRun")
			// 丁：命令体有「客户端壳没有回结果」那一档 ⇒ 响亮 + 1。
			return nil, nil
		},
		ClientPlanInstall: func(string, string) (*pyjson.Object, error) {
			// 乙：命令体**没有**"计划没回结果"那一档（`rowGet` 认 nil）⇒ 零值会被读成
			// "安装计划里一个步骤都没有"（`--dry-run` 还回 0）。那一档只能回错误。
			note("ClientPlanInstall")
			return nil, notWired("安装计划（`install-client --dry-run`）")
		},
		ClientInstall: func(string, install.ClientInstallOptions) (*install.ClientInstallResult, error) {
			note("ClientInstall")
			// 丁：命令体有「安装没有回结果」那一档 ⇒ 响亮 + 1（**不**编一个"✓ 安装完成"）。
			return nil, nil
		},
		ClientUninstall: func(install.ClientUninstallOptions) (*pyjson.Object, error) {
			note("ClientUninstall")
			// 丁：同上（「卸载没有回结果」那一档）。
			return nil, nil
		},
		UpdateEnabled:             func() bool { note("UpdateEnabled"); return false },
		UpdateInstallationForm:    func(string) string { note("UpdateInstallationForm"); return "" },
		UpdateReadInstallManifest: func(string) *pyjson.Object { note("UpdateReadInstallManifest"); return nil },
		UpdateCheck: func(bool, string, string) (*release.UpdateInfo, error) {
			note("UpdateCheck")
			// 甲：nil = "没查到"（命令体打「✓ 已是最新（或本次未查到更新）」）。
			// 零值 `&release.UpdateInfo{}` 会**编出一个版本**（`info != nil` ⇒ "✓ " + 空 Summary）
			// —— 那才是假成功。
			return nil, nil
		},
		UpdateDownload: func(*release.UpdateInfo, string) (string, string) {
			note("UpdateDownload")
			// 第二个返回值是"失败原因"：空路径 ⇒ 命令体打「✗ 下载失败：<这里>」+ 1。
			return "", "这一档没有下载面（`countingDeps` 是只计数的注入面）"
		},
		UpdateApply: func(string, string, string) release.UpdateApplyResult {
			note("UpdateApply")
			// 零值 `Applied=false` ⇒ `Ok()` 为假 ⇒ 命令体原样打印 + 非 0（不是"已应用"）。
			return release.UpdateApplyResult{}
		},
		UpdateApplyAppImage: func(string, string, string) release.UpdateApplyResult {
			note("UpdateApplyAppImage")
			return release.UpdateApplyResult{}
		},
		UpdateApplyDeb: func(string, string) release.UpdateApplyResult {
			note("UpdateApplyDeb")
			return release.UpdateApplyResult{}
		},

		// ── 第十三批 · S3 轨（`ask`：两块交互原语 + `internal/intake` 的七缝）──────────
		//
		// 与上一批同一套口径（甲/乙/丙/丁），逐条一句话：
		//
		//	ReadLineEOF / ReadSecretHidden  甲（读面）但**不许回空行**——
		//	   回 `LineInput{Text: ""}` 就是"EOF 当空串"那条死循环的老路，所以回 **`LineEOF`**
		//	   （`ask` 走"取消建工程 / 立刻收场"那一支）；
		//	ClassifyIntent                  甲：零值 = 意图判不出来（空串 ⇒ 落 debug 分支）；
		//	LooksLikeProject                甲：false = "不是有效项目"（走"按新建工程处理"）；
		//	AskTemplates                    甲：**空注册表**（`intake.NewRegistry()`，
		//	   不是 nil —— nil 会 panic 在 `Get` 上，那是"没接上"不是"没有模板"）；
		//	ScaffoldTarget                  甲：("", false, false) = 目标目录不存在（空转的那个
		//	   `while` 立刻 break，与"没有已存在的工程"同档）；
		//	GenerateProject / GenerateWithLLM / ExtractRequirements
		//	                                乙：三个都是**动作/读盘面**，回零值会被命令体
		//	   打成「已生成部署工程」「环境已就绪」（`generated == nil` 那条响亮分支就是
		//	   为它们留的）⇒ 回 `notWired`。
		ReadLineEOF: func(string) secrets.LineResult {
			note("ReadLineEOF")
			return secrets.LineResult{Kind: secrets.LineEOF}
		},
		ReadSecretHidden: func(string) secrets.LineResult {
			note("ReadSecretHidden")
			return secrets.LineResult{Kind: secrets.LineEOF}
		},
		ClassifyIntent: func(string, map[string]any) intake.IntentDecision {
			note("ClassifyIntent")
			return intake.IntentDecision{}
		},
		LooksLikeProject: func(string) bool { note("LooksLikeProject"); return false },
		AskTemplates: func() *intake.Registry {
			note("AskTemplates")
			return intake.NewRegistry()
		},
		ScaffoldTarget: func(string, map[string]any, string) (string, bool, bool) {
			note("ScaffoldTarget")
			return "", false, false
		},
		GenerateProject: func(*intake.Template, *intake.Params, string, bool,
			map[string]any) (*intake.ScaffoldResult, error) {
			note("GenerateProject")
			return nil, notWired("生成部署工程（`_scaffold_flow` 的落盘那一步）")
		},
		GenerateWithLLM: func(string, map[string]any, bool) (*intake.ScaffoldResult, error) {
			note("GenerateWithLLM")
			return nil, notWired("LLM 兜底生成 compose（**出网**）")
		},
		ExtractRequirements: func(string) ([]intake.Requirement, error) {
			note("ExtractRequirements")
			return nil, notWired("读项目的环境需求（preflight 第一步）")
		},
	}
}

// notWired 是"这一档没配置"的错误（乙类钩子用）。
//
// 为什么不是零值：这几条钩子是**动作**（写盘 / 写凭据库 / 回滚 / 建会话目录 / 出安装计划），
// 零值会被命令体**原样**打成「✓ 已导出」「✓ 已存入凭据库」「✓ 安装完成」——
// 用户会据此以为事情做完了。回一个错误，命令体走的是它自己那条"✗ … + 退出码 1"的分支。
func notWired(what string) error {
	return errors.New("未配置：" + what + " —— `countingDeps` 是**只计数**的注入面，" +
		"这一档不代跑真动作（回零值会让命令打出「假的成功」）")
}

// wiredCase 是一条"新接命令"的验收用例：注入**可控**的钩子 → 断言退出码 + 关键行。
type wiredCase struct {
	// path 命令路径（空格分隔）。
	path string
	// args 追加在命令路径后面的 argv（flag / 位置参数）。
	args []string
	// patch 把可控返回值装到 deps 上。
	patch func(*cli.Deps)
	// wantCode 期望退出码。
	wantCode int
	// wantLines 期望 stdout 里出现的**关键行**（逐条 `strings.Contains`）。
	wantLines []string
	// wantNot 期望 stdout 里**不出现**的东西（防"假成功"）。
	wantNot []string
}

func checkWiredCommandsRun() {
	touched := []string{}
	cases := wiredCases()
	bad := []string{}
	for _, item := range cases {
		deps := countingDeps(&touched)
		stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
		deps.Stdout, deps.Stderr = stdout, stderr
		if item.patch != nil {
			item.patch(&deps)
		}
		argv := append(strings.Split(item.path, " "), item.args...)
		code := cli.Run(deps, argv)
		out := stdout.String()
		problems := []string{}
		if code != item.wantCode {
			problems = append(problems, fmt.Sprintf("退出码 %d≠%d", code, item.wantCode))
		}
		for _, want := range item.wantLines {
			if !strings.Contains(out, want) {
				problems = append(problems, "缺 "+want)
			}
		}
		for _, not := range item.wantNot {
			if strings.Contains(out, not) {
				problems = append(problems, "不该出现 "+not)
			}
		}
		if len(problems) > 0 {
			bad = append(bad, item.path+"："+strings.Join(problems, "／")+
				"（stdout="+shorten(out)+"）")
		}
	}
	check(fmt.Sprintf("③.1 新接的 %d 条命令逐条真跑（退出码 + 关键行）", len(cases)),
		len(bad) == 0, strings.Join(bad, "；"))
	check("③.2 用例条数 == 本批真接的命令数（26 条主线里接了 23 条 + G 交付后的 5 条 kb*）",
		len(cases) == 28, fmt.Sprintf("%d 条", len(cases)))
}

// wiredCases 是 ③ 组的 23 条用例（**每条都注入可控钩子**，一条都不许靠真机器）。
func wiredCases() []wiredCase {
	okPlan := func() winservice.ServicePlan {
		plan := winservice.ServicePlan{Name: "myapp", Command: "cmd", Mechanism: "startup-folder",
			Reason: "未提权 → 启动文件夹"}
		plan.Steps = [][]string{{"schtasks", "/query", "/tn", "deployfix-myapp"}}
		return plan
	}
	spec := &toolchain.Spec{Key: "java", Title: "Eclipse Temurin JDK", Version: "17"}
	profile := models.NewProjectProfile("/tmp/proj")
	profile.Stack, profile.DeployMethod = "java", "local"
	entry := connections.NewEntry()
	entry.Name, entry.Host, entry.User, entry.Port, entry.Root = "prod", "host", "u", 22, "/opt"

	return []wiredCase{
		{path: "init", wantCode: 0,
			patch: func(d *cli.Deps) {
				d.InitConfig = func(bool) (string, error) { return "/tmp/init/config.toml", nil }
			},
			wantLines: []string{"deployfix init", "配置文件: /tmp/init/config.toml"}},
		{path: "config", args: []string{"--all"}, wantCode: 0,
			patch: func(d *cli.Deps) {
				d.LoadConfig = func() (map[string]any, error) {
					return map[string]any{"verify": map[string]any{"wait_window_s": int64(30)}}, nil
				}
			},
			wantLines: []string{"\"wait_window_s\": 30"}},
		{path: "check", args: []string{"/tmp/proj"}, wantCode: 1,
			patch: func(d *cli.Deps) {
				d.CheckRun = func(checker.CommandOptions) (checker.CommandResult, error) {
					return checker.CommandResult{Messages: []string{"✓ 已生成 x", "\n✗ 检查未通过"},
						ExitCode: 1}, nil
				}
			},
			wantLines: []string{"✓ 已生成 x", "✗ 检查未通过"}, wantNot: []string{"✓ 检查通过"}},
		{path: "eval run", args: []string{"--filter", "nope"}, wantCode: 1,
			patch: func(d *cli.Deps) {
				d.EvalScenarios = func(string) ([]eval.ScenarioSpec, error) { return nil, nil }
			},
			wantLines: []string{"未找到场景（"}},
		{path: "gc", wantCode: 0,
			patch: func(d *cli.Deps) {
				d.GCPruneSessions = func(int, int) ([]string, error) { return []string{"s-old"}, nil }
			},
			wantLines: []string{"✓ 已回收 1 个过期会话: s-old", "无残留后台进程记录"}},
		{path: "diag", wantCode: 0,
			patch: func(d *cli.Deps) {
				d.LoadConfig = func() (map[string]any, error) { return nil, errors.New("坏配置") }
				d.DiagCollect = func(diag.CollectOptions) *diag.Bundle { return diag.NewBundle() }
				d.DiagWrite = func(*diag.Bundle, string) (string, error) { return "/tmp/a.zip", nil }
			},
			wantLines: []string{"配置有问题（仍会打包，便于排查）：坏配置", "✓ 诊断包已生成：/tmp/a.zip",
				"提示：包内配置与 token 已脱敏"}},
		{path: "selfcheck", wantCode: 1,
			patch: func(d *cli.Deps) {
				d.CollectEnv = func() *envfingerprint.Fingerprint { return &envfingerprint.Fingerprint{} }
				d.SelfcheckRun = func(selfcheck.Options) *selfcheck.Report {
					report := &selfcheck.Report{}
					report.Add(selfcheck.Check{Key: "k", Title: "执行环境", Status: selfcheck.BLOCK,
						Detail: "某处不通", Fix: "按文档修", Manual: true})
					return report
				}
			},
			wantLines: []string{"部署前环境自检", "✖ 执行环境", "需人工", "需要你手动完成（自动修复无法处理）",
				"  1. 执行环境 — 某处不通", "     → 按文档修"}},
		{path: "deps up", args: []string{"/tmp/proj"}, wantCode: 0,
			patch: func(d *cli.Deps) {
				d.PrepareProject = func(string, *string) (*models.ProjectProfile, error) {
					return &profile, nil
				}
				d.DepsDetect = func(string, string, string) ([]deps.Dependency, error) {
					return []deps.Dependency{{Kind: "mysql", Port: 3306, Database: "app"}}, nil
				}
				d.DepsEnsure = func([]deps.Dependency, string) ([]string, error) {
					return []string{"已启动 mysql"}, nil
				}
			},
			wantLines: []string{"依赖: mysql:3306(app)", "✓ 已启动 mysql"}},
		{path: "deps down", args: []string{"/tmp/proj"}, wantCode: 0,
			patch: func(d *cli.Deps) {
				d.PrepareProject = func(string, *string) (*models.ProjectProfile, error) {
					return &profile, nil
				}
				d.DepsDown = func(string) (string, error) { return "依赖栈已下线", nil }
			},
			wantLines: []string{"依赖栈已下线"}},
		{path: "tools install", args: []string{"java"}, wantCode: 0,
			patch: func(d *cli.Deps) {
				d.ToolSpec = func(string) (*toolchain.Spec, bool) { return spec, true }
				d.ToolKeys = func() []string { return []string{"java"} }
				d.ToolVersions = func(*toolchain.Spec) []string { return nil }
				d.ToolInstall = func(*toolchain.Spec, map[string]any,
					toolchain.InstallOptions) (string, error) {
					return "/home/u/.deployfix/tools/java", nil
				}
			},
			wantLines: []string{"✓ Eclipse Temurin JDK 17 → /home/u/.deployfix/tools/java"}},
		{path: "tools remove", args: []string{"java"}, wantCode: 0,
			patch: func(d *cli.Deps) {
				d.ToolRemove = func(string, map[string]any) (bool, error) { return true, nil }
			},
			wantLines: []string{"✓ 已删除"}},
		{path: "kb search", args: []string{"boom"}, wantCode: 1,
			patch: func(d *cli.Deps) {
				d.KBSearch = func(map[string]any, string, int) (*kb.SearchResult, error) {
					return nil, errors.New("no such table")
				}
			},
			wantLines: []string{"知识库未就绪: no such table", "提示：先运行 deployfix kb sync 入库"}},
		{path: "kb case", wantCode: 0,
			patch: func(d *cli.Deps) {
				d.KBCases = func(map[string]any, string) ([]*kb.FixCase, error) { return nil, nil }
			},
			wantLines: []string{"暂无案例。成功修复的会话会自动沉淀为候选案例。"}},
		// ── G 轨交付 KB 写面之后 H 追加接的五条（闸门关着时必须**原样**回 + 非 0）──────
		{path: "kb review", args: []string{"c1"}, wantCode: 1,
			patch: func(d *cli.Deps) {
				d.KBSetCaseStatus = func(map[string]any, string, string) (bool, error) {
					return false, kb.ErrWriteGateClosed
				}
			},
			wantLines: []string{"未执行（闸门未开：", "DEPLOYFIX_KB"},
			wantNot:   []string{"案例不存在"}},
		{path: "kb vote", args: []string{"c1"}, wantCode: 0,
			patch: func(d *cli.Deps) {
				d.KBAddVote = func(map[string]any, string, int) (int, bool, error) {
					return 7, true, nil
				}
			},
			wantLines: []string{"✓ 案例 c1 票数 → 7"}},
		{path: "kb drop", args: []string{"https://github.com/docker/compose"}, wantCode: 0,
			patch: func(d *cli.Deps) {
				d.KBDropDocs = func(_ map[string]any, urlPattern string) (int, error) {
					if !strings.HasSuffix(urlPattern, "%") {
						return 0, errors.New("命令体没补 % 通配：" + urlPattern)
					}
					return 3, nil
				}
			},
			wantLines: []string{"✓ 已删除 3 条文档块"}},
		{path: "kb reindex", wantCode: 0,
			patch: func(d *cli.Deps) {
				d.KBReindexState = func(map[string]any) (bool, string, error) {
					return false, kb.VectorDepsMissing{Missing: "chromadb"}.Error(), nil
				}
			},
			wantLines: []string{kb.ReindexDisabledMessage, kb.ReindexNoNeedMessage}},
		{path: "kb sync", wantCode: 1,
			patch: func(d *cli.Deps) {
				d.LoadConfig = func() (map[string]any, error) {
					return map[string]any{"kb": map[string]any{
						"github_repos": []any{"docker/compose"}}}, nil
				}
				d.KBGithubToken = func(map[string]any) string { return "" }
				d.KBIngest = func(map[string]any, []string, string,
					int) ([]kb.KBDoc, []string, error) {
					return nil, nil, kb.ErrNetworkGateClosed
				}
			},
			wantLines: []string{"未执行（闸门未开：", "DEPLOYFIX_KB_ALLOW_NETWORK"},
			wantNot:   []string{"本次无新增文档", "已入库"}},
		{path: "agent", wantCode: 1, wantLines: []string{"当前只支持 --stdio（常驻监听端口在 P2）"}},
		{path: "web", wantCode: 0,
			patch: func(d *cli.Deps) {
				d.EngineServe = func(string, int) error { return nil }
			},
			wantLines: []string{"✓ 妙手 Web 控制台: http://127.0.0.1:8988",
				"浏览器打开后：输入项目路径 → 开始诊断；审批在页面上点。"}},
		{path: "service plan", args: []string{"myapp", "-c", "cmd"}, wantCode: 0,
			patch: func(d *cli.Deps) {
				d.ServicePlan = func(string, string, string, string) winservice.ServicePlan {
					return okPlan()
				}
			},
			wantLines: []string{"机制：startup-folder", "  理由：未提权 → 启动文件夹"}},
		{path: "service install", args: []string{"myapp", "-c", "cmd", "--dry-run"}, wantCode: 0,
			patch: func(d *cli.Deps) {
				d.ServicePlan = func(string, string, string, string) winservice.ServicePlan {
					return okPlan()
				}
				d.ServiceApply = func(plan winservice.ServicePlan,
					dryRun bool) winservice.ServiceResult {
					return winservice.ServiceResult{Name: plan.Name, DryRun: dryRun,
						Wrote: []string{"C:\\Startup\\deployfix-myapp.cmd"}}
				}
			},
			wantLines: []string{"机制：startup-folder", "将写入（--dry-run，未真的写入）"}},
		{path: "service uninstall", args: []string{"myapp", "--yes"}, wantCode: 0,
			patch: func(d *cli.Deps) {
				d.ServicePlanUninstall = func(string) winservice.ServicePlan { return okPlan() }
				d.ServiceApply = func(winservice.ServicePlan, bool) winservice.ServiceResult {
					return winservice.ServiceResult{Name: "myapp",
						Notes: []string{"已清理用户级自启项"}}
				}
			},
			wantLines: []string{"机制：startup-folder"}},
		{path: "service status", wantCode: 0,
			patch: func(d *cli.Deps) {
				d.ServiceDescribe = func() *pyjson.Object {
					return pyjson.NewObjectFrom(
						pyjson.F("platform", "posix"),
						pyjson.F("default_mechanism", "xdg-autostart"),
						pyjson.F("elevated", nil),
						pyjson.F("reason", "POSIX：XDG autostart"),
						pyjson.F("user_scope_dir", "/home/u/.config/autostart"),
						pyjson.F("tools", pyjson.NewObjectFrom(pyjson.F("systemctl", true))))
				}
			},
			wantLines: []string{"服务形态（posix）：默认机制 xdg-autostart｜管理员权限：不适用",
				"  工具：systemctl=有"}},
		{path: "remote add", args: []string{"u@host", "--name", "prod"}, wantCode: 0,
			patch: func(d *cli.Deps) {
				d.RemoteAdd = func(string, connections.AddOptions) (connections.Entry, error) {
					return entry, nil
				}
			},
			wantLines: []string{"✓ 已登记", "下一步：deployfix remote probe prod（体检）"}},
		{path: "remote remove", args: []string{"prod"}, wantCode: 0,
			patch: func(d *cli.Deps) {
				d.RemoteRemove = func(string) (bool, error) { return true, nil }
			},
			wantLines: []string{"✓ 已删除 prod"}},
		{path: "remote probe", args: []string{"prod"}, wantCode: 0,
			patch: func(d *cli.Deps) {
				d.RemoteGet = func(string) (connections.Entry, error) { return entry, nil }
				d.RemoteHealth = func(connections.Entry, int) (connections.HealthResult, error) {
					return connections.HealthResult{Name: "prod", OK: true, Detail: "可达（linux）",
						Probe: map[string]any{"reachable": true}}, nil
				}
			},
			wantLines: []string{"可达（linux）"}},
		{path: "remote capabilities", wantCode: 0,
			patch: func(d *cli.Deps) {
				d.RemoteCapabilities = func(bool, int,
					[]string) (connections.MergedCapabilities, error) {
					merged := connections.NewMergedCapabilities()
					merged.ByRemote["prod"] = map[string]any{}
					merged.Dimensions["prod"] = map[string]string{"container": "yes"}
					return merged, nil
				}
			},
			// 标题比表宽时按 rich 的 `fold` 口径**硬裁**（`rich/table.py` 的 title 走
			// `render_options.update(width=table_width)`）⇒ 这里断言被裁后的前缀。
			wantLines: []string{"能力矩阵（yes/no/unknow", "prod", "container", "yes"}},
	}
}

// ── ④ 未迁移的那些：一个钩子都不碰 + 响亮 ───────────────────────────────────

func checkNotMigratedUntouched() {
	paths := cli.NotMigratedCommands()
	notLoud := []string{}
	touchedSomething := []string{}
	wroteStdout := []string{}
	ownBody := []string{}
	for _, path := range paths {
		if !cli.CommandHasOwnBody(path) {
			continue
		}
		ownBody = append(ownBody, path)
		touched := []string{}
		depsOut := countingDeps(&touched)
		stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
		depsOut.Stdout, depsOut.Stderr = stdout, stderr
		argv := strings.Split(path, " ")
		for _, arg := range cli.CommandArgs(path) {
			argv = append(argv, "a-"+arg)
		}
		code := cli.Run(depsOut, argv)
		module, _, found := cli.ResolveNotMigrated(path)
		switch {
		case !found:
			notLoud = append(notLoud, path+"（查不到登记）")
		case module == "":
			// 空模块名会让下面那句 `strings.Contains(stderr, module)` **恒真** ⇒ 这条判据
			// 自己变成假绿（§10.4 第 69 条的同族：判据把"有没有接上"折成了一句永远成立的话）。
			notLoud = append(notLoud, path+"（登记没点名模块：空模块名会让 Contains 恒真）")
		case code != cli.ExitNotMigrated:
			notLoud = append(notLoud, fmt.Sprintf("%s（退出码 %d ≠ 3）", path, code))
		case !strings.Contains(stderr.String(), "这一步没做") ||
			!strings.Contains(stderr.String(), module):
			notLoud = append(notLoud, path+"（文案没点名模块/没说清「没做」）")
		}
		if len(touched) > 0 {
			touchedSomething = append(touchedSomething, path+"→"+strings.Join(touched, ","))
		}
		if stdout.Len() > 0 {
			wroteStdout = append(wroteStdout, path)
		}
	}
	sort.Strings(ownBody)
	fmt.Printf("      未迁移（有命令体）：%s\n", strings.Join(ownBody, "、"))
	if len(ownBody) == 0 {
		// **如实的 WARN，不是 PASS**：受检集合空着时 ④.1 / ④.2 / ④.3 三条都**恒真** ——
		// 一空就跑绿正是"守卫假绿"的另一种形状（旧 ②.4 那条"下限 14"想防的就是它）。
		// 这一档**不是**失败：全部命令都接完线时它本来就该是空的；真塌表（把登记清空而命令
		// 还没接）由 ②.2 / ②.4 的分片对账当场判红。
		warn("④.0 未迁移表里没有「有命令体」的条目 —— 这一组此刻**没有判据**（如实说明，不计失败）",
			"要么全部命令都已接线（好事），要么登记表被清空（那由 ②.2 / ②.4 判）")
	}
	check("④.1 未迁移命令仍**一个注入点都不碰**（不是「半跑」）",
		len(touchedSomething) == 0, strings.Join(touchedSomething, "；"))
	check("④.2 未迁移命令不往 stdout 写东西", len(wroteStdout) == 0,
		strings.Join(wroteStdout, "、"))
	check("④.3 每条未迁移命令都响亮（退出码 3 + 点名模块 + 说清「这一步没做」）",
		len(notLoud) == 0, strings.Join(notLoud, "；"))
}

// shorten 把一段输出截短（FAIL 的时候打印用）。
func shorten(text string) string {
	text = strings.ReplaceAll(text, "\n", "⏎")
	runes := []rune(text)
	if len(runes) <= 160 {
		return text
	}
	return string(runes[:160]) + "…"
}
