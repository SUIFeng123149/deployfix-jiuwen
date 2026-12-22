package connections

import "strings"

// DecideFunc 单次审批的决策回调（Web 弹窗 / CLI 交互）。
type DecideFunc func(params map[string]any) bool

// ApprovalPolicy 单次审批决策（等价于 `MakeApprovalPolicy(...)(params)`；给调用方当纯函数用）。
func ApprovalPolicy(params map[string]any, decide DecideFunc, autoAllowTier0 bool) bool {
	return MakeApprovalPolicy(decide, autoAllowTier0)(params)
}

// MakeApprovalPolicy 构造 `on_approval` 回调（跨连接审批桥）。
//
//   - 有 `decide(params) -> bool`：交给它（Web 弹窗/CLI 交互）；
//   - 没有 `decide` 且 `autoAllowTier0=true`：只自动放行只读（`tier == 0` 且非 danger、不含 sudo）；
//   - **T3 / danger 永不自动放行**（与本地审批同一纪律）。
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
		// Python：`True == 0` 是假（True 等于 1）→ 金标用例 `tier_bool_true_is_not_zero` 钉住
		return false
	}
	return number == 0
}
