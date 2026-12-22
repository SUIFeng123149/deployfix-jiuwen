package sandbox

// v0.56.104（用户第 2 条）：`approval.tier2` **必须真的按配置生效**。
//
// 用户原话（2026-10-17）：「设置保存后并没有在新会话中生效」；问下来改的是
// 「审批策略 / 超时」，看到的现象是「新会话仍弹原来的等级」。
//
// 根因在 `DecideApproval` 的 T2 分支：它把动作写死成 `user`（参考实现如此，
// 连金标用例都叫 `t2_always_user_even_with_auto`），而设置页从第一天起就把
// `approval.tier2` 的 `auto` / `confirm-once` 摆在选项里 ⇒ 那个下拉框是**假的**：
// 保存成功、新会话照旧每条系统级命令都弹卡。
//
// 这几条判据与金标（`t2_auto_allows` / `t2_confirm_once_first_asks` /
// `t2_confirm_once_approved_allows` / `t2_confirm_always_asks` /
// `t2_default_without_cfg_asks`）成对：金标钉"输出逐字节"，这里钉"语义不许悄悄退回去"。

import "testing"

// t2Analysis 是一条典型的 T2 命令（系统级安装）。
func t2Analysis() *CommandAnalysis {
	return &CommandAnalysis{Argv: []string{"apt-get", "install", "-y", "curl"}, Tier: 2,
		Family: "apt-get install"}
}

// TestT2HonorsTheConfiguredTier 「按配置来」的四个档位。
func TestT2HonorsTheConfiguredTier(t *testing.T) {
	cases := []struct {
		name          string
		cfg           map[string]any
		approvedTypes []string
		wantAction    string
	}{
		{"auto 必须自动放行", map[string]any{"tier2": "auto"}, nil, Auto},
		{"confirm-once 第一次要问", map[string]any{"tier2": "confirm-once"}, nil, "user"},
		{"confirm-once 批过一次后自动", map[string]any{"tier2": "confirm-once"}, []string{"t2"}, Auto},
		{"confirm-always 每次都问", map[string]any{"tier2": "confirm-always"}, []string{"t2"}, "user"},
		{"缺省（没有这一项）＝confirm-always", nil, nil, "user"},
		{"写成别的值也按「问」处理", map[string]any{"tier2": "什么鬼"}, nil, "user"},
	}
	for _, item := range cases {
		decision := DecideApproval(t2Analysis(), item.cfg, item.approvedTypes, false, nil)
		if decision.Action != item.wantAction {
			t.Errorf("%s：action = %q，期望 %q（reason: %s）",
				item.name, decision.Action, item.wantAction, decision.Reason)
		}
	}
}

// TestT2AutoDoesNotLeakIntoOtherTiers 反证：`tier2 = auto` **不许**顺手把 T3 也放行
// （T3 是"永不自动"的硬判据，见 `TestT3IsNeverAutoApproved`），也不许把 T1 的语义带跑。
func TestT2AutoDoesNotLeakIntoOtherTiers(t *testing.T) {
	cfg := map[string]any{"tier2": "auto"}
	// T1 的档位键是 tier1 —— 只配了 tier2 时 T1 仍按缺省 confirm-once（第一次要问）。
	t1 := DecideApproval(&CommandAnalysis{Argv: []string{"npm", "install"}, Tier: 1,
		Family: "npm install"}, cfg, nil, false, nil)
	if t1.Action != "user" {
		t.Errorf("只配了 tier2=auto，T1 第一次仍必须问用户，实际 %+v", t1)
	}
	// T3 配了 tier3=auto 也不许自动；只配 tier2 时更不许。
	t3 := DecideApproval(&CommandAnalysis{Argv: []string{"rm", "-rf", "/"}, Tier: 3,
		Danger: true, Family: "rm -rf"}, cfg, nil, true, nil)
	if t3.Action == Auto {
		t.Errorf("tier2=auto 把 T3 也放行了：%+v", t3)
	}
	// T2 的 auto 也**不许**顺手建立"同类命令记忆"（族记忆只对 T<=1 生效）。
	again := DecideApproval(t2Analysis(), map[string]any{"tier2": "confirm-always"},
		nil, false, []string{"apt-get install"})
	if again.Action != "user" {
		t.Errorf("族记忆不许放过 T2（confirm-always 下必须问），实际 %+v", again)
	}
}

// TestT2ConfirmOnceUsesTheSameSessionMemo T2 的"批过一次"用的是与 T1 同一个
// 会话级备忘（`ctx.ApprovedT1`，键 `t2`）—— 键名写错就等于永远是"第一次"。
func TestT2ConfirmOnceUsesTheSameSessionMemo(t *testing.T) {
	cfg := map[string]any{"tier2": "confirm-once"}
	// 只批过 T1 不算批过 T2（两档各记各的）
	onlyT1 := DecideApproval(t2Analysis(), cfg, []string{"t1"}, false, nil)
	if onlyT1.Action != "user" {
		t.Errorf("只批过 T1 时 T2 仍必须问，实际 %+v", onlyT1)
	}
	// 反向：只批过 T2 也不算批过 T1
	onlyT2 := DecideApproval(&CommandAnalysis{Argv: []string{"npm", "install"}, Tier: 1,
		Family: "npm install"}, map[string]any{"tier1": "confirm-once"}, []string{"t2"}, false, nil)
	if onlyT2.Action != "user" {
		t.Errorf("只批过 T2 时 T1 仍必须问，实际 %+v", onlyT2)
	}
}
