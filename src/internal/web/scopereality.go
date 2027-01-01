package web

import (
	"path"
	"slices"
	"sort"
	"strings"

	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
)

var ScopeSourceMarkers = []string{
	"package.json", "pnpm-lock.yaml", "yarn.lock", "package-lock.json",
	"pom.xml", "build.gradle", "settings.gradle", "build.gradle.kts",
	"go.mod", "cargo.toml", "composer.json", "gemfile", "requirements.txt",
	"pyproject.toml", "setup.py", "makefile", "dockerfile",
	"vue.config.js", "vite.config.js", "vite.config.ts", "angular.json", "next.config.js",
}

var ScopeSourceDirs = []string{"src", "app", "lib", "pages", "components"}

var ScopeBuildMarkers = []string{
	"dist", "build", "target", "out", ".next", ".nuxt", ".output",
	"node_modules", ".venv", "vendor",
}

// 三种判决。命名即语义（读代码的人不必去翻注释）。
const (
	ScopeStatusRunning        = "running"
	ScopeStatusNothing        = "nothing"
	ScopeStatusUndeterminable = "undeterminable"
)

type ScopeUnitVerdict struct {
	Name string
	// Status 四选一，见上面四个常量。
	Status  string
	Reasons []string
}

type scopeRuntime struct {
	root          string
	fs            intake.DetectFS
	observedPorts []int
	// componentNames 是"已接入组件"的名字（小写；`LiveSession.Components()` 的投影）。
	componentNames []string
	approvedPlan   []string
	bgPids         []int
}

func inspectScopeUnit(fs intake.DetectFS, root string, observedPorts []int,
	componentNames []string, unit *pyjson.Object) ScopeUnitVerdict {
	verdict := ScopeUnitVerdict{Name: scopeUnitTitle(unit), Reasons: []string{}}
	label := pyStrOr(objectField(unit, "label"))
	source := pyStrOr(objectField(unit, "source"))
	missing := pyStrOr(objectField(unit, "missing_path"))
	runtimeURL := pyStrOr(objectField(unit, "runtime"))

	found, hasSource, where := scopeSourceOnDisk(fs, root, unit)
	switch {
	case found && hasSource:
		verdict.Reasons = append(verdict.Reasons,
			"① 源码已在盘上："+where+"（有实际内容，不是占位 README）")
	case found:
		verdict.Reasons = append(verdict.Reasons,
			"① 源码**没到**："+where+" 只有占位 README / 空目录（不是有实际内容的源码）")
	default:
		verdict.Reasons = append(verdict.Reasons, "① 源码**没到**：本地找不到它的源码目录")
	}

	buildWhere := scopeBuildOutputOnDisk(fs, root, unit)
	if buildWhere != "" {
		verdict.Reasons = append(verdict.Reasons, "② 真被构建过："+buildWhere+" 非空")
	} else {
		verdict.Reasons = append(verdict.Reasons,
			"② 没找到构建产物（dist / build / target / … 都没有非空项）")
	}

	port := scopeUnitDeclaredPort(runtimeURL)
	portSeen := port > 0 && slices.Contains(observedPorts, port)
	componentSeen := scopeComponentNamesMatch(componentNames, label, source, missing)
	switch {
	case portSeen:
		verdict.Reasons = append(verdict.Reasons,
			"③ 真在跑：端口 "+itoa(port)+" 在本会话**真跑通过**的访问点里")
	case componentSeen:
		verdict.Reasons = append(verdict.Reasons, "③ 真在跑：它已在「已接入组件」里登记")
	case port > 0:
		verdict.Reasons = append(verdict.Reasons,
			"③ 没在跑：它声明用端口 "+itoa(port)+"，而那个端口**不在**本会话真跑通过的访问点里")
	default:
		verdict.Reasons = append(verdict.Reasons, "③ 没在跑：没有任何在跑的证据")
	}

	hasSource = hasSource || buildWhere != ""
	if hasSource && (portSeen || componentSeen) {
		verdict.Status = ScopeStatusRunning
		return verdict
	}
	if !hasSource && !componentSeen && !portSeen && (fs != nil || port > 0) {
		verdict.Status = ScopeStatusNothing
		return verdict
	}
	if hasSource {
		verdict.Reasons = append(verdict.Reasons,
			"⇒ 源码 / 构建产物在，但**没有任何“在跑”的硬证据**"+
				"（它不声明端口，本层也不自己去探）—— 无法判定它到底跑起来没有")
	} else {
		verdict.Reasons = append(verdict.Reasons,
			"⇒ 源码没找到、也没有任何在跑的证据 —— 无法判定它到底做了没有"+
				"（没挂文件系统探针时也走这一档：那是「没看」，不是「没有」）")
	}
	verdict.Status = ScopeStatusUndeterminable
	return verdict
}

