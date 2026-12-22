package sandbox

import (
	"fmt"
	"slices"

	"deployfix/src/internal/pyjson"
)

// 审批策略（设计文档 §5.2）：按配置决定"自动 / 需要用户 / 拒绝"。
//
// **判据逐字照抄**（安全敏感层）：`tier == 3` 时把这个档位的设置**强制**成 `DANGER`，
// 然后"无快照 → deny"、"有快照 → user（需输入 danger）"—— **永不自动放行**。
//
// ⚠ v0.56.104 的唯一一处偏离（**有意为之，不是抄错**）：`tier == 2` 改为**按配置**。
// 参考实现（与它导出的金标用例 `t2_always_user_even_with_auto` /
// `approved_types_do_not_affect_t2`）把 T2 写死成"永远问用户"，而设置页从来都把
// `approval.tier2` 的 auto / confirm-once 摆在选项里 ⇒ 那个下拉框是**假的**：
// 保存成功、新会话照旧每条系统级命令都弹卡（用户 2026-10-17 第 2 条原话
// 「设置保存后并没有在新会话中生效」）。两条金标用例随之改成新契约并登记为有意漂移。

// 策略常量。
const (
	// Auto 自动放行。
	Auto = "auto"
	// ConfirmOnce 同类型批准一次后自动。
	ConfirmOnce = "confirm-once"
	// ConfirmAlways 每次都问。
	ConfirmAlways = "confirm-always"
	// Danger 必须输入 danger 才放行。
	Danger = "danger"
)

// TierKeys 复刻 `TIER_KEYS`：风险级 → 配置键。
var TierKeys = map[int]string{0: "tier0", 1: "tier1", 2: "tier2", 3: "tier3"}

// Decision 复刻 `policy.Decision`（`action` 是 `auto | user | deny`）。
type Decision struct {
	Action string
	Reason string
}

