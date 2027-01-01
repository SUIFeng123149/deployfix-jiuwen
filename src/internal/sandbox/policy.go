package sandbox

import (
	"fmt"
	"slices"

	"deployfix/src/internal/pyjson"
)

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

var TierKeys = map[int]string{0: "tier0", 1: "tier1", 2: "tier2", 3: "tier3"}

type Decision struct {
	Action string
	Reason string
}

func DecideApproval(analysis *CommandAnalysis, approvalCfg map[string]any,
	approvedTypes []string, hasSnapshot bool, approvedFamilies []string) Decision {
	if analysis == nil {
		return Decision{Action: "deny", Reason: "没有可判定的命令分析结果"}
	}
	for _, arg := range analysis.Argv {
		if arg == "sudo" || arg == "su" {
			return Decision{Action: "deny", Reason: "禁止 sudo/su 提权操作：请改用项目内操作解决"}
		}
	}
	tier := analysis.Tier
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
