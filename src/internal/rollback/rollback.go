package rollback

import (
	"os"
	"strconv"
	"strings"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/verify"
)

type Options struct {
	Config  func() map[string]any
	Environ func(string) string
}

func Perform(options Options, sessionDir string, projectRoot string,
	deployMethod string) ([]string, error) {
	return perform(options, sessionDir, projectRoot, deployMethod, false)
}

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
		opts.Facts = offlineFacts(projectRoot, deployMethod)
	}
	lines, err := agent.PerformRollbackWith(rollbackDeps, sessionDir, projectRoot, deployMethod, opts)
	if err != nil {
		return nil, err
	}
	if adapter.err != nil {
		return nil, adapter.err
	}
	return lines, nil
}

type Check struct {
	// Ran 说明"有没有真的去核验"（部署形态没有可核验面 / 闸门关着时是 false）。
	Ran bool
	// OK 只在 Ran=true 时有意义：核验通过 = 回滚确实把该停的停了。
	OK    bool
	Lines []string
	// Reason 是 Ran=false 的原因（空 = 跑了）。
	Reason string
}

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

type Preview struct {
	ProjectRoot  string
	DeployMethod string
	Files        []FilePreview
	Service      ServicePreview
	Notes        []string
	GateOpen     bool
	GateEnv      string
}

func Plan(options Options, sessionDir string, projectRoot string, deployMethod string) (Preview, error) {
	snapshotDeps := sandbox.SnapshotSystem(sandbox.SystemOptions{GateEnv: options.Environ})
	manager, err := sandbox.NewSnapshotManager(snapshotDeps, sessionDir, projectRoot)
	if err != nil {
		return Preview{}, err
	}
	actions, err := manager.RollbackPlan()
	if err != nil {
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

func configOf(options Options) map[string]any {
	if options.Config == nil {
		return nil
	}
	return options.Config()
}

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
