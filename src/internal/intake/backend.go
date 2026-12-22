package intake

// 「本仓库之外还差什么」的另外两路证据（P0-③，v0.56.103）。
//
// # 为什么要有这一份
//
// 交付范围（`SiblingRepos`）原先只有三条证据源，**全部要求"另一个仓库的指针写在这个仓库的
// 某个子目录里"**：`.gitmodules`、两层子目录的顶层文档、compose 的 `build.context`。
// 真实事故（`D:\LabSystem` ← `RuoYi-Vue3`，会话 `se10b382021` 与 `s9a53d4386f`）里三条
// **一条都没命中**：
//
//	.gitmodules          不存在（不是子模块，是"配套的后端"）
//	两层子目录顶层 .md     src/ public/ vite/ html/ bin/ deploy/ 下一个 .md 都没有
//	compose build.context 接入时根本没有 compose
//
// 而**后端指针就在盘上**，就在 root 自己的 README 第 15 行：
//
//	* 配套后端代码仓库地址[RuoYi-Vue](https://gitee.com/y_project/RuoYi-Vue) 或 [RuoYi-Vue-fast](…)
//
// 前一版有意不扫 root README，理由是"root 的 README 讲的是**这个仓库自己**"（yudao 的根
// README 里是文档站 `https://doc.iocoder.cn/`）—— 那条理由对**裸链接**成立，对本例不成立：
// 这里写的是「**配套**后端代码仓库」，是一个**关系**，不是自我描述。
//
// 所以本文件不是"放开 root 扫描"（那会立刻把 ruoyi README 里 20+ 条配图链接、版本对比表里的
// **自镜像仓库**全收进来），而是给 root 文档加一道**语义闸门**：
//
//	siblingFromRootDocs  : 关系词（配套后端/后端代码/…）**必须和仓库地址在同一行**，
//	                       且地址末段**不得与本仓库自己同名**（挡 RuoYi-Vue2 / RuoYi-Vue3 自镜像）。
//	ProxyTargets         : 前端配置里写死的后端地址（`vite.config.*` 的 `proxy[*].target`、
//	                       `.env*` 的 `*_BASE_API`）—— 后端不在手里时，"它在 `localhost:8080`"
//	                       是**唯一**可观测的事实。
//
// 两路都**只读**（`DetectFS` 的读面），不落盘、不起子进程、不出网 ⇒ 不需要新闸门
// （与 `detect.go` / `siblings.go` 同一性质）。认不出就回空（**不猜**）。

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// RootDocRelations 是 root 文档里"这一条讲的是**另一个交付单元**"的关系词表。
//
// **顺序即契约**：一行里同时出现后端词与前端词时，先声明的赢（`backend` 在前）。
// 只收**高置信**的词：裸的「前端」「后端」不收 —— ruoyi 的 root README 第 14 行
// 「本仓库为**前端**技术栈 Vue3 …」讲的就是这个仓库自己，收了它立刻出假阳性。
var RootDocRelations = []struct {
	Kind    string
	Markers []string
}{
	{"backend", []string{"配套后端", "后端代码", "后端仓库", "后端源码", "后端服务",
		"服务端代码", "服务端仓库", "配套服务端", "backend", "back-end"}},
	{"frontend", []string{"配套前端", "前端代码", "前端仓库", "前端源码", "frontend", "front-end"}},
}

// rootDocKindOf 判一行里有没有"另一个交付单元"的关系词；没有返回 `""`（不猜）。
func rootDocKindOf(line string) string {
	lower := strings.ToLower(line)
	for _, entry := range RootDocRelations {
		for _, marker := range entry.Markers {
			if strings.Contains(lower, strings.ToLower(marker)) {
				return entry.Kind
			}
		}
	}
	return ""
}

