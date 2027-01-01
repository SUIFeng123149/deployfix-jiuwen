package intake_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
)

// siblingTree 造一棵最小工程树，返回 root。
func siblingTree(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

// siblingWrite 写真文件（自动建父目录）。
func siblingWrite(t *testing.T, path string, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
}

func siblingGet(item *pyjson.Object, key string) string {
	value, present := item.Get(key)
	if !present {
		return ""
	}
	text, _ := value.(string)
	return text
}

func TestSiblingReposFindsRepoURLInSubdirDoc(t *testing.T) {
	root := siblingTree(t)
	siblingWrite(t, filepath.Join(root, "pom.xml"), "<project/>")
	siblingWrite(t, filepath.Join(root, "yudao-ui", "yudao-ui-admin-vue3", "README.md"),
		"基于 Vue3 + element-plus 实现的管理后台。仓库地址：\n\n"+
			"* Gitee：<https://gitee.com/yudaocode/yudao-ui-admin-vue3>\n"+
			"* GitHub：<https://github.com/yudaocode/yudao-ui-admin-vue3>\n")
	siblingWrite(t, filepath.Join(root, "yudao-ui", "yudao-ui-mall-uniapp", "README.md"),
		"商城会员端。仓库地址：<https://gitee.com/yudaocode/yudao-ui-mall-uniapp>\n")

	deps := intake.System(intake.SystemOptions{})
	items := deps.SiblingRepos(root)
	if len(items) != 2 {
		t.Fatalf("应当认出 2 个兄弟仓库（镜像去重后），实际 %d：%s", len(items), siblingDump(items))
	}
	sources := siblingGet(items[0], "source") + " " + siblingGet(items[1], "source")
	if !strings.Contains(sources, "yudao-ui-admin-vue3") ||
		!strings.Contains(sources, "yudao-ui-mall-uniapp") {
		t.Errorf("两个不同的仓库都要在列表里，实际 %q", sources)
	}
	if got := siblingGet(items[0], "kind"); got != "frontend" {
		t.Errorf("kind 应当是 frontend，实际 %q", got)
	}
	if evidence := siblingGet(items[0], "evidence"); !strings.Contains(evidence, "README.md:") {
		t.Errorf("evidence 必须给 `文件:行`，实际 %q", evidence)
	}

	siblingWrite(t, filepath.Join(root, "yudao-ui", "yudao-ui-admin-vue3", "README.md"),
		"这里是前端目录的说明，没有任何仓库地址。\n")
	items = deps.SiblingRepos(root)
	if len(items) != 1 {
		t.Fatalf("删掉仓库地址后应当只剩 1 条，实际 %d：%s", len(items), siblingDump(items))
	}
	if got := siblingGet(items[0], "source"); !strings.Contains(got, "yudao-ui-mall-uniapp") {
		t.Errorf("剩下那条应当是不受影响的另一个仓库，实际 %q", got)
	}
}

func TestSiblingReposFindsMissingComposeBuildContext(t *testing.T) {
	root := siblingTree(t)
	siblingWrite(t, filepath.Join(root, "docker-compose.yml"),
		"services:\n"+
			"  server:\n"+
			"    build:\n"+
			"      context: ./yudao-server/\n"+
			"  admin:\n"+
			"    build:\n"+
			"      context: ./yudao-ui-admin\n")
	items := intake.System(intake.SystemOptions{}).SiblingRepos(root)
	if len(items) != 2 {
		t.Fatalf("应当认出 2 条缺失的构建上下文，实际 %d：%s", len(items), siblingDump(items))
	}
	paths := []string{siblingGet(items[0], "missing_path"), siblingGet(items[1], "missing_path")}
	joined := strings.Join(paths, "|")
	if !strings.Contains(joined, "yudao-server") || !strings.Contains(joined, "yudao-ui-admin") {
		t.Errorf("missing_path 应当逐条给出 compose 里声明的路径，实际 %q", joined)
	}
	if evidence := siblingGet(items[0], "evidence"); !strings.Contains(evidence, "docker-compose.yml#") {
		t.Errorf("evidence 应当给 `文件#服务名`，实际 %q", evidence)
	}

	if err := os.MkdirAll(filepath.Join(root, "yudao-server"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "yudao-ui-admin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if items := intake.System(intake.SystemOptions{}).SiblingRepos(root); len(items) != 0 {
		t.Errorf("两个目录都建出来之后不该再有候选，实际 %d：%s", len(items), siblingDump(items))
	}
}

func TestSiblingReposFindsGitmodules(t *testing.T) {
	root := siblingTree(t)
	siblingWrite(t, filepath.Join(root, ".gitmodules"),
		"[submodule \"web\"]\n\tpath = web\n\turl = https://github.com/acme/web-console.git\n")

	items := intake.System(intake.SystemOptions{}).SiblingRepos(root)
	if len(items) != 1 {
		t.Fatalf("应当认出 1 个子模块，实际 %d：%s", len(items), siblingDump(items))
	}
	if got := siblingGet(items[0], "source"); !strings.HasSuffix(got, "web-console.git") {
		t.Errorf("source 应当是 .gitmodules 里的 url，实际 %q", got)
	}
	if evidence := siblingGet(items[0], "evidence"); !strings.HasPrefix(evidence, ".gitmodules:") {
		t.Errorf("evidence 应当指 .gitmodules，实际 %q", evidence)
	}
}

func TestSiblingReposDoesNotGuess(t *testing.T) {
	root := siblingTree(t)
	siblingWrite(t, filepath.Join(root, "README.md"),
		"# 芋道源码\n\n文档地址：https://doc.iocoder.cn/\n官网：https://www.iocoder.cn/\n")
	siblingWrite(t, filepath.Join(root, "script", "docker", "docker-compose.yml"),
		"services:\n  mysql:\n    image: mysql:8\n")
	siblingWrite(t, filepath.Join(root, "yudao-ui", "README.md"),
		"前端目录占位说明（没有仓库地址）。\n")

	items := intake.System(intake.SystemOptions{}).SiblingRepos(root)
	if len(items) != 0 {
		t.Errorf("只有文档站链接时**不许猜**出候选，实际 %d：%s", len(items), siblingDump(items))
	}
}

func TestSiblingReposEmptyOnMissingRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "not-created-yet")
	items := intake.System(intake.SystemOptions{}).SiblingRepos(root)
	if items == nil {
		t.Fatal("必须是**空列表**（不是 nil）—— 长度与存在性都是契约")
	}
	if len(items) != 0 {
		t.Errorf("目录不存在时应当回空，实际 %d：%s", len(items), siblingDump(items))
	}
}

