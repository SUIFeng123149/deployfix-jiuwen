package intake

import (
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// ── 交付面探测：兄弟仓库候选（v0.56.76）─────────────────────────────────────────
//
// # 要解决的问题（用户原话）
//
// 「我给 deployfix 一个地址，其中包含前端和后端，但是是分离的仓库，正常来讲应该询问用户需要部署
// 哪些吧，而不是自己闷头干只弄出来一个后端，然后直接把前端丢了」。
//
// # 真实事故（2026-09-30，会话 s19f62ceb0b）
//
// ruoyi-vue-pro 的前端在 **5 个独立仓库**里，而 agent 手里**已经有全部证据**却没用上：
//   ① 它自己写下过「compose 的 `build.context` 指向 `./yudao-server/`、`./yudao-ui-admin`，
//      这两个目录在仓库里不存在」—— 只当成"compose 不能直接构建"的原因，**没有升级成
//      "这个项目还有别的仓库"的结论**；
//   ② `yudao-ui/*/README.md` 里 5 个「仓库地址：gitee.com/yudaocode/yudao-ui-admin-vue3」也没被利用。
// 结果是范围被静默缩到一个后端，只在结论里提了一句"前端未部署"。
//
// # 纪律：**只认显式证据，认不出就不猜**（与 `internal/stackid` 同一条）
//
// 没有证据的候选**一律不进列表**。三条证据源（按可信度排序，保序去重）：
//
//	① `.gitmodules` —— 真子模块（`path` + `url`）；
//	② 子目录的**顶层** `*.md` 里的 git 仓库地址（`仓库地址：<url>` / `GitHub：<url>` / 裸 URL）；
//	③ compose 的 `services.*.build.context` 指向**仓库里不存在的目录** ——
//	   "交付面被切走了"的强信号（yudao 正中这条）。
//
// 每一条都带 `evidence`（`文件:行`，compose 那条给 `文件#服务名`）—— 用户与模型都能自己复核，
// 这也正是"能写守卫、能做反证"的前提。

// SiblingRepoKindMarkers 是 `kind` 的**唯一**推断表（白名单，认不出就留空 —— 不猜）。
//
// 顺序即契约：先命中的赢。标记按"目录名 / 标签"做**大小写不敏感的子串**匹配。
var SiblingRepoKindMarkers = []struct {
	Kind    string
	Markers []string
}{
	{"frontend", []string{"ui", "frontend", "front-end", "web", "admin", "vue", "react",
		"uniapp", "h5", "portal", "console"}},
	{"backend", []string{"backend", "back-end", "server", "service", "api", "gateway"}},
}

// SiblingRepoDocGlobs 子目录里允许出现"仓库地址"的文档（**只顶层一层**，不递归 ——
// 递归会在 node_modules 那种体量上炸掉，而真实项目的这类指针都写在顶层 README）。
var SiblingRepoDocGlobs = []string{"*.md", "*.MD", "*.markdown"}

// SiblingRepoSkipDirs 是"**往下一层看时**跳过"的目录（全小写，按 basename 比）。
//
// 为什么非有不可（P1-④，v0.56.99）：`siblingFromSubdirDocs` 扫的是**两层**子目录的顶层
// `*.md`，而 `<依赖目录>/<包名>/README.md` 正是最典型的一层 —— npm 包的 README 里几乎
// 都有 `repository: https://github.com/<owner>/<repo>`，于是**每装一个依赖就可能多一个
// "交付单元"**：用户会看到「本次探测到 37 个交付单元从未进入部署范围」这种纯噪声，
// 而真正的兄弟仓库（ruoyi 那 5 个前端）淹没在里面。
//
// 与 `reuse.PruneDirs`（"走查源码时跳过的目录"）是**同一族事实**，但此处**只收高置信**的
// 依赖/产物/缓存目录：判错一个"其实是真兄弟仓库"的目录 = 少报一个交付单元，
// 而少报的代价正是这条链要解决的问题本身 ⇒ **宁缺勿滥**。
// （既不改 `reuse.PruneDirs` 去共享：那两个包之间没有依赖方向，且那份表的语义是"重装依赖
// 检查时的剪枝"，与这里的"文档扫描不该进"并不完全重合。）
var SiblingRepoSkipDirs = map[string]bool{
	// 依赖（各语言的包管理落点）
	"node_modules": true, "bower_components": true, "vendor": true, "site-packages": true,
	".venv": true, "venv": true, ".tox": true, ".eggs": true, "pods": true,
	// 产物
	"build": true, "dist": true, "target": true, "out": true, "bin": true, "obj": true,
	".next": true, ".nuxt": true, ".output": true, "coverage": true,
	// 缓存 / 工具 / VCS 内部
	".git": true, ".svn": true, ".hg": true, "__pycache__": true, ".cache": true,
	".pytest_cache": true, ".mypy_cache": true, ".ruff_cache": true, ".gradle": true,
	".mvn": true, ".terraform": true, ".deployfix": true, ".eval-session": true,
}

// SiblingRepoSchemes 认得的托管站（**显式清单**：不靠"看起来像 URL"这种模糊判据）。
//
// v0.56.103 补上 `gitcode.com`：两次真实事故（会话 `se10b382021` / `s9a53d4386f`）的靶子
// 项目正是从 `https://gitcode.com/yangzongzhuan/RuoYi-Vue3` clone 的，而它的 README 第 15 行
// 给出的后端备选之一 `RuoYi-Vue-fast` 也挂在 gitcode 上 —— 不收这个站会**少报一个交付单元**，
// 而那正是这条链要解决的问题本身。它仍然是**白名单**（形状闸门 `owner/repo` 一条不少）。
var SiblingRepoSchemes = []string{"github.com", "gitee.com", "gitlab.com", "bitbucket.org",
	"codeberg.org", "git.sr.ht", "gitea.com", "gitcode.com"}

// SiblingRepoReservedSegments 是"路径末段长得像仓库名、其实是站点功能页"的那些词。
//
// 只放**高置信**的（真机实测踩到 `…/ruoyi-vue-pro/issues` 与 `…/blob/…` 两条）。
var SiblingRepoReservedSegments = map[string]bool{
	"issues": true, "pulls": true, "blob": true, "tree": true, "wiki": true,
	"releases": true, "actions": true, "commit": true, "commits": true, "raw": true,
	"archive": true, "compare": true, "settings": true, "milestones": true,
	"labels": true, "packages": true, "sponsors": true, "security": true,
	"discussions": true, "search": true, "topics": true, "forks": true,
	"stars": true, "branches": true, "tags": true, "network": true, "pulse": true,
}

var (
	// 裸 URL（后续再按 SiblingRepoSchemes / `.git` 后缀判它是不是 git 仓库）。
	siblingURLRe = regexp.MustCompile(`https?://[^\s)\]>"'` + "`" + `]+`)
	// URL 结尾常见的中文标点/句点，取的时候要剥掉（否则 `…vue3。` 会带个句号）。
	siblingURLTrim = "。，、；：）】》”’.,;:)]}>\"'"
)

// SiblingRepos 返回 root 这个工程**交付面被切走**的候选（兄弟仓库），保序去重。
//
// 返回的每个对象只含**有证据**的键：
//
//	{"label": …, "kind": …, "source": <git 地址>, "missing_path": <compose 指向的缺失目录>,
//	 "evidence": "文件:行"}
//
// `kind` 认不出时**不写这个键**（而不是写个空串当答案）；`source` 与 `missing_path`
// 互斥地存在（前者=README 里的仓库地址，后者=compose 的 build.context）。
//
// `root` 不是目录、或三条证据一条都没有 ⇒ 返回**空列表**（不是 nil，键序与长度都是契约）。
func (d Deps) SiblingRepos(root string) []*pyjson.Object {
	items := []*pyjson.Object{}
	if !d.DetectFS.IsDir(root) {
		return items
	}
	seen := map[string]bool{}

	// 去重口径：按"**是不是同一个仓库**"去重，而不是按 URL 字符串。
	//
	// 为什么（真机实测）：同一份代码常同时挂 Gitee 与 GitHub，项目的 README 也习惯两个都列
	// （ruoyi-vue-pro 的 5 个前端就是 5×2=10 条 URL）。按 URL 去重会让用户面对两倍噪声；
	// 按末段名字去重得到 5 条，与"还有 5 个仓库"这个事实一致。**同名不同主的仓库会被折叠成
	// 一条** —— 这是有意的权衡（它们的标签本来就一样，分开列也分辨不出），代价是可能少报一条。
	add := func(label string, kind string, source string, missingPath string, evidence string) {
		key := ""
		switch {
		case source != "":
			key = "repo:" + siblingRepoKey(source)
		case missingPath != "":
			key = "path:" + strings.ToLower(strings.ReplaceAll(
				strings.TrimRight(missingPath, "/\\"), "\\", "/"))
		}
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		item := pyjson.NewObjectFrom(pyjson.F("label", label))
		if kind != "" {
			item.Set("kind", kind)
		}
		if source != "" {
			item.Set("source", source)
		}
		if missingPath != "" {
			item.Set("missing_path", missingPath)
		}
		item.Set("evidence", evidence)
		items = append(items, item)
	}

	// ① `.gitmodules`（真子模块）—— 最硬的证据，先收。
	d.siblingFromGitmodules(root, add)

	// ② 子目录顶层文档里的仓库地址。
	d.siblingFromSubdirDocs(root, add)

	// ③ compose 的 `build.context` 指向仓库内不存在的目录。
	d.siblingFromComposeContext(root, add)

	// ④（v0.56.103，P0-③）**root 顶层文档**里"配套后端/前端"的仓库地址 ——
	// 前三条都没命中时，这是"后端指针其实一直写在 README 上"的唯一落点。
	// 语义闸门两道（关系词 + 末段不得是本仓库自己），见 `backend.go` 文件头。
	d.siblingFromRootDocs(root, add)

	return items
}

// siblingRepoKey 把一个仓库地址折成"**是不是同一个仓库**"的键（末段名字，去 `.git`、转小写）。
//
// 见 `SiblingRepos` 里 `add` 那段注释：按末段而不是整条 URL，是为了把"同一仓库的多个镜像"
// 收成一条（Gitee + GitHub 双列是这类项目的常态）。
func siblingRepoKey(source string) string {
	trimmed := strings.TrimRight(source, "/")
	trimmed = strings.TrimSuffix(trimmed, ".git")
	if index := strings.LastIndexAny(trimmed, "/"); index >= 0 {
		trimmed = trimmed[index+1:]
	}
	return strings.ToLower(trimmed)
}

// siblingKindOf 从"标签 / 目录名"推断 kind；认不出返回 ""（**不猜**）。
func siblingKindOf(text string) string {
	lower := strings.ToLower(text)
	for _, entry := range SiblingRepoKindMarkers {
		for _, marker := range entry.Markers {
			if strings.Contains(lower, marker) {
				return entry.Kind
			}
		}
	}
	return ""
}

// siblingURLsIn 抽出一行里的 **git 仓库根地址**。
//
// 两道闸门，**宁缺勿滥**：
//
//	① **托管站白名单**（`SiblingRepoSchemes`）或 `.git` 后缀 —— 排除文档站/官网。
//	   （真实事故里那个 `https://doc.iocoder.cn/` 就是文档站，上一轮正是被它带偏的。）
//	② **必须是"仓库根"的形状**：路径恰好 `owner/repo`（末尾 `.git` 时放宽到 2–4 段，
//	   照顾 GitLab 子组与 `.gitmodules` 的写法）。
//
// 为什么要有 ②（**真机实测逼出来的**）：拿 ruoyi-vue-pro 真跑第一版，7 条候选里有 2 条
// 假阳性 —— `.gitee/ISSUE_TEMPLATE.zh-CN.md` 里的**本项目 issue 地址**
// （`…/ruoyi-vue-pro/issues`）与 `sql/tools/README.md` 里一条 **`/blob/` 文档页**
// （`…/docker-images/blob/main/…/README_CN.md`）。两者都不是"另一个仓库"，只是链接形状像。
// 收紧后这两条被挡掉，而 5 个真前端仓库一条不少。
//
// **有意的取舍**：URL 里带 3 段以上、又不以 `.git` 结尾的 GitLab 子组仓库会被漏掉
// （`.gitmodules` 里通常带 `.git` ⇒ 那条路不受影响）。宁可漏，不可猜。
func siblingURLsIn(line string) []string {
	out := []string{}
	for _, raw := range siblingURLRe.FindAllString(line, -1) {
		trimmed := strings.TrimRight(raw, siblingURLTrim)
		if trimmed == "" {
			continue
		}
		if siblingRepoSource(trimmed) {
			out = append(out, trimmed)
		}
	}
	return out
}

// siblingRepoSource 判一条 URL 是不是"仓库根地址"（见 `siblingURLsIn` 的两道闸门）。
func siblingRepoSource(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return false
	}
	host := strings.ToLower(parsed.Host)
	path := strings.Trim(parsed.Path, "/")
	if path == "" {
		return false
	}
	lowerPath := strings.ToLower(path)
	hasGitSuffix := strings.HasSuffix(lowerPath, ".git")
	if hasGitSuffix {
		path = path[:len(path)-len(".git")]
	}
	segments := strings.Split(strings.Trim(path, "/"), "/")
	if len(segments) < 2 || len(segments) > 4 {
		return false
	}
	if !hasGitSuffix && len(segments) != 2 {
		return false // 不带 .git 时只认 `owner/repo` 两段
	}
	if SiblingRepoReservedSegments[strings.ToLower(segments[len(segments)-1])] {
		return false // `…/issues`、`…/blob/…` 这类不是仓库根
	}
	if hasGitSuffix {
		return true // `.git` 是显式的仓库信号，托管站白名单可免
	}
	trimmedHost := strings.TrimPrefix(host, "www.")
	for _, scheme := range SiblingRepoSchemes {
		if trimmedHost == scheme || strings.HasSuffix(trimmedHost, "."+scheme) {
			return true
		}
	}
	return false
}

