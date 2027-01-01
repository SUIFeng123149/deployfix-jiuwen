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

var SiblingRepoKindMarkers = []struct {
	Kind    string
	Markers []string
}{
	{"frontend", []string{"ui", "frontend", "front-end", "web", "admin", "vue", "react",
		"uniapp", "h5", "portal", "console"}},
	{"backend", []string{"backend", "back-end", "server", "service", "api", "gateway"}},
}

var SiblingRepoDocGlobs = []string{"*.md", "*.MD", "*.markdown"}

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

var SiblingRepoSchemes = []string{"github.com", "gitee.com", "gitlab.com", "bitbucket.org",
	"codeberg.org", "git.sr.ht", "gitea.com", "gitcode.com"}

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

func (d Deps) SiblingRepos(root string) []*pyjson.Object {
	items := []*pyjson.Object{}
	if !d.DetectFS.IsDir(root) {
		return items
	}
	seen := map[string]bool{}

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

	d.siblingFromGitmodules(root, add)

	d.siblingFromSubdirDocs(root, add)

	d.siblingFromComposeContext(root, add)

	d.siblingFromRootDocs(root, add)

	return items
}

func siblingRepoKey(source string) string {
	trimmed := strings.TrimRight(source, "/")
	trimmed = strings.TrimSuffix(trimmed, ".git")
	if index := strings.LastIndexAny(trimmed, "/"); index >= 0 {
		trimmed = trimmed[index+1:]
	}
	return strings.ToLower(trimmed)
}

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

func (d Deps) siblingFromSubdirDocs(root string, add func(string, string, string, string, string)) {
	own := d.ownRepoNames(root)
	for _, level1 := range d.siblingSubdirs(root) {
		d.siblingDocsIn(root, level1, own, add)
		for _, level2 := range d.siblingSubdirs(level1) {
			d.siblingDocsIn(root, level2, own, add)
		}
	}
}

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

func (d Deps) siblingDocsIn(root string, dir string, own map[string]bool,
	add func(string, string, string, string, string)) {
	docs := []string{}
	for _, pattern := range SiblingRepoDocGlobs {
		docs = append(docs, d.DetectFS.Glob(dir, pattern)...)
	}
	sort.Strings(docs)
	dirName := baseName(dir)
	dirKind := siblingKindOf(dirName)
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
		return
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
			continue
		}
		label := baseName(strings.TrimRight(context, "/\\"))
		add(label, siblingKindOf(label), "", context, rel+"#"+field.Key)
	}
}

func fieldValue(object *pyjson.Object, key string) any {
	value, _ := object.Get(key)
	return value
}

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

func siblingRel(root string, path string) string {
	if rel, ok := relativeTo(path, root); ok {
		return rel
	}
	return path
}