func scopeRealityVerdicts(units []*pyjson.Object, runtime scopeRuntime) []ScopeUnitVerdict {
	if len(units) == 0 {
		return nil
	}
	out := []ScopeUnitVerdict{}
	seen := map[string]bool{}
	for _, unit := range units {
		name := scopeUnitTitle(unit)
		if name == "" || name == "（未命名单元）" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, inspectScopeUnit(runtime.fs, runtime.root, runtime.observedPorts,
			runtime.componentNames, unit))
	}
	return out
}

func scopeUnitDeclaredPort(runtime string) int {
	text := strings.TrimSpace(runtime)
	if text == "" {
		return 0
	}
	if index := strings.LastIndex(text, ":"); index >= 0 {
		tail := text[index+1:]
		if slash := strings.IndexAny(tail, "/?#"); slash >= 0 {
			tail = tail[:slash]
		}
		if port := pyIntOrZero(strings.TrimSpace(tail)); port > 0 {
			return port
		}
	}
	if port := pyIntOrZero(text); port > 0 {
		return port
	}
	return 0
}

// scopeComponentNamesMatch 判一个单元是不是已在"已接入组件"里（label / source / missing 任一命中）。
func scopeComponentNamesMatch(names []string, needles ...string) bool {
	for _, name := range names {
		lower := strings.ToLower(name)
		if lower == "" {
			continue
		}
		for _, needle := range needles {
			if needle != "" && strings.Contains(lower, strings.ToLower(needle)) {
				return true
			}
		}
	}
	return false
}

func scopeSourceOnDisk(fs intake.DetectFS, root string, unit *pyjson.Object) (bool, bool, string) {
	if fs == nil || root == "" {
		return false, false, ""
	}
	firstDir := ""
	for _, candidate := range scopeUnitPathCandidates(root, unit, fs) {
		if !fs.IsDir(candidate) {
			continue
		}
		if firstDir == "" {
			firstDir = candidate
		}
		if scopeDirHasRealSource(fs, candidate) {
			return true, true, candidate
		}
	}
	if firstDir == "" {
		return false, false, ""
	}
	return true, false, lastScopeDirOnDisk(fs, root, unit, firstDir)
}

func lastScopeDirOnDisk(fs intake.DetectFS, root string, unit *pyjson.Object, fallback string) string {
	where := fallback
	for _, candidate := range scopeUnitPathCandidates(root, unit, fs) {
		if fs.IsDir(candidate) {
			where = candidate
		}
	}
	return where
}

func scopeBuildOutputOnDisk(fs intake.DetectFS, root string, unit *pyjson.Object) string {
	if fs == nil || root == "" {
		return ""
	}
	for _, base := range scopeUnitPathCandidates(root, unit, fs) {
		if !fs.IsDir(base) {
			continue
		}
		for _, marker := range ScopeBuildMarkers {
			candidate := scopeJoinPath(base, marker)
			if fs.IsDir(candidate) && len(fs.ListDir(candidate)) > 0 {
				return candidate
			}
		}
	}
	return ""
}

