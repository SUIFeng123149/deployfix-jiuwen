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

// 场景前置：缺前置就「没跑」，不算通过也不算失败，并且不进分母（v0.56.166，候选 ②）。
//
// 评测集要从 compose / dockerfile / local / script 扩到 k8s / helm / remote，可这些场景在
// 不同机器上的可跑性天差地别：这台机器没装 kubectl、没有集群、没有第二台可 ssh 的机器。
// 旧口径只有「跑通了」和「跑挂了」两种结局，于是「环境不够」被记成「能力不行」——
// 那是最脏的一种假证据：分母里混进了根本没跑的用例，通过率既不能升也不能降，只会难看。
//
// 新口径：场景在 expected_fix.yaml 里声明 requires，缺前置就**没跑** —— 状态记 SKIPPED，
// 不算通过、也不算失败，且不进分母（CLI 层把它从聚合输入里摘掉）。这是 D15 那条
// 「确认不了 ≠ 失败」在评测层的落法，也是 D74「灰和红都不是结论」的同一句话。
//
// 探测只用 deps.Run（已有的注入点）：**不新增注入点**（仍是 22 个），而且没声明 requires
// 的场景在第一行就返回、一次 Run 都不发 —— 因此金标 run_scenario 那批用例的 calls
// 序列逐字节不变。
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

// requirementProbes 是每种前置的「问一句」命令。
//
// 用 <工具> version 而不是 --help：前者要真的把程序跑起来（缺动态库、缺 PATH、被闸门挡住
// 都能暴露），后者在很多实现里只看参数就打印。
var requirementProbes = map[string][]string{
	RequireKubectl: {"kubectl", "version", "--client"},
	RequireHelm:    {"helm", "version", "--short"},
	RequireKind:    {"kind", "--version"},
	RequireDocker:  {"docker", "version"},
}

// scenarioRequirements 读 spec.meta["requires"]；没声明返回 nil。
//
// 与 occupyPorts 的一处刻意不同：meta 不是映射时**不报错**，退化成「没声明前置」。
// 理由是 requires 是本轮新增的键、不属于参考实现的契约，不该给老场景换一条新报错
// （occupy_ports 那条响亮报错照旧，一个字不动）。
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

// scenarioSkipReason 返回「为什么这条没跑」；空串 = 前置都在，可以跑。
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

// probeRequirement 跑一句探测命令；空串 = 这个前置满足。
//
// 四种结局分开说，因为下一步该做什么完全不同：没装（去装）、装了但跑不起来（修环境）、
// 闸门关着（确认不了，开闸或换一台机器）、退出码非 0（读 stderr 第一行）。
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

// probeOutput 取失败时最相关的一行：stderr 优先、退回 stdout、都没有就说没有。
//
// 只留 40 个字：这一行最终被拼进「没跑：…」，而 summary 的上限是 SummaryLimit（80 字）。
// 取 120 会在中间被截断成半句话（真机：`…The command 'docker' could not be found i`），
// 读起来像工具坏了。顺带把 CRLF 归一 —— Windows 程序的输出常带 \r，留着会让终端回卷。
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

// skippedScenario 是「没跑」那一行的 dict —— 键序与正常结果逐条对齐（9 个键），
// 只多一个值：state=SKIPPED。CLI 只认 state 就够了，不必再判断别的键。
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