// siblingFromGitmodules 解析 `.gitmodules` 的 `[submodule "…"]` 块（`path` + `url`）。
func (d Deps) siblingFromGitmodules(root string, add func(string, string, string, string, string)) {
	path := joinPath(root, ".gitmodules")
	if !d.DetectFS.IsFile(path) {
		return
	}
	text, err := d.DetectFS.ReadText(path)
	if err != nil {
		return
	}
	name, url := "", ""
	flush := func(lineNo int) {
		if url != "" {
			label := name
			if label == "" {
				label = url
			}
			add(label, siblingKindOf(label), url, "", ".gitmodules:"+strconv.Itoa(lineNo))
		}
		name, url = "", ""
	}
	for index, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "[submodule"):
			flush(index) // 上一块收尾（行号给块的起始行，够定位）
			if start, end := strings.Index(trimmed, `"`), strings.LastIndex(trimmed, `"`); end > start+1 {
				name = trimmed[start+1 : end]
			}
		case strings.HasPrefix(trimmed, "url") && strings.Contains(trimmed, "="):
			url = strings.TrimSpace(strings.SplitN(trimmed, "=", 2)[1])
		}
	}
	flush(len(strings.Split(text, "\n")))
}

// siblingFromSubdirDocs 扫**两层**子目录的顶层文档，找里头的 git 仓库地址。
//
// 为什么是两层（真机实测的形状）：分离仓库的占位说明通常写在 `<容器>/<仓库名>/README.md`，
// 而那个容器目录自己**没有** README。ruoyi-vue-pro 就是这样 —— 5 个前端仓库的指针在
// `yudao-ui/yudao-ui-admin-vue3/README.md`，而 `yudao-ui/README.md` **根本不存在**
// （只扫一层会一条都认不出来，第一版实测正是这么红的）。
//
// 为什么不到第三层、也不 `RGlob`：真实项目的这类指针都写在顶层，而递归会在
// `node_modules` 那种体量上炸掉。**上限即纪律**。
//
// 为什么不扫 root 自己的 README：root 的 README 讲的是**这个仓库自己**（yudao 的
// 根 README 里是文档站 `https://doc.iocoder.cn/`），兄弟仓库的指针一定写在"那一块空位"上。
func (d Deps) siblingFromSubdirDocs(root string, add func(string, string, string, string, string)) {
	own := d.ownRepoNames(root)
	for _, level1 := range d.siblingSubdirs(root) {
		d.siblingDocsIn(root, level1, own, add)
		for _, level2 := range d.siblingSubdirs(level1) {
			d.siblingDocsIn(root, level2, own, add)
		}
	}
}

