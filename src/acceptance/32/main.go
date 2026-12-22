// 命令：32 —— P3 第二块（`internal/cli`：CLI 命令树 + 输出形状）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（注入点接没接上、未迁移的命令会不会"半跑"、
// 真实解码器给的是不是同一个形状、这台机器上跑出来是不是同一串字节）——
// 那部分只能在真机上验。**必须在仓库根跑**（下面的路径都是相对的：testdata/golden/cli/…）。
//
//	bash /mnt/d/.new_project/_scratch/round_p3_2/build_32.sh         # 交叉编译（linux + windows）
//	powershell -NoProfile -File D:\.new_project\_scratch\round_p3_2\accept_32.ps1   # Windows 原生
//	bash /mnt/d/.new_project/_scratch/round_p3_2/accept_32_linux.sh # Linux 侧同源
//
// 通过判据：最后一行 `ACCEPT_RESULT=PASS` 且退出码 0。`WARN` 不计入失败，但每条都带证据与理由。
//
// **纪律**：全程零出网、零子进程、零起容器、零写用户目录 —— 唯一落盘是 `os.MkdirTemp` 造的
// 临时家目录（与参考实现 regen.py 的临时 home 同性质）。
package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/checker"
	"deployfix/src/internal/cli"
	"deployfix/src/internal/clientshell"
	"deployfix/src/internal/config"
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

// tempHomes 记下造过的临时家目录，退出前统一删。
//
// 老账（`handoff/CURRENT.md` 的「仍然挂着的老账」）：本程序每次运行都在 `/tmp` 留若干个
// `df-cli-*` 家目录（`makeTempHome` 造的）。panicked / FAIL 那两条路径尤其会漏。
//
// ⚠ **不能用 `defer`**：本程序所有收尾都走 `os.Exit`，而 **`os.Exit` 不跑 defer**
// （Go 既定行为）⇒ 收尾必须是显式调用（`exitWith`）。
var tempHomes []string

// cleanupTempHomes 删掉本次运行造出来的全部临时家目录（幂等）。
func cleanupTempHomes() {
	for _, home := range tempHomes {
		_ = os.RemoveAll(home)
	}
	tempHomes = nil
}

// exitWith 是**带收尾的退出**：先清临时家目录，再 `os.Exit`（见 `tempHomes` 的说明）。
func exitWith(code int) {
	cleanupTempHomes()
	os.Exit(code)
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		exitWith(1)
	}
	goldenDir := filepath.Join(root, "src", "testdata", "golden", "cli")
	fmt.Printf("平台：%s/%s  金标：%s\n", runtime.GOOS, runtime.GOARCH, goldenDir)

	checkAssembly()
	checkNotMigratedIsLoudAndTouchesNothing()
	checkGolden(goldenDir)
	checkMasking(goldenDir)
	checkVersion()
	checkHelpShape()

	fmt.Println()
	if len(warnings) > 0 {
		fmt.Printf("WARN 项数：%d（不计入失败，逐条带理由，见上）\n", len(warnings))
	}
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		// **PASS 这条路也要收尾**：`return` 不走 `exitWith`（它是给异常路径用的）
		// —— 实测漏了这一行就是"跑一次漏 4 个家目录"（净增 4）。
		cleanupTempHomes()
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）：%s\n", len(failures), strings.Join(failures, "、"))
	exitWith(1)
}

// ── ① 生产装配（逐项非 nil + 与 InjectionPointCount 对账 + 缺一个点名 panic）────

// makeTempHome 造一个**与 regen.py 同长度**的临时家目录（`/tmp/df-cli-XXXXXXXX`，20 字符）。
//
// 长度为什么重要：`config set` 打印的 `配置：<home>/config.toml｜备份：<home>/config.toml.bak`
// 在**未掩码**时是 82 格 → rich 在 80 格处折行；路径长度变了折行位置就变（那是"输入不同"，
// 不是"实现不同"）。Go 的 `os.MkdirTemp("", "df-cli-")` 会补 **10** 位随机数（长度对不上），
// 所以这里自己补 8 位字母数字。（Windows 的临时目录前缀本来就长 → 那边只比对首/末行并 WARN。）
func makeTempHome() (string, bool) {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	// 参考侧是 `/tmp/df-cli-XXXXXXXX`：**恒 20 字符**（regen.py 用的 `tempfile` 补 8 位）。
	// 注意这里要拿**参考侧那一个**长度比，不能拿本平台的 `os.TempDir()` 拼一个 ——
	// 那样在 Windows 上会"自比自"恒真，然后拿着一条折行位置不同的输出去逐字节比（实测踩到）。
	const referenceLength = len("/tmp/df-cli-XXXXXXXX")
	for attempt := 0; attempt < 64; attempt++ {
		suffix := make([]byte, 8)
		for index := range suffix {
			value, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
			if err != nil {
				continue
			}
			suffix[index] = alphabet[value.Int64()]
		}
		path := filepath.Join(os.TempDir(), "df-cli-"+string(suffix))
		if err := os.Mkdir(path, 0o700); err != nil {
			continue
		}
		tempHomes = append(tempHomes, path)
		return path, len(path) == referenceLength
	}
	fmt.Println("FAIL  造临时家目录失败")
	exitWith(1)
	return "", false
}

func testDeps() cli.Deps {
	home, _ := makeTempHome()
	configFile := filepath.Join(home, "config.toml")
	if _, err := config.WriteDefaultConfig(configFile, true); err != nil {
		fmt.Println("FAIL  写默认配置:", err)
		exitWith(1)
	}
	return cli.System(cli.SystemOptions{
		Version: "0.56.55", ProgName: "deployfix", Home: home, ConfigFile: configFile,
		// 闸门全关：验收**只跑闸门关着的那条路**（不出网、不起子进程、不跑 docker）。
		Environ:        func(string) string { return "" },
		Stdout:         &bytes.Buffer{},
		Stderr:         &bytes.Buffer{},
		ConnectionsEnv: map[string]string{"DEPLOYFIX_HOME": home},
	})
}

