package clientshell

import (
	"os"
	"strings"
	"testing"
)

// v0.56.136：托盘「打开界面」要能把**换了令牌的**页面重新载入一次。
//
// 起因（真机实测）：引擎每次 start 都会重发 token（engine.go 头注「旧 token 立即失效」），
// 而界面地址里的 token 是**导航那一刻**写死的。引擎一重启（换版、托盘退出再开、崩溃后被拉起），
// 已经开着的那一页就全是 401 —— 实测设置页整页显示「读取失败：缺少或错误的 X-DeployFix-Token」、
// 点保存只回「没有改动」，用户原话是「全都保存不上」；而 v0.56.135 的托盘「打开界面」只
// Show 窗口，**没有出口**，只能退出客户端重开。
func TestUITokenStaleOnlyWhenTheDiskTokenChanged(t *testing.T) {
	cases := []struct {
		name    string
		used    string
		disk    func() string
		wantOK  bool
		wantNew string
	}{
		{"盘上令牌就是这一页用的 ⇒ 不动页面", "aaa", func() string { return "aaa" }, false, ""},
		{"引擎重启换了令牌 ⇒ 要重载", "aaa", func() string { return "bbb" }, true, "bbb"},
		{"没有 TokenReader（装配没接）⇒ 只 Show", "aaa", nil, false, ""},
		{"读不到（空串：没起过引擎 / 目录不对）⇒ 只 Show", "aaa", func() string { return "" }, false, ""},
		{"这一页的令牌没记下来 ⇒ 不敢动", "", func() string { return "bbb" }, false, ""},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			shell := &Shell{opts: ShellOptions{TokenReader: item.disk}}
			shell.rememberUIToken(item.used)
			fresh, stale := shell.uiTokenStale()
			if stale != item.wantOK {
				t.Fatalf("stale=%v（期望 %v）", stale, item.wantOK)
			}
			if fresh != item.wantNew {
				t.Fatalf("新令牌=%q（期望 %q）", fresh, item.wantNew)
			}
		})
	}
}

// TestTrayOpenReloadsOnRotation 是**源码守卫**：真正的行为在托盘回调里，而那个回调跑在
// 自己的消息循环上（构造它要起真图标）。这里只钉三件事确实在那个分支里：
// 比对、按现读的令牌重新导航、把新令牌记下来。
func TestTrayOpenReloadsOnRotation(t *testing.T) {
	raw, err := os.ReadFile("closing.go")
	if err != nil {
		t.Fatalf("读 closing.go：%v", err)
	}
	text := stripGoLineComments(string(raw))
	for _, want := range []string{
		"s.uiTokenStale()",
		"window.Navigate(UIURL(session.BaseURL, fresh))",
		"s.rememberUIToken(fresh)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("托盘「打开界面」里少了 %q —— 引擎重启后页面会一直 401，用户没有出口", want)
		}
	}
}

// stripGoLineComments 去掉整行与行尾的 `//` 注释：注释里写着的旧写法不算"还在写"。
func stripGoLineComments(text string) string {
	var kept []string
	for _, line := range strings.Split(text, "\n") {
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}