func TestSiblingReposRejectsNonRepoLinks(t *testing.T) {
	root := siblingTree(t)
	siblingWrite(t, filepath.Join(root, "sql", "tools", "README.md"),
		"# 工具\n\n"+
			"- 本项目 issue 地址：https://gitee.com/zhijiantianya/ruoyi-vue-pro/issues\n"+
			"- 参考文档页：https://github.com/oceanbase/docker-images/blob/main/oceanbase-ce/README_CN.md\n"+
			"- 官方文档站：https://doc.iocoder.cn/\n"+
			"- 官网：https://www.iocoder.cn/\n")

	deps := intake.System(intake.SystemOptions{})
	if items := deps.SiblingRepos(root); len(items) != 0 {
		t.Fatalf("issue 地址 / blob 文档页 / 文档站都不该算候选，实际 %d：%s",
			len(items), siblingDump(items))
	}

	siblingWrite(t, filepath.Join(root, "third_party", "README.md"),
		"依赖的仓库：https://gitlab.com/group/sub/repo.git\n")
	items := deps.SiblingRepos(root)
	if len(items) != 1 {
		t.Fatalf("带 .git 的多段地址应当被认出，实际 %d：%s", len(items), siblingDump(items))
	}
	if got := siblingGet(items[0], "source"); !strings.HasSuffix(got, "repo.git") {
		t.Errorf("source 应当是那条 .git 地址，实际 %q", got)
	}
	if _, present := items[0].Get("kind"); present {
		t.Error("认不出 kind 时**不许写这个键**（不猜：空串不是答案）")
	}
}

