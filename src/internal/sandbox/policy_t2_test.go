package sandbox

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

func TestT2AutoDoesNotLeakIntoOtherTiers(t *testing.T) {
	cfg := map[string]any{"tier2": "auto"}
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
	again := DecideApproval(t2Analysis(), map[string]any{"tier2": "confirm-always"},
		nil, false, []string{"apt-get install"})
	if again.Action != "user" {
		t.Errorf("族记忆不许放过 T2（confirm-always 下必须问），实际 %+v", again)
	}
}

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
