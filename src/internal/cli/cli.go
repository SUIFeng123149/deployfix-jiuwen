package cli

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/checker"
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

type Deps struct {
	Version  string
	ProgName string
	Home     string
	Width    int
	Stdout   io.Writer
	Stderr   io.Writer

	// ── 注入点（10 个）─────────────────────────────────────────────────────────	// LoadConfig `config.load_config`（用户文件深合并到默认值之上）。
	LoadConfig func() (map[string]any, error)
	// SettingsSnapshot `settings.snapshot()`（`config list` / `config get` 的数据面）。
	SettingsSnapshot func() map[string]any
	// SettingsApply `settings.apply(items)`（`config set`；写前备份在 `internal/config`）。
	SettingsApply func(items []any) (map[string]any, error)
	// Templates `intake.scaffold.template_catalog()`（`templates` 命令的行）。
	Templates func() ([]any, error)
	// ToolList `toolchain.list_installed()`（`tools list` 的行）。
	ToolList  func(config map[string]any) ([]any, error)
	ToolImage func(key string) (string, bool)
	// ToolsDir `toolchain.tools_dir()`（表标题里那个用户级目录）。
	ToolsDir func(config map[string]any) string
	// ListRemotes `connections.list_remotes()`（`remote list` 的行）。
	ListRemotes func() ([]any, error)
	Sessions    func(limit int) ([]any, error)

	// ── 引擎生命周期（5 个；判据层是 `internal/engine`）─────────────────────────
	// EngineStart `engine.start(config, host=…, port=…, wait_s=…)`（`engine start`）。
	EngineStart func(config map[string]any, host string, port int, waitS float64) (*engine.Info, error)
	// EngineStop `engine.stop(config, timeout=…)`（`engine stop`；false = 本来就没有实例）。
	EngineStop func(config map[string]any, timeout float64) (bool, error)
	// EngineStatus `engine.status(config)`（`engine status`；nil = 未运行）。
	EngineStatus func(config map[string]any) (*engine.Info, error)
	// EngineTokenPath `engine.token_path(config)`（`engine start|status` 打印的那个路径）。
	EngineTokenPath func(config map[string]any) string
	EngineServe     func(host string, port int) error

	PickFolder func(args []string, out io.Writer) int

	SetupRun         func(opts setupwizard.RunSetupOptions) (*setupwizard.SetupResult, error)
	SetupInteractive func() bool
	// SetupPrompt `typer.prompt` 的对位（写提示 + 读一行）；`out` 是提示的落点。
	SetupPrompt func(prompt string, out io.Writer) string

	DoctorRun func(opts doctor.CommandOptions) (doctor.CommandResult, error)

	// ── 配置面（`init` / 裸 `config`）───────────────────────────────────────────
	// InitConfig `config.write_default_config(force=…)`（`init` 的真实动作 + 路径）。
	InitConfig       func(force bool) (string, error)
	ConfigUserValues func() (map[string]any, bool, error)

	// ── `check`（第十批 C 轨留下的命令体；判据层 `internal/checker.RunCommand`）──────
	CheckRun func(opts checker.CommandOptions) (checker.CommandResult, error)

	EvalScenarios   func(dir string) ([]eval.ScenarioSpec, error)
	EvalRunScenario func(spec eval.ScenarioSpec, config map[string]any, workdirBase string,
		withKB bool) (*pyjson.Object, error)
	EvalAggregate   func(results []*pyjson.Object, runs int) (*pyjson.Object, error)
	EvalKeepWorkdir func(workdirBase string, clean bool) error
	EvalWorkdirBase func() string
	// EvalSleep `time.sleep`（"LLM 网关连续失败"那条重试的 60s；单独一个钩子是为了可测）。
	EvalSleep func(seconds float64)

	GCToolsRemove   func() ([]string, error)
	GCPruneSessions func(keep int, maxAgeDays int) ([]string, error)
	GCPruneOrphans  func() ([]string, error)
	GCStalePIDs     func() (map[string][]int, error)
	GCKillPIDs      func(sessionID string, pids []int) map[int]bool

	// ── `diag`（判据层 `internal/diag`）────────────────────────────────────────────
	DiagCollect func(opts diag.CollectOptions) *diag.Bundle
	DiagWrite   func(bundle *diag.Bundle, outDir string) (string, error)

	// ── 项目接入 / 环境指纹 / 部署前自检（`selfcheck` + `deps up|down` 共用）──────────
	// PrepareProject `intake.discover.prepare_project`（画像；`selfcheck` 与 `deps *` 都要）。
	PrepareProject func(location string, destDir *string) (*models.ProjectProfile, error)
	DemoProject    func(location string) (string, error)
	CollectEnv     func() *envfingerprint.Fingerprint
	// SelfcheckComposeFacts `preflight.selfcheck.compose_facts`（compose 的端口 / 镜像）。
	SelfcheckComposeFacts func(composePath string) ([]int, []string)
	// ReadProjectMeta `intake.scaffold.read_meta`（`.deployfix/meta.json` 的端口/镜像/资源）。
	ReadProjectMeta func(root string) *pyjson.Object
	// SelfcheckRun `preflight.selfcheck.run_selfcheck` 的整份判据层（`internal/selfcheck`）。
	SelfcheckRun func(opts selfcheck.Options) *selfcheck.Report

	// ── `tools install` / `tools remove`（判据层 `internal/toolchain` 的安装面）───────
	ToolSpec     func(key string) (*toolchain.Spec, bool)
	ToolKeys     func() []string
	ToolVersions func(spec *toolchain.Spec) []string
	ToolInstall  func(spec *toolchain.Spec, config map[string]any, opts toolchain.InstallOptions) (string, error)
	ToolRemove   func(key string, config map[string]any) (bool, error)

	// ── `deps up` / `deps down`（判据层 `internal/deps`）───────────────────────────
	DepsDetect func(root string, stack string, deployMethod string) ([]deps.Dependency, error)
	DepsEnsure func(items []deps.Dependency, projectRoot string) ([]string, error)
	DepsDown   func(projectRoot string) (string, error)

	// ── `kb search` / `kb case`（判据层 `internal/kb`）─────────────────────────────
	KBSearch func(config map[string]any, rawError string, topK int) (*kb.SearchResult, error)
	KBCases  func(config map[string]any, status string) ([]*kb.FixCase, error)

	KBSetCaseStatus func(config map[string]any, caseID string, status string) (bool, error)
	KBAddVote       func(config map[string]any, caseID string, delta int) (int, bool, error)
	KBDropDocs      func(config map[string]any, urlPattern string) (int, error)
	KBReindexState  func(config map[string]any) (enabled bool, vectorError string, err error)
	// KBReindex `KnowledgeBase.Reindex()`（API embedding 配置完整时重建 `kb_vectors`；
	// 未配置时回 0，未知向量后端响亮报错）。
	KBReindex func(config map[string]any) (int, error)
	KBIngest  func(config map[string]any, repos []string, token string,
		maxIssues int) ([]kb.KBDoc, []string, error)
	KBIndexDocs   func(config map[string]any, docs []kb.KBDoc) (int, error)
	KBGithubToken func(config map[string]any) string
	// KBBackfillComments refreshes selected canonical Issue chunks from GitHub
	// Issue metadata and bounded comments. Dry-run is the zero-side-effect path.
	KBBackfillComments func(config map[string]any, req kb.IssueBackfillRequest,
		token string, apply bool) (*kb.IssueBackfillReport, error)

	AgentStdio func(config map[string]any) int

	// ── `service *`（判据层 `internal/winservice`）─────────────────────────────────
	ServicePlan          func(name string, command string, workdir string, prefer string) winservice.ServicePlan
	ServicePlanUninstall func(name string) winservice.ServicePlan
	ServiceApply         func(plan winservice.ServicePlan, dryRun bool) winservice.ServiceResult
	ServiceDescribe      func() *pyjson.Object
	ServiceStatus        func(name string) *pyjson.Object
	Confirm              func(prompt string, defaultValue bool) (bool, error)

	// ── `remote *`（判据层 `internal/connections` / `internal/remote`）──────────────
	RemoteAdd          func(spec string, opts connections.AddOptions) (connections.Entry, error)
	RemoteGet          func(name string) (connections.Entry, error)
	RemoteRemove       func(name string) (bool, error)
	RemoteEntries      func() ([]connections.Entry, error)
	RemoteHealth       func(entry connections.Entry, timeout int) (connections.HealthResult, error)
	RemoteCheckAll     func(timeout int) ([]connections.HealthResult, error)
	RemoteUpdateProbe  func(name string, probe remote.ProbeResult) error
	RemoteCapabilities func(includeLocal bool, timeout int,
		names []string) (connections.MergedCapabilities, error)

	SessionGet      func(sessionID string) (*pyjson.Object, error)
	SessionCommands func(sessionID string) ([]*pyjson.Object, error)
	// SessionPatches `store.patches(session_id)`（报告里"文件修改"表的行）。
	SessionPatches func(sessionID string) ([]*pyjson.Object, error)
	// SessionDir `cfg.APP_DIR / "sessions" / session_id`（`replay` / `rollback` 的会话目录）。
	SessionDir       func(sessionID string) string
	TranscriptIsFile func(sessionDir string) bool
	ReplayRun        func(sessionDir string, fast bool) (int, error)
	GitDiffStat      func(root string) (string, error)
	ReportCase       func(sessionID string) (*ui.ReportCase, error)
	// WriteUserFile `Path(p).write_text(text, encoding="utf-8")`（`report --out` 的落盘）。
	WriteUserFile func(path string, text string) error
	RollbackRun   func(sessionDir string, projectRoot string, deployMethod string) ([]string, error)

	RemoteSecretStatus func(entry connections.Entry) map[string]any
	// RemoteKeychainPurge `keychain.purge_ref(ref)`（`remote secret clear`）。
	RemoteKeychainPurge            func(ref string) bool
	RemoteEnablePasswordCredential func(name string) (connections.Entry, error)
	// RemoteSetSecret `keychain.set_secret(name, secret)`（回"存进了哪个后端"）。
	RemoteSetSecret func(name string, secret string) (secrets.Backend, error)
	EnvValue        func(name string) string
	// ReadStdin `sys.stdin.read()`（`remote secret set --stdin`：脚本/CI 喂密码）。
	ReadStdin      func() string
	RemoteKeychain func() secrets.KeychainEnv
	// WhichCommand `shutil.which`（全树唯一一处 `exec.LookPath` = `internal/shellenv`）。
	WhichCommand     func(name string) string
	EngineBundlePath func() (string, bool)
	RemoteDeploy     func(entry connections.Entry,
		options connections.DeployOptions) connections.RemoteDeployResult

	AgentSessionStart      func(resumeID string) (agent.SessionBoot, error)
	AgentSessionRun        func(opts AgentSessionRunOptions) int
	DeployOptionsNormalize func(raw *pyjson.Object) (*pyjson.Object, error)
	// DeployOptionsSuggest `dopt.suggest(location)`（确认卡的默认值预填）。
	DeployOptionsSuggest func(location string) *pyjson.Object
	// DeployOptionsPortInUse `dopt.probe_port_in_use(port)`（一次轻量 bind 试探）。
	DeployOptionsPortInUse func(port int) bool
	DeployReuse            func(opts *pyjson.Object, location string) string
	DirectRun              func(opts DirectRunOptions) int

	ClientShellRun func(shell clientshell.ShellOptions,
		run clientshell.RunOptions) (*clientshell.Session, error)

	ClientPlanInstall func(source string, root string) (*pyjson.Object, error)
	ClientInstall     func(source string,
		opts install.ClientInstallOptions) (*install.ClientInstallResult, error)
	ClientUninstall func(opts install.ClientUninstallOptions) (*pyjson.Object, error)

	UpdateEnabled             func() bool
	UpdateInstallationForm    func(root string) string
	UpdateReadInstallManifest func(root string) *pyjson.Object
	UpdateCheck               func(force bool, current string, form string) (*release.UpdateInfo, error)
	UpdateDownload            func(info *release.UpdateInfo, outDir string) (string, string)
	UpdateApply               func(packagePath string, root string,
		expectVersion string) release.UpdateApplyResult
	UpdateApplyAppImage func(current string, packagePath string,
		expectVersion string) release.UpdateApplyResult
	UpdateApplyDeb func(packagePath string,
		expectVersion string) release.UpdateApplyResult

	ReadLineEOF      func(prompt string) secrets.LineResult
	ReadSecretHidden func(prompt string) secrets.LineResult

	// ClassifyIntent `intake.classify_intent(text, config=…)`（四向意图 + 降级可见）。
	ClassifyIntent func(text string, config map[string]any) intake.IntentDecision
	// LooksLikeProject `intake.looks_like_project(location)`（只有"存在的路径"或"git URL"算）。
	LooksLikeProject func(location string) bool
	// AskTemplates 模板注册表（`get_template` / `match_templates` / `template_keys` 都走它）。
	AskTemplates   func() *intake.Registry
	ScaffoldTarget func(outDir string, config map[string]any,
		templateKey string) (root string, exists bool, nonEmpty bool)
	GenerateProject func(tpl *intake.Template, params *intake.Params, outDir string,
		force bool, config map[string]any) (*intake.ScaffoldResult, error)
	GenerateWithLLM func(text string, config map[string]any,
		force bool) (*intake.ScaffoldResult, error)
	ExtractRequirements func(root string) ([]intake.Requirement, error)
}

