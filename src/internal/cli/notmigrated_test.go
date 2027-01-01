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
		if !inImplemented && cli.CommandHasOwnBody(path) && !registered[path] {
			t.Errorf("命令 `%s` 只有**父组回退**的登记（`%s` 不在未迁移表里）—— 记账不精确："+
				"它会被当成父组那条命令的未迁移，模块名也是错的", path, path)
		}
	}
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
		PickFolder:      func([]string, io.Writer) int { note("PickFolder"); return 0 },
		SetupRun: func(setupwizard.RunSetupOptions) (*setupwizard.SetupResult, error) {
			note("SetupRun")
			return &setupwizard.SetupResult{}, nil
		},
		SetupInteractive: func() bool { note("SetupInteractive"); return false },
		SetupPrompt:      func(string, io.Writer) string { note("SetupPrompt"); return "" },
		InitConfig:       func(bool) (string, error) { note("InitConfig"); return "", nil },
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

func TestNotMigratedCommandsAreLoud(t *testing.T) {
	checked := 0
	for _, path := range cli.NotMigratedCommands() {
		if !cli.CommandHasOwnBody(path) {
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
