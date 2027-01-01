package agent

import (
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// SnapshotRollback 是快照管理器的"恢复文件"那一面（`snapshot.rollback_files()`）。
type SnapshotRollback interface {
	RollbackFiles() []string
}

type RollbackDeps struct {
	// Snapshot 文件恢复源（`snapshot`）。
	Snapshot SnapshotRollback
	// FindCompose `intake.deploy_detect.find_compose(project_root)`。
	FindCompose func(projectRoot string) *string
	// ResolveCompose `services.compose.resolve_compose()`。
	ResolveCompose func() []string
	// WithFile `services.compose.with_file(base, compose_file)`（nil = 没有 `-f`）。
	WithFile func(base []string, composeFile *string) []string
	// RunSubprocess `subprocess.run(argv, cwd=…, capture_output=True, text=True,
	// errors="replace", timeout=300, check=False)`；返回 `(returncode, stderr)`。
	RunSubprocess func(argv []string, cwd string, timeoutSeconds int) (int, string)
	// ReadText `Path(p).read_text(encoding="utf-8")`（读 `bg_pids.json`）。
	ReadText func(path string) (string, error)
	// GateEnv 读闸门环境（生产 = `os.Getenv`）。
	GateEnv func(string) string
}

func (d RollbackDeps) Require() RollbackDeps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.Snapshot == nil, "Snapshot")
	add(d.FindCompose == nil, "FindCompose")
	add(d.ResolveCompose == nil, "ResolveCompose")
	add(d.WithFile == nil, "WithFile")
	add(d.RunSubprocess == nil, "RunSubprocess")
	add(d.ReadText == nil, "ReadText")
	add(d.GateEnv == nil, "GateEnv")
	if len(missing) > 0 {
		panic("agent: RollbackDeps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 Snapshot 会把「没备份」当成「无文件要恢复」、缺 RunSubprocess 会静默不清服务 —— 全是假结论）")
	}
	return d
}

// RollbackInjectionPointCount 是 `RollbackDeps` 的注入点个数。
func RollbackInjectionPointCount() int { return 7 }

type RollbackOptions struct {
	Confirm bool
	// Facts 是「资源下线」要用的静态事实（由装配层用只读探测收集）。
	Facts RollbackFacts
}

func PerformRollback(deps RollbackDeps, sessionDir string, projectRoot string,
	deployMethod string) ([]string, error) {
	return PerformRollbackWith(deps, sessionDir, projectRoot, deployMethod, RollbackOptions{})
}

func PerformRollbackWith(deps RollbackDeps, sessionDir string, projectRoot string,
	deployMethod string, opts RollbackOptions) ([]string, error) {
	if err := requireRollbackGates(deps, "会话回滚", EnvAllowSubprocess); err != nil {
		return nil, err
	}
	lines := []string{}
	restored := deps.Snapshot.RollbackFiles()
	if len(restored) > 0 {
		for _, item := range restored {
			lines = append(lines, "恢复: "+item)
		}
	} else {
		lines = append(lines, "无已备份文件（会话未做过文件修改）")
	}

	plan := PlanRollbackServices(deps, sessionDir, projectRoot, deployMethod)
	switch plan.Kind {
	case RollbackServiceCompose:
		composeName := "None"
		if plan.ComposeFile != nil {
			composeName = *plan.ComposeFile
		}
		code, stderr := deps.RunSubprocess(plan.Command, projectRoot, 300)
		if code == 0 {
			lines = append(lines, "compose 服务已下线（-f "+composeName+"）")
		} else {
			lines = append(lines, "compose down 失败（exit "+itoa(code)+"）: "+
				pytext.TruncateRunes(stderr, 200))
		}
	case RollbackServiceDockerfile:
		lines = append(lines, "（dockerfile 方式：构建的镜像保留在本地，需清理请手动 docker rmi）")
	case RollbackServiceLocal:
		pids := plan.PIDs
		if len(pids) > 0 {
			parts := make([]string, 0, len(pids))
			for _, pid := range pids {
				parts = append(parts, itoa(pid))
			}
			lines = append(lines, "本地服务后台进程残留: ["+joinStrings(parts, ", ")+
				"]（可用 deployfix gc --kill-stale 回收，"+
				"或手动 kill；Windows 侧进程用 tasklist | findstr 确认）")
		} else {
			lines = append(lines, "（无后台进程记录；本地服务如需停止请按项目入口手动处理）")
		}
	case RollbackServiceSystemd:
		lines = appendOfflineRollback(lines, deps, projectRoot, deployMethod, opts,
			"（systemd 服务单元未自动下线——请按项目部署方式 systemctl stop <unit>）")
	case RollbackServiceK8s:
		// 同上。k8s 与 helm 共用这一个 Kind（既有词表），具体命令由 facts 决定。
		lines = appendOfflineRollback(lines, deps, projectRoot, deployMethod, opts,
			"（k8s/helm 已下发资源未自动删除——如需清理请手动 kubectl delete / helm uninstall）")
	default:
		lines = append(lines, "（该部署形态未提供服务清理：文件已恢复，服务请按项目文档手动停止）")
	}

	lines = append(lines, "注意：git 工作区变更请用 git status/diff 人工确认；回滚不覆盖命令历史。")
	return lines, nil
}