type InjectionPoint struct {
	Name    string
	Missing func(Deps) bool
	Drop    func(*Deps)
}

var injectionPoints = []InjectionPoint{
	{Name: "LoadConfig", Missing: func(d Deps) bool { return d.LoadConfig == nil }, Drop: func(d *Deps) { d.LoadConfig = nil }},
	{Name: "SettingsSnapshot", Missing: func(d Deps) bool { return d.SettingsSnapshot == nil }, Drop: func(d *Deps) { d.SettingsSnapshot = nil }},
	{Name: "SettingsApply", Missing: func(d Deps) bool { return d.SettingsApply == nil }, Drop: func(d *Deps) { d.SettingsApply = nil }},
	{Name: "Templates", Missing: func(d Deps) bool { return d.Templates == nil }, Drop: func(d *Deps) { d.Templates = nil }},
	{Name: "ToolList", Missing: func(d Deps) bool { return d.ToolList == nil }, Drop: func(d *Deps) { d.ToolList = nil }},
	{Name: "ToolImage", Missing: func(d Deps) bool { return d.ToolImage == nil }, Drop: func(d *Deps) { d.ToolImage = nil }},
	{Name: "ToolsDir", Missing: func(d Deps) bool { return d.ToolsDir == nil }, Drop: func(d *Deps) { d.ToolsDir = nil }},
	{Name: "ListRemotes", Missing: func(d Deps) bool { return d.ListRemotes == nil }, Drop: func(d *Deps) { d.ListRemotes = nil }},
	{Name: "Sessions", Missing: func(d Deps) bool { return d.Sessions == nil }, Drop: func(d *Deps) { d.Sessions = nil }},
	{Name: "EngineStart", Missing: func(d Deps) bool { return d.EngineStart == nil }, Drop: func(d *Deps) { d.EngineStart = nil }},
	{Name: "EngineStop", Missing: func(d Deps) bool { return d.EngineStop == nil }, Drop: func(d *Deps) { d.EngineStop = nil }},
	{Name: "EngineStatus", Missing: func(d Deps) bool { return d.EngineStatus == nil }, Drop: func(d *Deps) { d.EngineStatus = nil }},
	{Name: "EngineTokenPath", Missing: func(d Deps) bool { return d.EngineTokenPath == nil }, Drop: func(d *Deps) { d.EngineTokenPath = nil }},
	{Name: "EngineServe", Missing: func(d Deps) bool { return d.EngineServe == nil }, Drop: func(d *Deps) { d.EngineServe = nil }},
	{Name: "PickFolder", Missing: func(d Deps) bool { return d.PickFolder == nil }, Drop: func(d *Deps) { d.PickFolder = nil }},
	{Name: "SetupRun", Missing: func(d Deps) bool { return d.SetupRun == nil }, Drop: func(d *Deps) { d.SetupRun = nil }},
	{Name: "SetupInteractive", Missing: func(d Deps) bool { return d.SetupInteractive == nil }, Drop: func(d *Deps) { d.SetupInteractive = nil }},
	{Name: "SetupPrompt", Missing: func(d Deps) bool { return d.SetupPrompt == nil }, Drop: func(d *Deps) { d.SetupPrompt = nil }},
	{Name: "DoctorRun", Missing: func(d Deps) bool { return d.DoctorRun == nil }, Drop: func(d *Deps) { d.DoctorRun = nil }},
	// ── 第十一批 · H 轨（顺序 = `Deps` 里的声明顺序）───────────────────────────────
	{Name: "InitConfig", Missing: func(d Deps) bool { return d.InitConfig == nil }, Drop: func(d *Deps) { d.InitConfig = nil }},
	{Name: "ConfigUserValues", Missing: func(d Deps) bool { return d.ConfigUserValues == nil }, Drop: func(d *Deps) { d.ConfigUserValues = nil }},
	{Name: "CheckRun", Missing: func(d Deps) bool { return d.CheckRun == nil }, Drop: func(d *Deps) { d.CheckRun = nil }},
	{Name: "EvalScenarios", Missing: func(d Deps) bool { return d.EvalScenarios == nil }, Drop: func(d *Deps) { d.EvalScenarios = nil }},
	{Name: "EvalRunScenario", Missing: func(d Deps) bool { return d.EvalRunScenario == nil }, Drop: func(d *Deps) { d.EvalRunScenario = nil }},
	{Name: "EvalAggregate", Missing: func(d Deps) bool { return d.EvalAggregate == nil }, Drop: func(d *Deps) { d.EvalAggregate = nil }},
	{Name: "EvalKeepWorkdir", Missing: func(d Deps) bool { return d.EvalKeepWorkdir == nil }, Drop: func(d *Deps) { d.EvalKeepWorkdir = nil }},
	{Name: "EvalWorkdirBase", Missing: func(d Deps) bool { return d.EvalWorkdirBase == nil }, Drop: func(d *Deps) { d.EvalWorkdirBase = nil }},
	{Name: "EvalSleep", Missing: func(d Deps) bool { return d.EvalSleep == nil }, Drop: func(d *Deps) { d.EvalSleep = nil }},
	{Name: "GCToolsRemove", Missing: func(d Deps) bool { return d.GCToolsRemove == nil }, Drop: func(d *Deps) { d.GCToolsRemove = nil }},
	{Name: "GCPruneSessions", Missing: func(d Deps) bool { return d.GCPruneSessions == nil }, Drop: func(d *Deps) { d.GCPruneSessions = nil }},
	{Name: "GCPruneOrphans", Missing: func(d Deps) bool { return d.GCPruneOrphans == nil }, Drop: func(d *Deps) { d.GCPruneOrphans = nil }},
	{Name: "GCStalePIDs", Missing: func(d Deps) bool { return d.GCStalePIDs == nil }, Drop: func(d *Deps) { d.GCStalePIDs = nil }},
	{Name: "GCKillPIDs", Missing: func(d Deps) bool { return d.GCKillPIDs == nil }, Drop: func(d *Deps) { d.GCKillPIDs = nil }},
	{Name: "DiagCollect", Missing: func(d Deps) bool { return d.DiagCollect == nil }, Drop: func(d *Deps) { d.DiagCollect = nil }},
	{Name: "DiagWrite", Missing: func(d Deps) bool { return d.DiagWrite == nil }, Drop: func(d *Deps) { d.DiagWrite = nil }},
	{Name: "PrepareProject", Missing: func(d Deps) bool { return d.PrepareProject == nil }, Drop: func(d *Deps) { d.PrepareProject = nil }},
	{Name: "DemoProject", Missing: func(d Deps) bool { return d.DemoProject == nil }, Drop: func(d *Deps) { d.DemoProject = nil }},
	{Name: "CollectEnv", Missing: func(d Deps) bool { return d.CollectEnv == nil }, Drop: func(d *Deps) { d.CollectEnv = nil }},
	{Name: "SelfcheckComposeFacts", Missing: func(d Deps) bool { return d.SelfcheckComposeFacts == nil }, Drop: func(d *Deps) { d.SelfcheckComposeFacts = nil }},
	{Name: "ReadProjectMeta", Missing: func(d Deps) bool { return d.ReadProjectMeta == nil }, Drop: func(d *Deps) { d.ReadProjectMeta = nil }},
	{Name: "SelfcheckRun", Missing: func(d Deps) bool { return d.SelfcheckRun == nil }, Drop: func(d *Deps) { d.SelfcheckRun = nil }},
	{Name: "ToolSpec", Missing: func(d Deps) bool { return d.ToolSpec == nil }, Drop: func(d *Deps) { d.ToolSpec = nil }},
	{Name: "ToolKeys", Missing: func(d Deps) bool { return d.ToolKeys == nil }, Drop: func(d *Deps) { d.ToolKeys = nil }},
	{Name: "ToolVersions", Missing: func(d Deps) bool { return d.ToolVersions == nil }, Drop: func(d *Deps) { d.ToolVersions = nil }},
	{Name: "ToolInstall", Missing: func(d Deps) bool { return d.ToolInstall == nil }, Drop: func(d *Deps) { d.ToolInstall = nil }},
	{Name: "ToolRemove", Missing: func(d Deps) bool { return d.ToolRemove == nil }, Drop: func(d *Deps) { d.ToolRemove = nil }},
	{Name: "DepsDetect", Missing: func(d Deps) bool { return d.DepsDetect == nil }, Drop: func(d *Deps) { d.DepsDetect = nil }},
	{Name: "DepsEnsure", Missing: func(d Deps) bool { return d.DepsEnsure == nil }, Drop: func(d *Deps) { d.DepsEnsure = nil }},
	{Name: "DepsDown", Missing: func(d Deps) bool { return d.DepsDown == nil }, Drop: func(d *Deps) { d.DepsDown = nil }},
	{Name: "KBSearch", Missing: func(d Deps) bool { return d.KBSearch == nil }, Drop: func(d *Deps) { d.KBSearch = nil }},
	{Name: "KBCases", Missing: func(d Deps) bool { return d.KBCases == nil }, Drop: func(d *Deps) { d.KBCases = nil }},
	{Name: "KBSetCaseStatus", Missing: func(d Deps) bool { return d.KBSetCaseStatus == nil }, Drop: func(d *Deps) { d.KBSetCaseStatus = nil }},
	{Name: "KBAddVote", Missing: func(d Deps) bool { return d.KBAddVote == nil }, Drop: func(d *Deps) { d.KBAddVote = nil }},
	{Name: "KBDropDocs", Missing: func(d Deps) bool { return d.KBDropDocs == nil }, Drop: func(d *Deps) { d.KBDropDocs = nil }},
	{Name: "KBReindexState", Missing: func(d Deps) bool { return d.KBReindexState == nil }, Drop: func(d *Deps) { d.KBReindexState = nil }},
	{Name: "KBReindex", Missing: func(d Deps) bool { return d.KBReindex == nil }, Drop: func(d *Deps) { d.KBReindex = nil }},
	{Name: "KBIngest", Missing: func(d Deps) bool { return d.KBIngest == nil }, Drop: func(d *Deps) { d.KBIngest = nil }},
	{Name: "KBIndexDocs", Missing: func(d Deps) bool { return d.KBIndexDocs == nil }, Drop: func(d *Deps) { d.KBIndexDocs = nil }},
	{Name: "KBGithubToken", Missing: func(d Deps) bool { return d.KBGithubToken == nil }, Drop: func(d *Deps) { d.KBGithubToken = nil }},
	{Name: "KBBackfillComments", Missing: func(d Deps) bool { return d.KBBackfillComments == nil }, Drop: func(d *Deps) { d.KBBackfillComments = nil }},
	{Name: "AgentStdio", Missing: func(d Deps) bool { return d.AgentStdio == nil }, Drop: func(d *Deps) { d.AgentStdio = nil }},
	{Name: "ServicePlan", Missing: func(d Deps) bool { return d.ServicePlan == nil }, Drop: func(d *Deps) { d.ServicePlan = nil }},
	{Name: "ServicePlanUninstall", Missing: func(d Deps) bool { return d.ServicePlanUninstall == nil }, Drop: func(d *Deps) { d.ServicePlanUninstall = nil }},
	{Name: "ServiceApply", Missing: func(d Deps) bool { return d.ServiceApply == nil }, Drop: func(d *Deps) { d.ServiceApply = nil }},
	{Name: "ServiceDescribe", Missing: func(d Deps) bool { return d.ServiceDescribe == nil }, Drop: func(d *Deps) { d.ServiceDescribe = nil }},
	{Name: "ServiceStatus", Missing: func(d Deps) bool { return d.ServiceStatus == nil }, Drop: func(d *Deps) { d.ServiceStatus = nil }},
	{Name: "Confirm", Missing: func(d Deps) bool { return d.Confirm == nil }, Drop: func(d *Deps) { d.Confirm = nil }},
	{Name: "RemoteAdd", Missing: func(d Deps) bool { return d.RemoteAdd == nil }, Drop: func(d *Deps) { d.RemoteAdd = nil }},
	{Name: "RemoteGet", Missing: func(d Deps) bool { return d.RemoteGet == nil }, Drop: func(d *Deps) { d.RemoteGet = nil }},
	{Name: "RemoteRemove", Missing: func(d Deps) bool { return d.RemoteRemove == nil }, Drop: func(d *Deps) { d.RemoteRemove = nil }},
	{Name: "RemoteEntries", Missing: func(d Deps) bool { return d.RemoteEntries == nil }, Drop: func(d *Deps) { d.RemoteEntries = nil }},
	{Name: "RemoteHealth", Missing: func(d Deps) bool { return d.RemoteHealth == nil }, Drop: func(d *Deps) { d.RemoteHealth = nil }},
	{Name: "RemoteCheckAll", Missing: func(d Deps) bool { return d.RemoteCheckAll == nil }, Drop: func(d *Deps) { d.RemoteCheckAll = nil }},
	{Name: "RemoteUpdateProbe", Missing: func(d Deps) bool { return d.RemoteUpdateProbe == nil }, Drop: func(d *Deps) { d.RemoteUpdateProbe = nil }},
	{Name: "RemoteCapabilities", Missing: func(d Deps) bool { return d.RemoteCapabilities == nil }, Drop: func(d *Deps) { d.RemoteCapabilities = nil }},
	// ── 第十二批 · S 轨（顺序 = `Deps` 里的声明顺序）───────────────────────────────
	{Name: "SessionGet", Missing: func(d Deps) bool { return d.SessionGet == nil }, Drop: func(d *Deps) { d.SessionGet = nil }},
	{Name: "SessionCommands", Missing: func(d Deps) bool { return d.SessionCommands == nil }, Drop: func(d *Deps) { d.SessionCommands = nil }},
	{Name: "SessionPatches", Missing: func(d Deps) bool { return d.SessionPatches == nil }, Drop: func(d *Deps) { d.SessionPatches = nil }},
	{Name: "SessionDir", Missing: func(d Deps) bool { return d.SessionDir == nil }, Drop: func(d *Deps) { d.SessionDir = nil }},
	{Name: "TranscriptIsFile", Missing: func(d Deps) bool { return d.TranscriptIsFile == nil }, Drop: func(d *Deps) { d.TranscriptIsFile = nil }},
	{Name: "ReplayRun", Missing: func(d Deps) bool { return d.ReplayRun == nil }, Drop: func(d *Deps) { d.ReplayRun = nil }},
	{Name: "GitDiffStat", Missing: func(d Deps) bool { return d.GitDiffStat == nil }, Drop: func(d *Deps) { d.GitDiffStat = nil }},
	{Name: "ReportCase", Missing: func(d Deps) bool { return d.ReportCase == nil }, Drop: func(d *Deps) { d.ReportCase = nil }},
	{Name: "WriteUserFile", Missing: func(d Deps) bool { return d.WriteUserFile == nil }, Drop: func(d *Deps) { d.WriteUserFile = nil }},
	{Name: "RollbackRun", Missing: func(d Deps) bool { return d.RollbackRun == nil }, Drop: func(d *Deps) { d.RollbackRun = nil }},
	{Name: "RemoteSecretStatus", Missing: func(d Deps) bool { return d.RemoteSecretStatus == nil }, Drop: func(d *Deps) { d.RemoteSecretStatus = nil }},
	{Name: "RemoteKeychainPurge", Missing: func(d Deps) bool { return d.RemoteKeychainPurge == nil }, Drop: func(d *Deps) { d.RemoteKeychainPurge = nil }},
	{Name: "RemoteEnablePasswordCredential", Missing: func(d Deps) bool { return d.RemoteEnablePasswordCredential == nil }, Drop: func(d *Deps) { d.RemoteEnablePasswordCredential = nil }},
	{Name: "RemoteSetSecret", Missing: func(d Deps) bool { return d.RemoteSetSecret == nil }, Drop: func(d *Deps) { d.RemoteSetSecret = nil }},
	{Name: "EnvValue", Missing: func(d Deps) bool { return d.EnvValue == nil }, Drop: func(d *Deps) { d.EnvValue = nil }},
	{Name: "ReadStdin", Missing: func(d Deps) bool { return d.ReadStdin == nil }, Drop: func(d *Deps) { d.ReadStdin = nil }},
	{Name: "RemoteKeychain", Missing: func(d Deps) bool { return d.RemoteKeychain == nil }, Drop: func(d *Deps) { d.RemoteKeychain = nil }},
	{Name: "WhichCommand", Missing: func(d Deps) bool { return d.WhichCommand == nil }, Drop: func(d *Deps) { d.WhichCommand = nil }},
	{Name: "EngineBundlePath", Missing: func(d Deps) bool { return d.EngineBundlePath == nil }, Drop: func(d *Deps) { d.EngineBundlePath = nil }},
	{Name: "RemoteDeploy", Missing: func(d Deps) bool { return d.RemoteDeploy == nil }, Drop: func(d *Deps) { d.RemoteDeploy = nil }},
	// ── 第十二批 · S2 轨（顺序 = `Deps` 里的声明顺序）───────────────────────────────
	{Name: "AgentSessionStart", Missing: func(d Deps) bool { return d.AgentSessionStart == nil }, Drop: func(d *Deps) { d.AgentSessionStart = nil }},
	{Name: "AgentSessionRun", Missing: func(d Deps) bool { return d.AgentSessionRun == nil }, Drop: func(d *Deps) { d.AgentSessionRun = nil }},
	{Name: "DeployOptionsNormalize", Missing: func(d Deps) bool { return d.DeployOptionsNormalize == nil }, Drop: func(d *Deps) { d.DeployOptionsNormalize = nil }},
	{Name: "DeployOptionsSuggest", Missing: func(d Deps) bool { return d.DeployOptionsSuggest == nil }, Drop: func(d *Deps) { d.DeployOptionsSuggest = nil }},
	{Name: "DeployOptionsPortInUse", Missing: func(d Deps) bool { return d.DeployOptionsPortInUse == nil }, Drop: func(d *Deps) { d.DeployOptionsPortInUse = nil }},
	{Name: "DeployReuse", Missing: func(d Deps) bool { return d.DeployReuse == nil }, Drop: func(d *Deps) { d.DeployReuse = nil }},
	// M6 · N5：确定性执行档（`internal/directexec` 的连接点）。
	{Name: "DirectRun", Missing: func(d Deps) bool { return d.DirectRun == nil }, Drop: func(d *Deps) { d.DirectRun = nil }},
	{Name: "ClientShellRun", Missing: func(d Deps) bool { return d.ClientShellRun == nil }, Drop: func(d *Deps) { d.ClientShellRun = nil }},
	{Name: "ClientPlanInstall", Missing: func(d Deps) bool { return d.ClientPlanInstall == nil }, Drop: func(d *Deps) { d.ClientPlanInstall = nil }},
	{Name: "ClientInstall", Missing: func(d Deps) bool { return d.ClientInstall == nil }, Drop: func(d *Deps) { d.ClientInstall = nil }},
	{Name: "ClientUninstall", Missing: func(d Deps) bool { return d.ClientUninstall == nil }, Drop: func(d *Deps) { d.ClientUninstall = nil }},
	{Name: "UpdateEnabled", Missing: func(d Deps) bool { return d.UpdateEnabled == nil }, Drop: func(d *Deps) { d.UpdateEnabled = nil }},
	{Name: "UpdateInstallationForm", Missing: func(d Deps) bool { return d.UpdateInstallationForm == nil }, Drop: func(d *Deps) { d.UpdateInstallationForm = nil }},
	{Name: "UpdateReadInstallManifest", Missing: func(d Deps) bool { return d.UpdateReadInstallManifest == nil }, Drop: func(d *Deps) { d.UpdateReadInstallManifest = nil }},
	{Name: "UpdateCheck", Missing: func(d Deps) bool { return d.UpdateCheck == nil }, Drop: func(d *Deps) { d.UpdateCheck = nil }},
	{Name: "UpdateDownload", Missing: func(d Deps) bool { return d.UpdateDownload == nil }, Drop: func(d *Deps) { d.UpdateDownload = nil }},
	{Name: "UpdateApply", Missing: func(d Deps) bool { return d.UpdateApply == nil }, Drop: func(d *Deps) { d.UpdateApply = nil }},
	{Name: "UpdateApplyAppImage", Missing: func(d Deps) bool { return d.UpdateApplyAppImage == nil }, Drop: func(d *Deps) { d.UpdateApplyAppImage = nil }},
	{Name: "UpdateApplyDeb", Missing: func(d Deps) bool { return d.UpdateApplyDeb == nil }, Drop: func(d *Deps) { d.UpdateApplyDeb = nil }},
	// ── 第十三批 · S3 轨（顺序 = `Deps` 里的声明顺序）───────────────────────────────
	// 两块交互原语（`internal/secrets/readline.go`）+ `ask` 的七缝判据面（`internal/intake`）。
	{Name: "ReadLineEOF", Missing: func(d Deps) bool { return d.ReadLineEOF == nil }, Drop: func(d *Deps) { d.ReadLineEOF = nil }},
	{Name: "ReadSecretHidden", Missing: func(d Deps) bool { return d.ReadSecretHidden == nil }, Drop: func(d *Deps) { d.ReadSecretHidden = nil }},
	{Name: "ClassifyIntent", Missing: func(d Deps) bool { return d.ClassifyIntent == nil }, Drop: func(d *Deps) { d.ClassifyIntent = nil }},
	{Name: "LooksLikeProject", Missing: func(d Deps) bool { return d.LooksLikeProject == nil }, Drop: func(d *Deps) { d.LooksLikeProject = nil }},
	{Name: "AskTemplates", Missing: func(d Deps) bool { return d.AskTemplates == nil }, Drop: func(d *Deps) { d.AskTemplates = nil }},
	{Name: "ScaffoldTarget", Missing: func(d Deps) bool { return d.ScaffoldTarget == nil }, Drop: func(d *Deps) { d.ScaffoldTarget = nil }},
	{Name: "GenerateProject", Missing: func(d Deps) bool { return d.GenerateProject == nil }, Drop: func(d *Deps) { d.GenerateProject = nil }},
	{Name: "GenerateWithLLM", Missing: func(d Deps) bool { return d.GenerateWithLLM == nil }, Drop: func(d *Deps) { d.GenerateWithLLM = nil }},
	{Name: "ExtractRequirements", Missing: func(d Deps) bool { return d.ExtractRequirements == nil }, Drop: func(d *Deps) { d.ExtractRequirements = nil }},
}

