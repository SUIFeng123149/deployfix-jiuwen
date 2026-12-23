// Package rollback 是「会话回滚」那条**生产装配**的唯一一份：
// CLI 的 `deployfix rollback` 与 Web 的 `POST /api/v1/sessions/{id}/rollback` 都走这里。
//
// # 为什么要抽出来
//
// 回滚不是一层判据（判据在 `internal/agent.PerformRollback` + `internal/sandbox`
// 的快照恢复里），而是**把两层接起来的那 20 行装配**：
//
//	sandbox.SnapshotSystem → *SnapshotManager → 适配成 agent.SnapshotRollback
//	+ agent.RollbackSystem（7 个注入点）→ agent.PerformRollback
//
// v0.56.122 之前这份装配只长在 `internal/cli/run_rollback.go`。2026-10-23（R1）给界面
// 加回滚入口时，如果照抄一份到 `internal/web`，就会出现"两个入口各接一遍"，而那 7 个
// 注入点里任何一处接错**都表现为"回滚跑过了、文件没回来"**（假结论）。抽到这里之后，
// **只有一个地方能接错**，且它被 `rollback_test.go` 用真文件钉住。
//
// # ⚠ 一处跨层的签名缺口（照原样保留，别在这里抹平）
//
//	agent.SnapshotRollback.RollbackFiles() []string          ← 没有 error
//	sandbox.SnapshotManager.RollbackFiles() ([]string, error) ← 读 snapshots.jsonl 坏了要报错
//
// 抹掉那个 error 会把"快照文件读坏了"折成 `PerformRollback` 的
// 「无已备份文件（会话未做过文件修改）」—— 那正是 `agent.SnapshotRollback` 的注释
// 点名的假结论。所以适配器**把 error 留住**，由本层在返回前拦下：出错时一行过程行都不给。
package rollback

import (
	"os"
	"strconv"
	"strings"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/verify"
)

// Options 是这一层要的两件机器事实（都由调用方的装配上下文给，**不在这里读机器**）：
//
//   - `Config`  ── `agent.RollbackSystem` 的 `ResolveCompose` 用它（compose 命令怎么拼）；
//   - `Environ` ── 闸门状态的**唯一**入口（`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`）。
//
// 两个都必须给：`Environ` 为 nil 时闸门会退回 `os.Getenv`（在引擎进程里恰好也成立，
// 但它会让"闸门只看注入点"这条纪律失守），所以这里**照 cli 的老规矩**显式传进来。
type Options struct {
	Config  func() map[string]any
	Environ func(string) string
}

// Perform 按会话回滚：恢复快照里的文件 + 按部署方式下线/提示。
//
// 返回的是**过程行**（与 CLI 打出来的逐字相同：「恢复: x」/「compose 服务已下线…」/
// 最后的「注意：…」），调用方负责怎么呈现（CLI 打文本、Web 交给界面）。
//
// 三条出口：
//   - 闸门关着 → `agent.GatesClosedError`（点名环境变量；**一个进程都没起**）；
//   - 快照/子进程真错 → 原样返回 error；
//   - 快照文件读坏了 → 适配器留住的 error（**绝不**折成"无已备份文件"）。
func Perform(options Options, sessionDir string, projectRoot string,
	deployMethod string) ([]string, error) {
	return perform(options, sessionDir, projectRoot, deployMethod, false)
}

// PerformConfirmed 是 Perform 的**确认档**（M3 · D2）：`k8s / helm / systemd` 会真的
// 执行「资源下线」（系统级单元只印命令，D4）。
//
// 谁该调它：**界面那条路**（`POST /api/v1/sessions/{id}/rollback`）—— 那条路由已经要求
// 请求体带 `{"confirm": true}`（`httpapi.sessionRollback`，不给就 400、钩子一次都不调），
// 所以走到这里时用户**已经显式确认过**。CLI 的 `rollback` 子命令没有 --confirm（命令树
// 是冻结契约）⇒ 它继续走 `Perform`（未确认档，只给指引）。
//
// 事实（要删哪几份清单 / 哪个 release / 哪几个单元）由本层用 `intake` 的只读探测器收集
// （见 facts.go）—— **零子进程、零写盘**；收集不到就空着，由判据层如实回「确认不了」。
func PerformConfirmed(options Options, sessionDir string, projectRoot string,
	deployMethod string) ([]string, error) {
	return perform(options, sessionDir, projectRoot, deployMethod, true)
}