// siblingLabelOf 从仓库地址取**原样大小写**的末段当标签（`…/RuoYi-Vue.git` → `RuoYi-Vue`）。
//
// 与 `siblingRepoKey` 的区别只有一个：那个折小写当去重键，这个要拿给人看。
func siblingLabelOf(raw string) string {
	trimmed := strings.TrimRight(raw, "/")
	trimmed = strings.TrimSuffix(trimmed, ".git")
	if index := strings.LastIndex(trimmed, "/"); index >= 0 {
		trimmed = trimmed[index+1:]
	}
	if trimmed == "" {
		return raw
	}
	return trimmed
}

// ownRepoNames 读 `<root>/.git/config` 里的 remote url，折成"**本仓库自己**"的末段名集合。
//
// 为什么读 `.git/config` 而不是 `package.json` 的 `repository`：真机实测
// `D:\LabSystem\package.json` 的 `repository.url` 写的是**后端**仓库
// （`https://gitee.com/y_project/RuoYi-Vue.git`）—— 拿它当"自己"，恰好会把后端指针误判成
// 自镜像而不报。`.git/config` 才是"这块盘是哪个仓库"的权威来源。
func (d Deps) ownRepoNames(root string) map[string]bool {
	names := map[string]bool{}
	text, err := d.DetectFS.ReadText(joinPath(joinPath(root, ".git"), "config"))
	if err != nil {
		return names
	}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "url") {
			continue
		}
		index := strings.Index(trimmed, "=")
		if index < 0 {
			continue
		}
		slug := siblingRepoKey(strings.TrimSpace(trimmed[index+1:]))
		if slug != "" {
			names[slug] = true
		}
	}
	return names
}

// siblingFromRootDocs 第四条证据源：**root 顶层文档**里"配套后端/前端"的仓库地址。
//
// 语义闸门两道（缺一不可，见文件头）：
//
//	① 关系词与地址**在同一行**（`RootDocRelations`）；
//	② 地址末段**不是本仓库自己**（`.git/config` 的 remote 末段；挡版本对比表里的自镜像）。
//
// `kind` 直接用关系词给出的那一档（`backend` / `frontend`），**不再走 `siblingKindOf`**
// —— 关系词是比"标签里恰好有 vue"更强的证据。
func (d Deps) siblingFromRootDocs(root string,
	add func(string, string, string, string, string)) {
	own := d.ownRepoNames(root)
	docs := []string{}
	for _, pattern := range SiblingRepoDocGlobs {
		docs = append(docs, d.DetectFS.Glob(root, pattern)...)
	}
	sort.Strings(docs)
	for _, doc := range docs {
		text, err := d.DetectFS.ReadText(doc)
		if err != nil {
			continue
		}
		rel := siblingRel(root, doc)
		for index, line := range strings.Split(text, "\n") {
			kind := rootDocKindOf(line)
			if kind == "" {
				continue
			}
			for _, url := range siblingURLsIn(line) {
				slug := siblingRepoKey(url)
				if slug == "" || own[slug] {
					continue
				}
				add(siblingLabelOf(url), kind, url, "", rel+":"+strconv.Itoa(index+1))
			}
		}
	}
}

// ── 「本项目假定后端在哪」────────────────────────────────────────────────────
//
// 后端源码不在手里时，前端配置里那句 `target: 'http://localhost:8080'` 就是**唯一**能说
// "还有一个交付单元、它应当是这个端口"的可观测事实。

// ProxyTarget 是一条"前端把请求打到哪儿"的证据。
type ProxyTarget struct {
	// Host 后端主机（URL 里的 host；没有 host 时留空，由调用方决定用什么默认值）。
	Host string
	// Port 端口（URL 里没写端口时为 0 —— **不拿协议默认值补**，那会凭空造出一个"后端在 80"）。
	Port int
	// Prefix 代理前缀（`/dev-api`；读不出就空）。
	Prefix string
	// Source 证据来自哪个文件（`vite.config.js:51` / `.env.development:3`）。
	Source string
	// Evidence 那一行原文（截断交给下游，这里给原样）。
	Evidence string
}