func checkAssembly() {
	defer func() {
		if recovered := recover(); recovered != nil {
			check("①.0 System() 不 panic", false, fmt.Sprint(recovered))
		}
	}()
	system := testDeps()
	// 逐项清单**不在这里手抄**：消费 `internal/cli` 的**唯一一份**注入点清单
	// （与 `internal/cli/assembly_test.go` 是同一份）。原来这里手抄了一张 9 项的表，
	// 包涨到 15 项之后它还停在 9 ——那就是这一条判据腐坏的形状（验收没人跑 ⇒ 没人看见）。
	// 判据强度没有降：①.1 仍是**相等对账**（清单条数 == 包自报数，两边都是写死的锚），
	// 而"清单自己会不会被悄悄删条目"由单测 `TestInjectionPointTableCoversEveryFuncField`
	// 按 `Deps` 的函数字段现算兜底 —— 三处（字段 / 清单 / 自报数）少一处就红。
	points := cli.InjectionPoints()
	check("①.1 生产装配逐项非 nil", len(points) == cli.InjectionPointCount(),
		fmt.Sprintf("清单 %d 项、包自报 %d", len(points), cli.InjectionPointCount()))
	missing := []string{}
	for _, point := range points {
		if point.Missing(system) {
			missing = append(missing, point.Name)
		}
	}
	check("①.2 逐项都接上了", len(missing) == 0, strings.Join(missing, "、"))

	// 逐项 drop → 必须 panic 且**点名那一个**（值类型装箱进 any 之后 ≠ nil，所以
	// drop 闭包在 `Deps` 上**直接置 nil**）。
	unnamed := []string{}
	for _, point := range points {
		func() {
			broken := system
			point.Drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					unnamed = append(unnamed, point.Name+"（没 panic）")
					return
				}
				message := fmt.Sprint(recovered)
				if !strings.Contains(message, point.Name) {
					unnamed = append(unnamed, point.Name+"（panic 没点名：)"+message+"）")
				}
			}()
			broken.Require()
		}()
	}
	check("①.3 逐项 drop 都点名 panic", len(unnamed) == 0, strings.Join(unnamed, "、"))

	// ①.4（P5 补的真判据）：`countingDeps`（② 组那套**手拼**的钩子）也必须把清单里每一格填上。
	//
	// 为什么补这一条：②.5 的 `engine *` 那一档要 `Require()`，而 `countingDeps` 是**手拼**的
	// 第二份"钩子表" —— P5 往 `cli.Deps` 加了三条（`SetupRun` / `SetupInteractive` /
	// `SetupPrompt`，15 → 18）之后，它当场在**深处 panic**（栈里才看得出是哪三条）。
	// 这条判据把"漏填"变成**点名的一行**，且**按 `cli.InjectionPoints()` 现算**
	// （不是再抄一份名字）⇒ 下次加钩子时这里立刻红，而不是等某条命令 panic。
	partial := countingDeps(&[]string{})
	unfilled := []string{}
	for _, point := range points {
		if point.Missing(partial) {
			unfilled = append(unfilled, point.Name)
		}
	}
	check("①.4 ②组那套手拼钩子（countingDeps）也填满了清单每一格", len(unfilled) == 0,
		strings.Join(unfilled, "、")+"（同步点：cli.injectionPoints —— 唯一一份清单）")
}

