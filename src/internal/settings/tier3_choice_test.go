package settings_test

// v0.56.104（用户第 2 条的同族）：`approval.tier3 = auto` 是**死选项**，必须当面拒掉。
//
// 目录（`catalog.json`，从参考实现导出、sha256 进金标）里 `approval.tier3` 的 choices 是
// `["danger", "confirm-always", "auto"]`，而策略层（`sandbox.DecideApproval`）对 T3 的判据
// 是"永不自动放行"（无快照 deny、有快照必须显式确认）—— 于是选 `auto` 会"保存成功、
// 行为一点不变"，正是用户 2026-10-17 第 2 条说的「设置保存后并没有在新会话中生效」。
//
// 取舍：**不改目录、不改策略**（目录是冻结的导出物；T3 的硬闸门是安全判据），
// 而是在 `Coerce` 这一格把它变成一个**说清楚原因的 400**。宁可选不了，也不要让人以为生效了。

import (
	"strings"
	"testing"

	"deployfix/src/internal/settings"
)

// itemOf 从真目录里取一项（不手抄 label / choices —— 那正是金标冻着的东西）。
func itemOf(t *testing.T, path string) settings.Item {
	t.Helper()
	for _, group := range settings.CatalogGroups() {
		for _, item := range group.Items {
			if item.Path == path {
				return item
			}
		}
	}
	t.Fatalf("目录里没有 %s —— 判据的前提不成立", path)
	return settings.Item{}
}

// TestCoerceRejectsAutoForTier3 死选项被拒、两个合法值照样过。
func TestCoerceRejectsAutoForTier3(t *testing.T) {
	item := itemOf(t, "approval.tier3")
	if _, err := settings.Coerce(item, "auto"); err == nil {
		t.Fatal("tier3=auto 必须被拒（策略层永不自动放行 T3，收下它就是骗人）")
	} else if !strings.Contains(err.Error(), "永不自动放行") {
		t.Errorf("拒绝理由必须说清「为什么」，实际：%v", err)
	}
	for _, value := range []string{"danger", "confirm-always"} {
		if got, err := settings.Coerce(item, value); err != nil || got != value {
			t.Errorf("tier3=%s 是合法值，应当原样通过（got=%v err=%v）", value, got, err)
		}
	}
}

// TestCoerceKeepsAutoForOtherTiers 反证：这条拒绝**只针对 tier3** ——
// tier2 的 auto 正是本轮要修好的那个"必须真的生效"的选项，绝不能被顺手拒掉。
func TestCoerceKeepsAutoForOtherTiers(t *testing.T) {
	for _, path := range []string{"approval.tier1", "approval.tier2"} {
		item := itemOf(t, path)
		if got, err := settings.Coerce(item, "auto"); err != nil || got != "auto" {
			t.Errorf("%s=auto 必须照收（got=%v err=%v）", path, got, err)
		}
	}
}
