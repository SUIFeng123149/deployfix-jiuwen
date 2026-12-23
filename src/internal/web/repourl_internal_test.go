package web

import (
	"testing"

	"deployfix/src/internal/reuse"
)

// 两份同名 `IsRepoURL` **是有意不同的两件事**，不是待去重的重复实现
// （`handoff/CURRENT.md` 在册候选 ④）。
//
// 这一组用例把**差异本身**钉住：谁哪天把两份"顺手合一"了，这里就该红，
// 而不是等到界面上 `ftp://…` 的判定悄悄变了一个方向才发现。
//
// ── 两份的分工（判据不同 ⇒ 语义本来就不能合并）────────────────────────────────
//
//  1. `web.IsRepoURL`（`deployfix/src/internal/web/attach.go:76-79`）判的是
//     **"这个 location 要不要去 clone"**：任意 scheme（`[A-Za-z][A-Za-z0-9+.-]*://`）
//     或 scp 形状 `git@` 就算 —— `ftp://` / `svn://` 一律 true（git 认不认那是 git 的事，
//     这一步只负责"它不是本机目录，走 clone 那条路"）；**保留大小写**、只 `TrimSpace`。
//  2. `reuse.IsRepoURL`（`deployfix/src/internal/reuse/reuse.go:339-351`）复刻参考实现的
//     `is_repo_url`，判的是**"这个来源算不算仓库/网址（而不是本机目录）"** —— 比的是
//     `RepoURLPrefixes` 那**固定六条**前缀，其余一律 false；**先折小写**、按 ASCII 空白集裁剪；
//     它还要进金标（`exports.go:46` 的 `REPO_URL_PREFIXES` 冻在
//     `src/testdata/golden/reuse/expected.json`），改一个前缀就是契约变更。
//
// **结论**：两份都留着，谁都不调谁；要变的只有"有人误以为它们是重复实现"这种想法。
func TestRepoURLJudgementsAreDeliberatelyDifferent(t *testing.T) {
	// 同一批输入，两份给出**相反**结论的那几条 —— 这正是"不能合并"的证据。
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
	// 前缀表本身进金标（`exports.go:46`）⇒ 顺手把它钉在这里：改它 = 契约变更，
	// 不是"顺手补一条前缀"。web 那份**不该**去用它（用了就等于把两份合成一份）。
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