// ── ② 未迁移：响亮 + **一个原语都不碰**（"半跑"比没跑更危险）────────────────────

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
		// 引擎五条 + 隐藏子命令 + 开箱向导三条 + 体检一条：**只计数**。`engine *` 那一档（②.5）需要
		// 控制返回值，用 `engineDeps` 在这上面逐项覆盖 —— 但 `Require()` 要求 **19 项**
		// （15 + P5 的三条 + 第十批 C 轨的 `DoctorRun`）都齐，
		// 所以这里必须全都接上（缺一项 ⇒ 命令体一进去就 panic；①.4 现在按清单现算点名）。
		EngineStart:     func(map[string]any, string, int, float64) (*engine.Info, error) { note("EngineStart"); return nil, nil },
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
		// 体检（第十批 · C 轨接线，18 → 19）：**只计数**、**不出网**（回空结果）。
		// ── 第十一批 · H 轨（26 条里真接的 23 条 = 45 个新钩子）：**只计数、不碰机器**。
		//
		// `Require()` 现在要求 **64 项全齐**（缺一项 ⇒ 命令体一进去就 panic 点名），
		// 所以**手拼 Deps 的这两处必须一起长** —— `internal/cli/notmigrated_test.go` 与
		// `acceptance/32/main.go`（第十批就是靠这条判据抓到漏填的：另一处停在上一个数）。
		InitConfig: func(bool) (string, error) { note("InitConfig"); return "", nil },
		ConfigUserValues: func() (map[string]any, bool, error) {
			note("ConfigUserValues")
			return nil, false, nil
		},
		CheckRun: func(checker.CommandOptions) (checker.CommandResult, error) {
			note("CheckRun")
			return checker.CommandResult{}, nil
		},
		EvalScenarios: func(string) ([]eval.ScenarioSpec, error) {
			note("EvalScenarios")
			return nil, nil
		},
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
		GCPruneSessions: func(int, int) ([]string, error) {
			note("GCPruneSessions")
			return nil, nil
		},
		GCPruneOrphans: func() ([]string, error) { note("GCPruneOrphans"); return nil, nil },
		GCStalePIDs: func() (map[string][]int, error) {
			note("GCStalePIDs")
			return nil, nil
		},
		GCKillPIDs: func(string, []int) map[int]bool { note("GCKillPIDs"); return nil },
		DiagCollect: func(diag.CollectOptions) *diag.Bundle {
			note("DiagCollect")
			return diag.NewBundle()
		},
		DiagWrite: func(*diag.Bundle, string) (string, error) {
			note("DiagWrite")
			return "", nil
		},
		PrepareProject: func(string, *string) (*models.ProjectProfile, error) {
			note("PrepareProject")
			profile := models.NewProjectProfile("")
			return &profile, nil
		},
		// v0.56.156（注入点 120）：`up demo` 的魔法值解析。假件回空串 = 「不是样例关键词」。
		DemoProject: func(string) (string, error) { note("DemoProject"); return "", nil },
		CollectEnv: func() *envfingerprint.Fingerprint {
			note("CollectEnv")
			return &envfingerprint.Fingerprint{}
		},
		SelfcheckComposeFacts: func(string) ([]int, []string) {
			note("SelfcheckComposeFacts")
			return nil, nil
		},
		ReadProjectMeta: func(string) *pyjson.Object {
			note("ReadProjectMeta")
			return pyjson.NewObject()
		},
		// ── 第十一批追加（G 轨交付 KB 写面之后）：`kb` 写面/出网面的 8 条钩子 ──────────
		KBSetCaseStatus: func(map[string]any, string, string) (bool, error) {
			note("KBSetCaseStatus")
			return false, nil
		},
		KBAddVote: func(map[string]any, string, int) (int, bool, error) {
			note("KBAddVote")
			return 0, false, nil
		},
		KBDropDocs: func(map[string]any, string) (int, error) {
			note("KBDropDocs")
			return 0, nil
		},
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
		KBGithubToken: func(map[string]any) string { note("KBGithubToken"); return "" }, SelfcheckRun: func(selfcheck.Options) *selfcheck.Report {
			note("SelfcheckRun")
			return &selfcheck.Report{}
		},
		ToolSpec: func(string) (*toolchain.Spec, bool) { note("ToolSpec"); return nil, false },
		ToolKeys: func() []string { note("ToolKeys"); return nil },
		ToolVersions: func(*toolchain.Spec) []string {
			note("ToolVersions")
			return nil
		},
		ToolInstall: func(*toolchain.Spec, map[string]any, toolchain.InstallOptions) (string, error) {
			note("ToolInstall")
			return "", nil
		},
		ToolRemove: func(string, map[string]any) (bool, error) {
			note("ToolRemove")
			return false, nil
		},
		DepsDetect: func(string, string, string) ([]deps.Dependency, error) {
			note("DepsDetect")
			return nil, nil
		},
		DepsEnsure: func([]deps.Dependency, string) ([]string, error) {
			note("DepsEnsure")
			return nil, nil
		},
		DepsDown: func(string) (string, error) { note("DepsDown"); return "", nil },
		KBSearch: func(map[string]any, string, int) (*kb.SearchResult, error) {
			note("KBSearch")
			return nil, nil
		},
		KBCases: func(map[string]any, string) ([]*kb.FixCase, error) {
			note("KBCases")
			return nil, nil
		},
		AgentStdio: func(map[string]any) int { note("AgentStdio"); return 0 },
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
		ServiceStatus: func(string) *pyjson.Object {
			note("ServiceStatus")
			return pyjson.NewObject()
		},
		Confirm: func(string, bool) (bool, error) { note("Confirm"); return true, nil },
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
		RemoteUpdateProbe: func(string, remote.ProbeResult) error {
			note("RemoteUpdateProbe")
			return nil
		},
		RemoteCapabilities: func(bool, int, []string) (connections.MergedCapabilities, error) {
			note("RemoteCapabilities")
			return connections.NewMergedCapabilities(), nil
		},
		DoctorRun: func(doctor.CommandOptions) (doctor.CommandResult, error) {
			note("DoctorRun")
			return doctor.CommandResult{}, nil
		},
		// ── 第十二批 · S 轨（`report` / `replay` / `rollback` + `remote secret|doctor|deploy`）──
		//
		// 20 个新钩子，**只计数、不碰机器**（与上面那 72 项同一个形状：任何一次调用都进
		// `touched`，②/④ 两组靠 `touched` 为空证明"未迁移的命令一个原语都不碰"）。
		SessionGet: func(string) (*pyjson.Object, error) {
			note("SessionGet")
			return nil, nil
		},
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
		ReportCase: func(string) (*ui.ReportCase, error) {
			note("ReportCase")
			return nil, nil
		},
		WriteUserFile: func(string, string) error { note("WriteUserFile"); return nil },
		RollbackRun: func(string, string, string) ([]string, error) {
			note("RollbackRun")
			return nil, nil
		},
		RemoteSecretStatus: func(connections.Entry) map[string]any {
			note("RemoteSecretStatus")
			return map[string]any{}
		},
		RemoteKeychainPurge: func(string) bool { note("RemoteKeychainPurge"); return false },
		RemoteEnablePasswordCredential: func(string) (connections.Entry, error) {
			note("RemoteEnablePasswordCredential")
			return connections.NewEntry(), nil
		},
		RemoteSetSecret: func(string, string) (secrets.Backend, error) {
			note("RemoteSetSecret")
			return secrets.Backend{}, nil
		},
		EnvValue:  func(string) string { note("EnvValue"); return "" },
		ReadStdin: func() string { note("ReadStdin"); return "" },
		RemoteKeychain: func() secrets.KeychainEnv {
			note("RemoteKeychain")
			return secrets.KeychainEnv{}
		},
		WhichCommand: func(string) string { note("WhichCommand"); return "" },
		EngineBundlePath: func() (string, bool) {
			note("EngineBundlePath")
			return "", false
		},
		RemoteDeploy: func(connections.Entry,
			connections.DeployOptions) connections.RemoteDeployResult {
			note("RemoteDeploy")
			return connections.RemoteDeployResult{}
		},
		// ── 第十二批 · S2 轨（会话三条 + C 组四条 = 18 个钩子）────────────────────────
		// 同样**只计数、不碰机器**：这七条命令体都真跑（已销账），它们**不在**未迁移表里；
		// 这些钩子存在只为让 `Require()` 的 110 项全齐（①.4 会逐格核对这一套）。
		AgentSessionStart: func(string) (agent.SessionBoot, error) {
			note("AgentSessionStart")
			return agent.SessionBoot{}, nil
		},
		AgentSessionRun: func(cli.AgentSessionRunOptions) int {
			note("AgentSessionRun")
			return cli.ExitOK
		},
		DeployOptionsNormalize: func(*pyjson.Object) (*pyjson.Object, error) {
			note("DeployOptionsNormalize")
			return pyjson.NewObject(), nil
		},
		DeployOptionsSuggest: func(string) *pyjson.Object {
			note("DeployOptionsSuggest")
			return pyjson.NewObject()
		},
		DeployOptionsPortInUse: func(int) bool { note("DeployOptionsPortInUse"); return false },
		DeployReuse:            func(*pyjson.Object, string) string { note("DeployReuse"); return "" },
		ClientShellRun: func(clientshell.ShellOptions,
			clientshell.RunOptions) (*clientshell.Session, error) {
			note("ClientShellRun")
			return clientshell.NewSession("", ""), nil
		},
		ClientPlanInstall: func(string, string) (*pyjson.Object, error) {
			note("ClientPlanInstall")
			return pyjson.NewObject(), nil
		},
		ClientInstall: func(string, install.ClientInstallOptions) (*install.ClientInstallResult, error) {
			note("ClientInstall")
			return &install.ClientInstallResult{}, nil
		},
		ClientUninstall: func(install.ClientUninstallOptions) (*pyjson.Object, error) {
			note("ClientUninstall")
			return pyjson.NewObject(), nil
		},
		UpdateEnabled: func() bool { note("UpdateEnabled"); return true },
		UpdateInstallationForm: func(string) string {
			note("UpdateInstallationForm")
			return ""
		},
		UpdateReadInstallManifest: func(string) *pyjson.Object {
			note("UpdateReadInstallManifest")
			return pyjson.NewObject()
		},
		UpdateCheck: func(bool, string, string) (*release.UpdateInfo, error) {
			note("UpdateCheck")
			return nil, nil
		},
		UpdateDownload: func(*release.UpdateInfo, string) (string, string) {
			note("UpdateDownload")
			return "", ""
		},
		UpdateApply: func(string, string, string) release.UpdateApplyResult {
			note("UpdateApply")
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
		// ── 第十三批 · S3 轨（`ask`：两块交互原语 + `internal/intake` 的七缝）────────────
		//
		// **只计数、不碰机器**：`ask` 在本轨销账 ⇒ 未迁移表**清零**，② 组的迭代对象
		// 变成 0 个（那件事由 ②.0 / ②.1 的显式"空"断言接管，见
		// `checkNotMigratedIsLoudAndTouchesNothing`）。这九格存在只为让 `Require()` 的
		// **119** 项全齐（①.4 按 `cli.InjectionPoints()` 逐格核对这一套）。
		//
		// ⚠ 两块交互原语回 `LineEOF`（**不是** `LineInput{Text: ""}`）：后者正是
		// "EOF 当空串"那条老路（管道/CI 里死循环的形状），本轨的存在就是为了把它换掉。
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
			return nil, nil
		},
		GenerateWithLLM: func(string, map[string]any, bool) (*intake.ScaffoldResult, error) {
			note("GenerateWithLLM")
			return nil, nil
		},
		ExtractRequirements: func(string) ([]intake.Requirement, error) {
			note("ExtractRequirements")
			return nil, nil
		},
	}
}

