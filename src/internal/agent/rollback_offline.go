package agent

import (
	"strings"

	"deployfix/src/internal/pytext"
)

type RollbackFacts struct {
	// K8sManifests 是 k8s 形态要 `kubectl delete -f` 的清单文件（工程里找到的那几份）。
	K8sManifests []string
	// HelmRelease 是 helm 形态要 `helm uninstall` 的 release 名（空 = 确认不了，不编）。
	HelmRelease        string
	HelmNamespace      string
	SystemdUserUnits   []string
	SystemdSystemUnits []string
}

type RollbackOfflineStep struct {
	// Kind 与 RollbackServiceKind 同词表（k8s / helm / systemd）。
	Kind string
	// Argv 是完整的命令 argv（已带好命名空间 / 单元名）。
	Argv []string
	// What 是一句人话（进预览与过程行，用户据此判断"这一条会删什么"）。
	What           string
	NeedsElevation bool
}

// RollbackOfflineCommand 是过程行 / 预览里显示的那一行命令原文。
func RollbackOfflineCommand(step RollbackOfflineStep) string {
	return strings.Join(step.Argv, " ")
}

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