func scopeUnitPathCandidates(root string, unit *pyjson.Object, fs intake.DetectFS) []string {
	out := []string{}
	seen := map[string]bool{}
	add := func(value string) {
		if value == "" {
			return
		}
		key := normScopePath(value)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, value)
	}

	missing := pyStrOr(objectField(unit, "missing_path"))
	label := pyStrOr(objectField(unit, "label"))
	source := pyStrOr(objectField(unit, "source"))

	rootClean := scopeCleanPath(root)
	parents := []string{rootClean}
	if missing != "" {
		trimmed := missing
		if !scopeIsAbsPath(trimmed) {
			trimmed = scopeJoinPath(rootClean,
				strings.TrimPrefix(strings.ReplaceAll(trimmed, "\\", "/"), "./"))
		}
		trimmed = scopeCleanPath(trimmed)
		add(trimmed)
		parents = []string{scopeDirPath(trimmed), rootClean}
	}
	subdirs := scopeSubdirs(fs, rootClean, 2)
	for _, name := range []string{label, scopeRepoName(source)} {
		if name == "" {
			continue
		}
		for index, parent := range parents {
			// 根那一份只挂一次（`parents` 里可能重复出现 root）。
			if index > 0 && parent == rootClean && parents[0] == rootClean {
				continue
			}
			add(scopeJoinPath(parent, name))
		}
		for _, sub := range subdirs {
			add(scopeJoinPath(sub, name))
		}
	}
	return out
}

func scopeSubdirs(fs intake.DetectFS, root string, depth int) []string {
	if fs == nil || depth <= 0 {
		return nil
	}
	level := []string{scopeCleanPath(root)}
	out := []string{}
	for step := 0; step < depth; step++ {
		next := []string{}
		for _, dir := range level {
			children := []string{}
			for _, entry := range fs.ListDir(dir) {
				if fs.IsDir(entry) {
					children = append(children, entry)
				}
			}
			sort.Strings(children)
			for _, child := range children {
				out = append(out, child)
				next = append(next, child)
			}
		}
		level = next
	}
	return out
}

// normScopePath 把路径归一成比较键（统一分隔符 + 小写）。
func normScopePath(value string) string {
	return strings.ToLower(strings.ReplaceAll(value, "\\", "/"))
}

func scopeCleanPath(value string) string {
	return path.Clean(strings.ReplaceAll(value, "\\", "/"))
}

func scopeJoinPath(base string, names ...string) string {
	parts := append([]string{scopeCleanPath(base)}, names...)
	return path.Join(parts...)
}

func scopeDirPath(value string) string { return path.Dir(scopeCleanPath(value)) }

func scopeIsAbsPath(value string) bool { return isAbsolutePath(strings.ReplaceAll(value, "\\", "/")) }

func scopeRepoName(source string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(source), "/")
	if trimmed == "" {
		return ""
	}
	trimmed = strings.TrimSuffix(trimmed, ".git")
	if index := strings.LastIndexAny(trimmed, "/\\"); index >= 0 {
		trimmed = trimmed[index+1:]
	}
	return trimmed
}

func scopeDirHasRealSource(fs intake.DetectFS, dir string) bool {
	names := []string{}
	for _, entry := range fs.ListDir(dir) {
		names = append(names, strings.ToLower(hostBaseName(entry)))
	}
	sort.Strings(names)
	for _, marker := range ScopeSourceMarkers {
		for _, name := range names {
			if name == marker {
				return true
			}
		}
	}
	for _, sub := range ScopeSourceDirs {
		candidate := scopeJoinPath(dir, sub)
		if fs.IsDir(candidate) && len(fs.ListDir(candidate)) > 0 {
			return true
		}
	}
	return false
}

// hostBaseName 取路径末段（宿主语义；`intake` 的 `baseName` 是包内私有的，本层不抄它）。
func hostBaseName(path string) string {
	trimmed := strings.TrimRight(path, "/\\")
	if index := strings.LastIndexAny(trimmed, "/\\"); index >= 0 {
		return trimmed[index+1:]
	}
	return trimmed
}
