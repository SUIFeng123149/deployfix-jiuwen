// Package cli 是 **Go 版 `deployfix` 命令行**（参考实现 `src/deployfix/cli/main.py`，2687 行）。
//
// # 这一层冻的是什么
//
// 用户**敲的第一个东西**就是命令名与 flag：`deployfix templates --json`、`deployfix doctor`、
// `deployfix kb search …` 这些字面量被文档、验收脚本与 CI 解析，**改一个字就是破坏契约**。
// 于是这一层的契约不是"某个函数的返回值"，而是 **退出码 + stdout + stderr 的逐字节形状**
// 与**命令树规格**（命令名 / 8 个子命令组 / flag / help 文本 / usage）。
//
// 契约来源：`testdata/golden/cli/`（34 条 invocation，P0 起就冻结在案）——
// 参考侧 `regen.py` 用 `typer.testing.CliRunner` **进程内**跑真 CLI，另加两条**真起进程**
// （`python -m deployfix version|--help`）钉住 `__main__` 与真进程的 prog 名；
// 记录『退出码 + stdout + stderr』（掩码后逐字）。Go 侧只认这份金标：
// 差异要么改 Go，要么登记进 `allowed_differences.json`（必须写理由）。
//
// 命令树规格（命令名、help、每个参数的选项串/类型格/帮助格）**由参考实现的 click 对象导出**
// （`testdata/command_tree.json` + `tree.go`，`tree_test.go` 逐字段对账），**不是手抄** ——
// "改一个字"这种缺陷必须由机器发现（§10.4 第 78 条的同族：规格也要有人验）。
//
// # 注入面（`Deps` 的 10 个钩子 + 6 个纯值）
//
// 这一层**自己不持有任何机器原语** —— 没有子进程、没有网络、没有直接文件系统调用
// （`TestLayerOwnsNoPrimitive` 是源码守卫：`os/exec` / `net` / `net/http` / `syscall` / `os`
// 一个都不许 import）。所有"读机器 / 写机器"都经 `Deps` 的钩子进来，生产装配
// （`System`）把它们接到**已经迁完、且闸门已经在原语上**的包：
//
//	internal/config        `load_config`（读配置文件）
//	internal/settings      `settings.snapshot` / `settings.apply`（配置项 spec 与行级写内核）
//	internal/intake        `template_catalog`（16 个内置组件模板）
//	internal/toolchain     `list_installed` / `specs` / `tools_dir`
//	                       （**探版本的子进程闸门在 `internal/toolchain` 自己的生产原语上**：
//	                       `DEPLOYFIX_TOOLCHAIN_ALLOW_PROBE`，默认关着 → `tools list` 的"本机"列是
//	                       "未探到"的既有形状，**本层不新增闸门**）
//	internal/connections   `list_remotes`（读登记表）
//	internal/store         `SessionStore.list`（会话库）
//
// **没有**任何一条命令会真起容器 / 真 clone / 真探端口 / 真出网 —— 那几条链
// （`engine.py` / `intake` 的 clone / `deps` 的起停 / Agent 循环）在本轮**未迁移**，
// 它们各自的命令在 `notMigrated` 里**响亮登记**（点名 `internal/engine` 等模块，
// 用户可见、退出码非 0），**绝不静默返回一个成功值**（§10.4 第 75 条）。
//
// # 严禁的坑（都踩过）
//
//   - `pyjson` 保序 + `json.Number`：用户可见的输出（`config get` 的 JSON）键序是契约；
//   - 中文宽度：help 面板的换行/截断按 rich 的 cell 宽度算（CJK = 2 格），
//     不是 `len()`（§10.4 第 135 条的同族）；
//   - 路径分隔符：金标里的路径是 POSIX 形状，跨平台比较要先归一（`golden_test.go`）。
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

