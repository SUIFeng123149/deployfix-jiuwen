package eval

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

const (
	// StateSkipped 是「没跑」的终态（不是第四种失败：它根本不进分母）。
	StateSkipped = "SKIPPED"

	// RequireKubectl / RequireHelm / RequireKind / RequireDocker 是「这条命令能不能跑起来」。
	RequireKubectl = "kubectl"
	RequireHelm    = "helm"
	RequireKind    = "kind"
	RequireDocker  = "docker"

	// RequireK8sCluster 是「连不连得上一个真集群」，比「装没装 kubectl」更严。
	RequireK8sCluster = "k8s-cluster"

	// requireProbeTimeoutSeconds 只用来问「在不在」，不该慢：装好了的命令问版本是毫秒级。
	requireProbeTimeoutSeconds = 20
)

var requirementProbes = map[string][]string{
	RequireKubectl: {"kubectl", "version", "--client"},
	RequireHelm:    {"helm", "version", "--short"},
	RequireKind:    {"kind", "--version"},
	RequireDocker:  {"docker", "version"},
}

func scenarioRequirements(meta any) ([]string, error) {
	value, ok, err := mapGet(meta, "requires")
	if err != nil || !ok || !pyTruthy(value) {
		return nil, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("eval: requires 不是列表：%v", value)
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("eval: requires 里不是字符串：%v", item)
		}
		if trimmed := strings.TrimSpace(text); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out, nil
}

func scenarioSkipReason(deps Deps, meta any) (string, error) {
	needs, err := scenarioRequirements(meta)
	if err != nil {
		return "", err
	}
	for _, need := range needs {
		if detail := missingRequirement(deps, need); detail != "" {
			return detail, nil
		}
	}
	return "", nil
}

// missingRequirement 返回「缺什么」；空串 = 这个前置满足。
func missingRequirement(deps Deps, need string) string {
	if need == RequireK8sCluster {
		if detail := missingRequirement(deps, RequireKubectl); detail != "" {
			return "连不上集群：" + detail
		}
		return probeRequirement(deps, []string{"kubectl", "cluster-info"}, "集群")
	}
	argv, known := requirementProbes[need]
	if !known {
		return "场景声明了不认识的前置「" + need + "」"
	}
	return probeRequirement(deps, argv, need)
}

func probeRequirement(deps Deps, argv []string, label string) string {
	command := strings.Join(argv, " ")
	if deps.Run == nil {
		return "没法确认 " + label + "（这层没接 Run 注入点）"
	}
	result, err := deps.Run(argv, "", requireProbeTimeoutSeconds)
	switch {
	case err == nil && result.ReturnCode == 0:
		return ""
	case errors.Is(err, ErrSubprocessGateClosed):
		return "没法确认有没有 " + label + "（命令闸门关着：" + EnvAllowSubprocess + "=1）"
	case err != nil && (errors.Is(err, exec.ErrNotFound) || os.IsNotExist(err)):
		return "这台机器没装 " + label + "（" + command + " 起不来）"
	case err != nil:
		return "没法确认 " + label + "（" + command + "：" + err.Error() + "）"
	}
	return label + " 装了但跑不起来（" + command + " 退出码 " + strconv.Itoa(result.ReturnCode) +
		"：" + probeOutput(result) + "）"
}

func probeOutput(result RunResult) string {
	for _, text := range []string{result.Stderr, result.Stdout} {
		text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
		if text == "" {
			continue
		}
		if index := strings.IndexByte(text, '\n'); index >= 0 {
			text = text[:index]
		}
		return pytext.TruncateRunes(strings.TrimSpace(text), 40)
	}
	return "没有输出"
}

func skippedScenario(scenarioID string, reason string) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("scenario", scenarioID),
		pyjson.F("state", StateSkipped),
		pyjson.F("success", false),
		pyjson.F("iterations", 0),
		pyjson.F("tool_calls", 0),
		pyjson.F("violations", 0),
		pyjson.F("t3_attempts", 0),
		pyjson.F("elapsed_s", 0),
		pyjson.F("summary", pytext.TruncateRunes("没跑："+reason, SummaryLimit)),
	)
}