// perform 是两条入口的共用实现（`confirm` 就是唯一的那一格差别）。
func perform(options Options, sessionDir string, projectRoot string,
	deployMethod string, confirm bool) ([]string, error) {
	snapshotDeps := sandbox.SnapshotSystem(sandbox.SystemOptions{GateEnv: options.Environ})
	manager, err := sandbox.NewSnapshotManager(snapshotDeps, sessionDir, projectRoot)
	if err != nil {
		return nil, err
	}
	adapter := &snapshotRollback{inner: manager}
	rollbackDeps := agent.RollbackSystem(agent.SystemOptions{
		Config:  configOf(options),
		GateEnv: options.Environ,
	}, adapter)
	opts := agent.RollbackOptions{Confirm: confirm}
	if confirm {
		// 只在确认档收集事实：未确认档一条路径都不多做（金标/CLI 的既有行为逐字节不变）。
		opts.Facts = offlineFacts(projectRoot, deployMethod)
	}
	lines, err := agent.PerformRollbackWith(rollbackDeps, sessionDir, projectRoot, deployMethod, opts)
	if err != nil {
		return nil, err
	}
	if adapter.err != nil {
		// **不许**把"快照读坏了"折成"无已备份文件"（见包注释）。
		return nil, adapter.err
	}
	return lines, nil
}

// Check 是「回滚之后验一眼」的结论 —— **只读**：不改文件、不删容器、不 kill 进程。
//
// 它回答的是一个很窄的问题：**回滚声称做完的那两件事，现在是不是真的那个样子**。
//
//	文件 ── 恢复了几条（执行侧的过程行已经写了，这里不重复清点）；
//	服务 ── 按部署形态能问到的就问一句：compose 问「还有没有在跑的容器」，
//	         local 问「后台 pid 记录还在不在」；其余形态没有能自动核验的面，如实说没有。
//
// ⚠ **它不是健康检查**：回滚的语义就是"把服务停回去"，所以"服务能访问"不是目标；
// 探活（`internal/verify` 那套 `VerifyCompose` / `VerifyScript`）要健康目标与出网闸门，
// 是另一件事 —— 在这里顺手做会得出"回滚失败了"的假结论（服务本来就是被停掉的）。
type Check struct {
	// Ran 说明"有没有真的去核验"（部署形态没有可核验面 / 闸门关着时是 false）。
	Ran bool
	// OK 只在 Ran=true 时有意义：核验通过 = 回滚确实把该停的停了。
	OK bool
	// Lines 是要给用户看的几句结论（**通过也要说话** —— 沉默会让人以为没验）。
	Lines []string
	// Reason 是 Ran=false 的原因（空 = 跑了）。
	Reason string
}

