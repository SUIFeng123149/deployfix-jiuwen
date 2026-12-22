package hostpath

import (
	"strings"
	"testing"
)

// 路径代数**本身就是契约**（docs §10.4 第 109/122 条）：
// `""` → `.`、`a//b/` → `a/b`、`a/../b` **原样保留**（`filepath.Clean` 会吃掉 `..`）。
//
// 这一份是**全仓库唯一的一份**（P2 第二十块把 intake / sandbox / packaging 三处收口到这里）。
func TestStrFollowsPathlib(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "."},
		{".", "."},
		{"a//b/", "a/b"},
		{"a/../b", "a/../b"},
		{"./x", "x"},
		{"/usr/bin/", "/usr/bin"},
		{"/", "/"},
		{"/x/y/../z", "/x/y/../z"},
	}
	for _, item := range cases {
		if got := Str(item.in); got != item.want {
			t.Errorf("Str(%q) = %q，期望 %q", item.in, got, item.want)
		}
	}
}

func TestParentsAndParent(t *testing.T) {
	parents := Parents("/proj/src/app.py")
	if strings.Join(parents, ",") != "/proj/src,/proj,/" {
		t.Errorf("Parents 不对：%v", parents)
	}
	if got := Parents("/proj"); strings.Join(got, ",") != "/" {
		t.Errorf("Parents(\"/proj\") 不对：%v", got)
	}
	if got := Parent("."); got != "." {
		t.Errorf("Parent(\".\") = %q，期望 \".\"", got)
	}
	if got := Parent("/"); got != "/" {
		t.Errorf("Parent(\"/\") = %q，期望 \"/\"", got)
	}
}

func TestNameAndIsAbs(t *testing.T) {
	cases := []struct{ in, want string }{
		{"/a/b.py", "b.py"},
		{"/", ""},
		{".", ""},
		{"", ""},
		{"a//b/", "b"},
	}
	for _, item := range cases {
		if got := Name(item.in); got != item.want {
			t.Errorf("Name(%q) = %q，期望 %q", item.in, got, item.want)
		}
	}
	if !IsAbs("/x") {
		t.Error("IsAbs(\"/x\") 该为真")
	}
	if IsAbs("x") {
		t.Error("IsAbs(\"x\") 该为假")
	}
}

// Resolve 与 Str 的区别就在 `..` —— 混用就是改行为（§10.4 第 109 条）。
func TestResolveEatsDotDotButStrKeepsIt(t *testing.T) {
	if got := Str("a/../b"); got != "a/../b" {
		t.Errorf("Str 不该吃掉 `..`：%q", got)
	}
	if got := Resolve("a/../b"); got != "b" {
		t.Errorf("Resolve 该吃掉 `..`：%q", got)
	}
	if got := Resolve("/proj/a/../b"); got != "/proj/b" {
		t.Errorf("Resolve 不对：%q", got)
	}
	if got := Resolve("../a"); got != "../a" {
		t.Errorf("根之上的 `..` 要保留：%q", got)
	}
	if got := Resolve(""); got != "." {
		t.Errorf("Resolve(\"\") = %q，期望 \".\"", got)
	}
}

func TestRelativeAndExpandUser(t *testing.T) {
	if !IsRelativeTo("/proj/src/a.py", "/proj") {
		t.Error("IsRelativeTo 该为真")
	}
	if IsRelativeTo("/other/a.py", "/proj") {
		t.Error("项目根之外不该算相对")
	}
	if !IsRelativeTo("/proj", "/proj") {
		t.Error("相等也算相对")
	}
	if got := RelativeTo("/proj/src/a.py", "/proj"); got != "src/a.py" {
		t.Errorf("RelativeTo 不对：%q", got)
	}
	if got := ExpandUser("~/proj/a", "/home/tester"); got != "/home/tester/proj/a" {
		t.Errorf("ExpandUser 不对：%q", got)
	}
	if got := ExpandUser("~", "/home/tester"); got != "/home/tester" {
		t.Errorf("ExpandUser(~) 不对：%q", got)
	}
	if got := Absolute("/proj", "src/a"); got != "/proj/src/a" {
		t.Errorf("Absolute 不对：%q", got)
	}
}