// RollbackServiceKind 是「回滚时服务这一侧会做什么」。
type RollbackServiceKind string

const (
	RollbackServiceCompose    RollbackServiceKind = "compose"
	RollbackServiceDockerfile RollbackServiceKind = "dockerfile"
	RollbackServiceLocal      RollbackServiceKind = "local"
	RollbackServiceSystemd    RollbackServiceKind = "systemd"
	RollbackServiceK8s        RollbackServiceKind = "k8s"
	RollbackServiceNone       RollbackServiceKind = "none"
)

type RollbackServicePlan struct {
	Kind        RollbackServiceKind
	Command     []string
	ComposeFile *string
	PIDs        []int
}

func PlanRollbackServices(deps RollbackDeps, sessionDir string, projectRoot string,
	deployMethod string) RollbackServicePlan {
	switch deployMethod {
	case "compose":
		composeFile := deps.FindCompose(projectRoot)
		command := append(append([]string{}, deps.WithFile(deps.ResolveCompose(), composeFile)...), "down")
		return RollbackServicePlan{Kind: RollbackServiceCompose, Command: command, ComposeFile: composeFile}
	case "dockerfile":
		return RollbackServicePlan{Kind: RollbackServiceDockerfile}
	case "local":
		return RollbackServicePlan{Kind: RollbackServiceLocal, PIDs: bgPidsOf(deps, sessionDir)}
	case "systemd":
		return RollbackServicePlan{Kind: RollbackServiceSystemd}
	case "k8s", "helm":
		return RollbackServicePlan{Kind: RollbackServiceK8s}
	default:
		return RollbackServicePlan{Kind: RollbackServiceNone}
	}
}

func bgPidsOf(deps RollbackDeps, sessionDir string) []int {
	text, err := deps.ReadText(sessionDir + "/bg_pids.json")
	if err != nil {
		return []int{}
	}
	value, err := pyjson.Decode([]byte(text))
	if err != nil {
		return []int{}
	}
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return []int{}
	}
	raw, present := obj.Get("pids")
	if !present {
		return []int{}
	}
	items, ok := raw.([]any)
	if !ok {
		return []int{}
	}
	out := []int{}
	for _, item := range items {
		switch typed := item.(type) {
		case int:
			out = append(out, typed)
		case int64:
			out = append(out, int(typed))
		case float64:
			out = append(out, int(typed))
		case bool:
			if typed {
				out = append(out, 1)
			} else {
				out = append(out, 0)
			}
		default:
			if number, ok := numberText(item); ok {
				if parsed, ok := parseIntLiteral(number); ok {
					out = append(out, parsed)
				}
			}
		}
	}
	return out
}

func requireRollbackGates(deps RollbackDeps, what string, needs ...string) error {
	closed := []string{}
	if GateClosedSubprocess(deps.GateEnv) {
		closed = append(closed, EnvAllowSubprocess)
	}
	if GateClosedNetwork(deps.GateEnv) {
		closed = append(closed, EnvAllowNetwork)
	}
	if GateClosedWrite(deps.GateEnv) {
		closed = append(closed, EnvAllowWrite)
	}
	missing := []string{}
	for _, env := range closed {
		for _, need := range needs {
			if env == need {
				missing = append(missing, env)
			}
		}
	}
	if len(missing) > 0 {
		return GatesClosedError{What: what, Envs: missing}
	}
	return nil
}