// engineDeps 是 ②.5 用的那套钩子：计数照旧，但**返回值可控**（真值由判据给），
// 而且 `engine serve` 把转发进来的 `host:port` 一起记进 touched —— 顺手钉住
// "默认值 `127.0.0.1:8988` 一字不改地进了命令体"（与 `engine_serve_test.go` ①同一条契约）。
func engineDeps(touched *[]string, info *engine.Info) cli.Deps {
	deps := countingDeps(touched)
	deps.EngineStart = func(map[string]any, string, int, float64) (*engine.Info, error) {
		*touched = append(*touched, "EngineStart")
		return info, nil
	}
	deps.EngineStop = func(map[string]any, float64) (bool, error) {
		*touched = append(*touched, "EngineStop")
		return true, nil
	}
	deps.EngineStatus = func(map[string]any) (*engine.Info, error) {
		*touched = append(*touched, "EngineStatus")
		return info, nil
	}
	deps.EngineServe = func(host string, port int) error {
		*touched = append(*touched, fmt.Sprintf("EngineServe[%s:%d]", host, port))
		return nil
	}
	return deps
}

// checkEngineCommands 是 ②.5 —— 按**今天的真相**重写过的那一条。
//
// 旧判据（**过期**）：要求 `engine start|stop|status|serve` 四条在未迁移登记表里**逐字点名
// `internal/engine`**。它说的是"这四条还没迁"——`internal/engine` 在 **P3 第三块**就迁完了、
// `engine serve` 的整条链在 **P3 第八块**接通（`web.Build(...).Handler()` + `internal/webstatic`
// 的内嵌首页），四条命令早就在 `implementedCommands` 里、未迁移表里**一条都不剩**。
// 所以旧判据永远红，而它红的是**期望值过期**，不是代码有缺陷。
//
// 新判据（两条一起判，一条都不许写成空的）：
//
//	① **登记面**：四条都在已实现清单里、都**不在**未迁移登记里。还挂着登记 = 接线被回退
//	   （或"实现已迁、登记没销"）；两边同时挂着 = 一个静默的矛盾。
//	② **行为面（真跑）**：用只计数的钩子真跑一遍这四条命令，每条必须**恰好**调用它该调的
//	   那几个引擎钩子、退出码与用户可见文案对得上，并且**绝不许**落到"这一步没做"
//	   （退出码 3 / 文案里出现「这一步没做」）。
//
// 为什么这条判据**还有意义**（不是把旧判据换成一个空判据）：它是**真机行为**判据 ——
// 真二进制、真 argv 解析、真 `cli.Run` 分派、真 `internal/engine` 钩子调用序。
// 单测那两条（`TestEngineCommandsWiredToInternalEngine` 只看两张表、
// `TestEngineServeCommandBody` 只看 `EngineServe` 一个钩子）都替代不了它：
// 这一条同时钉住另外四个引擎钩子真的被命令体调用，以及四条命令的用户可见文案/退出码形状
// （"引擎已就绪 …"/"✓ 引擎已停止"/"✓ 运行中 …"）。
func checkEngineCommands() {
	implemented := map[string]bool{}
	for _, path := range cli.ImplementedCommands() {
		implemented[path] = true
	}
	info := &engine.Info{
		Host: "127.0.0.1", Port: 8988, Pid: 4242,
		StartedAt: "2026-01-02T03:04:05Z", Version: "0.56.55", Home: "/tmp/df-cli-accept",
	}
	cases := []struct {
		path        string
		argv        []string
		wantTouched []string
		wantCode    int
		wantOut     string
	}{
		{
			path: "engine start", argv: []string{"engine", "start"},
			wantTouched: []string{"LoadConfig", "EngineStart", "EngineTokenPath"},
			wantCode:    cli.ExitOK,
			wantOut:     "✓ 引擎已就绪 http://127.0.0.1:8988（pid 4242，v0.56.55）",
		},
		{
			path: "engine stop", argv: []string{"engine", "stop"},
			wantTouched: []string{"LoadConfig", "EngineStop"},
			wantCode:    cli.ExitOK,
			wantOut:     "✓ 引擎已停止",
		},
		{
			path: "engine status", argv: []string{"engine", "status"},
			wantTouched: []string{"LoadConfig", "EngineStatus", "EngineTokenPath"},
			wantCode:    cli.ExitOK,
			wantOut:     "✓ 运行中 http://127.0.0.1:8988（pid 4242，启动于 2026-01-02T03:04:05Z）",
		},
		{
			path: "engine serve", argv: []string{"engine", "serve"},
			wantTouched: []string{"EngineServe[127.0.0.1:8988]"},
			wantCode:    cli.ExitOK,
			wantOut:     "",
		},
	}
	problems := []string{}
	for _, item := range cases {
		if !cli.CommandHasOwnBody(item.path) {
			problems = append(problems, item.path+"（命令树里没有命令体）")
			continue
		}
		if !implemented[item.path] {
			problems = append(problems, item.path+"（不在已实现清单里）")
		}
		if module, _, found := cli.ResolveNotMigrated(item.path); found {
			problems = append(problems, item.path+"（还登记着未迁移："+module+"）")
		}
		touched := []string{}
		deps := engineDeps(&touched, info)
		stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
		deps.Stdout, deps.Stderr = stdout, stderr
		code := cli.Run(deps, item.argv)
		if code != item.wantCode {
			problems = append(problems, fmt.Sprintf("%s（退出码 %d，期望 %d）", item.path, code, item.wantCode))
		}
		if code == cli.ExitNotMigrated || strings.Contains(stdout.String()+stderr.String(), "这一步没做") {
			problems = append(problems, item.path+"（落进了「这一步没做」——那是未迁移的形状）")
		}
		if got := strings.Join(touched, ","); got != strings.Join(item.wantTouched, ",") {
			problems = append(problems, fmt.Sprintf("%s（调用序 %q，期望 %q）",
				item.path, got, strings.Join(item.wantTouched, ",")))
		}
		if item.wantOut == "" {
			// 只有 `engine serve` 是空文案（前台阻塞、成功不说话）：空串不能拿 Contains 比
			// （`Contains(x, "")` 恒真 = 空判据），所以这里判**必须一个字都没写**。
			if stdout.Len() != 0 {
				problems = append(problems, fmt.Sprintf("%s（stdout 应当是空的：%q）",
					item.path, firstLines(stdout.String(), 3)))
			}
		} else if !strings.Contains(stdout.String(), item.wantOut) {
			problems = append(problems, fmt.Sprintf("%s（stdout 里没有 %q：%q）",
				item.path, item.wantOut, firstLines(stdout.String(), 3)))
		}
	}
	check("②.5 `engine *` 四条已接 `internal/engine`：真跑到钩子 + 不在未迁移登记里",
		len(problems) == 0, strings.Join(problems, "；"))
}

