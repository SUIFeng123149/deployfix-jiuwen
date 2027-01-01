package settings_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/settings"
)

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

func TestCoerceKeepsAutoForOtherTiers(t *testing.T) {
	for _, path := range []string{"approval.tier1", "approval.tier2"} {
		item := itemOf(t, path)
		if got, err := settings.Coerce(item, "auto"); err != nil || got != "auto" {
			t.Errorf("%s=auto 必须照收（got=%v err=%v）", path, got, err)
		}
	}
}