// Deps 是这一层的全部外部依赖：**注入点**（函数钩子）逐个经 `Require()` 点名，
// 纯值字段（版本 / 路径 / 宽度 / 输出流）由调用方给。
//
// 规矩（与 `internal/httpapi.Deps` / `internal/selfcheck.Deps` 一致）：
// **没填 → 那条命令走"未装配"分支（响亮报错），绝不静默返回成功值**。
type Deps struct {
	// ── 纯值 ──────────────────────────────────────────────────────────────────
	// Version 是 `deployfix.__version__`（`deployfix version` 直接打印它）。
	// Go 侧没有这个模块级事实源，必须由启动处给（`capabilities.System` 同款判据）。
	Version string
	// ProgName 是用法行里的程序名（`Usage: <ProgName> …`）。
	//
	// 参考实现由 click 从调用现场推：CliRunner → `root`；`python -m deployfix` →
	// `python -m deployfix`。Go 二进制自己那份由 `cmd/deployfix` 给（`deployfix`），
	// 金标重放时按用例把它当**输入**喂进来（与 `Version` 同理）。
	ProgName string
	// Home 是**数据目录**（`config.APP_DIR`；v0.56.65 加，用户第 3 条的配套）。
	//
	// 谁用它：`client` 的**单实例**判定（`nativewindow.InstanceNameFor(Home)` —— 名字按数据目录
	// 派生，于是临时 `DEPLOYFIX_HOME` 的探针/自测彼此不干扰），以及托盘/内嵌窗口的诊断日志落点。
	// ⚠ 它不是注入点（`InjectionPoints()` 只数**函数**字段）：空值只意味着"这一档不做单实例"，
	// 与 `Version` / `ProgName` 那种"缺了就报错"的机器事实不同。
	Home string
	// Width 终端宽度（help 面板排版用）。0 → 80（rich 在非 tty 下的默认值，金标就是它）。
	Width int
	// Stdout / Stderr 用户可见输出。两条流分开 —— 金标分别冻了它们。
	Stdout io.Writer
	Stderr io.Writer

	// ── 注入点（10 个）─────────────────────────────────────────────────────────	// LoadConfig `config.load_config`（用户文件深合并到默认值之上）。
	LoadConfig func() (map[string]any, error)
	// SettingsSnapshot `settings.snapshot()`（`config list` / `config get` 的数据面）。
	SettingsSnapshot func() map[string]any
	// SettingsApply `settings.apply(items)`（`config set`；写前备份在 `internal/config`）。
	SettingsApply func(items []any) (map[string]any, error)
	// Templates `intake.scaffold.template_catalog()`（`templates` 命令的行）。
	Templates func() ([]any, error)
	// ToolList `toolchain.list_installed()`（`tools list` 的行）。
	ToolList func(config map[string]any) ([]any, error)
	// ToolImage `toolchain.specs()[key].container_image`（"容器兜底"列；
	// 第二个返回值 = 这一项在不在工具链表里）。
	ToolImage func(key string) (string, bool)
	// ToolsDir `toolchain.tools_dir()`（表标题里那个用户级目录）。
	ToolsDir func(config map[string]any) string
	// ListRemotes `connections.list_remotes()`（`remote list` 的行）。
	ListRemotes func() ([]any, error)
	// Sessions `SessionStore.list(limit)`（`status` 的行；空库 → 引导话术）。
	Sessions func(limit int) ([]any, error)

	// ── 引擎生命周期（5 个；判据层是 `internal/engine`）─────────────────────────
	// EngineStart `engine.start(config, host=…, port=…, wait_s=…)`（`engine start`）。
	EngineStart func(config map[string]any, host string, port int, waitS float64) (*engine.Info, error)
	// EngineStop `engine.stop(config, timeout=…)`（`engine stop`；false = 本来就没有实例）。
	EngineStop func(config map[string]any, timeout float64) (bool, error)
	// EngineStatus `engine.status(config)`（`engine status`；nil = 未运行）。
	EngineStatus func(config map[string]any) (*engine.Info, error)
	// EngineTokenPath `engine.token_path(config)`（`engine start|status` 打印的那个路径）。
	EngineTokenPath func(config map[string]any) string
	// EngineServe `engine.serve(host, port)`（`engine serve`：**前台阻塞**，由 `engine start`
	// 拉起、一般不手工调用）。生产实现 = `internal/engine.Deps.Serve`，它的 App 来自
	// `engine.SystemOptions.CreateApp`（= `web.Build(...).Handler()`，含 `internal/webstatic`
	// 的内嵌首页）。
	EngineServe func(host string, port int) error

	// ── 隐藏子命令（1 个；判据层是 `internal/folderpick`）───────────────────────
	// PickFolder `pick-folder`（`cli/main.py:1439` → `folder_pick.main([initial])`）：
	// 弹系统目录选择器，把结果打**一行 JSON** 到 stdout，退出码就是它的返回值。
	//
	// ⚠ 这一条**不是给人用的**（命令树上 `Hidden=true`）：它是引擎「浏览…」按钮的
	// **短命子进程**那半（`folder_pick.picker_command()` 拼出来的 argv 就是它），
	// stdout 是 JSON 协议通道 —— 所以它写成"`args` + `out`"的钩子，
	// 由 `internal/folderpick` 决定协议细节（本层只转发）。
	PickFolder func(args []string, out io.Writer) int

	// ── 开箱向导（3 个；判据层是 `internal/setupwizard`，P5）────────────────────
	// SetupRun `setup_wizard.run_setup`（`setup` 命令体的判据层）：生产装配
	// （`System`）把 `internal/setupwizard.System(...)` 的 deps 与 `_setup_provision`
	// 的缺省 provisioner 一起接上；本层只决定"给向导什么"（flag / 交互 / 输出流）。
	SetupRun func(opts setupwizard.RunSetupOptions) (*setupwizard.SetupResult, error)
	// SetupInteractive `sys.stdin.isatty()` 的**读法**（`--yes` / `--json` / 管道都为假
	// ⇒ 向导退化成纯只读）。
	//
	// 为什么是钩子而不是纯值：`internal/cli` **一个机器原语都不持有**
	// （`TestLayerOwnsNoPrimitive` 连标准库那个 os 包都不许 import）⇒ "读终端"只能是
	// `internal/setupwizard` 那一层的原语，从这里转进来。
	SetupInteractive func() bool
	// SetupPrompt `typer.prompt` 的对位（写提示 + 读一行）；`out` 是提示的落点。
	SetupPrompt func(prompt string, out io.Writer) string

	// ── 体检（1 个；判据层是 `internal/doctor`，第十批 C 轨）─────────────────────
	// DoctorRun `doctor.RunCommand`（`deployfix doctor` 的命令体）：参考实现那一层做五件事
	// （`cli/main.py:1382–1431`），**顺序即契约** —— ① `load_config()`（失败 → 退出码 1）；
	// ② 逐 provider 体检 → 表格；③ 工具链表**非空才**打印；④ embedding 一行；
	// ⑤ `any_ok` 为假 → 那句黄字 + 退出码 1。
	//
	// 为什么是**一条钩子**而不是三四条：`internal/doctor.RunCommand` 已经把五件事串好了
	// （它自己收 `doctor.Deps` 的 14 个注入点），本层只决定"给谁跑、往哪写、什么退出码"——
	// 白盒拆开会让"顺序"这条契约失去唯一落点。
	DoctorRun func(opts doctor.CommandOptions) (doctor.CommandResult, error)

	// ── 第十一批 · H 轨（CLI 命令体装配，26 条"判据层已迁完、只差接线"的命令）────────
	//
	// 口径与 `SetupRun` / `DoctorRun` 一致：**一条命令一组钩子**，钩子只做"把那一步的原语
	// 交给命令体"，用户可见的每一行文案都由 `run_*.go` 里的命令体拼（那是契约）。
	// 生产装配在 `system_*.go` 的同名 `system<组>` 函数里（每个都只往 `Deps` 上填**自己那一组**
	// 字段，最后统一 `Require()`），闸门全部留在被调包的生产原语上 —— 本层**不新增任何闸门**
	// （`TestLayerOwnsNoPrimitive` 钉着：这一层连 `os` 都不许 import）。

	// ── 配置面（`init` / 裸 `config`）───────────────────────────────────────────
	// InitConfig `config.write_default_config(force=…)`（`init` 的真实动作 + 路径）。
	InitConfig func(force bool) (string, error)
	// ConfigUserValues 读**用户配置文件**的原始 TOML（裸 `config` 不带 `--all` 时打的就是它）。
	// 第二个返回值 = 文件在不在（参考实现按 `CONFIG_FILE.exists()` 分叉），
	// 解析失败走 error（参考实现打印红字 + 退出码 1）。
	ConfigUserValues func() (map[string]any, bool, error)

	// ── `check`（第十批 C 轨留下的命令体；判据层 `internal/checker.RunCommand`）──────
	CheckRun func(opts checker.CommandOptions) (checker.CommandResult, error)

	// ── `eval run`（第十批 D 轨留下的命令体；判据层 `internal/eval`）────────────────
	// 六条钩子对应 `cli/main.py::eval_run`（2371–2448）用到的六个模块级名字；
	// **编排循环写在本层的命令体里**（参考实现就是在那一段里写的）。
	EvalScenarios func(dir string) ([]eval.ScenarioSpec, error)
	// EvalRunScenario 的 `withKB` 来自 `eval run --with-kb`（缺省 false ⇒ 与参考实现的
	// `include_kb=False` 一致）。置 true 才把 `kb_search` 放回工具集，**检索层才进评测**。
	EvalRunScenario func(spec eval.ScenarioSpec, config map[string]any, workdirBase string,
		withKB bool) (*pyjson.Object, error)
	EvalAggregate   func(results []*pyjson.Object, runs int) (*pyjson.Object, error)
	EvalKeepWorkdir func(workdirBase string, clean bool) error
	EvalWorkdirBase func() string
	// EvalSleep `time.sleep`（"LLM 网关连续失败"那条重试的 60s；单独一个钩子是为了可测）。
	EvalSleep func(seconds float64)

	// ── `gc`（判据层 `internal/gc` + `internal/store` + `internal/toolchain`）────────
	// 五条钩子 = 参考实现 `cli/main.py::gc`（1296–1345）那五件事；
	// 数据目录 / session 目录的拼法留在生产闭包里（本层没有 `os`）。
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
	// DemoProject `internal/demo`：`up` 位置参数的魔法值解析（v0.56.156）。
	// 入参是用户写的那个位置参数，返回 "" = 不是样例关键词（照旧当路径）；
	// 非空 = 样例已经落到磁盘上、用这个路径代替（`up demo`）。
	DemoProject func(location string) (string, error)
	// CollectEnv `env.fingerprint.collect_env`（自检的第一份输入）。
	CollectEnv func() *envfingerprint.Fingerprint
	// SelfcheckComposeFacts `preflight.selfcheck.compose_facts`（compose 的端口 / 镜像）。
	SelfcheckComposeFacts func(composePath string) ([]int, []string)
	// ReadProjectMeta `intake.scaffold.read_meta`（`.deployfix/meta.json` 的端口/镜像/资源）。
	ReadProjectMeta func(root string) *pyjson.Object
	// SelfcheckRun `preflight.selfcheck.run_selfcheck` 的整份判据层（`internal/selfcheck`）。
	SelfcheckRun func(opts selfcheck.Options) *selfcheck.Report

	// ── `tools install` / `tools remove`（判据层 `internal/toolchain` 的安装面）───────
	ToolSpec func(key string) (*toolchain.Spec, bool)
	// ToolKeys 是同一张表的**键序**（`specs().keys`），只给「未知工具链」那句话用（v0.56.171）。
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

	// ── `kb *` 的**写面/出网面**（第十一批 G 轨交付的 `internal/kb` 写面；H 轨接线）────
	//
	// G 轨的接线点表（`_scratch/round_batch11/G/docs_section.md` §⑤）有两条硬要求：
	// ① 写闸门关着时 `internal/kb` 回 `kb.ErrWriteGateClosed`（文案已带「未执行（闸门未开：…）」）
	//    ⇒ 命令体**原样打印** + **非 0 退出**，绝不许折成"没有匹配／完成 0 条"；
	// ② `kb sync` 的第一步（出网）就要停：`IngestGithub` 在 `fetch == nil` 时**建目录之前**
	//    就回 `kb.ErrNetworkGateClosed`。
	KBSetCaseStatus func(config map[string]any, caseID string, status string) (bool, error)
	KBAddVote       func(config map[string]any, caseID string, delta int) (int, bool, error)
	KBDropDocs      func(config map[string]any, urlPattern string) (int, error)
	// KBReindexState 回答"向量检索开没开 / 为什么没开"（`KnowledgeBase.Vector` / `.VectorError`）。
	KBReindexState func(config map[string]any) (enabled bool, vectorError string, err error)
	// KBReindex `KnowledgeBase.Reindex()`（API embedding 配置完整时重建 `kb_vectors`；
	// 未配置时回 0，未知向量后端响亮报错）。
	KBReindex func(config map[string]any) (int, error)
	// KBIngest `kb.IngestGithub(…)`（摄取：真出网，**闸门关着时第一步就停**）。
	KBIngest func(config map[string]any, repos []string, token string,
		maxIssues int) ([]kb.KBDoc, []string, error)
	// KBIndexDocs `kb.IndexDocs(…)`（把摄取到的块写进检索面；**写闸门**在那一层）。
	KBIndexDocs func(config map[string]any, docs []kb.KBDoc) (int, error)
	// KBGithubToken `kb.github_token or os.environ["GITHUB_TOKEN"]`（**读环境的唯一入口**）。
	KBGithubToken func(config map[string]any) string
	// KBBackfillComments refreshes selected canonical Issue chunks from GitHub
	// Issue metadata and bounded comments. Dry-run is the zero-side-effect path.
	KBBackfillComments func(config map[string]any, req kb.IssueBackfillRequest,
		token string, apply bool) (*kb.IssueBackfillReport, error)

	// ── `agent --stdio`（判据层 `internal/agentstdio`）─────────────────────────────
	// 退出码**就是** `run_stdio_agent` 的返回值（本层不翻译）。
	AgentStdio func(config map[string]any) int

	// ── `service *`（判据层 `internal/winservice`）─────────────────────────────────
	ServicePlan          func(name string, command string, workdir string, prefer string) winservice.ServicePlan
	ServicePlanUninstall func(name string) winservice.ServicePlan
	ServiceApply         func(plan winservice.ServicePlan, dryRun bool) winservice.ServiceResult
	ServiceDescribe      func() *pyjson.Object
	ServiceStatus        func(name string) *pyjson.Object
	// Confirm `typer.confirm(prompt, default=…)` 的对位（`service install|uninstall` 少了 `--yes`
	// 时的那个确认；非交互 stdin 上参考实现抛的是 `typer.Abort` ⇒ 这里回 `(false, err)`）。
	Confirm func(prompt string, defaultValue bool) (bool, error)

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

	// ── 第十二批 · S 轨：`report` / `replay` / `rollback`（判据层已就绪、只差接线）─────
	//
	// 这三条的判据层分别在 `internal/ui`（`SessionReport` / `ReplayTranscript`，第十一批
	// F 轨）与 `internal/agent` + `internal/sandbox`（`PerformRollback` / `RollbackSystem` /
	// `SnapshotManager`）。口径与前面每一组一致：**一条命令一组钩子**，钩子只把"那一步的
	// 原语"交给命令体，用户可见的每一行仍由 `run_report.go` / `run_rollback.go` 拼。

	// SessionGet `store.get(session_id)`（`report` / `rollback` 的第一句；找不到 → nil）。
	SessionGet func(sessionID string) (*pyjson.Object, error)
	// SessionCommands 报告里"执行命令"表的行。
	//
	// 生产装配读 `store.CommandsWithReasons`（六键行，多带 `end_reason`）：报告要按原因
	// 说清「为什么没拿到退出码」（v0.56.172）。假件只给五键也照跑 —— `end_reason` 缺键
	// 等价于「没有原因」，报告退回笼统那句。
	SessionCommands func(sessionID string) ([]*pyjson.Object, error)
	// SessionPatches `store.patches(session_id)`（报告里"文件修改"表的行）。
	SessionPatches func(sessionID string) ([]*pyjson.Object, error)
	// SessionDir `cfg.APP_DIR / "sessions" / session_id`（`replay` / `rollback` 的会话目录）。
	SessionDir func(sessionID string) string
	// TranscriptIsFile `(session_dir / "transcript.jsonl").exists()` —— `replay` 的存在性
	// 预检；**与回放本体读的是同一个** `agent.TranscriptPath`（两处不许分叉）。
	TranscriptIsFile func(sessionDir string) bool
	// ReplayRun `ui.replay_transcript(console, session_dir, fast=…)` 的整份判据层
	//（含 `ui.Deps` 与宿主 Console 的装配 —— 本层没有终端原语）。
	// 返回 `(回放了几条, error)`；"无轨迹"那一档由 `TranscriptIsFile` 拦在前面。
	ReplayRun func(sessionDir string, fast bool) (int, error)
	// GitDiffStat `git -C <root> diff --stat` 的 stdout（**已 strip**；非 0 退出/空输出
	// → 空串）。error 非 nil = 那次调用**没成**：`sandbox.ErrSubprocessGateClosed` 是
	// "闸门关着、一次都没试"（命令体据此**响亮 + 非 0**），其余（git 没装/超时）按
	// 参考实现吞掉。
	GitDiffStat func(root string) (string, error)
	// ReportCase 关联到的沉淀案例（`KBStore(base/"kb.db").list_cases(100)` 里**第一条**
	// `session_id` 命中的；nil = 没关联上 ⇒ 报告里不出现那一段）。
	ReportCase func(sessionID string) (*ui.ReportCase, error)
	// WriteUserFile `Path(p).write_text(text, encoding="utf-8")`（`report --out` 的落盘）。
	WriteUserFile func(path string, text string) error
	// RollbackRun `agent.PerformRollback(...)` 的整份判据层（会话快照文件恢复 +
	// 按部署方式的 compose down / 进程残留提示 / 显式指引）。错误非 nil = 闸门关着
	//（`agent.GatesClosedError`，点名环境变量）或快照/子进程真出错 —— **两种情况都非 0**。
	RollbackRun func(sessionDir string, projectRoot string, deployMethod string) ([]string, error)

	// ── 第十二批 · S 轨：`remote secret` / `remote doctor` / `remote deploy` ──────────
	//
	// 判据层在 `internal/connections`（第九批 W7/W8）与 `internal/secrets`（凭据库那一半），
	// 早就齐了 —— 第十一批只接了 `remote add|remove|probe|capabilities` 四条，这三条
	// 因为时间预算留在册上。

	// RemoteSecretStatus `entry.secret_status()`（**绝不含秘密本身**）。
	RemoteSecretStatus func(entry connections.Entry) map[string]any
	// RemoteKeychainPurge `keychain.purge_ref(ref)`（`remote secret clear`）。
	RemoteKeychainPurge func(ref string) bool
	// RemoteEnablePasswordCredential `cx.enable_password_credential(name)`：
	// **只补上 keychain 引用**（`remote secret set` 在没登记过引用时的第一步）。
	RemoteEnablePasswordCredential func(name string) (connections.Entry, error)
	// RemoteSetSecret `keychain.set_secret(name, secret)`（回"存进了哪个后端"）。
	RemoteSetSecret func(name string, secret string) (secrets.Backend, error)
	// EnvValue 读一个环境变量（`os.environ.get(name, "")`）—— `--from-env` 与
	// `update` 的 `APPIMAGE` 都用它；**闸门不看这个口**（那只看 `SystemOptions.Environ`）。
	EnvValue func(name string) string
	// ReadStdin `sys.stdin.read()`（`remote secret set --stdin`：脚本/CI 喂密码）。
	ReadStdin func() string
	// RemoteKeychain 凭据库那一层的注入面（`internal/secrets.KeychainEnv`：
	// `Backend` / `Available` / `Summarize` / `SSHVersion`）—— `remote doctor` 的体检面。
	RemoteKeychain func() secrets.KeychainEnv
	// WhichCommand `shutil.which`（全树唯一一处 `exec.LookPath` = `internal/shellenv`）。
	WhichCommand func(name string) string
	// EngineBundlePath `Path("dist/build/engine")` 存在与否（bootstrap 要推它）；
	// 第二个返回值 = 在不在（在 → 交回那个路径）。
	EngineBundlePath func() (string, bool)
	// RemoteDeploy `connections.Deps.DeployEntry`（**真 ssh + 事件直播 + 本地审批策略**）。
	RemoteDeploy func(entry connections.Entry,
		options connections.DeployOptions) connections.RemoteDeployResult

	// ── 第十二批 · S2 轨：`diagnose` / `up` / `resume`（会话四条里先接三条）──────────
	//
	// 判据层是 T 轨刚落盘的 `internal/web` 本地会话装配（`NewLocalSession` /
	// `RunToCompletion` / `TerminalPolicy` / `RenderersConsumer`）与第十一批的
	// `internal/agent` 会话生命周期（`StartSession` / `FinalizeSession`）。
	// 本层只做"读 flag → 打表 → 调钩子 → 回码"，用户可见的每一行仍由
	// `run_diagnose.go` 的命令体拼。

	// AgentSessionStart `agent.StartSession(deps, home, resume_id)`：起会话目录（挂
	// `DEPLOYFIX_AGENT_ALLOW_WRITE`）+ 续诊时读上一会话记录。**必须**在装配会话之前调
	// （会话目录由它建，`NewLocalSession` 不建目录）。
	AgentSessionStart func(resumeID string) (agent.SessionBoot, error)
	// AgentSessionRun 把一条会话**跑到终态**并收尾：`web.NewLocalSession` →
	// `RunToCompletion` → `ui.RenderReport` → `agent.FinalizeSession`（**finally 语义**：
	// 不论成败都收尾）。返回退出码 —— 参考实现那条 `finally` 与两条错误分支都在这里。
	AgentSessionRun func(opts AgentSessionRunOptions) int
	// DeployOptionsNormalize `dopt.normalize({deploy_dir, port}, base_dir=…)`（`up` 的
	// 部署要求归一：越界端口 / 目录被文件占用 → 错误）。
	DeployOptionsNormalize func(raw *pyjson.Object) (*pyjson.Object, error)
	// DeployOptionsSuggest `dopt.suggest(location)`（确认卡的默认值预填）。
	DeployOptionsSuggest func(location string) *pyjson.Object
	// DeployOptionsPortInUse `dopt.probe_port_in_use(port)`（一次轻量 bind 试探）。
	DeployOptionsPortInUse func(port int) bool
	// DeployReuse `_with_reuse`：给部署要求补上**复用事实**（`opts["reuse"]`）。
	// 返回值 = 要打的那句 `复用提示：…`（"" = 没什么可说的）；探测失败一律吞掉。
	DeployReuse func(opts *pyjson.Object, location string) string
	// DirectRun 是 **M6 · N5 确定性执行档**的整份判据层（`internal/directexec`）。
	//
	// 只在 `[deploy].executor = "direct"`（或 `DEPLOYFIX_EXECUTOR=direct`）且
	// `mission == "bringup"` 时被调到；**默认路径一次都不碰它**（金标 `agent` 域逐字节不变）。
	//
	// 为什么是一条钩子而不是七八条：确定性档的"起服务 / 验证 / 登记"三段各有一整套注入面
	// （`directexec.Deps`），拆到本层就是让 `internal/cli` 认识那些原语 —— 而这一层
	// **一个机器原语都不许持有**（`TestLayerOwnsNoPrimitive`）。钩子只传"用户给了什么"。
	DirectRun func(opts DirectRunOptions) int

	// ── 第十二批 · S2 轨：`client`（客户端壳）───────────────────────────────────
	//
	// 判据层在 `internal/clientshell`（`client/` 的 pywebview→浏览器→打印 URL 降级链）。
	// 两个入参分开给：`ShellOptions` 是"这一份壳用哪份配置、话往哪写"，
	// `RunOptions` 是"这一次怎么跑"（参考实现的 `ClientShell(...)` 与 `.run(...)`）。
	ClientShellRun func(shell clientshell.ShellOptions,
		run clientshell.RunOptions) (*clientshell.Session, error)

	// ── 第十二批 · S2 轨：`install-client` / `uninstall-client` ─────────────────
	//
	// 判据层在 `internal/install`（`client_installer`：免管理员装到用户目录 + 装后自检）。
	// **三条都会真写安装目录**（写闸门 `DEPLOYFIX_INSTALL_ALLOW_WRITE` 在那一层）——
	// 验收一律用临时 `--root`（D52：绝不许碰用户的真安装目录）。
	ClientPlanInstall func(source string, root string) (*pyjson.Object, error)
	ClientInstall     func(source string,
		opts install.ClientInstallOptions) (*install.ClientInstallResult, error)
	ClientUninstall func(opts install.ClientUninstallOptions) (*pyjson.Object, error)

	// ── 第十二批 · S2 轨：`update`（客户端更新链）────────────────────────────────
	//
	// 判据层在 `internal/release`（`check_update` / `download_package` / 三形态 apply）。
	// 纯函数（`FormatOf` / `IsEnabled` / `FORMATS`）本层直接调，**不进注入面**。
	UpdateEnabled             func() bool
	UpdateInstallationForm    func(root string) string
	UpdateReadInstallManifest func(root string) *pyjson.Object
	UpdateCheck               func(force bool, current string, form string) (*release.UpdateInfo, error)
	// UpdateDownload `download_package(info, target_dir)`：返回 `(落盘路径, 失败原因)`；
	// 路径为空 = 下载失败（`outDir` 为空 → 用 `release.DataRoot(cfg)/updates`）。
	UpdateDownload func(info *release.UpdateInfo, outDir string) (string, string)
	UpdateApply    func(packagePath string, root string,
		expectVersion string) release.UpdateApplyResult
	UpdateApplyAppImage func(current string, packagePath string,
		expectVersion string) release.UpdateApplyResult
	UpdateApplyDeb func(packagePath string,
		expectVersion string) release.UpdateApplyResult

	// ── 第十三批 · S3 轨：`ask`（会话四条里最后一条；两块**交互原语**）────────────────
	//
	// 为什么这两格必须先有（教训 253「没有原语不许造命令体」）：参考实现的四段对话框
	// 靠 `typer.prompt` 的 `EOFError` / `Abort` 区分"**回车**（用默认值）"、
	// "**EOF**（取消、立刻收场）"与"**中断**"，而本层原来唯一那口读行
	// （`Deps.SetupPrompt`）把 EOF 折成空串 ⇒ 两档同形；硬接的后果是
	// `_scaffold_flow` 的 `while True` 在管道 / CI 里把 EOF 当成"再问一次"⇒ **死循环**。
	//
	// 判据层在 `internal/secrets/readline.go`（`ReadLineEOF` / `ReadSecretHidden`，
	// 平台分文件；**不起 `stty` 子进程** —— 教训 176「能就地做就别起子进程」）。

	// ReadLineEOF 读一行，分档见 `secrets.LineKind`：`LineInput`（**空行也走这档**）/
	// `LineEOF` / `LineInterrupted` / `LineNoTerminal`（没有交互终端：**一个字节都不读**）。
	ReadLineEOF func(prompt string) secrets.LineResult
	// ReadSecretHidden **不回显**读一行（模板密值参数）。非终端上关不掉回显 ⇒
	// 那一档回 `LineNoTerminal`（**绝不用回显的提示顶替**）。
	ReadSecretHidden func(prompt string) secrets.LineResult

	// ── 第十三批 · S3 轨：`ask` 的判据面（`internal/intake` 早已迁完的那几缝）────────
	//
	// 口径与前十一批一致：**一条命令一组钩子**，钩子只把"那一步的原语"交给命令体；
	// 用户可见的每一行仍由 `run_ask.go` 的命令体拼（那是契约）。这几缝都是
	// `intake.Deps` 上已有的**方法**（它们读机器：LLM 网关 / 文件系统 / `~`），
	// 纯函数（`intake.DefaultParams` / `ValidateParams` / `CompareRequirements` /
	// `MergeRequirements` / `ApplyScaffoldPort`）本层**直接调**，不进注入面。

	// ClassifyIntent `intake.classify_intent(text, config=…)`（四向意图 + 降级可见）。
	ClassifyIntent func(text string, config map[string]any) intake.IntentDecision
	// LooksLikeProject `intake.looks_like_project(location)`（只有"存在的路径"或"git URL"算）。
	LooksLikeProject func(location string) bool
	// AskTemplates 模板注册表（`get_template` / `match_templates` / `template_keys` 都走它）。
	AskTemplates func() *intake.Registry
	// ScaffoldTarget 回答 `_scaffold_flow` 那个 `while` 循环要的三个事实：
	// 目标根目录（`~` 已展开）+ 它**存不存在** + 目录里**有没有东西**。
	// `outDir == ""` ⇒ 用「默认工作区 / <模板 key>」（参考实现里那个 `workspace / tpl.key`）。
	ScaffoldTarget func(outDir string, config map[string]any,
		templateKey string) (root string, exists bool, nonEmpty bool)
	// GenerateProject `intake.generate_project(tpl, params, out_dir, force=…, config=…)`
	//（**落盘**原语；目录非空且没 force → 那条"已存在且非空"的错误）。
	GenerateProject func(tpl *intake.Template, params *intake.Params, outDir string,
		force bool, config map[string]any) (*intake.ScaffoldResult, error)
	// GenerateWithLLM `intake.generate_with_llm(text, config=…, force=…)`（**出网**；
	// 闸门 `DEPLOYFIX_INTAKE_ALLOW_LLM` 关着时它自己先回 `intake.ErrLLMGateClosed`）。
	GenerateWithLLM func(text string, config map[string]any,
		force bool) (*intake.ScaffoldResult, error)
	// ExtractRequirements `env_requirements.extract_requirements(root)`（`preflight` 第一步）。
	// 后两步（`CompareRequirements` / `MergeRequirements`）是纯函数，本层直接调。
	ExtractRequirements func(root string) ([]intake.Requirement, error)
}