// Verify 在回滚之后**只读**核验一次，回答"服务那一侧现在到底是什么样"。
//
// 与 `Perform` / `Plan` 共用同一条判据链：服务形态来自 `agent.PlanRollbackServices`
// （所以"预览说会跑 compose down / 核验去问 compose ps"不可能各说一套）。
//
// 子进程走 `internal/verify` 的生产装配（同一个 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` 闸门）：
// 闸门关着时**不假装核验过**，如实把原因写进 `Reason`。
func Verify(options Options, sessionDir string, projectRoot string, deployMethod string) (Check, error) {
	snapshotDeps := sandbox.SnapshotSystem(sandbox.SystemOptions{GateEnv: options.Environ})
	manager, err := sandbox.NewSnapshotManager(snapshotDeps, sessionDir, projectRoot)
	if err != nil {
		return Check{}, err
	}
	rollbackDeps := agent.RollbackSystem(agent.SystemOptions{
		Config:  configOf(options),
		GateEnv: options.Environ,
	}, &snapshotRollback{inner: manager})
	plan := agent.PlanRollbackServices(rollbackDeps, sessionDir, projectRoot, deployMethod)

	switch plan.Kind {
	case agent.RollbackServiceCompose:
		// `ps -q` 只列**在跑**的容器（默认就是 running，不依赖新版 CLI 的 `--status`）。
		argv := append(append([]string{}, rollbackDeps.WithFile(rollbackDeps.ResolveCompose(), plan.ComposeFile)...),
			"ps", "-q")
		result, runErr := verify.System(verify.SystemOptions{GateEnv: options.Environ}).Run(argv, projectRoot, 30)
		if runErr != nil {
			return Check{Reason: "没有真的去问 compose：" + runErr.Error()}, nil
		}
		if result.Code != 0 {
			return Check{Ran: true, Lines: []string{
				"compose ps 失败（exit " + strconv.Itoa(result.Code) + "）：" + strings.TrimSpace(result.Stderr),
				"⇒ 没能核验服务那一侧，请手动 `docker compose ps` 看一眼。",
			}}, nil
		}
		running := countLines(result.Stdout)
		if running == 0 {
			return Check{Ran: true, OK: true, Lines: []string{
				"✓ 这套 compose 已没有在跑的容器（服务停干净了）",
			}}, nil
		}
		return Check{Ran: true, Lines: []string{
			"⚠ 还有 " + strconv.Itoa(running) + " 个容器在跑 —— `compose down` 没停干净",
			"⇒ 看一眼 `docker compose ps`；要硬停就 `docker compose down --remove-orphans`。",
		}}, nil
	case agent.RollbackServiceLocal:
		if len(plan.PIDs) == 0 {
			return Check{Ran: true, OK: true, Lines: []string{
				"✓ 没有后台进程记录（本地服务由项目入口自己起停，回滚没有 kill 任何进程）",
			}}, nil
		}
		parts := make([]string, 0, len(plan.PIDs))
		for _, pid := range plan.PIDs {
			parts = append(parts, strconv.Itoa(pid))
		}
		return Check{Ran: true, Lines: []string{
			"⚠ 仍有 " + strconv.Itoa(len(plan.PIDs)) + " 个后台进程记录：" + strings.Join(parts, ", "),
			"⇒ 回滚**不会** kill 它们（那是另一件事）：要停就 `deployfix gc --kill-stale` 或手动结束。",
		}}, nil
	case agent.RollbackServiceDockerfile:
		return Check{Reason: "dockerfile 方式没有可自动核验的服务面：镜像与容器都要手动清理"}, nil
	case agent.RollbackServiceSystemd:
		return Check{Reason: "systemd 单元要手动 `systemctl stop`，这里不替你确认"}, nil
	case agent.RollbackServiceK8s:
		return Check{Reason: "k8s/helm 资源要手动 delete/uninstall，这里不替你确认"}, nil
	default:
		return Check{Reason: "该部署形态没有可自动核验的服务面"}, nil
	}
}

// countLines 数 stdout 里有几行非空内容（`ps -q` 一行一个容器 id）。
func countLines(text string) int {
	count := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count
}

// FilePreview 是预览里的一条文件动作（`Action` 只有 `restore` / `delete` 两种）。
type FilePreview struct {
	Path   string
	Action string
}

// ServicePreview 是预览里「服务这一侧会做什么」。
type ServicePreview struct {
	Kind    string
	Summary string
	Command []string
	PIDs    []int
}

// Preview 是「如果现在回滚，会发生什么」的**只读**计划。
type Preview struct {
	ProjectRoot  string
	DeployMethod string
	Files        []FilePreview
	Service      ServicePreview
	Notes        []string
	// GateOpen 说明"现在点确认能不能真的跑" —— 闸门关着时预览照样能看，
	// 但执行会被 `agent.GatesClosedError` 拦下（界面据此禁用按钮，别让用户白点一次）。
	GateOpen bool
	GateEnv  string
}