// siblingSubdirs 一层子目录（**排序**：枚举顺序 = 真机顺序，排序只为可复现）。
//
// v0.56.99（P1-④）：依赖/产物/缓存目录**不进**（见 `SiblingRepoSkipDirs`）——
// 不跳的话 `<依赖目录>/<包名>/README.md` 会把每个 npm 包的仓库地址都变成一条"交付单元"。
func (d Deps) siblingSubdirs(base string) []string {
	dirs := []string{}
	for _, child := range d.DetectFS.ListDir(base) {
		if !d.DetectFS.IsDir(child) {
			continue
		}
		if SiblingRepoSkipDirs[strings.ToLower(baseName(child))] {
			continue
		}
		dirs = append(dirs, child)
	}
	sort.Strings(dirs)
	return dirs
}

// siblingDocsIn 扫 `dir` 的**顶层**文档，把里面的 git 仓库地址按 `文件:行` 收下来。
//
// # 交付单元名取"地址末段"，**不是**目录名（v0.56.106，真机事故 s492ac7e53a）
//
// 真机现场：用户给的 `D:\LabSystem` 起手是空的，agent 自己把 `RuoYi-Vue3` clone 成了
// `D:\LabSystem\RuoYi-Vue3\`；而那个目录的 README 第 15 行写着**配套后端**
// `https://gitee.com/y_project/RuoYi-Vue`。旧的 `label := baseName(dir)` 于是把这条指针登记成
// 名为 **`RuoYi-Vue3`** 的交付单元 —— 恰好是本次**唯一真正部署起来**的那个单元。终局对账
// （`undeliveredUnitsOf`）本来就没批过计划 ⇒ 全算未交付 ⇒ 用户看到的第一句话是
// 「⚠ 未完成：本次探测到 1 个交付单元从未进入部署范围（RuoYi-Vue3）」，**指向的是已经跑起来的
// 那个前端**，而真正缺的后端一个字都没提。
//
// 两处修正（与 `siblingFromRootDocs` 同一口径，见 `backend.go` 文件头）：
//
//	① `label` 用地址末段（`siblingLabelOf`）—— 这条指针指的是**哪个仓库**，就用那个名字；
//	② 地址末段是**本仓库自己**（`.git/config` 的 remote 末段）⇒ 不收 —— 在子目录里写自己
//	   的地址不是"还有另一个仓库"，而是这个仓库的自述（README 里指回自己是最常见的一种）。
//
// `kind` 仍先按目录名推断（目录名往往带 `-ui` / `-server`，比地址末段更像"角色"），目录名认
// 不出时退到地址末段 —— 两个都是"标签"，不猜新的东西。
//
// **`own` 要把"被扫的那个目录自己的 remote"也算进去**：真机现场 `D:\LabSystem` 自己没有
// `.git`（用户给的是空目录，仓库是 agent clone 进来的），本仓库的 remote 在**子目录**的
// `.git/config` 里。只读 root 那份等于没有闸门，README 里指回自己的那一行又会以子目录名
// 混进交付单元清单。（判据：一个目录自己就是仓库根时，它文档里指向自己的地址不是"另一个仓库"。）
func (d Deps) siblingDocsIn(root string, dir string, own map[string]bool,
	add func(string, string, string, string, string)) {
	docs := []string{}
	for _, pattern := range SiblingRepoDocGlobs {
		docs = append(docs, d.DetectFS.Glob(dir, pattern)...)
	}
	sort.Strings(docs)
	dirName := baseName(dir)
	dirKind := siblingKindOf(dirName)
	// 目录自己就是仓库根（有自己的 remote）⇒ 它自己文档里指回自己的地址不算交付单元。
	// 与传进来的 `own` **合并成一份局部集合**（不改调用方的 map：那是"root 自己"的口径）。
	blocked := d.ownRepoNames(dir)
	for name := range own {
		blocked[name] = true
	}
	for _, doc := range docs {
		text, err := d.DetectFS.ReadText(doc)
		if err != nil {
			continue
		}
		rel := siblingRel(root, doc)
		for index, line := range strings.Split(text, "\n") {
			for _, url := range siblingURLsIn(line) {
				slug := siblingRepoKey(url)
				if slug == "" || blocked[slug] {
					continue // 本仓库自己的地址：不是"另一个交付单元"
				}
				label := siblingLabelOf(url)
				// `kind` 的证据强度：关系词（同一行写着「配套后端代码仓库地址」）> 目录名
				// （`yudao-ui-admin-vue3` 这种名字本身带角色）> 地址末段。三级都认不出就不写这个键。
				kind := rootDocKindOf(line)
				if kind == "" {
					kind = dirKind
				}
				if kind == "" {
					kind = siblingKindOf(label)
				}
				add(label, kind, url, "", rel+":"+strconv.Itoa(index+1))
			}
		}
	}
}