// ── 注入点清单（**唯一一份**）─────────────────────────────────────────────────

// InjectionPoint 是 `Deps` 的一个注入点，也是**唯一一份**注入点清单里的一条。
//
// 为什么要有这张表：注入点原来有**三份**清单 —— `Require()`、`assembly_test.go` 的两张表、
// 真机验收 `acceptance/32` 的两张表。三份就会腐坏，而且腐坏得**没声音**：P3 第八块/第十三块
// 陆续加了 5 个引擎钩子 + `PickFolder`（9 → 15）之后，`acceptance/32` 那两份还停在 9 项，
// 直到 E 轨手工全量跑验收才看见"列了 9 项、包自报 15"（验收程序当时**不在**
// `_scratch/verify_remote.sh` 里 ⇒ 没人跑）。现在：清单在本文件里**只有这一份**，
// `Require()`、单测（`assembly_test.go`）、真机验收（`acceptance/32` ①）**都消费它**。
//
// 它自己拦不住的那一件事由 `TestInjectionPointTableCoversEveryFuncField` 兜底：那条守卫用
// `reflect` **按 `Deps` 的函数字段现算**注入面（结构即规格），三条对齐 ——
// 函数字段数 == 本清单条数 == `InjectionPointCount()`。
type InjectionPoint struct {
	// Name 是这一格的名字：`Require()` 的 panic 点名、单测与真机验收报表里的那一格。
	Name string
	// Missing 逐项判断"这一格没接上"。**必须**在这一格的具体函数字段上直接判 `== nil`：
	// Go 里"值为 nil 的函数"装箱进 `any` 之后**不等于 nil**（类型有了），那样整张清单会
	// 静默失效（`docs/dev/go-architecture.md` §10.4 第 69 条，能力表那批踩过）。
	Missing func(Deps) bool
	// Drop 把这一格在 `*Deps` 上置空：单测与真机验收用它做"少一个必须点名 panic"的反证。
	Drop func(*Deps)
}

