package pytext

import "testing"

// 包内单测：`SplitLines` 的边界字符集（金标只能覆盖有限的样本，这里把规则本身钉死）。
func TestSplitLinesBoundaries(t *testing.T) {
	got := SplitLines("a\nb\r\nc\vd\x1ce\u0085f\u2028g\u2029h")
	want := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	if len(got) != len(want) {
		t.Fatalf("边界数不对：%q（期望 %d 段）", got, len(want))
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("第 %d 段：%q ≠ %q", index, got[index], want[index])
		}
	}
	if lines := SplitLines(""); len(lines) != 0 {
		t.Fatalf("空串应给空切片：%q", lines)
	}
	if lines := SplitLines("abc"); len(lines) != 1 || lines[0] != "abc" {
		t.Fatalf("无换行：%q", lines)
	}
	if lines := SplitLines("a\n"); len(lines) != 1 || lines[0] != "a" {
		t.Fatalf("结尾换行不该产生空尾元素：%q", lines)
	}
	if lines := SplitLines("a\n\nb"); len(lines) != 3 || lines[1] != "" {
		t.Fatalf("中间的空行要保留：%q", lines)
	}
	if lines := SplitLines("\n"); len(lines) != 1 || lines[0] != "" {
		t.Fatalf("只有一个换行 = 一个空行：%q", lines)
	}
}

// TestRepr 钉住 Python `repr(str)` 的引号选择与转义（文案里会原样出现）。
func TestRepr(t *testing.T) {
	cases := []struct{ in, want string }{
		{"abc", "'abc'"},
		{"it's", `"it's"`},
		{`say "hi"`, `'say "hi"'`},
		{`it's "x"`, `'it\'s "x"'`},
		{"a\\b", `'a\\b'`},
		{"a\nb", `'a\nb'`},
		{"a\tb", `'a\tb'`},
		{"a\x00b", `'a\x00b'`},
		{"中文", "'中文'"},
		{"", "''"},
	}
	for _, item := range cases {
		if got := Repr(item.in); got != item.want {
			t.Errorf("Repr(%q) = %s，期望 %s", item.in, got, item.want)
		}
	}
}

// TestQuote 钉住 `shlex.quote` 的三条分支（安全字符 / 空串 / 单引号转义）。
func TestQuote(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "''"},
		{"python3", "python3"},
		{"/usr/bin/python3.11", "/usr/bin/python3.11"},
		{"a@b:c,d=e%f+g-h_i", "a@b:c,d=e%f+g-h_i"},
		{"a b", "'a b'"},
		{"it's", `'it'"'"'s'`},
		{"$HOME", "'$HOME'"},
		{"中文路径", "'中文路径'"},
		{"~/x", "'~/x'"},
	}
	for _, item := range cases {
		if got := Quote(item.in); got != item.want {
			t.Errorf("Quote(%q) = %s，期望 %s", item.in, got, item.want)
		}
	}
}

// TestTruncateRunes 按字符（不是字节）截断 —— 中文路径两侧都不会被切坏。
func TestTruncateRunes(t *testing.T) {
	if got := TruncateRunes("中文路径", 2); got != "中文" {
		t.Errorf("按字符截断：%q", got)
	}
	if got := TruncateRunes("abc", 10); got != "abc" {
		t.Errorf("短于上限时原样返回：%q", got)
	}
	if got := TruncateRunes("abc", 0); got != "" {
		t.Errorf("上限 0 → 空串：%q", got)
	}
	// 负数**不许 panic**（2026-11-03 收敛：全树 21 份同义实现里 16 份会在这里
	// slice bounds out of range，而 limit 来自配置 ⇒ 一个写错的负数能把整条会话打成 ERROR）。
	if got := TruncateRunes("abc", -5); got != "abc" {
		t.Errorf("负数上限 → 原样返回（不许 panic）：%q", got)
	}
	if got := TailRunes("abcdef", -1); got != "abcdef" {
		t.Errorf("TailRunes 负数上限 → 原样返回：%q", got)
	}
}

// TestTailRunes 复刻 text[-n:]：按字符从尾部切，短于上限时原样返回。
func TestTailRunes(t *testing.T) {
	if got := TailRunes("中文路径", 2); got != "路径" {
		t.Errorf("按字符从尾部切：%q", got)
	}
	if got := TailRunes("abc", 10); got != "abc" {
		t.Errorf("短于上限时原样返回：%q", got)
	}
	if got := TailRunes("abc", 0); got != "" {
		t.Errorf("上限 0 → 空串：%q", got)
	}
}

// TestPathName 钉住 `PurePosixPath(p).name` 的四条容易写错的语义（尾随斜杠 / `.` 分量 /
// 空串与纯斜杠 / Windows 反斜杠不是分隔符）。
func TestPathName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"/bin/bash", "bash"},
		{"/usr/bin/zsh/", "zsh"},
		{"/usr//bin//sh", "sh"},
		{"bash", "bash"},
		{"", ""},
		{"/", ""},
		{".", ""},
		{"a/./b", "b"},
		{"..", ".."},
		{"a/..", ".."},
		{`C:\Windows\system32\cmd.exe`, `C:\Windows\system32\cmd.exe`},
		{"/c/Windows/cmd.exe", "cmd.exe"},
		{"中文/脚本.sh", "脚本.sh"},
	}
	for _, item := range cases {
		if got := PathName(item.in); got != item.want {
			t.Errorf("PathName(%q) = %q，期望 %q", item.in, got, item.want)
		}
	}
}
