package agent

// M3 · D2：回滚里的「**资源下线**」那一档（k8s / helm / systemd）。
//
// # 这一档补的是什么
//
// v0.56.185 及之前，`PerformRollback` 对 systemd / k8s / helm 只回**一句指引**
// （「未自动下线——请手动 systemctl stop / kubectl delete / helm uninstall」）。
// 用户点了「回滚」，文件回来了、容器（compose）停了，而这三种形态下发的资源**原样还在**，
// 卡片上却写着「回滚完成」—— 这正是 D2 要补的缺口。
//
// # 两条硬边界（卡里点名，这里落地）
//
//  1. **默认仍是「只给指引」**：`RollbackOptions.Confirm` 为 false（零值）时，
//     输出与 v0.56.185 **逐字节相同**（`agent` 金标的 `rollback_k8s` /
//     `rollback_helm` / `rollback_systemd` 三条 lines 逐字钉着它）。
//     确认档与界面那层 `{"confirm": true}` 是**同一档**，不另造一道。
//  2. **系统级单元只给命令**：`systemctl stop <unit>`（不带 `--user`）需要管理员，
//     按 D4「永不代跑提权」—— 计划里 `NeedsElevation=true`，执行时**只印命令**。
//     用户级 `systemctl --user stop <unit>` 免提权，与 `service uninstall` 的既有边界一致。
//
// # 为什么不读盘、不查机器
//
// 本层是**纯函数**：需要的事实（要删的清单 / release 名 / 单元名）由 `RollbackFacts`
// 显式传进来，由装配层（`internal/rollback`）用 `internal/intake` 的既有只读探测器收集。
// 理由有两条，都是判据：
//   - `RollbackDeps` 是**7 个注入点**，`assembly_test.go` 逐项数着 —— 加第 8 个（探测器）
//     会让那条判据红，而"多一个注入点"本身也没换来任何东西（探测器是纯只读的）；
//   - 金标重放一次真读盘都不能有（`agent` 域那一行注释写着"一次真子进程、一次真连接、
//     一次真写盘都没有"）。把事实做成**入参**，金标路径就自动是空事实 ⇒ 零读盘。

import (
	"strings"

	"deployfix/src/internal/pytext"
)

// RollbackFacts 是「资源下线」要用的**静态事实**（由装配层用只读探测收集）。
//
// 零值 = 一个事实都没有 ⇒ `PlanRollbackOffline` 返回空计划 ⇒ 回滚走「只给指引」那一档
// （与 v0.56.185 逐字节相同）。这条等价关系是金标安全的基础，不许改。
type RollbackFacts struct {
	// K8sManifests 是 k8s 形态要 `kubectl delete -f` 的清单文件（工程里找到的那几份）。
	K8sManifests []string
	// HelmRelease 是 helm 形态要 `helm uninstall` 的 release 名（空 = 确认不了，不编）。
	HelmRelease string
	// HelmNamespace 是 release 所在的命名空间（空 ⇒ 用 `default`，与 verify 那侧的口径一致）。
	HelmNamespace string
	// SystemdUserUnits 是**用户级**单元（`~/.config/systemd/user/` 下真有文件的那几个）：
	// `systemctl --user stop` 免提权，确认后可以代跑。
	SystemdUserUnits []string
	// SystemdSystemUnits 是**系统级**单元：只给命令，**永不代跑**（D4）。
	SystemdSystemUnits []string
}

// RollbackOfflineStep 是一条「把这次部署下发的资源收掉」的命令（**只描述，不执行**）。
type RollbackOfflineStep struct {
	// Kind 与 RollbackServiceKind 同词表（k8s / helm / systemd）。
	Kind string
	// Argv 是完整的命令 argv（已带好命名空间 / 单元名）。
	Argv []string
	// What 是一句人话（进预览与过程行，用户据此判断"这一条会删什么"）。
	What string
	// NeedsElevation 表示这条要管理员权限：**只印命令，不代跑**（D4 永不代跑提权）。
	NeedsElevation bool
}

// RollbackOfflineCommand 是过程行 / 预览里显示的那一行命令原文。
func RollbackOfflineCommand(step RollbackOfflineStep) string {
	return strings.Join(step.Argv, " ")
}