var (
	// viteConfigVarRe 抓 `const baseUrl = 'http://localhost:8080'` 这类赋值（**值里必须有 `://`**）。
	viteConfigVarRe = regexp.MustCompile(`(?m)^[ \t]*(?:const|let|var)[ \t]+([A-Za-z_$][\w$]*)[ \t]*=[ \t]*['"]([^'"]*://[^'"]*)['"]`)
	// viteTargetRe 抓 `target: <表达式>`（表达式可能是变量名，也可能是字面量）。
	viteTargetRe = regexp.MustCompile(`(?m)(?:^|[^A-Za-z_$])target[ \t]*:[ \t]*([^,}\n]+)`)
	// viteProxyKeyRe 抓 `'/dev-api': {` 这类代理前缀键（用来给 target 配上它服务的路径）。
	viteProxyKeyRe = regexp.MustCompile(`(?m)^[ \t]*['"]([^'"]+)['"][ \t]*:[ \t]*\{`)
	// envBaseAPIRe 抓 `.env*` 里的 `VITE_APP_BASE_API = '/dev-api'`。
	envBaseAPIRe = regexp.MustCompile(`(?m)^[ \t]*([A-Za-z0-9_]*BASE_API[A-Za-z0-9_]*)[ \t]*=[ \t]*['"]?([^'"\s]+)`)
	// proxyHostPortRe 从 URL 里取 host[:port]（`http://localhost:8080/x` → `localhost` / `8080`）。
	proxyHostPortRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*://([^/?#]+)`)
)

// ProxyTargets 读前端配置里的后端地址（`vite.config.*` 的 `proxy[*].target` 与 `.env*` 的
// `*_BASE_API`），保序去重（按 `host:port`）。
//
// 返回**空切片**（不是 nil）—— 长度与顺序都是契约（与 `SiblingRepos` 同一口径）。
func (d Deps) ProxyTargets(root string) []ProxyTarget {
	out := []ProxyTarget{}
	seen := map[string]bool{}
	appendTarget := func(target ProxyTarget) {
		key := strings.ToLower(target.Host) + ":" + strconv.Itoa(target.Port)
		if target.Port == 0 {
			key = "path:" + strings.ToLower(target.Prefix)
		}
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, target)
	}
	for _, target := range d.viteProxyTargets(root) {
		appendTarget(target)
	}
	for _, target := range d.envBaseAPITargets(root) {
		appendTarget(target)
	}
	return out
}

// viteProxyTargets 解析 `vite.config.*` 里的 `proxy[*].target`。
//
// 两步：先把文件里"变量 = 字面 URL"的赋值收成一张表（ruoyi 就是
// `const baseUrl = 'http://localhost:8080' // 后端接口` + `target: baseUrl`），再逐条
// `target:` 求值。求不出 URL 的（函数调用、拼接表达式）**跳过**（不猜）。
func (d Deps) viteProxyTargets(root string) []ProxyTarget {
	out := []ProxyTarget{}
	for _, name := range viteConfigNames {
		path := joinPath(root, name)
		text, err := d.DetectFS.ReadText(path)
		if err != nil {
			continue
		}
		lines := strings.Split(text, "\n")
		vars := map[string]string{}
		for _, match := range viteConfigVarRe.FindAllStringSubmatch(text, -1) {
			vars[match[1]] = match[2]
		}
		for index, line := range lines {
			for _, match := range viteTargetRe.FindAllStringSubmatch(line, -1) {
				raw := strings.TrimSpace(match[1])
				raw = strings.Trim(raw, `'"`)
				if value, present := vars[raw]; present {
					raw = value
				}
				host, port := splitHostPort(raw)
				if host == "" && port == 0 {
					continue
				}
				out = append(out, ProxyTarget{Host: host, Port: port,
					Prefix:   proxyPrefixBefore(lines, index),
					Source:   name + ":" + strconv.Itoa(index+1),
					Evidence: strings.TrimSpace(line)})
			}
		}
	}
	return out
}

// proxyPrefixBefore 往上找最近的 `'<前缀>': {`（`target` 就写在那个代理块里）。
//
// **只是把证据写全**，不参与任何判断 —— 找不着就空。
func proxyPrefixBefore(lines []string, index int) string {
	for cursor := index; cursor >= 0 && cursor >= index-40; cursor-- {
		if match := viteProxyKeyRe.FindStringSubmatch(lines[cursor]); match != nil {
			return match[1]
		}
	}
	return ""
}

