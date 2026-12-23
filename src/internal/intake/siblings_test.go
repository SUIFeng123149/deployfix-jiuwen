package intake_test

// 交付面探测（`SiblingRepos`）的判据 —— **真文件、真目录、真 io**，不打桩。
//
// 三条反证必须能"第一遍就红"（`go-architecture.md` §10.4 第 208 条）：
//  1. 把 README 里那行仓库地址删掉 ⇒ 该候选必须消失；
//  2. 把 compose 声明的 `build.context` 目录**建出来** ⇒ 该候选必须消失；
//  3. 只有文档站链接（真实事故里那个 `https://doc.iocoder.cn/`）⇒ **必须回空**（认不出不猜）。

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

// siblingGet 读候选里的一个键（不在 → ""）。
func siblingGet(item *pyjson.Object, key string) string {
	value, present := item.Get(key)
	if !present {
		return ""
	}
	text, _ := value.(string)
	return text
}

// TestSiblingReposFindsRepoURLInSubdirDoc 复刻真实形状：`yudao-ui/<前端仓库名>/README.md`
// 里写着「仓库地址：<url>」⇒ 必须被认出来，并带 `文件:行` 证据。
//
// 顺带钉住**去重口径**：同一份 README 里 Gitee 与 GitHub **两个镜像**只算**一条**
// （否则 ruoyi-vue-pro 的 5 个前端会变成 10 条候选，用户面对两倍噪声）。
func TestSiblingReposFindsRepoURLInSubdirDoc(t *testing.T) {
	root := siblingTree(t)
	siblingWrite(t, filepath.Join(root, "pom.xml"), "<project/>")
	siblingWrite(t, filepath.Join(root, "yudao-ui", "yudao-ui-admin-vue3", "README.md"),
		"基于 Vue3 + element-plus 实现的管理后台。仓库地址：\n\n"+
			"* Gitee：<https://gitee.com/yudaocode/yudao-ui-admin-vue3>\n"+
			"* GitHub：<https://github.com/yudaocode/yudao-ui-admin-vue3>\n")
	// 第二个**不同的**仓库：用来反证"去重没有去过头"。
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

	// ── 反证①：把 vue3 那份 README 里的仓库地址删掉 ⇒ 那条候选必须消失（只剩另一个）──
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

// TestSiblingReposFindsMissingComposeBuildContext 真实事故的**主证据**：
// compose 的 `build.context` 声明了一个仓库里不存在的目录 ⇒ 交付面被切走。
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
	// `./yudao-server/` 与 `./yudao-ui-admin` 都**不建** ⇒ 两条候选。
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

	// ── 反证②：把目录**建出来** ⇒ 这条声明就自洽了，候选必须消失 ──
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

// TestSiblingReposFindsGitmodules 真子模块（`.gitmodules`）—— 最硬的那一条证据。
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

// TestSiblingReposDoesNotGuess 认不出就**不猜**（与 `internal/stackid` 同一条纪律）。
//
// 这里两个坑都是真实事故里的：① 给出的是**文档站**（`https://doc.iocoder.cn/`）而不是仓库；
// ② 根目录自己的 README 讲的是"这个仓库自己"，**不是**兄弟仓库指针。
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

// TestSiblingReposEmptyOnMissingRoot root 不存在 ⇒ 空列表（不是 nil，也不是报错）。
//
// 这条同时是 `acceptance/311` ③.1（`questionIDs == "deploy_dir,port"`）能保持绿的前提：
// 模板形态那一刻工程目录**还没落盘**，这里必须如实回空。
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

// TestSiblingReposRejectsNonRepoLinks 钉住**真机实测踩到的两条假阳性**：
// 链接形状像仓库、其实不是"另一个仓库"。判据收紧的依据就在这个用例里，谁放宽谁红。
//
// 实测来源：拿 ruoyi-vue-pro 真跑第一版，7 条候选里混进
//
//	① `…/ruoyi-vue-pro/issues`（**本项目自己的 issue 地址**，写在 `.gitee/ISSUE_TEMPLATE.zh-CN.md`）
//	② `…/docker-images/blob/main/oceanbase-ce/README_CN.md`（**别人的文档页**，写在 `sql/tools/README.md`）
//
// 收紧成"必须是 `owner/repo` 形状的仓库根"之后，5 个真前端仓库一条不少、这两条被挡掉。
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

	// 反证的另一半：带 `.git` 的写法（含 GitLab 子组的多段路径）**必须认**，
	// 否则这条收紧就变成了"把真仓库也一起挡掉"。顺带钉"kind 认不出就不写这个键"。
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

// TestSiblingReposSkipsDependencyDirs v0.56.99（P1-④）：`<依赖目录>/<包名>/README.md`
// **不是**交付单元 —— 每个 npm 包的 README 里都有 `repository: https://github.com/…`，
// 不跳的话用户会看到几十条"从未进入部署范围"的纯噪声，真正的兄弟仓库淹在里面。
//
// 反证（判别性）：把**同一份** README 挪到一个普通目录下 ⇒ 必须**又被认出来**。
// 这一半证明挡掉的是"依赖目录"这件事本身，而不是把 URL 一起挡了。
func TestSiblingReposSkipsDependencyDirs(t *testing.T) {
	root := siblingTree(t)
	// 真正的兄弟仓库指针（必须留）。
	siblingWrite(t, filepath.Join(root, "yudao-ui", "yudao-ui-admin-vue3", "README.md"),
		"仓库地址：<https://gitee.com/yudaocode/yudao-ui-admin-vue3>\n")
	// 依赖包的 README（必须被挡）——写到两层，正好是这条扫描会走到的深度。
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

	// 判别性：同一份依赖 README 挪到普通目录下 ⇒ 必须认出来（证明挡的是目录名）。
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

// TestSiblingReposNamesTheUnitAfterTheRepoSiteNotTheDirectory v0.56.106（真机事故 s492ac7e53a）：
// 交付单元名必须取**地址末段**，不是"指针写在哪个目录里"。
//
// 现场逐字复刻：用户给的 `D:\LabSystem` 起手是空目录，agent 自己把前端仓库 clone 成
// `D:\LabSystem\RuoYi-Vue3\`；那个目录的 README 第 15 行写着配套后端
// `https://gitee.com/y_project/RuoYi-Vue`。旧实现 `label := baseName(dir)` 于是把这条指针
// 登记成名为 `RuoYi-Vue3` 的交付单元 —— 恰好是**本次唯一真正部署起来**的那个单元，终局对账
// 把它报成「从未进入部署范围」，而真正缺的后端一个字都没提。
//
// 两条反证都要能第一遍就红：
//  1. 地址末段是**这个目录自己的 remote**（`.git/config`）⇒ 必须不收（README 指回自己是自述，
//     不是"还有另一个仓库"）；
//  2. 目录名认不出角色、地址末段认得出 ⇒ `kind` 要退到地址末段（别为了改名把 kind 丢了）。
func TestSiblingReposNamesTheUnitAfterTheRepoSiteNotTheDirectory(t *testing.T) {
	root := siblingTree(t)
	// 现场形状：root 自己**不是**仓库（用户给的空目录），仓库套在子目录里。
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
	// 真机最刺眼的那个错名字：`RuoYi-Vue3`（= 已部署成功的那个前端）**一个都不许出现**。
	for _, item := range items {
		if siblingGet(item, "label") == "RuoYi-Vue3" {
			t.Fatalf("把目录名当成交付单元名了（正是事故里的误报）：%s", siblingDump(items))
		}
	}

	// ── 反证①：地址末段就是本目录自己的 remote ⇒ 不收 ──
	// （README 里指回自己是这个仓库的自述：`RuoYi-Vue3/stargazers` 徽章、`RuoYi-Vue3` 的对比表，
	// 真实 README 里这两种写法都很常见。）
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