// injectionPoints 是**唯一一份**注入点清单（顺序 = `Deps` 里的声明顺序）。
//
// 加/删一个钩子时：`Deps` 的字段、本表、`InjectionPointCount()` 那个数**三处一起改**；
// 少改一处就会被 `TestInjectionPointTableCoversEveryFuncField`（按结构现算）
// 或真机验收 `acceptance/32` ①.1（清单 vs 自报数）当场拦下。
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

// InjectionPoints 返回注入点清单的**副本**（调用方改不动包内那一份）。
//
// 单测与真机验收都按它逐项对账；给副本是为了让"验收在清单上动手脚"这件事不可能发生。
func InjectionPoints() []InjectionPoint {
	out := make([]InjectionPoint, len(injectionPoints))
	copy(out, injectionPoints)
	return out
}

// InjectionPointCount 是注入点的个数。
//
// 它是一根**独立于清单的锚**（一个写死的数，不许写成 `len(injectionPoints)`）：
// `Deps` 的函数字段数、本清单条数、这个数**三条对齐**，两处各自现算一次 ——
// `TestInjectionPointTableCoversEveryFuncField`（单测，按结构）与真机验收
// `acceptance/32` ①.1（清单 vs 本函数）—— 所以"加了钩子忘了登记"与"登记里多了/少了"
// 都拦得住。
//
// P5 起 **15 → 18**：`setup` 命令体接线（`SetupRun` / `SetupInteractive` / `SetupPrompt`）。
// 第十批（C 轨）**18 → 19**：`doctor` 命令体接线（`DoctorRun`）。
// 第十一批（H 轨）**19 → 64**：26 条"判据层已迁完、只差装配"的命令接线 —— 45 条新钩子
// （配置 2 / `check` 1 / `eval run` 6 / `gc` 5 / `diag` 2 / 项目接入与自检 5 / `tools` 4 /
// `deps` 3 / `kb` 2 / `agent` 1 / `service` 6 / `remote` 8）。
// 第十一批（H 轨，G 轨交付 KB 写面之后）**64 → 72**：`kb` 写面/出网面的 8 条钩子
// （`SetCaseStatus` / `AddVote` / `DropDocs` / `ReindexState` / `Reindex` / `Ingest` /
// `IndexDocs` / `GithubToken`；读面那两条 `KBSearch` / `KBCases` 已在 64 里面）。
// 第十二批（S 轨）**72 → 82**：`report` / `replay` / `rollback` 三条（判据层在第十一批
// 就已就绪，缺的只是命令体）—— 会话库读面 3 条（`SessionGet` / `SessionCommands` /
// `SessionPatches`）、会话目录与轨迹 2 条（`SessionDir` / `TranscriptIsFile`）、
// 回放 1 条（`ReplayRun`）、报告的 `git diff --stat` 与案例关联与导出 3 条
// （`GitDiffStat` / `ReportCase` / `WriteUserFile`）、回滚 1 条（`RollbackRun`）。
// 第十二批（S 轨，下半）**82 → 92**：`remote secret` / `remote doctor` / `remote deploy`
// 三条 —— 凭据现状与三个动作 4 条（`RemoteSecretStatus` / `RemoteKeychainPurge` /
// `RemoteEnablePasswordCredential` / `RemoteSetSecret`）、环境与标准输入 2 条
// （`EnvValue` / `ReadStdin`）、体检面 3 条（`RemoteKeychain` / `WhichCommand` /
// `EngineBundlePath`）、远程部署 1 条（`RemoteDeploy`）。
// 第十二批（S2 轨）**92 → 110**：把 CLI 剩下的命令体接完 ——
//   - **T 组三条**（`diagnose` / `resume` / `up`）：会话生命周期 2 条
//     （`AgentSessionStart` / `AgentSessionRun`）、`up` 的部署要求 3 条
//     （`DeployOptionsNormalize` / `DeployOptionsSuggest` / `DeployOptionsPortInUse`）、
//     复用事实 1 条（`DeployReuse`）；
//
// M6（N5 · 确定性执行档）**121 → 122**：多了 `DirectRun` 一条（`internal/directexec` 的
// 连接点；只在 `executor=direct` 时被调到，默认路径一次都不碰）。
//   - **C 组四条**（`client` / `update` / `install-client` / `uninstall-client`）：
//     客户端壳 1 条（`ClientShellRun`）、客户端安装/卸载 3 条
//     （`ClientPlanInstall` / `ClientInstall` / `ClientUninstall`）、更新链 8 条
//     （`UpdateEnabled` / `UpdateInstallationForm` / `UpdateReadInstallManifest` /
//     `UpdateCheck` / `UpdateDownload` / `UpdateApply` / `UpdateApplyAppImage` /
//     `UpdateApplyDeb`）。
//   - `ask`（会话四条里的最后一条）**仍在未迁移表里**：它的交互式建工程四段对话框要
//     "带 EOF 语义的读行原语"与"不回显读一行"，Go 侧两块都没有（见 docs_section §3）。
//
// 第十三批（S3 轨）**110 → 119**：两块**交互原语**（`internal/secrets/readline.go`，
// 平台分文件）—— `ReadLineEOF`（**把"回车"与"EOF"分成两档**）与 `ReadSecretHidden`
// （不回显读一行）—— 加 **`ask` 的七缝判据面**（`ClassifyIntent` / `LooksLikeProject` /
// `AskTemplates` / `ScaffoldTarget` / `GenerateProject` / `GenerateWithLLM` /
// `ExtractRequirements`）。`ask` 就是靠这九格接上的：`notMigrated` **1 → 0**（账本清空）、
// `implementedCommands` **56 → 57**。判据：`internal/cli/run_ask_test.go`（四段对话的
// 注入假件 + EOF 立刻收场）+ `internal/secrets` 的真读单测（真文件 / 真管道 / 真伪终端）
// + 两平台 `acceptance/61`。
func InjectionPointCount() int { return 123 }

