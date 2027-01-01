package nativewindow_test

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
	if strings.Contains(base, `\`) {
		t.Errorf("名字里不许有反斜杠（内核对象名建不出来）：%q", base)
	}
}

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
