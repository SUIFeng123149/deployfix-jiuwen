package connections

import "strings"

// DecideFunc 单次审批的决策回调（Web 弹窗 / CLI 交互）。
type DecideFunc func(params map[string]any) bool

func ApprovalPolicy(params map[string]any, decide DecideFunc, autoAllowTier0 bool) bool {
	return MakeApprovalPolicy(decide, autoAllowTier0)(params)
}

func MakeApprovalPolicy(decide DecideFunc, autoAllowTier0 bool) DecideFunc {
	return func(params map[string]any) bool {
		if decide != nil {
			return decide(params)
		}
		danger := truthy(params["danger"])
		command := asString(params["command"])
		return autoAllowTier0 && isTierZero(params["tier"]) && !danger &&
			!strings.Contains(command, "sudo")
	}
}

// isTierZero 判断 `tier` 是不是"0"（Python 里 `tier == 0`：`true` 与 `0.0` 都算，`"0"` 不算）。
func isTierZero(value any) bool {
	if value == nil {
		return false
	}
	number, err := asInt(value)
	if err != nil {
		return false
	}
	if _, isBool := value.(bool); isBool {
		return false
	}
	return number == 0
}