// Require 逐项点名断言注入点都接上了。
//
// 逐项判空走的是 `injectionPoints` 里那一格的 `Missing`（**唯一一份清单**），
// 每一格都在具体函数字段上直接判 `== nil` —— **不许**把值装箱进 `any` 再判
// （见 `InjectionPoint.Missing` 的说明与 §10.4 第 69 条）。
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

// Width 解析后的终端宽度（0 → 80；rich 在非 tty 下的默认宽度，金标就是 80）。
func (d Deps) width() int {
	if d.Width <= 0 {
		return 80
	}
	return d.Width
}

// ── 退出码（与 click 同口径）────────────────────────────────────────────────

const (
	// ExitOK 成功。
	ExitOK = 0
	// ExitBusiness `typer.Exit(code=1)`：业务失败（未知设置项、引擎未运行…）。
	ExitBusiness = 1
	// ExitUsage click 的 `UsageError.exit_code`：用法错误（未知命令、缺参数）。
	ExitUsage = 2
	// ExitNotMigrated 本层**独有**：这条命令依赖的模块还没迁（`notMigrated`）。
	//
	// 为什么不用 1：1 是"参考实现里那条业务失败"，而"这一步没做"是**另一种事实**
	// （§10.4 第 72/75 条：闸门关着 / 未迁移**不许**落进"试过了但失败"的形状）。
	// 用一个只属于"没做"的退出码，脚本才能把"没做"与"做了但失败"分开。
	ExitNotMigrated = 3
)

