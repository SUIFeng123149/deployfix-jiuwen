package rollback

import (
	"strings"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/intake"
)

func collectionGateEnv(string) string { return "" }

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
		if chartDir := intake.FindChartDir(deps, projectRoot); chartDir != "" {
			facts.HelmRelease = baseNameOf(chartDir)
		}
	case "systemd":
		facts.SystemdUserUnits = deps.FindSystemdUnits(projectRoot)
	}
	return facts
}

func baseNameOf(path string) string {
	text := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(path), "\\", "/"), "/")
	if index := strings.LastIndex(text, "/"); index >= 0 {
		return text[index+1:]
	}
	return text
}
