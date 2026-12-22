package release

import (
	"path/filepath"
	"strings"
	"testing"
)

// `relativeTo` 的**单元级**回归（P4 第十一块 · E 轨）。
//
// 它是 Windows 真机验收抓到的那处缺陷的**最小判据**：旧实现拿**原始字符串**做前缀匹配，
// 于是"两个等价写法"（`./`、重复分隔符、Windows 上 `/` 与 `\`）只要写法不同就算不出来。
// 参考实现是 `pathlib`：这些写法它**全都认**。
func TestRelativeToNormalizesEquivalentForms(t *testing.T) {
	sep := string(filepath.Separator)
	cases := []struct {
		path, root, want string
	}{
		{"/a/b/c", "/a/b", "c"},
		{"/a/b/c", "/a/b/", "c"},
		{"/a/./b/c", "/a/b/", "c"},
		{"/a/b//c", "/a/b", "c"},
		// **不相对**时回空串（参考实现抛 `ValueError`，调用方据此看到"没算出来"）。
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
	// 返回值统一是 **posix 形态**（`.cmd` 正文那一步自己 `filepath.FromSlash`）。
	if got := relativeTo("/a/b/c", "/a/b"); strings.Contains(got, "\\") {
		t.Errorf("归一后的相对路径不该带反斜杠：%q", got)
	}
}
