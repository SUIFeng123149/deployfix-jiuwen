package cli

import "sort"

// ── 未迁移的响亮登记（点名模块；**绝不静默返回成功值**）───────────────────────
//
// 纪律（`docs/dev/go-architecture.md` §10.4 第 75 / 78 条 + `handoff/CURRENT.md` ⑤）：
// 一条命令要么**真跑**（走已迁的包 + 注入的钩子），要么**响亮登记"这一步没做"**并点名模块。
// 第三条路——"看着像跑过了，其实什么都没做"——是这一层最危险的形状：
// `deployfix up` 假装部署成功、`deployfix doctor` 假装体检过，用户会据此做决定。
//
// 所以：
//   - 未迁移的命令**一个注入点都不碰**（`TestNotMigratedCommandsTouchNoPrimitive` 用计数钩子钉住）；
//   - 退出码是 `ExitNotMigrated`（3），与"参考实现里那条业务失败"（1）分开；
//   - 文案固定为「`deployfix <cmd>` 这一步没做（未迁移：<模块>）」，**不许**写成
//     "试过了但失败"（第 72 条：闸门关着 / 未实现**必须挑一个能表达它的形状**）。
//
// 这份表同时是**覆盖账本**：命令树的每一条命令都必须落在"已实现"或"本表"里
// （`TestEveryCommandIsImplementedOrRegistered` 现算，不靠人记）。
var notMigrated = map[string]struct {
	Module string
	What   string
}{
	// `init` **已销账（第十一批 · H 轨）**：`internal/config.WriteDefaultConfig` 早就迁完
	// （含 `ErrConfigExists` 的对位），命令体在 `internal/cli/run_config.go::commandInit`
	// （写默认配置 → Panel；已存在且没 `--force` → 那句原话 + 退出码 1）。
	// 注入点 `InitConfig`（19 → 20）。判据：`internal/cli/config_test.go`（注入钩子 + 面板形状）。
	// `diagnose` **已销账（第十二批 · S2 轨）**：判据层**整份都在** ——
	// 会话生命周期是 `internal/agent.StartSession`（会话 id / 目录 / 续诊读记录 / 写闸门）
	// 与 `FinalizeSession`（后台进程清单 + 过期会话回收），会话本体是 T 轨刚落盘的
	// `internal/web.NewLocalSession`（审批走 `web.TerminalPolicy`、事件走
	// `web.RenderersConsumer(ui.MakeRenderers(console))`、前台跑 `RunToCompletion`、
	// 终局面板 `ui.RenderReport`）。命令体在 `internal/cli/run_diagnose.go::commandDiagnose`
	// （与 `up` / `resume` **共用** `runDiagnose`），生产装配在 `system_session.go::systemSession`。
	// 注入点 6 条（92 → 98 里的前 2 条 + `up` 的 4 条）。
	// 判据：接线单测 + 两平台 `acceptance/61`。
	// `up` / `resume` **一并销账**（同一条命令体的另两档：`mission="bringup"` 与
	// 「先读会话记录再续诊」）。
	// `ask` **已销账（第十三批 · S3 轨）**：这一条原来**不是**"判据层缺东西"，
	// 而是**缺两块交互原语** —— 本轨先把原语补出来，再把命令体接上。
	//
	//  ① **带 EOF 语义的读行原语** → `internal/secrets.ReadLineEOF`（`readline.go`，
	//     平台分文件 `readline_windows.go` / `readline_other.go`）。分档是
	//     `secrets.LineKind` 四档：`LineInput`（**空行也走这档** = 用户直接回车）、
	//     `LineEOF`（流关了 —— **与空行分得开**）、`LineInterrupted`、`LineNoTerminal`
	//     （非交互终端：**一个字节都不读**）。四段对话框（`_prompt_project_path` /
	//     `_ask_params` / `_confirm_scaffold` / `_ask_auto_deploy`）靠它分清三件事。
	//  ② **不回显读一行** → `internal/secrets.ReadSecretHidden`（模板密值参数
	//     `param.secret=True`）。POSIX 走 termios、Windows 走 `SetConsoleMode` 清
	//     `ENABLE_ECHO_INPUT`；**不起 `stty` 子进程**（教训 176）。非终端上关不掉回显
	//     ⇒ 那一档回 `LineNoTerminal`，**绝不用回显的提示顶替**。
	//
	// 命令体在 `internal/cli/run_ask.go`（四段对话 + `_run_preflight` + 三条意图分支，
	// 与 `run_diagnose.go` 共用 `runDiagnose`）；注入面 `ReadLineEOF` /
	// `ReadSecretHidden`（110 → 112），生产装配在 `system.go::System`（**一个** `Stream`）。
	// 判据：`internal/cli/run_ask_test.go`（四段对话的注入假件 + EOF **立刻收场、不重问**）、
	// `internal/secrets` 的真读单测（真文件 / 真管道 / 真伪终端）、两平台 `acceptance/61`。
	// **有意差异**（逐条在 docs §13.42）：① 参考实现的密值那一档其实**没有真的关回显**
	// （Rich 的 `Console.input(password=…)` 默认 `False`，只是提示语这么写），Go 侧真关；
	// ② 非 TTY + 要问真人时本层**不读管道**（按"没有交互终端"响亮收场），参考实现会去读；
	// ③ 生成期非"目录非空"的异常参考实现带 traceback 崩，本层打成一行 + 退出码 1。
	// `rollback` **已销账（第十二批 · S 轨）**：判据层**整份都在** ——
	// `internal/agent.PerformRollback`（`core/rollback.py` 71 行的对位）+ 它的
	// `RollbackSystem` 七条注入点 + `internal/sandbox.SnapshotManager.rollback_files`
	// （真文件恢复）。命令体在 `internal/cli/run_rollback.go::commandRollback`。
	// 注入点 `RollbackRun`（72 → 82）。判据：`internal/cli/run_report_replay_rollback_test.go`
	// + 真机 `acceptance/61`。
	// ⚠ 一处**跨层签名缺口**如实登记：`agent.SnapshotRollback.RollbackFiles() []string`
	// 没有 error，而 `sandbox.SnapshotManager.RollbackFiles()` 有 —— 适配器把 error
	// 留住、由装配处拦下（**绝不**折成"无已备份文件"），建议合并轮改 `internal/agent` 的签名。
	// 2026-10-23（R1）：适配器与那段装配搬到 `internal/rollback`（CLI 的 `rollback` 与
	// 界面 `POST /api/v1/sessions/{id}/rollback` **共用这一份**，理由见那个包的注释）。
	// `report` **已销账（第十二批 · S 轨）**：`ui/` 的会话报告渲染在第十一批（F 轨）迁到
	// `internal/ui.SessionReport`（含 `TokensText` / `PatchDiffSummary` 两个纯函数），
	// 命令体在 `internal/cli/run_report.go::commandReport`（`--out` 落盘 + 三处吞异常的对位）。
	// 注入点 6 条（`SessionGet` / `SessionCommands` / `SessionPatches` / `GitDiffStat` /
	// `ReportCase` / `WriteUserFile`）。判据：金标域 `uireport`（35 例）+ 真机 `acceptance/61`。
	// 一处**有意差异**：`git diff --stat` 的"闸门关着"那一档响亮 + 非 0（参考实现没有这一档，
	// 它把 OSError/超时一律吞成"不打这一段"）—— 见 `run_report.go` 文件头。
	// `replay` **已销账（第十二批 · S 轨）**：终端回放在第十一批（F 轨）迁到
	// `internal/ui.ReplayTranscript`（金标域 `uireport` 的 `transcript_*` 几档），
	// 命令体在 `internal/cli/run_report.go::commandReplay` —— 存在性预检走
	// `agent.TranscriptPath`（与回放本体**同一个**路径），缺失时打
	// `agent.MissingTranscriptLine` 并退出码 1（与参考实现逐字一致）。
	// 注入点 `TranscriptIsFile` / `ReplayRun`。判据：真机 `acceptance/61` + 接线单测。
	// `check` **已销账（第十一批 · H 轨）**：判据层整份在 `internal/checker.RunCommand`
	// （第十批 C 轨），命令体在 `internal/cli/run_check.go::commandCheck`
	// （flag → `CommandOptions`；`Messages` 逐行写出；`ExitCode` 原样回）。
	// 注入点 `CheckRun`（20 → 21）。判据：金标域 `checker`（46 例）+ `internal/cli/run_check_test.go`。
	// `gc` **已销账（第十一批 · H 轨）**：判据层在 `internal/gc`（`PruneSessions` /
	// `PruneOrphanDirs` / `CollectStaleBGPIDs` / `KillPIDs`），命令体在
	// `internal/cli/run_gc.go::commandGC`（五件事的顺序即契约）。注入点 5 条。
	// `web` **已销账（第十一批 · H 轨）**：判据层与 `engine serve` **同一份**
	// （`web.Build(...).Handler()`）⇒ 命令体复用 `Deps.EngineServe`（**不新增注入点**），
	// 只多了"先打那句控制台地址"。判据：`internal/cli/run_web_agent_test.go`。
	// `doctor` **已销账（第十批 · C 轨）**：`doctor.py`（90 行）整模块迁到 `internal/doctor`
	// （`RunCommand` = 参考实现 `cli/main.py:1382–1431` 那五件事、**顺序即契约**；
	// 出网原语挂 `DEPLOYFIX_DOCTOR_ALLOW_NETWORK`，关着时体检项如实回"未执行"）。
	// 命令体在 `internal/cli/run.go::commandDoctor`（注入点 18 → 19：`DoctorRun`），
	// 原登记写的是「`llm/gateway.py` 的连通性体检命令体」——它现在**真的跑**了，
	// 所以这条登记**销账**而不是订正。
	// `selfcheck` / `diag` **已销账（第十一批 · H 轨）**：
	//   `selfcheck` → `internal/cli/run_selfcheck.go::commandSelfcheck`（画像表 + 自检表 +
	//   汇总 + 已自动修复 + 手动清单；阻断项 → 退出码 1）。注入点 5 条
	//   （`PrepareProject` / `CollectEnv` / `SelfcheckComposeFacts` / `ReadProjectMeta` /
	//   `SelfcheckRun`）。原登记写的是「`internal/selfcheck` 的命令体（`_selfcheck_gate`
	//   与三态表格渲染）」—— 它现在**真的跑**了。
	//   `diag` → `internal/cli/run_diag.go::commandDiag`（配置坏了**也出包** + 摘要 + 缺席项
	//   ≤6 条 + 脱敏提示）。注入点 2 条（`DiagCollect` / `DiagWrite`）。
	// `client` / `update` / `install-client` / `uninstall-client` **四条已销账
	// （第十二批 · S2 轨）**：判据层分别在 `internal/clientshell`（客户端壳的三档降级链）、
	// `internal/release`（查更新 / 下载 / 三形态应用）、`internal/install`
	//（免管理员装到用户目录 + 装后自检 + 卸载）。
	// 命令体在 `internal/cli/run_client.go` / `run_update.go` / `run_install_client.go`，
	// 生产装配在各自的 `systemClient` / `systemUpdate` / `systemClientInstall`。
	// ⚠ 三条 `install*` / `update` 都会**真写安装目录**（闸门族在 `internal/install` /
	// `internal/release` 的生产原语上）⇒ 验收一律用临时 `--root`，**绝不许碰用户的真安装目录**
	//（D52：Python 版那份产物是保留备份）。
	// ⚠ 原登记里 `update` 写的「`internal/release` 的命令体 + 客户端更新链」现在**真的跑**了
	//（`release.main` 那条路早在第十一批就接了，本轮接的是 **CLI 的 `update` 命令**那一半）。
	// `agent` **已销账（第十一批 · H 轨）**：`agent_stdio.py` 整模块早已迁到
	// `internal/agentstdio`（17 个注入点），命令体在
	// `internal/cli/run_web_agent.go::commandAgent` —— 没有 `--stdio` 时那句黄字 + 退出码 1，
	// 有 `--stdio` 时**退出码就是** `Run()` 的返回值（协议输出走三条流，本层不夹话）。
	// 注入点 `AgentStdio`。
	// P5：**`setup` 已销账** —— `setup_wizard.py`（406 行 / 11 个公开名）整模块迁到
	// `internal/setupwizard`（`ProvisioningPlan` / `StartPlan` / `LLMStep` / `ContainerStep` /
	// `SelfcheckStep` / `RunSetup` / `RunProvision` / `Provision` + 三个 dataclass 的对位），
	// 命令体在 `internal/cli/run.go::commandSetup`（真跑：交互判定 / `--json` / 面板渲染 /
	// 阻断项退出码 1），注入点 `SetupRun` / `SetupInteractive` / `SetupPrompt`（15 → 18）。
	// 判据：金标域 `setupwizard`（96 例）+ `internal/cli/setup_test.go` + 真机 `acceptance/50`。
	// 原登记写的是「开箱向导（`cli/main.py::setup` 的三步流程）/ LLM → 容器后端 → 部署前自检」
	// —— 这三步现在**真的跑**了，所以这条登记**销账**而不是订正。
	// P3 第十三块：`pick-folder` **已销账** —— `folder_pick.py` 整模块迁到
	// `internal/folderpick`（`Pick` / `PickerCommand` / `ChooseFolder` / `Main` / `PickUnavailable`），
	// 命令体在这一层只做转发（`Deps.PickFolder`）。原登记写的是「`winhost` 的目录选择器命令体」——
	// 那句**从来没实现过**（`internal/winhost` 里没有任何对话框原语，grep 为证），
	// 现在的落点是 `internal/folderpick`（新包），所以这条登记**销账**而不是订正。
	// `kb` **整族已销账（第十一批 · H 轨，G 轨交付判据层之后）**：
	//   读面两条（`kb search` / `kb case`）→ `internal/cli/run_kb.go` 的
	//   `KBSearch` / `KBCases` 钩子（判据层 `internal/kb` 的 `KnowledgeBase.Search`
	//   与 `KBStore.ListCases`）；
	//   写面/出网面五条（`kb sync` / `kb drop` / `kb reindex` / `kb review` / `kb vote`）→
	//   同一个文件，判据层是 G 轨交付的 `internal/kb` 写面（`kb.SetCaseStatus` /
	//   `kb.AddVote` / `kb.DropDocs` / `KnowledgeBase.Reindex` / `kb.IngestGithub` +
	//   `kb.IndexDocs`；金标域 `kbingest` 31 例、`write_test.go` 真 sqlite、`acceptance/59` 两平台）。
	//   **闸门关着时的形状是判据**（G 轨 §⑤ 的两条硬要求）：`kb.ErrWriteGateClosed` /
	//   `kb.ErrNetworkGateClosed` 的原文**原样**打印 + **非 0 退出**，**绝不**折成
	//   "无匹配文档块／完成 0 条"（那正是第 75 条说的假成功）。
	//   `kb reindex` 的降级那一支（生产下**永远**走它）打两句常量 + `VectorError` 后回 0；
	//   真有向量库那一支回 `kb.ErrVectorReindexNotMigrated`（**响亮**，不静默回 0）。
	//   判据：`internal/cli/run_kb_test.go` + 真机 `acceptance/60` ③。
	// `tools install` / `tools remove` **已销账（第十一批 · H 轨）**：判据层在
	// `internal/toolchain` 的安装面（`Install` / `Remove` / `SupportedVersions`，
	// 闸门 `DEPLOYFIX_TOOLCHAIN_ALLOW_INSTALL` 挂在那一层的生产原语上），命令体在
	// `internal/cli/run_tools.go`（含"多版本工具怎么选版本"那两行与 `[toolchain]` 段的就地改）。
	// 注入点 4 条（`ToolSpec` / `ToolVersions` / `ToolInstall` / `ToolRemove`）。
	// `remote add` / `remote remove` / `remote probe` / `remote capabilities` **已销账
	// （第十一批 · H 轨）**：判据层在 `internal/connections`（`AddRemote` / `RemoveRemote` /
	// `CheckHealth` + `UpdateProbe` / `CollectCapabilities`，金标域与 `acceptance/36` 都在），
	// 命令体在 `internal/cli/run_remote.go`。注入点 8 条。
	// **`remote secret` / `remote doctor` / `remote deploy` 三条已销账（第十二批 · S 轨）**：
	// 判据层**早就是齐的**（`internal/connections` 的 `SecretStatus` / `EnablePasswordCredential`
	// / `DeployEntry` + `internal/secrets` 的凭据库那一半，金标域 `remotedeploy` 27 例、
	// `acceptance/36` 真机跑过），第十一批只是**没接完**（时间预算）。
	// 命令体在 `internal/cli/run_remote_secret.go`（`secret` 三个动作）/
	// `run_remote_doctor.go`（本机侧四项 + 每台目标）/ `run_remote_deploy.go`（真 ssh 编排）。
	// 注入点 10 条（82 → 92）。判据：接线单测 + 真机 `acceptance/61`。
	//
	// ⚠ 一处**如实留档的原语缺口**：`remote secret set` 的**交互式**输入要
	// `typer.prompt(hide_input=True)` 的对位（**不回显读一行**），Go 侧没有这一块
	//（终端原语的落点在 `internal/secrets`）⇒ 那一档响亮回"未执行" + `ExitNotMigrated`，
	// 并给脚本化替代（`--stdin` / `--from-env`）—— **绝不用回显的提示顶替**（那是安全回退）。
	// `deps up` / `deps down` **已销账（第十一批 · H 轨）**：判据层在 `internal/deps`
	// （`DetectDependencies` / `EnsureDeps` / `DownDeps`），命令体在
	// `internal/cli/run_deps.go`（`prepare_project` 的画像 → 探测 → `✓` 逐行）。
	// 注入点 3 条 + 共用 `PrepareProject`。
	// `eval run` **已销账（第十一批 · H 轨）**：判据层在 `internal/eval`（第十批 D 轨，
	// 金标域 `evalrun` 66 例），**编排循环**写在 `internal/cli/run_eval.go::commandEvalRun`
	// （逐场景 × 逐轮 / 单场景异常折 8 键 dict / "LLM 网关连续失败"重试一次 / 聚合 / 表格 /
	// 三段结论 / `KeepWorkdir`）。注入点 6 条。
	// ⚠ **如实边界**：`internal/eval.System` 的 `RunAgent` **没装配**（那是 `internal/agent`
	// + 会话上下文的装配面）⇒ 每一轮会**响亮**地折成 `✗ ERROR`（不假装跑过），
	// 详见 docs_section。
	// 裸 `config` **已销账（第十一批 · H 轨）**：命令体在
	// `internal/cli/run_config.go::commandConfig`（`--all` / 用户文件两条分支 + 解析失败 → 1）。
	// 注入点 `ConfigUserValues`。**有意差异**：键序（Python 插入序 vs Go 按键排序），见 docs_section。
	// `service *` 四条 **已销账（第十一批 · H 轨）**：判据层在 `internal/winservice`
	// （`PlanInstall` / `PlanUninstall` / `ApplyPlan` / `Describe` / `Status`），命令体在
	// `internal/cli/run_service.go`（计划 → 确认 → 执行；`--dry-run` / `--json` 两条档）。
	// 注入点 6 条（含 `Confirm`：复用 `internal/setupwizard` 的 `IsTTY` + `Prompt`）。
}

// NotMigratedCommands 是"未迁移"的命令路径（排序后），装配守卫 / 真机验收按它逐条对账。
func NotMigratedCommands() []string {
	out := make([]string, 0, len(notMigrated))
	for path := range notMigrated {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

// notMigratedFor 查一条命令路径的未迁移登记（含逐级回退：`kb search` → `kb`）。
func notMigratedFor(path string) (module string, what string, found bool) {
	candidate := path
	for candidate != "" {
		if entry, ok := notMigrated[candidate]; ok {
			return entry.Module, entry.What, true
		}
		if index := lastSpace(candidate); index >= 0 {
			candidate = candidate[:index]
			continue
		}
		break
	}
	return "", "", false
}

func lastSpace(text string) int {
	for index := len(text) - 1; index >= 0; index-- {
		if text[index] == ' ' {
			return index
		}
	}
	return -1
}