func InjectionPoints() []InjectionPoint {
	out := make([]InjectionPoint, len(injectionPoints))
	copy(out, injectionPoints)
	return out
}

func InjectionPointCount() int { return 123 }

func (d Deps) Require() Deps {
	missing := []string{}
	for _, point := range injectionPoints {
		if point.Missing(d) {
			missing = append(missing, point.Name)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		panic("cli: 注入点没接上：" + strings.Join(missing, "、") +
			"（`Deps.Require()` 逐项点名；没填的钩子会让那条命令变成**假判据**）")
	}
	if d.Version == "" {
		panic("cli: 需要 Version（`deployfix.__version__`；Go 侧没有这个模块级事实源）")
	}
	if d.ProgName == "" {
		panic("cli: 需要 ProgName（用法行里的程序名，由调用处给）")
	}
	if d.Stdout == nil || d.Stderr == nil {
		panic("cli: 需要 Stdout / Stderr（两条流分开，金标分别冻了它们）")
	}
	return d
}

func (d Deps) width() int {
	if d.Width <= 0 {
		return 80
	}
	return d.Width
}

const (
	// ExitOK 成功。
	ExitOK = 0
	// ExitBusiness `typer.Exit(code=1)`：业务失败（未知设置项、引擎未运行…）。
	ExitBusiness = 1
	// ExitUsage click 的 `UsageError.exit_code`：用法错误（未知命令、缺参数）。
	ExitUsage       = 2
	ExitNotMigrated = 3
)

// NotMigratedError 是一条"这一步没做"的错误：点名模块，用户可见。
type NotMigratedError struct {
	// Command 命令路径（如 `engine status`）。
	Command string
	// Module 该命令依赖的模块（如 `internal/engine`）。
	Module string
	What   string
}

func (e *NotMigratedError) Error() string {
	return fmt.Sprintf("`deployfix %s` 这一步没做（未迁移：%s）—— %s。"+
		"Go 版不会假装跑过：请用 Python 版 `deployfix %s`，或等这一块迁完",
		e.Command, e.Module, e.What, e.Command)
}

// asNotMigrated 如实回答"这个 error 是不是'未迁移'"。
func asNotMigrated(err error) (*NotMigratedError, bool) {
	var target *NotMigratedError
	if errors.As(err, &target) {
		return target, true
	}
	return nil, false
}

func CommandPaths() []string {
	out := []string{}
	var walk func(node *treeNode, prefix string)
	walk = func(node *treeNode, prefix string) {
		for _, sub := range node.Subs {
			path := sub.Name
			if prefix != "" {
				path = prefix + " " + sub.Name
			}
			out = append(out, path)
			walk(sub, path)
		}
	}
	walk(commandTree, "")
	sort.Strings(out)
	return out
}

func ImplementedCommands() []string {
	out := make([]string, 0, len(implementedCommands))
	for path := range implementedCommands {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

func ResolveNotMigrated(path string) (module string, what string, found bool) {
	return notMigratedFor(path)
}

func CommandArgs(path string) []string {
	node := findNode(path)
	if node == nil {
		return nil
	}
	out := []string{}
	for _, param := range node.Params {
		if param.Kind != "argument" || param.Hidden {
			continue
		}
		name := param.ArgName
		if name == "" {
			name = param.Name
		}
		out = append(out, name)
	}
	return out
}

func CommandHasOwnBody(path string) bool {
	node := findNode(path)
	if node == nil {
		return false
	}
	if len(node.Subs) == 0 {
		return true
	}
	return node.InvokeWithoutCommand
}

// findNode 按命令路径（空格分隔）查节点；找不到返回 nil。
func findNode(path string) *treeNode {
	node := commandTree
	if path == "" {
		return node
	}
	for _, part := range strings.Split(path, " ") {
		node = findSub(node, part)
		if node == nil {
			return nil
		}
	}
	return node
}