// envBaseAPITargets 读 `.env*` 里的 `*_BASE_API`。
//
// 值是**绝对 URL**（`http://localhost:8080`）时给出 host/port；是**路径**（`/dev-api`，
// 生产里最常见）时给出 `Port == 0` 的一条 —— 它证明"前端假定后端在某个前缀后面"，
// 但**说不出后端在哪**，所以不能当"后端地址"用（下游按 `Port > 0` 筛）。
func (d Deps) envBaseAPITargets(root string) []ProxyTarget {
	out := []ProxyTarget{}
	for _, name := range NodeEnvFiles {
		path := joinPath(root, name)
		text, err := d.DetectFS.ReadText(path)
		if err != nil {
			continue
		}
		for index, line := range strings.Split(text, "\n") {
			match := envBaseAPIRe.FindStringSubmatch(line)
			if match == nil {
				continue
			}
			value := match[2]
			host, port := splitHostPort(value)
			prefix := ""
			if port == 0 {
				prefix = value
			}
			out = append(out, ProxyTarget{Host: host, Port: port, Prefix: prefix,
				Source:   name + ":" + strconv.Itoa(index+1),
				Evidence: strings.TrimSpace(line)})
		}
	}
	return out
}

// splitHostPort 从一条 URL（或裸 `host:port`）里取主机与端口；取不出就返回空 / 0。
//
// 端口只认**显式写法**（`…:8080`）—— 协议默认端口（80/443）**不补**：补出来的
// "后端在 80" 是凭空造的事实，而漏报的代价只是少一条证据（与 `DetectPort` 的
// 「探不到返回 nil，不猜」同一口径）。
func splitHostPort(raw string) (string, int) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", 0
	}
	if match := proxyHostPortRe.FindStringSubmatch(text); match != nil {
		text = match[1]
	}
	if index := strings.Index(text, "@"); index >= 0 {
		text = text[index+1:] // 去掉可能的 user:pass@
	}
	host := text
	port := 0
	if index := strings.LastIndex(text, ":"); index >= 0 {
		host = text[:index]
		if value, err := strconv.Atoi(text[index+1:]); err == nil && value > 0 && value <= 65535 {
			port = value
		}
	}
	host = strings.Trim(host, "[]")
	if host == "" || strings.ContainsAny(host, "/\\ \t") {
		return "", 0
	}
	return host, port
}

// ── 能力页：前端自己的界面反证"后端一定要中间件"──────────────────────────────
//
// 最弱、但**在真实事故里唯一存在**的一路证据。`D:\LabSystem` 的 `package.json` 里
// mysql/redis 命中 **0**（前端确实不直接连数据库），可它的 root README 第 70 / 72 行写着
// 「缓存监控：对系统的缓存信息查询，命令统计等。」「连接池监视：监视当前系统数据库连接池状态」
// —— 一个能"监控缓存 / 监视数据库连接池"的界面，背后一定有缓存与 SQL 数据库。
//
// 两条纪律：
//
//	① 只扫**有界的**两处：root 顶层文档（`SiblingRepoDocGlobs`）与 `src/api/**`
//	   （前端约定俗成的接口清单目录，很小）。**不 RGlob 整棵树** —— 那会把 node_modules
//	   里几万个包的 README 读一遍，而 `ProbeServices`/`CapabilityEvidence` 每 15 秒要跑一次。
//	② 每条都带 `Note` 说清"它凭什么"以及"什么时候会被更精确的证据覆盖" —— 它是最弱的一路，
//	   必须让读者知道自己的置信度。

// CapabilityEvidence 是一条"前端带着某个能力页 ⇒ 后端需要某个中间件"的证据。
type CapabilityEvidence struct {
	// Kind 中间件类型（`redis` / `mysql` / …）。**不带端口** —— 端口由调用方从服务表取，
	// 本层不猜（它只是一条界面证据，不是依赖声明）。
	Kind string
	// Source 证据来自哪个文件的哪一行（`README.md:16` / `src/api/monitor/cache.js`）。
	Source string
	// Evidence 那一行原文（或文件里的那一条命中）。
	Evidence string
	// Note 这一条凭什么、什么时候会被更精确的证据覆盖（**不许空**）。
	Note string
}