// NotMigratedError 是一条"这一步没做"的错误：点名模块，用户可见。
type NotMigratedError struct {
	// Command 命令路径（如 `engine status`）。
	Command string
	// Module 该命令依赖的模块（如 `internal/engine`）。
	Module string
	// What 参考实现里这一步是什么（一句话，写给人看）。
	What string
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

// ── 命令树的对外视图（守卫 / 真机验收 / 覆盖账本用，都是**现算**，不靠人记）────────

// CommandPaths 返回命令树里**每一条**命令路径（含 hidden，排序）。
//
// "每条命令要么真跑、要么响亮登记未迁移"这条账**只能现算** —— 手写的清单会在下一次
// 加命令时静默过期（§10.4 第 78 条）。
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

// ImplementedCommands 返回本轮**真的接了实现**的命令路径（排序）。
func ImplementedCommands() []string {
	out := make([]string, 0, len(implementedCommands))
	for path := range implementedCommands {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

// ResolveNotMigrated 查一条命令路径的未迁移登记（真机验收 / 守卫用；含逐级回退）。
func ResolveNotMigrated(path string) (module string, what string, found bool) {
	return notMigratedFor(path)
}

// CommandArgs 返回某条命令路径的**位置参数名**（按声明顺序）——守卫与真机验收拿它把
// 一条命令拼成"参数齐全"的 argv（缺参数的命令在 click 那一层就 exit 2，走不到命令体）。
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

// CommandHasOwnBody 这条命令路径**自己有没有命令体**。
//
// 命令组里 `no_args_is_help` / 既没 `invoke_without_command` 的那种**没有自己的体**：
// 不带子命令时 click 给的是"帮助"或"缺命令"的**用法错误**（两条都与参考实现逐字一致），
// 所以它们不需要登记"未迁移"。有体的（叶子命令、`config` 那种带 callback 的组）必须有归宿。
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
