package release

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRelativeToNormalizesEquivalentForms(t *testing.T) {
	sep := string(filepath.Separator)
	cases := []struct {
		path, root, want string
	}{
		{"/a/b/c", "/a/b", "c"},
		{"/a/b/c", "/a/b/", "c"},
		{"/a/./b/c", "/a/b/", "c"},
		{"/a/b//c", "/a/b", "c"},
		{"/a/bc", "/a/b", ""},
		{"/a/b", "/a/b", ""},
		{"/other/c", "/a/b", ""},
	}
	for _, item := range cases {
		if got := relativeTo(item.path, item.root); got != item.want {
			t.Errorf("relativeTo(%q, %q) = %q，期望 %q", item.path, item.root, got, item.want)
		}
	}
	// 宿主形态自洽：`<root><sep><rest>` 必须算得出来（Windows 上就是反斜杠那一档）。
	hostRoot := "/x" + sep + "y"
	if got := relativeTo(hostRoot+sep+"z", hostRoot); got != "z" {
		t.Errorf("宿主形态（%q）算不出来：%q", hostRoot, got)
	}
	if got := relativeTo("/a/b/c", "/a/b"); strings.Contains(got, "\\") {
		t.Errorf("归一后的相对路径不该带反斜杠：%q", got)
	}
}
