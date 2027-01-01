package clientshell

import (
	"os"
	"strings"
	"testing"
)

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
