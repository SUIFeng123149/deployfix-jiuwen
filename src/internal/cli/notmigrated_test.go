package cli_test

import (
	"bytes"
	"io"
	"strings"
	"testing"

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

// 未迁移这一档的三条守卫。
//
// 判据（docs §10.4 第 75 / 78 条 + `handoff/CURRENT.md` ⑤）：
//  ① **覆盖账本**：命令树的每一条要么"已实现"、要么"登记未迁移"（现算，不靠人记）；
//  ② **响亮**：未迁移的命令必须非 0 退出 + 文案里点名模块（`internal/...`）+ 说清"这一步没做"；
//  ③ **一个原语都不碰**：未迁移的命令**一次钩子调用都不许发生** —— 否则就是"半跑"，
//    那比"完全没跑"更危险（用户会以为它做了半件事）。

// TestEveryCommandIsImplementedOrRegistered 覆盖账本。
func TestEveryCommandIsImplementedOrRegistered(t *testing.T) {
	paths := cli.CommandPaths()
	if len(paths) == 0 {
		t.Fatal("命令树是空的（树没装载？这条守卫会假绿）")
	}
	implemented := map[string]bool{}
	for _, path := range cli.ImplementedCommands() {
		implemented[path] = true
	}
	registered := map[string]bool{}
	for _, path := range cli.NotMigratedCommands() {
		registered[path] = true
	}
	for _, path := range paths {
		inImplemented := implemented[path]
		_, _, inRegistered := cli.ResolveNotMigrated(path)
		if !inImplemented && !inRegistered && cli.CommandHasOwnBody(path) {
			t.Errorf("命令 `%s` 既没实现、也没登记未迁移（用户敲下去会得到一个未定义的行为）", path)
		}
		if inImplemented && registered[path] {
			t.Errorf("命令 `%s` 同时出现在「已实现」与「未迁移」表里（要么实现、要么登记）", path)
		}
		// ⚠ **精确登记**（第十一批 H 轨的反证发现的缺口，见 docs_section ⑦）：
		// `ResolveNotMigrated` 是**含逐级回退**的（`kb search` → `kb`），于是"把某条命令从
		// 已实现清单里删掉"可以**静默落进父组那条登记**（模块名还是父组的）—— 上面那两条
		// 判据都拦不住（`inRegistered` 为真、`registered[path]` 为假但没人问）。
		// 所以这里补一条：**有自己命令体的命令**必须**精确**登记，不许只靠父组回退。
		if !inImplemented && cli.CommandHasOwnBody(path) && !registered[path] {
			t.Errorf("命令 `%s` 只有**父组回退**的登记（`%s` 不在未迁移表里）—— 记账不精确："+
				"它会被当成父组那条命令的未迁移，模块名也是错的", path, path)
		}
	}
	// 反向：登记表里的路径必须真的存在（过期条目也要红）。
	known := map[string]bool{}
	for _, path := range paths {
		known[path] = true
	}
	for _, path := range cli.NotMigratedCommands() {
		if !known[path] {
			t.Errorf("未迁移表里的 `%s` 在命令树里不存在（清单过期）", path)
		}
	}
	for _, path := range cli.ImplementedCommands() {
		if !known[path] {
			t.Errorf("已实现清单里的 `%s` 在命令树里不存在（清单过期）", path)
		}
	}
}

// countingDeps 是一套**只计数**的注入点：任何一次调用都会把名字记进 touched。
func countingDeps(touched *[]string) cli.Deps {
	note := func(name string) { *touched = append(*touched, name) }
	return cli.Deps{
		Version:          "9.9.9-test",
		ProgName:         "cli_test",
		Width:            80,
		Stdout:           &bytes.Buffer{},
		Stderr:           &bytes.Buffer{},
		LoadConfig:       func() (map[string]any, error) { note("LoadConfig"); return map[string]any{}, nil },
		SettingsSnapshot: func() map[string]any { note("SettingsSnapshot"); return map[string]any{} },
		SettingsApply: func([]any) (map[string]any, error) {
			note("SettingsApply")
			return map[string]any{}, nil
		},
		Templates: func() ([]any, error) { note("Templates"); return nil, nil },
		ToolList:  func(map[string]any) ([]any, error) { note("ToolList"); return nil, nil },
		ToolImage: func(string) (string, bool) { note("ToolImage"); return "", false },
		ToolsDir:  func(map[string]any) string { note("ToolsDir"); return "" },
		ListRemotes: func() ([]any, error) {
			note("ListRemotes")
			return nil, nil
		},
		Sessions: func(int) ([]any, error) { note("Sessions"); return nil, nil },
		EngineStart: func(map[string]any, string, int, float64) (*engine.Info, error) {
			note("EngineStart")
			return nil, nil
		},
		EngineStop: func(map[string]any, float64) (bool, error) {
			note("EngineStop")
			return false, nil
		},
		EngineStatus: func(map[string]any) (*engine.Info, error) {
			note("EngineStatus")
			return nil, nil
		},
		EngineTokenPath: func(map[string]any) string { note("EngineTokenPath"); return "" },
		EngineServe:     func(string, int) error { note("EngineServe"); return nil },
		// `pick-folder`（P3 第十三块）：**只计数不弹框** —— 这一套假件是"未迁移命令
		// 一个原语都不许碰"的哨兵（`TestNotMigratedCommandsTouchNoPrimitive`），
		// 而 `pick-folder` 现在**不在**未迁移表里（已销账），它这条钩子存在只为让
		// `Require()` 的 15 项都齐（缺一项会让别的命令当场 panic）。
		PickFolder: func([]string, io.Writer) int { note("PickFolder"); return 0 },
		// 开箱向导三条（P5：`setup` 已销账 ⇒ 也不在未迁移表里）：同样只为让
		// `Require()` 的 19 项都齐；`SetupInteractive` 回 false（非 TTY = 只读那一档）。
		SetupRun: func(setupwizard.RunSetupOptions) (*setupwizard.SetupResult, error) {
			note("SetupRun")
			return &setupwizard.SetupResult{}, nil
		},
		SetupInteractive: func() bool { note("SetupInteractive"); return false },
		SetupPrompt:      func(string, io.Writer) string { note("SetupPrompt"); return "" },
		// 体检（第十批 · C 轨接线，18 → 19）：同样只为让 `Require()` 齐。
		// 回一份**空结果**（`Render()` 无行、退出码 0）—— 假件**不许真出网**；
		// 真出网那条路由 `internal/doctor` 自己的闸门守卫与 `acceptance/55` 钉。
		// ── 第十一批 · H 轨（26 条里真接的 23 条 = 45 个新钩子）：**只计数、不碰机器**。
		//
		// `Require()` 现在要求 **64 项全齐**（缺一项 ⇒ 命令体一进去就 panic 点名），
		// 所以**手拼 Deps 的这几处必须一起长** —— `internal/cli/notmigrated_test.go`、
		// `acceptance/32/main.go` 与 `acceptance/60/main.go`（第十批就是靠这条判据抓到
		// 漏填的：另一处停在上一个数；v0.56.156 加 DemoProject 时 `acceptance/60` 正是这么红的）。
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
		// v0.56.156（注入点 120）：`up demo` 的魔法值解析。假件回空串 = 「不是样例关键词」，
		// 于是这些只计数的命令照旧把参数当路径 —— 一个文件都不会往磁盘上写。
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
		KBGithubToken: func(map[string]any) string { note("KBGithubToken"); return "" },
		KBBackfillComments: func(map[string]any, kb.IssueBackfillRequest, string,
			bool) (*kb.IssueBackfillReport, error) {
			note("KBBackfillComments")
			return &kb.IssueBackfillReport{DryRun: true}, nil
		},
		SelfcheckRun: func(selfcheck.Options) *selfcheck.Report {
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
		// ── 第十二批 · S 轨（`report` / `replay` / `rollback` 三条的 10 个钩子）─────────
		// 同样**只计数、不碰机器**：这几条命令体都真跑（已销账），所以它们**不在**
		// 未迁移表里；这些钩子存在只为让 `Require()` 的 82 项全齐。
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
		SessionDir: func(string) string { note("SessionDir"); return "" },
		TranscriptIsFile: func(string) bool {
			note("TranscriptIsFile")
			return false
		},
		ReplayRun: func(string, bool) (int, error) { note("ReplayRun"); return 0, nil },
		GitDiffStat: func(string) (string, error) {
			note("GitDiffStat")
			return "", nil
		},
		ReportCase: func(string) (*ui.ReportCase, error) {
			note("ReportCase")
			return nil, nil
		},
		WriteUserFile: func(string, string) error { note("WriteUserFile"); return nil },
		RollbackRun: func(string, string, string) ([]string, error) {
			note("RollbackRun")
			return nil, nil
		},
		// ── 第十二批 · S 轨（下半：`remote secret` / `remote doctor` / `remote deploy`）────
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
		// 同样**只计数、不碰机器**：这七条命令体都真跑（已销账），所以它们**不在**
		// 未迁移表里；这些钩子存在只为让 `Require()` 的 110 项全齐。
		//
		// ⚠ 会话三条那两格（`AgentSessionStart` / `AgentSessionRun`）在本测试里回**零值**
		// —— "未迁移的命令一个注入点都不许碰"（`TestNotMigratedCommandsTouchNoPrimitive`）
		// 靠的就是这一套计数假件；真跑会话的判据在两平台 `acceptance/61` 与
		// `internal/cli/run_diagnose_test.go` 的注入版里。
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
		// M6 · N5：确定性执行档的连接点（只在 executor=direct 时被调到）。
		DirectRun: func(cli.DirectRunOptions) int { note("DirectRun"); return cli.ExitOK },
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

		// ── 第十三批 · S3 轨（`ask`：两块交互原语 + `internal/intake` 的七缝）──────────
		//
		// 同样**只计数、不碰机器**：`ask` 在本轨销账（`notMigrated` 清零）⇒ 这套计数假件
		// 现在是"未迁移命令一个原语都不许碰"那条判据的**空转守卫**的一半
		//（另一半在 `TestNotMigratedCommandsAreLoud` 的显式"空表"断言里）；
		// 这些钩子存在只为让 `Require()` 的 **119** 项全齐。
		//
		// ⚠ 两块交互原语回 `LineEOF`（**不是** `LineInput{Text: ""}`）：回后者就等于
		// 把"EOF 当空串"那条**死循环**的老路重新接上（本轨的全部意义就在这一格）。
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

// TestNotMigratedCommandsAreLoud 未迁移的命令：非 0 退出 + 点名模块 + 说清"这一步没做"。
//
// 必须**把位置参数补全**再跑：缺参数的命令在 click 那一层就 exit 2（用法错误），
// 走不到命令体 —— 那是**正确**的（参考实现同样如此），不是未迁移的判据。
func TestNotMigratedCommandsAreLoud(t *testing.T) {
	checked := 0
	for _, path := range cli.NotMigratedCommands() {
		if !cli.CommandHasOwnBody(path) {
			// 没有自己的命令体的组（`deployfix kb` 不带子命令 → click 给"缺命令"用法错误）：
			// 那条路径由**解析器**忠实复刻，不走"未迁移"这一档。
			continue
		}
		module, _, found := cli.ResolveNotMigrated(path)
		if !found {
			t.Fatalf("`%s` 查不到登记", path)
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
		if code != cli.ExitNotMigrated {
			t.Errorf("`%s` 的退出码是 %d（期望 %d = 「这一步没做」）：stderr=%q",
				path, code, cli.ExitNotMigrated, stderr.String())
			continue
		}
		text := stderr.String()
		if !strings.Contains(text, "这一步没做") {
			t.Errorf("`%s` 没有说清「这一步没做」：%q", path, text)
		}
		if !strings.Contains(text, module) {
			t.Errorf("`%s` 的文案没有点名模块 %q：%q", path, module, text)
		}
		if len([]rune(module)) < 4 {
			t.Errorf("`%s` 登记的模块名太短、不像个定位：%q", path, module)
		}
		if len(touched) != 0 {
			t.Errorf("`%s` 在「没做」的同时碰了注入点 %v —— 那是「半跑」，比完全没跑更危险",
				path, touched)
		}
		if stdout.Len() != 0 {
			t.Errorf("`%s` 往 stdout 写了东西（用户会以为它做了）：%q", path, stdout.String())
		}
		checked++
	}
	// 下限跟着**账本**走（不是"放宽判据"）：第十一批 · H 轨把 23 条 + G 轨交付后的 5 条
	// `kb*` 真接上之后，登记表从 43 条降到 **14 条**（**全部**有自己的命令体）；
	// 第十二批 · S 轨又销掉 `report` / `replay` / `rollback` + `remote secret` /
	// `remote doctor` / `remote deploy` 六条 ⇒ **8 条**；
	// 第十二批 · S2 轨把 `diagnose` / `up` / `resume` / `client` / `update` /
	// `install-client` / `uninstall-client` 七条接上 ⇒ **1 条**；
	// **第十三批 · S3 轨**把最后一条 `ask` 接上（两块交互原语补出来之后）⇒ **0 条**。
	//
	// ⚠ **空表这一档必须显式断言「空」**（不是留一个"循环 0 次所以 PASS"的空转形状
	// —— 教训 224 族）：上面那个 `for` 在表空时一次都不跑，于是这条守卫会**假绿**。
	// 所以清空时改判三件事：表**真的**空 + `ask` 在"已实现"里 + 那条登记**不在**册。
	if checked == 0 {
		if len(cli.NotMigratedCommands()) != 0 {
			t.Errorf("一条都没检查到，而未迁移表是非空的（%v）—— 守卫空转了",
				cli.NotMigratedCommands())
		}
		implemented := map[string]bool{}
		for _, path := range cli.ImplementedCommands() {
			implemented[path] = true
		}
		if !implemented["ask"] {
			t.Error("未迁移表已空，但 `ask` **不在**已实现清单里 —— 账本两半都漏了它")
		}
		if module, _, found := cli.ResolveNotMigrated("ask"); found {
			t.Errorf("未迁移表已空，但 `ask` 还查得到登记（%q）", module)
		}
		return
	}
	if checked < 1 {
		t.Fatalf("只检查了 %d 条未迁移命令（登记表塌了？守卫会假绿）", checked)
	}
}

// TestEngineCommandsWiredToInternalEngine 任务书点名的那一条（**P3 第三块 + P3 第八块已销账**）：
//
//   - `engine start` / `engine stop` / `engine status` / **`engine serve`** **接上了
//     `internal/engine`** ⇒ 它们在"已实现"清单里、**不在**未迁移表里；
//   - `engine serve` 的整条链在本轮（P3 第八块）才真的通：`internal/engine.Serve` 的流程
//     早就迁完（隐藏控制台 → 对齐数据目录 → token 幂等 → 起 App），P3 第六块补上了
//     `web.Build(...).Handler()`，**最后一块**是 UI 静态文件的落点
//     （`internal/webstatic`：`go:embed` 的 `web/static/index.html` 副本）——
//     没有它，接上就是"引擎起来了 `/` 却 404"（白屏），所以那之前一直**如实不接**。
//     现在它**必须**在已实现清单里：还留在未迁移表里就说明接线被回退了。
func TestEngineCommandsWiredToInternalEngine(t *testing.T) {
	implemented := map[string]bool{}
	for _, path := range cli.ImplementedCommands() {
		implemented[path] = true
	}
	for _, path := range []string{"engine start", "engine stop", "engine status", "engine serve"} {
		if !implemented[path] {
			t.Errorf("`%s` 没有接上实现（还留在未迁移表里？）", path)
		}
		if module, _, found := cli.ResolveNotMigrated(path); found {
			t.Errorf("`%s` 既实现了又登记未迁移：%q", path, module)
		}
	}
}

// TestNotMigratedCommandsHelpStillWorks 未迁移**不影响 `--help`**：
// 帮助是纯规格（命令名 / flag / 用法行），一条命令都不需要那一层实现。
func TestNotMigratedCommandsHelpStillWorks(t *testing.T) {
	touched := []string{}
	deps := countingDeps(&touched)
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	deps.Stdout, deps.Stderr = stdout, stderr
	for _, path := range []string{"engine status", "kb search", "deps up", "service plan", "setup"} {
		stdout.Reset()
		stderr.Reset()
		code := cli.Run(deps, append(strings.Split(path, " "), "--help"))
		if code != cli.ExitOK {
			t.Errorf("`%s --help` 退出码 %d（期望 0）", path, code)
		}
		if !strings.Contains(stdout.String(), "Usage: ") {
			t.Errorf("`%s --help` 没有用法行：%q", path, stdout.String())
		}
	}
	if len(touched) != 0 {
		t.Errorf("`--help` 碰了注入点 %v —— 帮助是纯规格，不该读机器", touched)
	}
}