// siblingFromComposeContext 找 compose 里指向**仓库内不存在目录**的 `build.context`。
//
// 为什么这条算证据：`build.context` 是"这份编排要在这里构建"的**声明**。声明的地方**不存在**
// ⇒ 要么这个目录没被 clone（分离仓库），要么它由别的东西生成 ⇒ 无论哪种，**交付面都不完整**，
// 必须让用户看见（yudao 的 compose 声明了 `./yudao-server/` 与 `./yudao-ui-admin`，两个都不在）。
func (d Deps) siblingFromComposeContext(root string, add func(string, string, string, string, string)) {
	compose := d.FindCompose(root)
	if compose == nil || d.YAML == nil {
		return
	}
	text, err := d.DetectFS.ReadText(*compose)
	if err != nil {
		return
	}
	loaded, err := d.YAML(text)
	if err != nil {
		return // 解析失败静默跳过（与 k8s.go 同一条既有纪律）
	}
	doc, ok := loaded.(*pyjson.Object)
	if !ok {
		return
	}
	servicesValue, _ := doc.Get("services")
	services, ok := servicesValue.(*pyjson.Object)
	if !ok {
		return
	}
	rel := siblingRel(root, *compose)
	dir := dirName(*compose)
	for _, field := range services.Fields() {
		service, ok := field.Value.(*pyjson.Object)
		if !ok {
			continue
		}
		context := ""
		switch build := fieldValue(service, "build"); typed := build.(type) {
		case string:
			context = typed
		case *pyjson.Object:
			context = pyStr(fieldValue(typed, "context"))
		}
		if context == "" {
			continue
		}
		resolved := context
		if !filepath.IsAbs(resolved) {
			resolved = joinPath(dir, resolved)
		}
		if d.DetectFS.IsDir(resolved) {
			continue // 目录在 ⇒ 这份编排自洽，不是"交付面被切走"
		}
		label := baseName(strings.TrimRight(context, "/\\"))
		add(label, siblingKindOf(label), "", context, rel+"#"+field.Key)
	}
}

// fieldValue 取对象里的键（不在 → nil）。`pyjson.Object.Get` 的二元返回在这里多余。
func fieldValue(object *pyjson.Object, key string) any {
	value, _ := object.Get(key)
	return value
}

// baseName / dirName：本文件只用到这两个路径问法，走**宿主语义**
// （与 detect.go 的文件头同一口径：Windows 上是反斜杠）。
// `relativeTo` 复用 `steps.go:65` 那一份（`filepath.Clean` + 前缀判定），**不另造第二份**。
func baseName(path string) string {
	trimmed := strings.TrimRight(path, "/\\")
	if index := strings.LastIndexAny(trimmed, "/\\"); index >= 0 {
		return trimmed[index+1:]
	}
	return trimmed
}

func dirName(path string) string {
	if index := strings.LastIndexAny(path, "/\\"); index >= 0 {
		return path[:index]
	}
	return path
}

// siblingRel 把绝对路径折成**相对 root 的展示路径**（判据里给人看的 `文件:行` 用）。
// 折不动（不在 root 下）⇒ 原样回绝对路径，**不假装**。
func siblingRel(root string, path string) string {
	if rel, ok := relativeTo(path, root); ok {
		return rel
	}
	return path
}
