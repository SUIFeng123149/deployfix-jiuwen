package web

import (
	"testing"

	"deployfix/src/internal/reuse"
)

func TestRepoURLJudgementsAreDeliberatelyDifferent(t *testing.T) {
	for _, item := range []struct {
		location     string
		webExpects   bool
		reuseExpects bool
		why          string
	}{
		{"https://github.com/a/b", true, true, "两份都认（这是它们唯一真正重叠的那一块）"},
		{"git@github.com:a/b.git", true, true, "scp 形状：两份都认"},
		{"ssh://git@host/a", true, true, "ssh scheme：两份都认"},
		{"ftp://host/a", true, false,
			"任意 scheme 通配 vs 固定六前缀白名单 —— **两份结论相反**"},
		{"svn://host/a", true, false, "同上（web 只问\"不是本机目录\"，不问 git 认不认）"},
		{"HTTPS://GITHUB.COM/A/B", true, true,
			"reuse 折小写后仍命中 `https://`；web 的正则本来就对大小写不敏感"},
		{"HTTP://HOST/A", true, true, "同上（前缀表里 `http://` 也在）"},
		{"FTP://HOST/A", true, false,
			"折小写也救不了它：`ftp://` 不在那固定六条里 —— **两份结论相反**"},
		{"git@Host:Owner/Repo", true, true, "scp 形状两边都认（reuse 折小写后命中 `git@`）"},
		{"GIT@Host:Owner/Repo", false, true,
			"反方向的不一致：web 的 `git@` 是**字面量**（大小写敏感）而 reuse 折小写 —— 两份相反"},
		{"D:\\work\\demo", false, false, "Windows 本机路径：两份都不认（reuse 那条还被金标冻着）"},
		{"/home/tester/demo", false, false, "POSIX 本机路径：两份都不认"},
		{"", false, false, "空串：两份都不认"},
		{"  https://github.com/a/b  ", true, true,
			"两边都裁剪空白（web 只 `TrimSpace`；reuse 按 ASCII 空白集 `\" \\t\\n\\r\\v\\f\"`）"},
	} {
		webGot := IsRepoURL(item.location)
		narrowed := item.location
		reuseGot := reuse.IsRepoURL(&narrowed)
		if webGot != item.webExpects {
			t.Errorf("web.IsRepoURL(%q) = %v，应 %v（%s）",
				item.location, webGot, item.webExpects, item.why)
		}
		if reuseGot != item.reuseExpects {
			t.Errorf("reuse.IsRepoURL(%q) = %v，应 %v（%s）",
				item.location, reuseGot, item.reuseExpects, item.why)
		}
	}
	if len(reuse.RepoURLPrefixes) != 6 {
		t.Errorf("reuse.RepoURLPrefixes 有 %d 条（金标冻着 6 条）：%v",
			len(reuse.RepoURLPrefixes), reuse.RepoURLPrefixes)
	}
	// web 那一份必须是"任意 scheme 通配"：`ftp://` 认了才算没被悄悄换成前缀表。
	if !IsRepoURL("ftp://host/a") {
		t.Error("web.IsRepoURL 不再认任意 scheme —— 是不是被改成调 reuse 的前缀表了？" +
			"（那是界面行为变更，不是重构；见 docs/dev/go-architecture.md §12.17 的登记）")
	}
}
