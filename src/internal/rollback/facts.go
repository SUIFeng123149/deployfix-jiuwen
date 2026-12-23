package rollback

// M3 · D2：回滚时「资源下线」要用的事实**从哪来**。
//
// 判据层（`agent.PlanRollbackOffline`）是纯函数，事实由这里收集 —— 收集走
// `internal/intake` 的**既有只读探测器**（`FindK8sManifests` / `FindChartDir` /
// `FindSystemdUnits`），一个子进程都不起、一个字节都不写：
//
//	k8s      → 工程里的清单文件（`kubectl delete -f <文件>` 逐份删）
//	helm     → chart 目录名当 release 名（**只做线索**：算不出就空着，让判据层回「确认不了」）
//	systemd  → 工程里的 `*.service` 单元名（用户级 / 系统级由单元文件**装到哪**决定，
//	           工程里分不出来 ⇒ 一律按**用户级**给（免提权、可代跑）；系统级单元只由用户
//	           在登记里显式声明时才会进 `SystemdSystemUnits`，本层不猜）
//
// 为什么 release 名不猜：`helm uninstall <错名字>` 会删掉**别的项目的 release**。
// 宁可空着让用户在过程行里看到「确认不了」，也不给一条会误删的命令（与 D2 卡里
// 「helm uninstall <release> -n <ns>」的语义一致 —— release 必须是**确定的**那个）。

import (
	"strings"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/intake"
)

// collectionGateEnv 是收集事实时用的闸门环境：**全空**（一道闸门都没开）。
//
// 收集只做静态读盘，本来就不需要子进程；把闸门传成"全空"是一道**保险**：
// 万一将来有人在这条路上接了会在闸门下起进程的原语，它只会如实回「闸门关着」，
// 不会在用户没批准的情况下起一条命令。
func collectionGateEnv(string) string { return "" }

// offlineFacts 收集这次回滚的「资源下线」事实（**只读**，零子进程）。
//
// `projectRoot` 空 / 目录不在 ⇒ 空事实（判据层于是回「确认不了」而不是编命令）。
func offlineFacts(projectRoot string, deployMethod string) agent.RollbackFacts {
	facts := agent.RollbackFacts{}
	if strings.TrimSpace(projectRoot) == "" {
		return facts
	}
	deps := intake.System(intake.SystemOptions{GateEnv: collectionGateEnv})
	switch deployMethod {
	case "k8s":
		facts.K8sManifests = deps.FindK8sManifests(projectRoot)
	case "helm":
		// release 名：chart 目录名是最接近的**确定**线索（`helm install <name> <chart>` 的常见形态），
		// 但仍然只是线索 —— 与 `helm list` 对不上时**不覆盖**用户的判断，留给过程行说明。
		if chartDir := intake.FindChartDir(deps, projectRoot); chartDir != "" {
			facts.HelmRelease = baseNameOf(chartDir)
		}
	case "systemd":
		// 工程里的 `*.service` 一律按**用户级**给：这是免提权的那一档，代跑安全。
		// 系统级单元本层**不猜**（D4：永不代跑提权）。
		facts.SystemdUserUnits = deps.FindSystemdUnits(projectRoot)
	}
	return facts
}

// baseNameOf 取路径最后一段（`\` 与 `/` 都认 —— 判据机在 Linux 上也要算对 Windows 路径）。
func baseNameOf(path string) string {
	text := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(path), "\\", "/"), "/")
	if index := strings.LastIndex(text, "/"); index >= 0 {
		return text[index+1:]
	}
	return text
}
