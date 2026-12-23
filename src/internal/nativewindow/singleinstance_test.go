package nativewindow_test

// v0.56.65（用户第 3 条的配套）：单实例判定的**平台无关**那一半。
//
// 真判定（命名互斥体 / 把已有窗口叫到前面）在 Windows 上，只有真机判得了；这里钉的是
// 那条**能在 Linux CI 上判**的口径 —— 名字怎么来（同一个数据目录 ⇒ 同一个名字；
// 不同数据目录 ⇒ 不同名字；大小写/斜杠写法不影响），以及"非 Windows / 拿不到判定 ⇒
// **当作第一个**"（宁可多开一次，也绝不让用户"双击没反应"）。

import (
	"runtime"
	"strings"
	"testing"

	"deployfix/src/internal/nativewindow"
)

func TestInstanceNameFollowsTheDataDirectory(t *testing.T) {
	base := nativewindow.InstanceNameFor(`C:\Users\tester\.deployfix`)
	same := nativewindow.InstanceNameFor(`c:\users\tester\.deployfix\`)
	slashes := nativewindow.InstanceNameFor(`C:/Users/tester/.deployfix`)
	other := nativewindow.InstanceNameFor(`C:\Users\tester\.deployfix-probe`)
	if base != same {
		t.Errorf("同一个数据目录（大小写 / 末尾斜杠不同）必须得到同一个名字：%q vs %q", base, same)
	}
	if base != slashes {
		t.Errorf("斜杠写法不该改变名字：%q vs %q", base, slashes)
	}
	if base == other {
		t.Errorf("不同数据目录必须得到不同名字（否则临时 DEPLOYFIX_HOME 的探针会把真的那份顶掉）：%q", base)
	}
	if !strings.HasPrefix(base, "DeployFix.Client.") {
		t.Errorf("名字要带可辨认的前缀（Process Explorer 里认得出）：%q", base)
	}
	// 名字里**不许**出现反斜杠：Windows 的内核对象名把它当命名空间分隔符（建不出来）。
	if strings.Contains(base, `\`) {
		t.Errorf("名字里不许有反斜杠（内核对象名建不出来）：%q", base)
	}
}

// 非 Windows：这一档不存在 ⇒ `AcquireInstance` 回"我是第一个"、`ActivateExisting` 回 false。
//
// ⚠ 这条判据在**真 Windows** 上不成立也不该成立（那里会真的去建互斥体）⇒ 按平台分叉。
func TestInstanceStubIsHonestOnOtherPlatforms(t *testing.T) {
	instance := nativewindow.AcquireInstance(nativewindow.InstanceNameFor("/tmp/df-home"), "")
	defer instance.Release()
	if instance.Name() == "" {
		t.Error("名字要如实带着（诊断用）")
	}
	if runtime.GOOS == "windows" {
		t.Skip("Windows：这一档是真实现，判据在真机上（见 internal/cli 的单实例测试）")
	}
	if !instance.IsFirst() {
		t.Error("非 Windows 必须恒回「我是第一个」（挡在门外 = 用户双击没反应）")
	}
	if instance.ActivateExisting("") {
		t.Error("非 Windows 没有我们的窗口可叫（必须如实回 false）")
	}
}

// 空句柄（nil）也要安全：调用方可能"没拿到判定"就直接问。
func TestNilInstanceIsSafe(t *testing.T) {
	var instance *nativewindow.Instance
	if !instance.IsFirst() {
		t.Error("nil 必须回「第一个」（拿不到判定时宁可少拦一次）")
	}
	if instance.ActivateExisting("x") {
		t.Error("nil 不能假装叫出来了")
	}
	instance.Release() // 不许 panic
	if instance.Name() != "" {
		t.Error("nil 的名字是空的")
	}
}
