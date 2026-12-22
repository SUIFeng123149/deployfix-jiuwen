package tray_test

// P3b（用户第 3 条）里**平台无关**的那一半：菜单有哪些项、点了哪一项叫谁、认不出的 id 怎么办、
// 以及"非 Windows 这一档不存在"必须**响亮**（Linux CI 上直接判）。

import (
	"errors"
	"runtime"
	"testing"

	"deployfix/src/internal/tray"
)

func TestMenuHasOpenDiagQuitInThatOrder(t *testing.T) {
	items := tray.Menu()
	if len(items) != 3 {
		t.Fatalf("菜单项数 = %d，期望 3（打开界面 / 导出诊断包 / 退出）：%+v", len(items), items)
	}
	want := []uint32{tray.ItemOpen, tray.ItemDiag, tray.ItemQuit}
	for index, id := range want {
		if items[index].ID != id {
			t.Errorf("第 %d 项 id = %d，期望 %d：%+v", index+1, items[index].ID, id, items)
		}
	}
	for _, item := range items {
		if item.Label == "" {
			t.Errorf("菜单项必须有给用户看的文案：%+v", item)
		}
		if item.ID == 0 {
			t.Errorf("id 0 是 TrackPopupMenu 的「没选中」：%+v", item)
		}
	}
	// id 必须是两两不同的三项：`Dispatch` 靠 id 分派，撞号 = 有一项永远点不到。
	seen := map[uint32]bool{}
	for _, item := range items {
		if seen[item.ID] {
			t.Errorf("菜单 id 撞号：%+v", items)
		}
		seen[item.ID] = true
	}
}

func TestDispatchRoutesEveryItemAndIgnoresUnknown(t *testing.T) {
	opened, diagnosed, quit := 0, 0, 0
	actions := tray.Actions{
		Open: func() { opened++ },
		Diag: func() { diagnosed++ },
		Quit: func() { quit++ },
	}
	if !tray.Dispatch(tray.ItemOpen, actions) || opened != 1 || diagnosed != 0 || quit != 0 {
		t.Errorf("「打开界面」没派发对：opened=%d diag=%d quit=%d", opened, diagnosed, quit)
	}
	if !tray.Dispatch(tray.ItemDiag, actions) || diagnosed != 1 {
		t.Errorf("「导出诊断包」没派发对：diag=%d", diagnosed)
	}
	if !tray.Dispatch(tray.ItemQuit, actions) || quit != 1 {
		t.Errorf("「退出」没派发对：quit=%d", quit)
	}
	if tray.Dispatch(9999, actions) {
		t.Error("认不出的 id 必须回 false（不许当成退出）")
	}
	if opened != 1 || diagnosed != 1 || quit != 1 {
		t.Errorf("认不出的 id 不该触发任何动作：opened=%d diag=%d quit=%d", opened, diagnosed, quit)
	}
}

func TestDispatchToleratesNilCallbacks(t *testing.T) {
	// 空回调不许 panic（装配缺口要由上层如实说，不在这里崩）。
	for _, id := range []uint32{tray.ItemOpen, tray.ItemDiag, tray.ItemQuit} {
		if !tray.Dispatch(id, tray.Actions{}) {
			t.Errorf("id %d 认得出就该回 true（只是没事可做）", id)
		}
	}
}

func TestStartIsUnsupportedOffWindows(t *testing.T) {
	icon, err := tray.Start(tray.Options{Title: "x"})
	if runtime.GOOS == "windows" {
		if err == nil {
			icon.Stop() // 在真 Windows 上（CI 不会走到）—— 挂上就摘掉，别留残留。
		}
		return
	}
	if !errors.Is(err, tray.ErrUnsupported) {
		t.Fatalf("非 Windows 上必须回 ErrUnsupported，实际 err=%v icon=%v", err, icon)
	}
	if icon != nil {
		t.Error("这一档不存在时不许回一个假图标")
	}
}