func checkNotMigratedIsLoudAndTouchesNothing() {
	paths := cli.NotMigratedCommands()
	notLoud := []string{}
	touchedSomething := []string{}
	wroteStdout := []string{}
	ownBody := 0
	for _, path := range paths {
		if !cli.CommandHasOwnBody(path) {
			continue // 组自己没体：不带子命令时 click 给"缺命令"用法错误（由解析器忠实复刻）
		}
		ownBody++
		module, _, found := cli.ResolveNotMigrated(path)
		if !found {
			notLoud = append(notLoud, path+"（查不到登记）")
			continue
		}
		touched := []string{}
		deps := countingDeps(&touched)
		stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
		deps.Stdout, deps.Stderr = stdout, stderr
		argv := strings.Split(path, " ")
		for _, arg := range cli.CommandArgs(path) {
			argv = append(argv, "a-"+arg)
		}
		code := cli.Run(deps, argv)
		switch {
		case code != cli.ExitNotMigrated:
			notLoud = append(notLoud, fmt.Sprintf("%s（退出码 %d）", path, code))
		case !strings.Contains(stderr.String(), "这一步没做") || !strings.Contains(stderr.String(), module):
			notLoud = append(notLoud, path+"（文案没点名模块/没说清「没做」）")
		}
		if len(touched) > 0 {
			touchedSomething = append(touchedSomething, path+"→"+strings.Join(touched, ","))
		}
		if stdout.Len() > 0 {
			wroteStdout = append(wroteStdout, path)
		}
	}
	// ⚠ 这条下限**跟着账本走**（不是"放宽判据"）：第十一批 · H 轨把 23 条 + G 轨交付后的 5 条
	// `kb*` 真接上之后，未迁移登记从 43 条降到 **14 条**（全部有自己的命令体）⇒ 从 30 改成 14；
	// **第十二批 · S 轨**（父代理开窄例外授权本轨同步这一处）又销掉 6 条 ——
	// `report` / `replay` / `rollback` + `remote secret` / `remote doctor` / `remote deploy`
	// ⇒ **14 → 8**；**第十二批 · S2 轨**把 `diagnose` / `up` / `resume` / `client` /
	// `update` / `install-client` / `uninstall-client` 七条接上 ⇒ **8 → 1**
	//（只剩 `ask`：理由**不是判据层缺东西**，而是缺两块交互原语 ——
	//「带 EOF 语义的读行原语」与「不回显读一行」）。
	//
	// ⚠ **第十三批 · S3 轨把最后一条 `ask` 接上了**（两块原语补出来之后）⇒ 锚 **1 → 0**。
	// 这不是"我说的"，是**上一批自己立的规矩**：本文件 ②.0 的注释写着
	//「若哪天真的清了零，这一条会**响亮地说"已无对象"并要求**同时把 ②.1 的锚改成 0
	// 且显式断言 `len(cli.NotMigratedCommands()) == 0`（"循环 0 次"不是 PASS 的理由）」。
	// 现在就照那句话做：**锚 = 0 + 显式断言表空 + 反向断言 `ask` 真的在已实现那一半里**
	//（只断言"空"会被"两半都漏了它"这种塌法骗过去 —— 那正是 ②.0 防的空转形状）。
	//
	// 仍然保持"写死的锚"这个形状（改成现算 `len(NotMigratedCommands())`
	// 就等于把"账本漂移"这条判据做没了）。
	// 它管的是"登记表塌了（守卫会假绿）"，不是"必须有多少条没做"。
	//
	// ⚠ **空转假绿守卫（第十二批 · S2 轨补，教训 224 族）**：②.2 / ②.3 / ②.4 都是
	// **按这个列表迭代**的 —— 列表清了零就会"循环 0 次所以 PASS"。
	// 所以先显式把"这一组还有几个对象"钉出来（而不是留一个空转形状）。
	// **第十三批起有且只有 0 条**：这时 ②.2/②.3/②.4 是空转，由 ②.0 与 ②.1 显式断言"空"顶上。
	registered := cli.NotMigratedCommands()
	check("②.0 ②组的迭代对象数（空转假绿守卫）", len(registered) == ownBody,
		fmt.Sprintf("未迁移登记 %d 条、其中有自己命令体的 %d 条（对象：%s）",
			len(registered), ownBody, strings.Join(registered, "、")))
	if len(registered) == 0 {
		fmt.Println("      ②组已无对象（未迁移表为空）—— ②.2/②.3/②.4 是**空转**，" +
			"此时只有 ②.0/②.1 这两条显式断言「空」，不算 PASS 的替代品")
	} else {
		fmt.Printf("      ②组的迭代对象：%s（这一组仍有对象，②.2/②.3/②.4 非空转）\n",
			strings.Join(registered, "、"))
	}
	// ②.1：锚 **0**（第十三批 · S3 轨：`notMigrated` 清零）+ **显式**两向断言。
	askImplemented := false
	for _, path := range cli.ImplementedCommands() {
		if path == "ask" {
			askImplemented = true
		}
	}
	_, askModule, askRegistered := cli.ResolveNotMigrated("ask")
	check("②.1 未迁移命令数（有命令体的）== 0，且 `ask` 真的落在「已实现」那一半",
		ownBody == 0 && len(cli.NotMigratedCommands()) == 0 && askImplemented && !askRegistered,
		fmt.Sprintf("未迁移里有命令体 %d 条（锚 0）、表长 %d、`ask` 在已实现清单里=%v、"+
			"`ask` 还登记着未迁移=%v%v",
			ownBody, len(cli.NotMigratedCommands()), askImplemented, askRegistered,
			func() string {
				if askRegistered {
					return "（登记：" + askModule + "）"
				}
				return ""
			}()))
	check("②.2 每条都非 0 退出 + 点名模块 + 说清「这一步没做」", len(notLoud) == 0,
		strings.Join(notLoud, "；"))
	check("②.3 未迁移命令**一个注入点都不碰**（不是「半跑」）", len(touchedSomething) == 0,
		strings.Join(touchedSomething, "；"))
	check("②.4 未迁移命令不往 stdout 写东西", len(wroteStdout) == 0, strings.Join(wroteStdout, "、"))

	// ②.5：`engine *` 四条**已迁**（P3 第三块/第八块）—— 判据按今天的真相重写，
	// 见 `checkEngineCommands` 的注释（旧判据"必须逐字点名 internal/engine"是**未迁移**档的形状，
	// 事实变了 ⇒ 期望值同步；新判据判的是"真跑到钩子 + 不在未迁移登记里"）。
	checkEngineCommands()

	// 未迁移**不影响 `--help`**：帮助是纯规格，一条命令都不该读机器。
	touched := []string{}
	deps := countingDeps(&touched)
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	deps.Stdout, deps.Stderr = stdout, stderr
	helpOK := true
	for _, path := range []string{"engine status", "kb search", "deps up", "service plan", "setup"} {
		stdout.Reset()
		stderr.Reset()
		if code := cli.Run(deps, append(strings.Split(path, " "), "--help")); code != cli.ExitOK {
			helpOK = false
		}
		if !strings.Contains(stdout.String(), "Usage: ") {
			helpOK = false
		}
	}
	check("②.6 未迁移命令的 `--help` 照常可用且不读机器", helpOK && len(touched) == 0,
		fmt.Sprintf("helpOK=%v touched=%v", helpOK, touched))
}