// DecideApproval 复刻 `decide_approval(...)`：按风险级确定审批行为。
//
//   - 提权命令（`sudo` / `su`）直接拒绝：非交互环境必失败且危险；
//   - T0: auto | confirm
//   - T1: confirm-once（同类型批准一次后自动）/ auto / confirm-always
//   - T2: auto / confirm-once（**v0.56.104 起真的按配置**）/ confirm-always（缺省）
//   - T3: danger（必须用户显式确认；**无快照直接拒绝**，`auto` 也不放行）
//
// 四处**顺序**是契约：① `sudo`/`su` 判定在一切之前（连族记忆都不看）；
// ② 族记忆在档位判定之前、但**只对 `tier <= 1` 且非 danger 生效**；
// ③ T3 的"设置归一"发生在 `has_snapshot` 判定之前（虽然它不影响输出，但那是照抄）；
// ④ T2 里「内联程序」(`InlineForm != ""`) 排在 auto / confirm-once 之前 —— **v0.56.165 新增，
// 参考实现没有这个概念**，理由见 `inline.go` 文件头：代码当场现写，事前没人看过。
func DecideApproval(analysis *CommandAnalysis, approvalCfg map[string]any,
	approvedTypes []string, hasSnapshot bool, approvedFamilies []string) Decision {
	if analysis == nil {
		// 参考实现拿不到 None（`CommandAnalysis` 是必填参数）；Go 侧显式拒绝，不猜。
		return Decision{Action: "deny", Reason: "没有可判定的命令分析结果"}
	}
	for _, arg := range analysis.Argv {
		if arg == "sudo" || arg == "su" {
			return Decision{Action: "deny", Reason: "禁止 sudo/su 提权操作：请改用项目内操作解决"}
		}
	}
	tier := analysis.Tier
	// v0.53.0：会话级「同类命令都允许」——**只对 T1 且非危险**生效
	// （T2 系统级、T3/danger 永不记忆：免得"批准一次 compose up"顺带放过 docker rm / rm -rf）
	family := analysis.Family
	if family != "" && slices.Contains(approvedFamilies, family) && tier <= 1 && !analysis.Danger {
		return Decision{Action: Auto, Reason: "本会话已允许同类命令（" + family + "）"}
	}
	key, present := TierKeys[tier]
	if !present {
		key = "tier0" // `TIER_KEYS.get(tier, "tier0")`
	}
	defaultSetting := ConfirmAlways
	if tier == 0 {
		defaultSetting = Auto
	}
	setting := settingOf(approvalCfg, key, defaultSetting)

	if tier == 3 {
		if setting != Danger && setting != ConfirmAlways {
			setting = Danger
		}
		if !hasSnapshot {
			return Decision{Action: "deny", Reason: "T3 危险命令且会话尚未建立快照，已拒绝"}
		}
		return Decision{Action: "user",
			Reason: "T3 危险操作：需要用户显式确认（需输入 danger）"}
	}

	if tier == 0 {
		if setting == Auto {
			return Decision{Action: Auto, Reason: "T0 只读命令（策略 " + setting + "）"}
		}
		return Decision{Action: "user", Reason: "T0 只读命令（策略 " + setting + "）"}
	}

	if tier == 1 {
		if setting == Auto {
			return Decision{Action: Auto, Reason: "T1 项目内写操作（策略 auto）"}
		}
		if setting == ConfirmOnce {
			if slices.Contains(approvedTypes, "t1") {
				return Decision{Action: Auto, Reason: "T1 同会话已批准过一次（confirm-once）"}
			}
			return Decision{Action: "user", Reason: "T1 项目内写操作（confirm-once）"}
		}
		return Decision{Action: "user", Reason: "T1 项目内写操作（策略 " + setting + "）"}
	}

	// T2（v0.56.104：**按配置来** —— 以前这里写死成"永远问用户"，
	// 而设置页把 `approval.tier2` 的 auto / confirm-once 当选项摆着 ⇒ 用户改完
	// 保存、新会话照样每一条系统级命令都弹卡："设置保存了却不生效"。
	// 用户 2026-10-17 第 2 条报的就是这个形状。）
	// v0.56.165（候选 ⑧）：**当场写程序再跑**这一类不按配置来。
	//
	// 代码是模型在这一刻现写的，事前没有人看过（`node -e "while(true){}"` 那次就是靠
	// `approval.tier2=auto` 直接放行的）。这里排在 auto / confirm-once **之前**：每次 `-e` 的
	// 代码都不一样，记住一次就等于以后都不问。T0/T1 不到这里（规则已经判完档了）。
	if analysis.InlineForm != "" {
		return Decision{Action: "user",
			Reason: "当场写程序再跑（" + analysis.InlineForm + "）：这条即使 tier2=auto 也要问一次"}
	}

	if setting == Auto {
		return Decision{Action: Auto, Reason: "T2 系统级/环境外写操作（策略 auto）"}
	}
	if setting == ConfirmOnce {
		if slices.Contains(approvedTypes, "t2") {
			return Decision{Action: Auto, Reason: "T2 同会话已批准过一次（confirm-once）"}
		}
		return Decision{Action: "user", Reason: "T2 系统级/环境外写操作（confirm-once）"}
	}
	return Decision{Action: "user", Reason: "T2 系统级/环境外写操作（" + setting + "）"}
}

// settingOf 复刻 `approval_cfg.get(key, default)`（**只在键不存在时**回落；
// 键存在但值不是字符串时，参考实现会把它原样拿去比较 —— 这里如实取字符串）。
func settingOf(cfg map[string]any, key string, fallback string) string {
	if cfg == nil {
		return fallback
	}
	value, present := cfg[key]
	if !present {
		return fallback
	}
	text, ok := value.(string)
	if !ok {
		return pyStr(value)
	}
	return text
}

// pyStr 复刻 `str(x)` 的标量子集（参考实现在配置值不是字符串时真的会走比较分支，
// 并把值拼进用户可见文案）。容器类型交给 Go 的默认表示（登记在案，与 capabilities 的
// `pyStr` 同族：真配置里这些位置永远是字符串）。
func pyStr(value any) string {
	switch item := value.(type) {
	case nil:
		return "None"
	case bool:
		if item {
			return "True"
		}
		return "False"
	case string:
		return item
	case float64:
		return pyjson.FormatFloat(item)
	case int:
		return itoa(item)
	case int64:
		return itoa(int(item))
	}
	return fmt.Sprintf("%v", value)
}
