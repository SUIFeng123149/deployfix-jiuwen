package intake

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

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

type ProxyTarget struct {
	// Host 后端主机（URL 里的 host；没有 host 时留空，由调用方决定用什么默认值）。
	Host string
	Port int
	// Prefix 代理前缀（`/dev-api`；读不出就空）。
	Prefix string
	Source string
	// Evidence 那一行原文（截断交给下游，这里给原样）。
	Evidence string
}

var (
	viteConfigVarRe = regexp.MustCompile(`(?m)^[ \t]*(?:const|let|var)[ \t]+([A-Za-z_$][\w$]*)[ \t]*=[ \t]*['"]([^'"]*://[^'"]*)['"]`)
	// viteTargetRe 抓 `target: <表达式>`（表达式可能是变量名，也可能是字面量）。
	viteTargetRe = regexp.MustCompile(`(?m)(?:^|[^A-Za-z_$])target[ \t]*:[ \t]*([^,}\n]+)`)
	// viteProxyKeyRe 抓 `'/dev-api': {` 这类代理前缀键（用来给 target 配上它服务的路径）。
	viteProxyKeyRe = regexp.MustCompile(`(?m)^[ \t]*['"]([^'"]+)['"][ \t]*:[ \t]*\{`)
	// envBaseAPIRe 抓 `.env*` 里的 `VITE_APP_BASE_API = '/dev-api'`。
	envBaseAPIRe    = regexp.MustCompile(`(?m)^[ \t]*([A-Za-z0-9_]*BASE_API[A-Za-z0-9_]*)[ \t]*=[ \t]*['"]?([^'"\s]+)`)
	proxyHostPortRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*://([^/?#]+)`)
)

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

func proxyPrefixBefore(lines []string, index int) string {
	for cursor := index; cursor >= 0 && cursor >= index-40; cursor-- {
		if match := viteProxyKeyRe.FindStringSubmatch(lines[cursor]); match != nil {
			return match[1]
		}
	}
	return ""
}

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

type CapabilityEvidence struct {
	Kind   string
	Source string
	// Evidence 那一行原文（或文件里的那一条命中）。
	Evidence string
	Note     string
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