// capabilityDocNeedles 是 root 文档里"这个界面背后一定有中间件"的关键词表（顺序 = 声明序）。
var capabilityDocNeedles = []struct {
	Needle string
	Kind   string
}{
	{"缓存监控", "redis"},
	{"缓存列表", "redis"},
	{"Redis", "redis"},
	{"redis", "redis"},
	{"连接池监视", "mysql"},
	{"连接池监控", "mysql"},
	{"Druid", "mysql"},
	{"druid", "mysql"},
	{"PostgreSQL", "postgres"},
	{"MongoDB", "mongo"},
	{"Elasticsearch", "elasticsearch"},
	{"MinIO", "minio"},
}

// capabilityPathNeedles 是 `src/api/**` 里文件名/路径的命中表（顺序 = 声明序）。
var capabilityPathNeedles = []struct {
	Needle string
	Kind   string
}{
	{"monitor/cache", "redis"},
	{"cache", "redis"},
	{"redis", "redis"},
	{"druid", "mysql"},
	{"datasource", "mysql"},
}

// CapabilityEvidence 扫 root 顶层文档与 `src/api/**`，找"前端带着中间件管理界面"的证据。
//
// 保序、按 kind 去重（**一 kind 一条**）、**空 ⇒ 空切片**（不是 nil）。
func (d Deps) CapabilityEvidence(root string) []CapabilityEvidence {
	out := []CapabilityEvidence{}
	seen := map[string]bool{}
	appendHint := func(kind string, source string, evidence string) {
		if kind == "" || seen[kind] {
			return
		}
		seen[kind] = true
		out = append(out, CapabilityEvidence{Kind: kind, Source: source,
			Evidence: evidence, Note: capabilityNote(kind)})
	}
	docs := []string{}
	for _, pattern := range SiblingRepoDocGlobs {
		docs = append(docs, d.DetectFS.Glob(root, pattern)...)
	}
	sort.Strings(docs)
	for _, doc := range docs {
		text, err := d.DetectFS.ReadText(doc)
		if err != nil {
			continue
		}
		rel := siblingRel(root, doc)
		for index, line := range strings.Split(text, "\n") {
			for _, row := range capabilityDocNeedles {
				if strings.Contains(line, row.Needle) {
					appendHint(row.Kind, rel+":"+strconv.Itoa(index+1), strings.TrimSpace(line))
				}
			}
		}
	}
	for _, base := range []string{joinPath(joinPath(root, "src"), "api")} {
		for _, pattern := range []string{"*.js", "*.ts"} {
			for _, path := range d.DetectFS.RGlob(base, pattern) {
				rel := siblingRel(root, path)
				lower := strings.ToLower(strings.ReplaceAll(rel, "\\", "/"))
				for _, row := range capabilityPathNeedles {
					if strings.Contains(lower, row.Needle) {
						appendHint(row.Kind, rel, rel)
					}
				}
			}
		}
	}
	return out
}

// capabilityNote 一条能力页证据凭什么、以及什么时候会被更精确的证据覆盖。
func capabilityNote(kind string) string {
	what := map[string]string{
		"redis":         "缓存",
		"mysql":         "关系型数据库（连接池 / SQL 监控界面）",
		"postgres":      "PostgreSQL",
		"mongo":         "MongoDB",
		"elasticsearch": "Elasticsearch",
		"minio":         "MinIO 对象存储",
	}[kind]
	if what == "" {
		what = kind
	}
	return "前端自己带着" + what + "的管理/监控界面 ⇒ 后端一定要连它。" +
		"这一路是**界面证据**（最弱）：后端的配置文件一旦到手，" +
		"会被「读项目清单/配置探测到」那条**更精确**的证据覆盖。"
}