// ── ③ 金标逐字节（真机重放）──────────────────────────────────────────────────

func loadObject(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("FAIL  读金标（请在仓库根跑：本程序认相对路径）:", err)
		exitWith(1)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		fmt.Println("FAIL  解析金标:", err)
		exitWith(1)
	}
	return out
}

var isoPattern = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:[+-]\d{2}:\d{2}|Z)?`)

func realHomes() []string {
	out := []string{}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		out = append(out, filepath.ToSlash(home), home)
	}
	for _, key := range []string{"HOME", "USERPROFILE"} {
		if value := os.Getenv(key); value != "" {
			out = append(out, value, filepath.ToSlash(value))
		}
	}
	return out
}

func mask(text, home string) string {
	out := strings.ReplaceAll(text, "\\", "/")
	for _, candidate := range []string{home, filepath.ToSlash(home)} {
		if candidate != "" {
			out = strings.ReplaceAll(out, candidate, "<TMP>")
		}
	}
	for _, candidate := range realHomes() {
		out = strings.ReplaceAll(out, candidate, "<HOME>")
	}
	return isoPattern.ReplaceAllString(out, "<TS>")
}

// implementedCases 是**逐字节对平**的金标用例（与 `internal/cli/golden_test.go` 的 cliCases 同源；
// 这里显式列出来，是为了让验收自己能报"少了一条"）。
var implementedCases = []string{
	"version", "process_version", "help_top", "process_help", "config_help",
	"config_get_int", "config_get_unknown", "config_get_nested_provider", "config_get_after_set",
	"config_set_wrong_form", "config_set_ok", "config_set_unknown",
	"templates", "tools_list", "remote_list", "status",
	"help_kb", "help_service", "help_engine", "help_remote", "help_deps", "help_eval",
	"help_tools", "help_doctor", "help_selfcheck", "help_diag", "help_client", "help_setup",
	"service_plan_missing_name", "unknown_command", "misspelled_command", "unknown_subcommand",
}

// notYetCases 是**还没对平**的两条（与单测里的 `cliNotYet` 同源）。
// 合并轮更新了 `config_list` 那条的措辞：`internal/settings` 的缺陷已由并行期间的修补提交 `1cbe568`
// 修掉，现在**实测只剩 2 行不一致**（默认值列的 Go map repr vs Python `str(list[dict])`，根在
// `internal/cli/pyvalue`）。这里只比"理由非空"，所以措辞更新不影响判定。
var notYetCases = map[string]string{
	"config_list": "命令体已实现，**实测只剩 2 行不一致**：默认值列的 Go map repr 与 Python " +
		"`str(list[dict])` 不同（根在 `internal/cli/pyvalue`；原先那处 `internal/settings` 缺陷" +
		"已由修补提交 `1cbe568` 修掉，差异从 73/77 行降到 2 行）",
	"engine_status": "`internal/engine` 未迁移 → 响亮登记「这一步没做」（退出码 3）",
}

func checkGolden(goldenDir string) {
	cases := loadObject(filepath.Join(goldenDir, "cases.json"))
	expected := loadObject(filepath.Join(goldenDir, "expected.json"))
	invocations, _ := cases["invocations"].([]any)
	bucket, _ := expected["invocations"].(map[string]any)
	check("③.1 金标用例条数", len(invocations) == 34, fmt.Sprintf("实际 %d", len(invocations)))

	home, sameLength := makeTempHome()
	// 与 regen.py 同长度时，`config set` 那条 82 格的行才会在同一个位置折行。
	if !sameLength {
		warn("③.2 临时家目录长度与 regen.py 不同",
			fmt.Sprintf("%q（参考侧是 `/tmp/df-cli-XXXXXXXX` 共 20 字符）；"+
				"`config_set_ok` 的换行位置取决于**未掩码**的路径长度，本平台只比对首行/末行", home))
	}
	configFile := filepath.Join(home, "config.toml")
	if _, err := config.WriteDefaultConfig(configFile, true); err != nil {
		check("③.3 写默认配置", false, err.Error())
		return
	}
	base := cli.System(cli.SystemOptions{
		Version: "0.56.55", ProgName: "root", Home: home, ConfigFile: configFile,
		Environ: func(string) string { return "" }, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{},
		ConnectionsEnv: map[string]string{"DEPLOYFIX_HOME": home},
	})
	// `tools list` 的"本机/用户级安装/shim"读的是**这台机器的状态**：金标 regen.py 用
	// `frozen_toolchains()` 冻成固定两行 → 重放必须喂同一份输入。
	base.ToolList = func(map[string]any) ([]any, error) {
		return []any{
			map[string]any{"key": "maven", "title": "Apache Maven", "version": "3.9.9",
				"installed": "", "host": "3.6.3", "shim": ""},
			map[string]any{"key": "gradle", "title": "Gradle", "version": "8.10.2",
				"installed": "", "host": "", "shim": ""},
		}, nil
	}

	implemented := map[string]bool{}
	for _, id := range implementedCases {
		implemented[id] = true
	}
	mismatched := []string{}
	covered := 0
	for _, raw := range invocations {
		invocation, _ := raw.(map[string]any)
		id, _ := invocation["id"].(string)
		want, _ := bucket[id].(map[string]any)
		if want == nil {
			mismatched = append(mismatched, id+"（金标里没有期望值）")
			continue
		}
		if reason, registered := notYetCases[id]; registered {
			if strings.TrimSpace(reason) == "" {
				mismatched = append(mismatched, id+"（notYet 没写理由）")
			}
			continue
		}
		if !implemented[id] {
			mismatched = append(mismatched, id+"（既没实现也没登记）")
			continue
		}
		deps := base
		if mode, _ := invocation["mode"].(string); mode == "process" {
			deps.ProgName = "python -m deployfix"
		}
		stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
		deps.Stdout, deps.Stderr = stdout, stderr
		argv := []string{}
		if rawArgv, ok := invocation["argv"].([]any); ok {
			for _, item := range rawArgv {
				argv = append(argv, fmt.Sprint(item))
			}
		}
		if mode, _ := invocation["mode"].(string); mode == "process" && len(argv) >= 3 && argv[0] == "-m" {
			argv = argv[2:]
		}
		code := cli.Run(deps, argv)
		wantCode := 0
		if value, ok := want["exit_code"].(float64); ok {
			wantCode = int(value)
		}
		wantOut, _ := want["stdout"].(string)
		wantErr, _ := want["stderr"].(string)
		gotOut, gotErr := mask(stdout.String(), home), mask(stderr.String(), home)
		// 含 `<HOME>` 的行按 **rstrip 后**比较：居中补空格取决于**未掩码**的路径长度
		// （`工具链（用户级目录 <path>）` 那一行），那是平台事实、不是实现差异。
		wantOut, gotOut = normalizeHomeLines(wantOut), normalizeHomeLines(gotOut)
		wantErr, gotErr = normalizeHomeLines(wantErr), normalizeHomeLines(gotErr)
		if code != wantCode {
			mismatched = append(mismatched, fmt.Sprintf("%s（退出码 参考 %d/Go %d）", id, wantCode, code))
			continue
		}
		if gotOut != wantOut || gotErr != wantErr {
			if id == "config_set_ok" && !sameLength {
				// 只比对与路径长度无关的首行/末行（WARN 已在上面登记）。
				if firstLine(gotOut) != firstLine(wantOut) || lastLine(gotOut) != lastLine(wantOut) {
					mismatched = append(mismatched, id+"（首/末行也不同）")
					continue
				}
			} else {
				mismatched = append(mismatched, id+"（stdout/stderr 与金标不一致："+
					firstDiff(wantOut+wantErr, gotOut+gotErr)+"）")
				continue
			}
		}
		covered++
	}
	check("③.4 逐字节对平的金标用例数", covered == len(implementedCases),
		fmt.Sprintf("对平 %d / 期望 %d；不一致：%s", covered, len(implementedCases), strings.Join(mismatched, "、")))
	check("③.5 对不平的用例都逐条登记了理由", len(notYetCases) == 2, fmt.Sprintf("%d 条", len(notYetCases)))
	_ = sort.Strings
}

// normalizeHomeLines 把含 `<HOME>` 的行**去掉行尾空格**后再比：
// 那些行的居中补空格取决于**未掩码**的路径长度（平台事实），内容才是判据。
func normalizeHomeLines(text string) string {
	lines := strings.Split(text, "\n")
	for index, line := range lines {
		if strings.Contains(line, "<HOME>") {
			lines[index] = strings.TrimRight(line, " ")
		}
	}
	return strings.Join(lines, "\n")
}

func firstLine(text string) string {
	if index := strings.Index(text, "\n"); index >= 0 {
		return text[:index]
	}
	return text
}

func lastLine(text string) string {
	trimmed := strings.TrimRight(text, "\n")
	if index := strings.LastIndex(trimmed, "\n"); index >= 0 {
		return trimmed[index+1:]
	}
	return trimmed
}

func firstDiff(want, got string) string {
	wantRunes, gotRunes := []rune(want), []rune(got)
	for index := 0; index < len(wantRunes) && index < len(gotRunes); index++ {
		if wantRunes[index] != gotRunes[index] {
			return fmt.Sprintf("第 %d 个字符起", index)
		}
	}
	return fmt.Sprintf("长度不同：参考 %d / Go %d", len(wantRunes), len(gotRunes))
}

// ── ④ 掩码自查（已提交金标里没有这台机器的 home / 用户名 / 主机名）────────────────

func checkMasking(goldenDir string) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("④.1 读 expected.json", false, err.Error())
		return
	}
	text := string(raw)
	leaked := []string{}
	for _, secret := range realHomes() {
		if len(secret) >= 4 && strings.Contains(text, secret) {
			leaked = append(leaked, "<home "+fmt.Sprint(len(secret))+" 字符>")
		}
	}
	if user := os.Getenv("USER") + os.Getenv("USERNAME"); user != "" && len(user) >= 4 &&
		strings.Contains(text, user) {
		leaked = append(leaked, "<用户名>")
	}
	if host, err := os.Hostname(); err == nil && len(host) >= 4 && strings.Contains(text, host) {
		leaked = append(leaked, "<主机名>")
	}
	check("④.1 已提交金标里没有这台机器的 home/用户名/主机名", len(leaked) == 0, strings.Join(leaked, "、"))
	check("④.2 掩码真的生效过（金标里出现过 <HOME> 与 <TMP>）",
		strings.Contains(text, "<HOME>") && strings.Contains(text, "<TMP>"), "")
}

// ── ⑤ 版本与退出码 ───────────────────────────────────────────────────────────

func checkVersion() {
	out := &bytes.Buffer{}
	deps := testDeps()
	deps.ProgName = "deployfix"
	deps.Stdout, deps.Stderr = out, &bytes.Buffer{}
	code := cli.Run(deps, []string{"version"})
	check("⑤.1 `version` 退出码 0", code == cli.ExitOK, fmt.Sprint(code))
	check("⑤.2 `version` 文案", strings.HasPrefix(out.String(), "妙手（DeployFix）v"),
		fmt.Sprintf("%q", out.String()))

	// 用法错误走 **stderr** 且退出码 2；业务失败走 stdout 且退出码 1。
	deps.Stdout, deps.Stderr = &bytes.Buffer{}, &bytes.Buffer{}
	code = cli.Run(deps, []string{"nope-command"})
	check("⑤.3 未知命令 → 退出码 2 + stderr", code == cli.ExitUsage && deps.Stderr.(*bytes.Buffer).Len() > 0,
		fmt.Sprintf("code=%d", code))
	deps.Stdout, deps.Stderr = &bytes.Buffer{}, &bytes.Buffer{}
	code = cli.Run(deps, []string{"config", "get", "nope.key"})
	check("⑤.4 业务失败 → 退出码 1 + **stdout**", code == cli.ExitBusiness &&
		deps.Stdout.(*bytes.Buffer).Len() > 0 && deps.Stderr.(*bytes.Buffer).Len() == 0,
		fmt.Sprintf("code=%d stdout=%q", code, deps.Stdout.(*bytes.Buffer).String()))
}

// ── ⑥ help 形状（面板宽度恒 80、用法行在第二行）───────────────────────────────

func checkHelpShape() {
	deps := testDeps()
	deps.ProgName = "root"
	out := &bytes.Buffer{}
	deps.Stdout, deps.Stderr = out, &bytes.Buffer{}
	code := cli.Run(deps, []string{"--help"})
	lines := strings.Split(out.String(), "\n")
	bad := []string{}
	for index, line := range lines {
		if line == "" {
			continue
		}
		if width := cellLen(line); width != 80 {
			bad = append(bad, fmt.Sprintf("第 %d 行 %d 格", index+1, width))
		}
	}
	check("⑥.1 `--help` 退出码 0", code == cli.ExitOK, fmt.Sprint(code))
	check("⑥.2 `--help` 每行恰好 80 格（CJK 按 2 格）", len(bad) == 0, strings.Join(bad, "、"))
	check("⑥.3 `--help` 里有 Usage / Options / Commands 三段",
		strings.Contains(out.String(), "Usage: root ") &&
			strings.Contains(out.String(), "╭─ Options ") &&
			strings.Contains(out.String(), "╭─ Commands "), "")

	// 工具链表：闸门关着时"本机"列必须是"未探到"的固有形状（**没有真起探版本子进程**）。
	out.Reset()
	deps.Stdout, deps.Stderr = out, &bytes.Buffer{}
	code = cli.Run(deps, []string{"tools", "list"})
	text := out.String()
	check("⑥.4 `tools list` 退出码 0", code == cli.ExitOK, fmt.Sprint(code))
	check("⑥.5 `tools list` 闸门关着 → 本机列没有探到的版本号",
		!strings.Contains(text, "3.9.9") && !strings.Contains(text, "8.10.2"),
		fmt.Sprintf("输出里出现了版本号：%q", firstLines(text, 4)))
}

func firstLines(text string, count int) string {
	lines := strings.Split(text, "\n")
	if len(lines) > count {
		lines = lines[:count]
	}
	return strings.Join(lines, "|")
}

// cellLen 只给验收自查用（与 internal/cli 的实现独立：这里按"码位 + CJK 宽字符"粗算，
// 用于"每行是否 80 格"这一条；真正的逐字节判据在 ③）。
func cellLen(text string) int {
	total := 0
	for _, r := range text {
		switch {
		case r >= 0x1100 && (r <= 0x115F || (r >= 0x2E80 && r <= 0xA4CF) ||
			(r >= 0xAC00 && r <= 0xD7A3) || (r >= 0xF900 && r <= 0xFAFF) ||
			(r >= 0xFE30 && r <= 0xFE6F) || (r >= 0xFF00 && r <= 0xFF60) ||
			(r >= 0xFFE0 && r <= 0xFFE6) || (r >= 0x20000 && r <= 0x3FFFD)):
			total += 2
		default:
			total++
		}
	}
	return total
}