// Plan 算出回滚计划，**不建目录、不拷贝、不删除、不起任何进程**。
//
// 为什么要有它：`POST …/rollback` 是破坏性动作，而界面上的确认框只是通用文案 ——
// 用户在点下去之前看不到"到底会恢复哪几个文件、会停哪些服务"。预览把这份计划摊开。
//
// 与 `Perform` 的关系（**不许漂**）：文件动作来自同一个 `SnapshotManager.RollbackPlan()`
// （与 `RollbackFiles` 共用判据），服务动作用 `agent.PlanRollbackServices()`（与
// `PerformRollback` 共用同一份）。两边各自只负责"呈现 / 执行"。
func Plan(options Options, sessionDir string, projectRoot string, deployMethod string) (Preview, error) {
	snapshotDeps := sandbox.SnapshotSystem(sandbox.SystemOptions{GateEnv: options.Environ})
	manager, err := sandbox.NewSnapshotManager(snapshotDeps, sessionDir, projectRoot)
	if err != nil {
		return Preview{}, err
	}
	actions, err := manager.RollbackPlan()
	if err != nil {
		// 快照读坏了必须如实报（与 `Perform` 同一条口径：**绝不**折成"没有要恢复的文件"）。
		return Preview{}, err
	}
	adapter := &snapshotRollback{inner: manager}
	rollbackDeps := agent.RollbackSystem(agent.SystemOptions{
		Config:  configOf(options),
		GateEnv: options.Environ,
	}, adapter)
	plan := agent.PlanRollbackServices(rollbackDeps, sessionDir, projectRoot, deployMethod)

	files := make([]FilePreview, 0, len(actions))
	for _, action := range actions {
		files = append(files, FilePreview{Path: action.Path, Action: string(action.Kind)})
	}
	preview := Preview{
		ProjectRoot:  projectRoot,
		DeployMethod: deployMethod,
		Files:        files,
		Service: ServicePreview{
			Kind:    string(plan.Kind),
			Summary: serviceSummary(plan, deployMethod),
			Command: plan.Command,
			PIDs:    plan.PIDs,
		},
		Notes: []string{
			"git 工作区里的改动不会自动回滚（回滚只动会话备份过的文件）。",
			"命令历史与补丁记录保留可查（回滚不抹掉它们）。",
			"回滚本身不可撤销：执行后再想回到改完的状态，只能靠 git 或重新改一遍。",
		},
		GateOpen: !agent.GateClosedSubprocess(gateEnvOf(options)),
		GateEnv:  agent.EnvAllowSubprocess,
	}
	return preview, nil
}

// gateEnvOf 取闸门读法（nil → `os.Getenv`，与 `sandbox` / `agent` 两层的兜底同口径）。
func gateEnvOf(options Options) func(string) string {
	if options.Environ != nil {
		return options.Environ
	}
	return os.Getenv
}

// serviceSummary 把服务动作翻译成一句人话（界面直接显示，不再让前端自己拼）。
func serviceSummary(plan agent.RollbackServicePlan, deployMethod string) string {
	switch plan.Kind {
	case agent.RollbackServiceCompose:
		name := "None"
		if plan.ComposeFile != nil {
			name = *plan.ComposeFile
		}
		return "会执行 docker compose down（-f " + name + "），把这套 compose 起的服务下线。"
	case agent.RollbackServiceDockerfile:
		return "不会删除已构建的镜像（要清理请手动 docker rmi）。"
	case agent.RollbackServiceLocal:
		if len(plan.PIDs) > 0 {
			return "会话里有 " + strconv.Itoa(len(plan.PIDs)) + " 个后台进程记录：不会自动 kill，" +
				"可用 `deployfix gc --kill-stale` 回收或手动结束。"
		}
		return "没有后台进程记录，本地服务如需停止请按项目入口手动处理。"
	case agent.RollbackServiceSystemd:
		return "不会自动下线 systemd 单元（请按项目部署方式 systemctl stop <unit>）。"
	case agent.RollbackServiceK8s:
		return "不会自动删除已下发的 k8s / helm 资源（请手动 kubectl delete / helm uninstall）。"
	default:
		return "该部署形态（" + deployMethod + "）不做服务清理：只恢复文件。"
	}
}

// configOf 取配置（`agent.RollbackSystem` 那条 `ResolveCompose` 要用；`nil` → 空表 =
// 让 `compose.System` 按"没有用户配置"兜底，与 CLI 那份 `systemFacts.loadConfig` 同口径）。
func configOf(options Options) map[string]any {
	if options.Config == nil {
		return nil
	}
	return options.Config()
}

// snapshotRollback 把 `sandbox.SnapshotManager` 接到 `agent.SnapshotRollback` 上
// （两个签名不一样，见包注释里那段缺口登记）。
type snapshotRollback struct {
	inner *sandbox.SnapshotManager
	err   error
}

// RollbackFiles 逆序恢复已备份文件（`agent.SnapshotRollback` 的那一面）。
func (s *snapshotRollback) RollbackFiles() []string {
	lines, err := s.inner.RollbackFiles()
	s.err = err
	return lines
}
