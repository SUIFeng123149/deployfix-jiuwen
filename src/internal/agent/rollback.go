package agent

import (
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 会话回滚（`core/rollback.py` 71 行）：文件恢复 + 按部署方式的服务清理。
//
// 安全边界（沿用并明确）：
//   - 只做"文件级恢复 + 容器/进程下线提示"；**git 工作区变更一律人工确认**
//     （`exec_pre` 记录的 git HEAD 仅审计，不做自动 `git reset` —— 防误删用户未提交工作）；
//   - 回滚**不会撤销命令历史**（`commands` / `patches` 表保留可查）。
//
// ⚠ 这一层会**真起子进程**（`docker compose down`）—— 这是本机事故原型之一
// （docs §10.4 第 55 条）。所以：`PerformRollback` **进门第一步**就查子进程闸门，
// 关着时如实回 `GatesClosedError`（点名环境变量），**一个进程都不起**。

// SnapshotRollback 是快照管理器的"恢复文件"那一面（`snapshot.rollback_files()`）。
type SnapshotRollback interface {
	// RollbackFiles 逆序恢复已备份文件，返回过程行（"备份不存在 = 当时新建的文件" → 删除）。
	RollbackFiles() []string
}

// RollbackDeps 是回滚那一层的注入面（**7 个注入点**）。
//
// 单独一张表（不是 `Deps` 的一部分）的理由：参考实现里 `perform_rollback` 只用到
// 这几个模块级名字（`resolve_compose` / `with_file` / `find_compose` / `subprocess` /
// `Path.read_text`），而 `Agent` 主循环一个都不用 —— 混在一起会让"这一层缺什么"
// 看不出来。真机验收与装配守卫分别钉两张表。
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

// Require 断言回滚那一层的注入点全接上（逐项 `== nil`，§10.4 第 69 条）。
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

// RollbackOptions 是回滚执行侧的**可选事实与开关**（M3 · D2 新增）。
//
// 零值 = **v0.56.185 的既有行为**（`agent` 金标 15 条 rollback_* 逐字节钉着）：
//   - `Confirm=false` ⇒ k8s / helm / systemd 仍然只给指引、一条命令都不跑；
//   - `Facts` 零值 ⇒ 没有任何「资源下线」对象。
//
// 为什么单独一张结构体、而不是往 `RollbackDeps` 里加第 8 个注入点：
// `assembly_test.go::TestRollbackSystemHasEveryInjectionPoint` 逐项数着那 7 个；
// 而且这里要的是**这一次调用的事实**（清单 / release / 单元），不是进程级原语。
type RollbackOptions struct {
	// Confirm 是「确认执行破坏性下线」那一档 —— 与界面 `{"confirm": true}` **同一档**。
	//
	// 默认 false：k8s / helm / systemd 只给指引（卡里那句「默认仍是只给指引」）。
	Confirm bool
	// Facts 是「资源下线」要用的静态事实（由装配层用只读探测收集）。
	Facts RollbackFacts
}

// PerformRollback 复刻 `perform_rollback`：返回过程行。
//
//   - compose：文件恢复 + `docker compose down`（**必须带 `-f compose_file`** ——
//     原 CLI 实现裸 down：项目 compose 在子目录时作用于错误的默认文件，
//     轻则 "no configuration file"、重则 down 错栈 —— 真实事故面）；
//   - local：文件恢复 + 后台进程残留提示（读 `bg_pids.json`，可 `gc --kill-stale`）；
//   - systemd / k8s / helm / script：文件恢复 + 对应形态的显式指引（原实现静默无提示）；
//   - 未知形态：至少告知"文件已恢复、服务不回滚"。
//
// 这是 `PerformRollbackWith` 的**未确认档**（逐字节等于 v0.56.185）：编排与 CLI 都还走它。
func PerformRollback(deps RollbackDeps, sessionDir string, projectRoot string,
	deployMethod string) ([]string, error) {
	return PerformRollbackWith(deps, sessionDir, projectRoot, deployMethod, RollbackOptions{})
}

// PerformRollbackWith 是 PerformRollback 的**带选项**版本（M3 · D2）。
//
// 与老入口的差别只有一处：`opts.Confirm` 为真时，k8s / helm / systemd 会真的执行
// 「资源下线」（系统级单元除外 —— D4：只印命令）。其余形态（compose / dockerfile /
// local / 未知）**一个分支都不变**，所以 `docker compose down` 的既有行为一字未改。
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

	// 服务那一步的**计划**与预览共用同一份（`PlanRollbackServices`）：命令拼法 / pid 读法
	// 只写一次，否则「预览说会跑 A、真跑的是 B」两边都自洽却互相矛盾。
	plan := PlanRollbackServices(deps, sessionDir, projectRoot, deployMethod)
	switch plan.Kind {
	case RollbackServiceCompose:
		// 文案里是 `str(compose_file)` —— 参考实现在没有 compose 文件时打的是 `None`
		// （Python 的 `str(None)`），**照抄这处怪形状**（它进用户可见的回滚过程行）。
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
		// M3 · D2：默认仍只给指引（逐字节同 v0.56.185）；确认档才真跑用户级单元。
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

// RollbackServicePlan 是服务那一侧的计划（**只描述，不执行**）：
//
//   - `Command` 是 compose 那条路会**真起**的 argv（已经带好 `-f <file>`）；
//   - `ComposeFile` 是过程行里 `-f <name>` 那个名字（nil → 文案打 `None`，照抄参考实现）；
//   - `PIDs` 是 local 形态记在 `bg_pids.json` 里的后台进程。
//
// `PerformRollback` 与 `internal/rollback` 的预览共用这一个函数 —— 判据只写一次。
type RollbackServicePlan struct {
	Kind        RollbackServiceKind
	Command     []string
	ComposeFile *string
	PIDs        []int
}

// PlanRollbackServices 算出「服务这一侧会做什么」，**不执行、不查闸门**（预览要能在闸门关着时看）。
//
// 与 `PerformRollback` 的关系：那边拿到计划后执行，这边只交计划。之所以不把两件事并成一个
// "可选执行"的开关：执行那条路的文案被 `agent` 金标逐字钉住，多一个分支就多一处能漂的地方。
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

// bgPidsOf 复刻 `_bg_pids_of`：读 `bg_pids.json`，只认**真整数**（`isinstance(p, int)`）。
//
// 任何读/解析失败都折成空列表（参考实现捕 `OSError` / `ValueError` / `JSONDecodeError`）。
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
		// `isinstance(p, int)`：**bool 也是 int 的子类**（Python 里 `True` 会被收下），
		// 但 `json.loads` 的 `true` 走的是 bool → `int(True) == 1`。
		//
		// ⚠ **`json.Number` 那一档必须有**（§10.4 第 158 条）：真解码器把 `11` 解成
		// `json.Number("11")`，漏了这一档整张 pid 表**静默变空**（只留下 bool 那一档）。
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

// requireRollbackGates 是回滚那一层的进门第一步。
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