func TestSiblingReposSkipsDependencyDirs(t *testing.T) {
	root := siblingTree(t)
	// 真正的兄弟仓库指针（必须留）。
	siblingWrite(t, filepath.Join(root, "yudao-ui", "yudao-ui-admin-vue3", "README.md"),
		"仓库地址：<https://gitee.com/yudaocode/yudao-ui-admin-vue3>\n")
	siblingWrite(t, filepath.Join(root, "node_modules", "left-pad", "README.md"),
		"# left-pad\n\nrepository: https://github.com/stevemao/left-pad\n")
	// 依赖目录自己那一层的文档也挡（`node_modules/README.md` 这种东西也真实存在）。
	siblingWrite(t, filepath.Join(root, "node_modules", "README.md"),
		"https://github.com/npm/cli\n")
	// Python 侧的同类：站点包 / 虚拟环境。
	siblingWrite(t, filepath.Join(root, ".venv", "lib", "README.md"),
		"https://github.com/python/cpython\n")
	// 产物目录。
	siblingWrite(t, filepath.Join(root, "dist", "web", "README.md"),
		"https://github.com/acme/bundled-web\n")

	items := intake.System(intake.SystemOptions{}).SiblingRepos(root)
	if len(items) != 1 {
		t.Fatalf("依赖/产物目录里的 README 都不该算交付单元，应当只剩 1 条，实际 %d：%s",
			len(items), siblingDump(items))
	}
	if got := siblingGet(items[0], "source"); !strings.Contains(got, "yudao-ui-admin-vue3") {
		t.Errorf("剩下的应当是那个真兄弟仓库，实际 %q", got)
	}

	siblingWrite(t, filepath.Join(root, "third_party", "left-pad", "README.md"),
		"# left-pad\n\nrepository: https://github.com/stevemao/left-pad\n")
	items = intake.System(intake.SystemOptions{}).SiblingRepos(root)
	if len(items) != 2 {
		t.Fatalf("普通目录下的同一份 README 应当被认出来，实际 %d：%s",
			len(items), siblingDump(items))
	}
	sources := siblingGet(items[0], "source") + " " + siblingGet(items[1], "source")
	if !strings.Contains(sources, "left-pad") {
		t.Errorf("挪出依赖目录之后必须认出来（否则这条判据挡过头了）：%q", sources)
	}
}

func TestSiblingReposNamesTheUnitAfterTheRepoSiteNotTheDirectory(t *testing.T) {
	root := siblingTree(t)
	siblingWrite(t, filepath.Join(root, "RuoYi-Vue3", "package.json"), `{"name":"ruoyi-vue3"}`)
	siblingWriteGitConfig(t, filepath.Join(root, "RuoYi-Vue3"),
		"https://gitcode.com/yangzongzhuan/RuoYi-Vue3.git")
	siblingWrite(t, filepath.Join(root, "RuoYi-Vue3", "README.md"),
		"* 本仓库为前端技术栈 Vue3 版本。\n"+
			"* 配套后端代码仓库地址[RuoYi-Vue](https://gitee.com/y_project/RuoYi-Vue) 或 "+
			"[RuoYi-Vue-fast](https://gitcode.com/yangzongzhuan/RuoYi-Vue-fast) 版本。\n"+
			"![star](https://gitee.com/y_project/RuoYi-Vue/stargazers)\n")

	items := intake.System(intake.SystemOptions{}).SiblingRepos(root)
	if len(items) != 2 {
		t.Fatalf("两条后端地址 ⇒ 应当 2 条，实际 %d：%s", len(items), siblingDump(items))
	}
	for index, want := range []string{"RuoYi-Vue", "RuoYi-Vue-fast"} {
		if got := siblingGet(items[index], "label"); got != want {
			t.Errorf("第 %d 条 label 应当是地址末段 %q，实际 %q（不许拿目录名当交付单元名）",
				index+1, want, got)
		}
		if got := siblingGet(items[index], "source"); !strings.HasSuffix(got, "/"+want) {
			t.Errorf("第 %d 条 source 应当指向 %q，实际 %q", index+1, want, got)
		}
		if got := siblingGet(items[index], "kind"); got != "backend" {
			t.Errorf("第 %d 条 kind 应当由地址末段推断出 backend，实际 %q", index+1, got)
		}
	}
	for _, item := range items {
		if siblingGet(item, "label") == "RuoYi-Vue3" {
			t.Fatalf("把目录名当成交付单元名了（正是事故里的误报）：%s", siblingDump(items))
		}
	}

	siblingWrite(t, filepath.Join(root, "RuoYi-Vue3", "README.md"),
		"* 前端仓库地址：<https://gitcode.com/yangzongzhuan/RuoYi-Vue3>\n")
	if items := intake.System(intake.SystemOptions{}).SiblingRepos(root); len(items) != 0 {
		t.Fatalf("指回自己的地址不算另一个交付单元，实际 %d：%s", len(items), siblingDump(items))
	}
}

// siblingDump 给失败信息用（把候选折成一行，便于一眼看出多认了什么）。
func siblingDump(items []*pyjson.Object) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, "{"+siblingGet(item, "label")+"|"+siblingGet(item, "kind")+"|"+
			siblingGet(item, "source")+siblingGet(item, "missing_path")+"|"+
			siblingGet(item, "evidence")+"}")
	}
	return strings.Join(parts, " ")
}