// PlanRollbackOffline 算出「资源下线」这一档要跑哪些命令，**不执行、不读盘**。
//
// 三种形态各自的命令（卡里点名的形状）：
//
//	k8s      每份清单一条  kubectl delete -f <文件>
//	helm     一条           helm uninstall <release> -n <ns>
//	systemd  每个用户级单元 systemctl --user stop <unit>（可代跑）
//	         每个系统级单元 systemctl stop <unit>（NeedsElevation=true，只印命令）
//
// **空事实 ⇒ 空计划**（不编命令）：找不到清单 / release / 单元时宁可回「确认不了」，
// 也不给一条会删错东西的命令。k8s / helm / systemd 之外的形态一律空计划。
func PlanRollbackOffline(deployMethod string, facts RollbackFacts) []RollbackOfflineStep {
	steps := []RollbackOfflineStep{}
	switch deployMethod {
	case "k8s":
		for _, manifest := range facts.K8sManifests {
			if strings.TrimSpace(manifest) == "" {
				continue
			}
			steps = append(steps, RollbackOfflineStep{
				Kind: string(RollbackServiceK8s),
				Argv: []string{"kubectl", "delete", "-f", manifest},
				What: "k8s 资源下线（" + manifest + "）",
			})
		}
	case "helm":
		release := strings.TrimSpace(facts.HelmRelease)
		if release != "" {
			namespace := strings.TrimSpace(facts.HelmNamespace)
			if namespace == "" {
				namespace = "default"
			}
			steps = append(steps, RollbackOfflineStep{
				Kind: string(RollbackServiceK8s),
				Argv: []string{"helm", "uninstall", release, "-n", namespace},
				What: "helm release 卸载（" + release + "@" + namespace + "）",
			})
		}
	case "systemd":
		for _, unit := range facts.SystemdUserUnits {
			if strings.TrimSpace(unit) == "" {
				continue
			}
			steps = append(steps, RollbackOfflineStep{
				Kind: string(RollbackServiceSystemd),
				Argv: []string{"systemctl", "--user", "stop", unit},
				What: "systemd 用户级单元下线（" + unit + "）",
			})
		}
		for _, unit := range facts.SystemdSystemUnits {
			if strings.TrimSpace(unit) == "" {
				continue
			}
			steps = append(steps, RollbackOfflineStep{
				Kind:           string(RollbackServiceSystemd),
				Argv:           []string{"systemctl", "stop", unit},
				What:           "systemd 系统级单元下线（" + unit + "）",
				NeedsElevation: true,
			})
		}
	}
	return steps
}

// appendOfflineRollback 把「资源下线」这一段折成过程行。
//
// 三档，**分界就是 Confirmed**：
//
//   - 未确认（默认）⇒ 只印那句指引，与 v0.56.185 **逐字节相同**（金标盯着）；
//   - 确认了但事实空 ⇒ 指引 + 一句「确认不了要删哪些对象」（不许静默当"没有资源"）；
//   - 确认且有事实 ⇒ 逐条执行；需要管理员的**只印命令**（D4）。
//
// 返回新的 lines（不改入参切片的内容，只追加）。
func appendOfflineRollback(lines []string, deps RollbackDeps, projectRoot string,
	deployMethod string, opts RollbackOptions, guidance string) []string {
	steps := PlanRollbackOffline(deployMethod, opts.Facts)
	if !opts.Confirm {
		return append(lines, guidance)
	}
	if len(steps) == 0 {
		return append(lines,
			guidance,
			"（已确认要下线资源，但**确认不了**这一档要收哪些对象：工程里没找到可用的清单/release/单元"+
				"——请手动跑 kubectl delete -f <清单> / helm uninstall <release> -n <ns> / systemctl stop <unit>）")
	}
	for _, step := range steps {
		command := RollbackOfflineCommand(step)
		if step.NeedsElevation {
			// D4：**永不代跑提权**。只把命令摆出来，用户自己开管理员终端跑。
			lines = append(lines, "（需管理员，**未执行**）："+command)
			continue
		}
		code, stderr := deps.RunSubprocess(step.Argv, projectRoot, 300)
		if code == 0 {
			lines = append(lines, "✓ "+step.What+"："+command)
			continue
		}
		detail := pytext.TruncateRunes(strings.TrimSpace(stderr), 200)
		if detail == "" {
			detail = "（没有输出）"
		}
		lines = append(lines, "✗ "+step.What+"失败（exit "+itoa(code)+"）："+command+" —— "+detail)
	}
	return lines
}
