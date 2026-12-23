package toolchain

import (
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 项目声明的版本 + 四个处置结论 —— `normalize_java_version` / `*_version_for` /
// `installed_java_dirs` / `java_plan` / `node_plan` / `tool_plan`（`go_plan` / `python_plan`）。
//
// 为什么要单独一套（v0.56.36 的由来）：JDK 与 maven/gradle 不同 —— 它没有"wrapper"，
// 项目要哪个版本由 `pom.xml` / `build.gradle` 决定；**装错版本**（装了 21、项目要 8）
// 会以"编译通过但运行时行为不对"的方式埋雷。所以这里只做**声明式**读取：正则认不出就返回空，
// `${...}` 这类变量替换**不做**（宁可读不到，也不要猜错版本 —— 猜错会装错 JDK）。
//
// 所有 `read_text` 走注入的 `ReadText`；`OSError` 一律**吞掉当没这个文件**（照抄
// `contextlib.suppress(OSError)`），其余异常（JSON 坏掉之类）**照原样往上报**。

// pySpaceClass 是 Python str 模式 `\s` 的等价字符类。
//
// Go 的 `\s` 只有 5 个 ASCII 字符，Python 的 `\s` 等于 `str.isspace()` 的集合
// （含 U+00A0 / U+3000 等）。真项目文件里不会出现，但"看起来等价的写法"正是这一层最容易
// 静默走样的地方（§10.4 第 14/17 条），所以显式展开（同 `internal/shellenv` 的做法）。
const pySpaceClass = `[\s\x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}]`

// JavaNormalize 是 `_JAVA_NORMALIZE`（老写法 `1.8` → `8` 这一档；进金标 constants）。
var JavaNormalize = map[string]string{"1.8": "8", "1.7": "7", "1.6": "6", "1.5": "5"}

var (
	// `(\d+)(?:\.(\d+))?` —— 只认 ASCII 数字（Python 的 `\d` 含 Unicode 数字，登记在案）。
	javaNormalizeRe = regexp.MustCompile(`([0-9]+)(?:\.([0-9]+))?`)
	pomPatterns     = []*regexp.Regexp{
		regexp.MustCompile(`<maven\.compiler\.release>` + pySpaceClass + `*([^<]+)`),
		regexp.MustCompile(`<maven\.compiler\.source>` + pySpaceClass + `*([^<]+)`),
		regexp.MustCompile(`<maven\.compiler\.target>` + pySpaceClass + `*([^<]+)`),
		regexp.MustCompile(`<java\.version>` + pySpaceClass + `*([^<]+)`),
	}
	gradlePatterns = []*regexp.Regexp{
		regexp.MustCompile(`sourceCompatibility` + pySpaceClass + `*=?` + pySpaceClass +
			`*["']?([0-9._v]+)`),
		regexp.MustCompile(`targetCompatibility` + pySpaceClass + `*=?` + pySpaceClass +
			`*["']?([0-9._v]+)`),
		regexp.MustCompile(`languageVersion` + pySpaceClass + `*=` + pySpaceClass +
			`*JavaLanguageVersion\.of\(([0-9]+)\)`),
		regexp.MustCompile(`JavaLanguageVersion\.of\(([0-9]+)\)`),
	}
	nodeDigitsRe     = regexp.MustCompile(`([0-9]+)`)
	goDirectiveRe    = regexp.MustCompile(`(?m)^go` + pySpaceClass + `+([0-9]+\.[0-9]+)`)
	pythonVersionRe  = regexp.MustCompile(`([0-9]+)\.([0-9]+)`)
	requiresPythonRe = regexp.MustCompile(`requires-python` + pySpaceClass + `*=` +
		pySpaceClass + `*["']([^"']+)`)
)

// NormalizeJavaVersion 复刻 `normalize_java_version(text)`：
// `1.8`→`8`、`17.0.9`→`17`、`17`→`17`；认不出来返回空串。
func NormalizeJavaVersion(text *string) string {
	raw := strings.TrimSpace(orDefault2(ptrText(text), ""))
	match := javaNormalizeRe.FindStringSubmatch(raw)
	if match == nil {
		return ""
	}
	major, err := strconv.Atoi(match[1])
	if err != nil {
		return ""
	}
	if major == 1 && match[2] != "" {
		if fixed, ok := JavaNormalize["1."+match[2]]; ok {
			return fixed
		}
		value, err := strconv.Atoi(match[2])
		if err != nil {
			return ""
		}
		return strconv.Itoa(value)
	}
	return strconv.Itoa(major)
}

// JavaVersionFor 复刻 `java_version_for(root)`：`pom.xml` / `build.gradle[.kts]` / `.java-version`。
func JavaVersionFor(deps Deps, root *string) (string, error) {
	deps.Require()
	base, ok, err := projectRoot(deps, root)
	if err != nil || !ok {
		return "", err
	}
	for _, name := range []string{".java-version", ".sdkmanrc"} {
		candidate := PosixJoin(base, name)
		if !deps.FS.IsFile(candidate) {
			continue
		}
		text, err := deps.ReadText(candidate)
		if err != nil { // `suppress(OSError)`：读不了当没有
			continue
		}
		if version := NormalizeJavaVersion(&text); version != "" {
			return version, nil
		}
	}
	pom := PosixJoin(base, "pom.xml")
	if deps.FS.IsFile(pom) {
		if text, err := deps.ReadText(pom); err == nil {
			for _, pattern := range pomPatterns {
				match := pattern.FindStringSubmatch(text)
				if match == nil {
					continue
				}
				version := NormalizeJavaVersion(&match[1])
				// `${…}` 一律不猜（宁可读不到，也不要装错 JDK）。
				if version != "" && !strings.Contains(version, "${") {
					return version, nil
				}
			}
		}
	}
	for _, name := range []string{"build.gradle", "build.gradle.kts"} {
		candidate := PosixJoin(base, name)
		if !deps.FS.IsFile(candidate) {
			continue
		}
		text, err := deps.ReadText(candidate)
		if err != nil {
			continue
		}
		for _, pattern := range gradlePatterns {
			match := pattern.FindStringSubmatch(text)
			if match == nil {
				continue
			}
			if version := NormalizeJavaVersion(&match[1]); version != "" {
				return version, nil
			}
		}
	}
	return "", nil
}

// NodeVersionFor 复刻 `node_version_for(root)`：项目要的 Node **大版本**。
//
// `.nvmrc` / `.node-version` 优先（那是项目自己钉的），其次 `package.json` 的 `engines.node`
// 区间下限。只取大版本：小版本兼容性由包管理器管，部署只要"大版本对得上"。
func NodeVersionFor(deps Deps, root *string) (string, error) {
	deps.Require()
	base, ok, err := projectRoot(deps, root)
	if err != nil || !ok {
		return "", err
	}
	for _, name := range []string{".nvmrc", ".node-version"} {
		candidate := PosixJoin(base, name)
		if !deps.FS.IsFile(candidate) {
			continue
		}
		text, err := deps.ReadText(candidate)
		if err != nil {
			continue
		}
		if match := nodeDigitsRe.FindStringSubmatch(text); match != nil {
			return match[1], nil
		}
	}
	pkg := PosixJoin(base, "package.json")
	if deps.FS.IsFile(pkg) {
		text, err := deps.ReadText(pkg)
		if err != nil {
			return "", nil // `suppress(OSError, ValueError)`
		}
		decoded, err := pyjson.Decode([]byte(text))
		if err != nil {
			return "", nil // `json.JSONDecodeError` 是 ValueError 的子类
		}
		table, ok := decoded.(*pyjson.Object)
		if !ok {
			// 登记在案：参考实现这里会抛 `AttributeError`（不是被吞的那两类）；Go 当"读不到"。
			return "", nil
		}
		engines, _ := table.Get("engines")
		spec := ""
		switch item := engines.(type) {
		case *pyjson.Object:
			if item != nil {
				value, _ := item.Get("node")
				spec = orEmpty(value)
			}
		}
		if match := nodeDigitsRe.FindStringSubmatch(spec); match != nil {
			return match[1], nil
		}
	}
	return "", nil
}

// GoVersionFor 复刻 `go_version_for(root)`：`go.mod` 的 `go 1.22` 指令，其次 `go.work`。
//
// 只取 `major.minor`：Go 的工具链按 minor 兼容（1.22 能跑 1.21 的项目，反之不行）。
func GoVersionFor(deps Deps, root *string) (string, error) {
	deps.Require()
	base, ok, err := projectRoot(deps, root)
	if err != nil || !ok {
		return "", err
	}
	for _, name := range []string{"go.mod", "go.work"} {
		candidate := PosixJoin(base, name)
		if !deps.FS.IsFile(candidate) {
			continue
		}
		text, err := deps.ReadText(candidate)
		if err != nil {
			continue
		}
		if match := goDirectiveRe.FindStringSubmatch(text); match != nil {
			return match[1], nil
		}
	}
	return "", nil
}

// PythonVersionFor 复刻 `python_version_for(root)`：`.python-version`，其次 `pyproject.toml`
// 的 `requires-python`（取 `major.minor`：`3.12.7` → `3.12`；`>=3.10` → `3.10`）。
func PythonVersionFor(deps Deps, root *string) (string, error) {
	deps.Require()
	base, ok, err := projectRoot(deps, root)
	if err != nil || !ok {
		return "", err
	}
	dot := PosixJoin(base, ".python-version")
	if deps.FS.IsFile(dot) {
		if text, err := deps.ReadText(dot); err == nil {
			if match := pythonVersionRe.FindStringSubmatch(text); match != nil {
				return match[1] + "." + match[2], nil
			}
		}
	}
	pyproject := PosixJoin(base, "pyproject.toml")
	if deps.FS.IsFile(pyproject) {
		if text, err := deps.ReadText(pyproject); err == nil {
			if match := requiresPythonRe.FindStringSubmatch(text); match != nil {
				if found := pythonVersionRe.FindStringSubmatch(match[1]); found != nil {
					return found[1] + "." + found[2], nil
				}
			}
		}
	}
	return "", nil
}

// projectRoot 复刻 `if not root: return ""` + `Path(root).is_dir()` 那两行（四种工具共用）。
func projectRoot(deps Deps, root *string) (string, bool, error) {
	if root == nil || *root == "" {
		return "", false, nil
	}
	if !deps.WriteFS.IsDir(*root) {
		return "", false, nil
	}
	return PosixJoin(*root), true, nil
}

// InstalledJavaDirs 复刻 `installed_java_dirs(config)`：
// 已装的**版本化** JDK：`{"17": ~/.deployfix/tools/java-17, …}`。
func InstalledJavaDirs(deps Deps, config map[string]any) *pyjson.Object {
	deps.Require()
	out := pyjson.NewObject()
	base := ToolsDir(deps, config)
	if !deps.WriteFS.IsDir(base) {
		return out
	}
	for _, child := range deps.WriteFS.ListDir(base) {
		if !deps.WriteFS.IsDir(child) {
			continue
		}
		name := pytext.PathName(child)
		if !strings.HasPrefix(name, "java-") {
			continue
		}
		if deps.WriteFS.IsDir(PosixJoin(child, "bin")) {
			out.Set(name[len("java-"):], child)
		}
	}
	return out
}

// PlanOptions 是四个 `*_plan` 的关键字入参（`host_version` / `installed` / `prefix`）。
//
// **nil 与空值不是一回事**（§10.4 第 12/22 条）：
//   - `HostVersion == nil` → 去探本机（`host_tool`）；`&""` = 明确"本机没有"；
//   - `Installed == nil` → 去扫安装目录；非 nil（**含空表**）→ 用给的那份。
type PlanOptions struct {
	HostVersion *string
	Installed   map[string]string
	Prefix      string
}

// JavaPlan 复刻 `java_plan(root, config, *, host_version, installed)`：
// `{needed, host, installed, action, version, [path], message}`（六种 action）。
func JavaPlan(deps Deps, root *string, config map[string]any, opts PlanOptions) (*pyjson.Object, error) {
	deps.Require()
	spec, err := deps.Specs.Get("java")
	if err != nil {
		return nil, err
	}
	needed, err := JavaVersionFor(deps, root)
	if err != nil {
		return nil, err
	}
	installed := opts.Installed
	if installed == nil {
		installed = javaDirsToMap(InstalledJavaDirs(deps, config))
	}
	host, err := resolveHostVersion(deps, spec, opts.HostVersion)
	if err != nil {
		return nil, err
	}
	own := NormalizeJavaVersion(host)
	covered := sortVersions(keysOf(installed))

	if needed != "" && hasKey(installed, needed) {
		return planObject(needed, host, covered, "use_installed", needed, installed[needed],
			"用已装的 JDK "+needed+"（"+installed[needed]+"）"), nil
	}
	if needed != "" && own != "" && tupleGE(ParseVersion(&own), ParseVersion(&needed)) {
		return planObject(needed, host, covered, "host_ok", own, "",
			"本机 JDK "+own+" 满足项目要求 "+needed), nil
	}
	if needed != "" {
		supported := supportedOf(spec)
		if slices.Contains(supported, needed) {
			return planObject(needed, host, covered, "install", needed, "",
				"需要 JDK "+needed+"（本机 "+orMissing(own)+"），可自动安装"), nil
		}
		return planObject(needed, host, covered, "unsupported", needed, "",
			"项目要 JDK "+needed+"，但内置可安装版本只有 "+
				supportedText(spec)+"：请手动装该版本或改用兼容版本"), nil
	}
	if own != "" || len(covered) > 0 {
		pick := own
		if pick == "" {
			pick = covered[len(covered)-1]
		}
		return planObject("", host, covered, "host_ok", pick, "",
			"项目没声明 JDK 版本，用现有 JDK "+pick), nil
	}
	return planObject("", host, covered, "missing", "", "",
		"没有可用的 JDK：装一个（deployfix tools install java --version 17）"+
			"或在设置里把部署方式改成容器化"), nil
}

// NodePlan 复刻 `node_plan(root, config, *, host_version, installed)`（与 `java_plan` 同形）。
func NodePlan(deps Deps, root *string, config map[string]any, opts PlanOptions) (*pyjson.Object, error) {
	deps.Require()
	spec, err := deps.Specs.Get("node")
	if err != nil {
		return nil, err
	}
	needed, err := NodeVersionFor(deps, root)
	if err != nil {
		return nil, err
	}
	base := ToolsDir(deps, config)
	found := opts.Installed
	if found == nil {
		found = map[string]string{}
		if deps.WriteFS.IsDir(base) {
			for _, child := range deps.WriteFS.ListDir(base) {
				if !deps.WriteFS.IsDir(child) {
					continue
				}
				name := pytext.PathName(child)
				if !strings.HasPrefix(name, "node-") {
					continue
				}
				if deps.WriteFS.IsDir(PosixJoin(child, "bin")) {
					found[name[len("node-"):]] = child
				}
			}
		}
	}
	host, err := resolveHostVersion(deps, spec, opts.HostVersion)
	if err != nil {
		return nil, err
	}
	own := NormalizeJavaVersion(host)
	names := sortedKeys(found)

	if needed != "" && hasKey(found, needed) {
		return planObject(needed, host, names, "use_installed", needed, found[needed],
			"用已装的 Node "+needed+"（"+found[needed]+"）"), nil
	}
	if needed != "" && own != "" && tupleGE(ParseVersion(&own), ParseVersion(&needed)) {
		return planObject(needed, host, names, "host_ok", own, "",
			"本机 Node "+own+" 满足项目要求 "+needed), nil
	}
	if needed != "" {
		if spec != nil && slices.Contains(supportedOf(spec), needed) {
			return planObject(needed, host, names, "install", needed, "",
				"需要 Node "+needed+"（本机 "+orMissing(own)+"），可自动安装"), nil
		}
		return planObject(needed, host, names, "unsupported", needed, "",
			"项目要 Node "+needed+"，内置可装版本："+supportedText(spec)), nil
	}
	if own != "" || len(found) > 0 {
		pick := own
		if pick == "" {
			pick = names[len(names)-1]
		}
		return planObject("", host, names, "host_ok", pick, "",
			"项目没声明 Node 版本，用现有 Node "+pick), nil
	}
	return planObject("", host, names, "missing", "", "",
		"没有可用的 Node：装一个（deployfix tools install node --version 20）"+
			"或改用容器化部署"), nil
}

// ToolPlan 复刻 `tool_plan(key, root, config, *, needed, host_version, installed, prefix)`：
// 通用的"需求 vs 本机/已装"结论（go/python 用它，少一份复制粘贴）。
//
// **照抄的一条怪癖**：`if installed is None or not installed:` —— 传进来的**空表**也会
// 触发"去扫安装目录"（不是"用空表"）。
func ToolPlan(deps Deps, key string, root *string, config map[string]any, needed string,
	opts PlanOptions) (*pyjson.Object, error) {
	deps.Require()
	spec, err := deps.Specs.Get(key)
	if err != nil {
		return nil, err
	}
	installed := opts.Installed
	if installed == nil || len(installed) == 0 {
		base := ToolsDir(deps, config)
		tag := opts.Prefix
		if tag == "" {
			tag = key + "-"
		}
		found := map[string]string{}
		if deps.WriteFS.IsDir(base) {
			for _, child := range deps.WriteFS.ListDir(base) {
				if !deps.WriteFS.IsDir(child) {
					continue
				}
				name := pytext.PathName(child)
				if !strings.HasPrefix(name, tag) {
					continue
				}
				if deps.WriteFS.IsDir(PosixJoin(child, "bin")) {
					found[name[len(tag):]] = child
				}
			}
		}
		installed = found
	}
	host, err := resolveHostVersion(deps, spec, opts.HostVersion)
	if err != nil {
		return nil, err
	}
	versions := []string{}
	title := key
	if spec != nil {
		versions = supportedOf(spec)
		title = spec.Title
	}
	names := sortedKeys(installed)

	if needed != "" && hasKey(installed, needed) {
		return planObject(needed, host, names, "use_installed", needed, installed[needed],
			"用已装的 "+title+" "+needed), nil
	}
	if needed != "" && host != nil && *host != "" &&
		tupleGE(ParseVersion(host), ParseVersion(&needed)) {
		return planObject(needed, host, names, "host_ok", *host, "",
			"本机 "+key+" "+*host+" 满足项目要求 "+needed), nil
	}
	if needed != "" {
		if slices.Contains(versions, needed) {
			return planObject(needed, host, names, "install", needed, "",
				"需要 "+key+" "+needed+"（本机 "+orMissing(ptrText(host))+"），可自动安装"), nil
		}
		text := "（无）"
		if len(versions) > 0 {
			text = strings.Join(versions, "、")
		}
		return planObject(needed, host, names, "unsupported", needed, "",
			"项目要 "+key+" "+needed+"，内置可装版本："+text), nil
	}
	if (host != nil && *host != "") || len(installed) > 0 {
		pick := ptrText(host)
		if pick == "" {
			pick = names[len(names)-1]
		}
		return planObject("", host, names, "host_ok", pick, "",
			"项目没声明版本，用现有 "+key+" "+pick), nil
	}
	return planObject("", host, names, "missing", "", "",
		"没有可用的 "+key+"：装一个（deployfix tools install "+key+"）或改用容器化部署"), nil
}

// GoPlan 复刻 `go_plan(root, config, **kw)`。
func GoPlan(deps Deps, root *string, config map[string]any, opts PlanOptions) (*pyjson.Object, error) {
	needed, err := GoVersionFor(deps, root)
	if err != nil {
		return nil, err
	}
	return ToolPlan(deps, "go", root, config, needed, opts)
}

// PythonPlan 复刻 `python_plan(root, config, **kw)`。
func PythonPlan(deps Deps, root *string, config map[string]any, opts PlanOptions) (*pyjson.Object, error) {
	needed, err := PythonVersionFor(deps, root)
	if err != nil {
		return nil, err
	}
	return ToolPlan(deps, "python", root, config, needed, opts)
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

// planObject 拼那一份结论（键序 = 参考实现里 dict 字面量的顺序；金标比对走
// `CanonicalString`（按键排序）看不见顺序，所以另有单测钉住，§10.4 第 49 条）。
func planObject(needed string, host *string, installed []string, action, version, path,
	message string) *pyjson.Object {
	obj := pyjson.NewObjectFrom(
		pyjson.F("needed", needed),
		pyjson.F("host", optionalString(host)),
		pyjson.F("installed", pyjson.AsList(installed)),
		pyjson.F("action", action),
		pyjson.F("version", version),
	)
	if action == "use_installed" {
		obj.Set("path", path)
	}
	obj.Set("message", message)
	return obj
}

// resolveHostVersion 复刻 `host_version if host_version is not None else (host_tool(spec)[1] if spec else None)`。
func resolveHostVersion(deps Deps, spec *Spec, given *string) (*string, error) {
	if given != nil {
		return given, nil
	}
	if spec == nil {
		return nil, nil
	}
	return HostTool(deps, spec).Version, nil
}

// supportedOf 复刻 `supported_versions(spec) if spec else []`。
func supportedOf(spec *Spec) []string {
	if spec == nil {
		return []string{}
	}
	return SupportedVersions(spec)
}

// supportedText 复刻 `'、'.join(supported_versions(spec)) if spec else '（无）'`（Node 那条）。
//
// 注意判据是 **spec 在不在**，不是"版本表空不空" —— 空表照样 join 出空串（照抄）。
func supportedText(spec *Spec) string {
	if spec == nil {
		return "（无）"
	}
	return strings.Join(SupportedVersions(spec), "、")
}

// orMissing 复刻 `own or '没有'`。
func orMissing(value string) string {
	if value == "" {
		return "没有"
	}
	return value
}

// keysOf 取一份 `{版本: 路径}` 的键（保持插入序，供稳定排序用）。
func keysOf(table map[string]string) []string {
	out := make([]string, 0, len(table))
	for key := range table {
		out = append(out, key)
	}
	return out
}

// sortedKeys 复刻 `sorted(installed)`（Python 的字符串排序 = 码点序）。
func sortedKeys(table map[string]string) []string {
	out := keysOf(table)
	sort.Strings(out)
	return out
}

// sortVersions 复刻 `sorted(installed, key=lambda v: parse_version(v))`（元组比较，稳定）。
func sortVersions(items []string) []string {
	out := append([]string{}, items...)
	sort.SliceStable(out, func(i, j int) bool {
		left, right := ParseVersion(&out[i]), ParseVersion(&out[j])
		return tupleCompare(left, right) < 0
	})
	return out
}

// tupleCompare 复刻 Python 的元组比较（前缀短的更小）。
func tupleCompare(left []int, right []int) int {
	for index := 0; index < len(left) && index < len(right); index++ {
		if left[index] != right[index] {
			if left[index] < right[index] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(left) < len(right):
		return -1
	case len(left) > len(right):
		return 1
	}
	return 0
}

func hasKey(table map[string]string, key string) bool {
	_, ok := table[key]
	return ok
}

// javaDirsToMap 把 `installed_java_dirs` 的保序对象折成普通表（内部用）。
func javaDirsToMap(obj *pyjson.Object) map[string]string {
	out := map[string]string{}
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		if text, ok := field.Value.(string); ok {
			out[field.Key] = text
		}
	}
	return out
}

// ptrText 取出可选字符串的值（nil → ""）。
func ptrText(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
