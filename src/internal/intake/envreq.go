package intake

import (
	"regexp"
	"slices"
	"strings"

	"deployfix/src/internal/pyjson"
)

type Requirement struct {
	// Name 组件名（java / node / python / go / maven / gradle / npm / php / ruby / dotnet）。
	Name string
	// Spec 需求版本串（"1.8" / ">=22" / "22-alpine" 里的 "22"…）。
	Spec string
	// Source 出处（用户可核对）。
	Source string
}

// Object 渲染成 `{name, spec, source}`（键序即契约）。
func (r Requirement) Object() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("name", r.Name), pyjson.F("spec", r.Spec), pyjson.F("source", r.Source))
}

// ComparedRequirement 一行"需求 vs 本机"对比结果（`compare_requirements` 的契约）。
type ComparedRequirement struct {
	// Name 组件名。
	Name string
	// Need 需求版本串。
	Need string
	Have string
	// OK 是否满足（宽松系列语义）。
	OK bool
	// Advice 缺口/建议（用户可见文案）。
	Advice string
	// Source 出处。
	Source string
}

func (c ComparedRequirement) Object() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("name", c.Name), pyjson.F("need", c.Need), pyjson.F("have", c.Have),
		pyjson.F("ok", c.OK), pyjson.F("advice", c.Advice), pyjson.F("source", c.Source))
}

// ── 正则（逐字翻译；`\s` / `\w` 按 Python str 语义展开）────────────────────────

var (
	javaVersionRE = regexp.MustCompile(`(?i)<[^>]*?(?:java\.version|maven\.compiler\.source|java\.source)[^>]*>[` +
		pySpaceClass + `]*([^<]+)[` + pySpaceClass + `]*<`)
	gradleSourceRE = regexp.MustCompile(`(?i)(?:sourceCompatibility|targetCompatibility|languageVersion[` +
		pySpaceClass + `]=[` + pySpaceClass + `]*[\p{L}\p{N}\p{M}\p{Pc}]*[` + pySpaceClass + `]*of)[` +
		pySpaceClass + `]*[=:][` + pySpaceClass + `]*['"]?(\d+(?:\.\d+)?)['"]?`)
	gradleToolchainRE = regexp.MustCompile(`languageVersion[` + pySpaceClass + `]*=[` + pySpaceClass +
		`]*JavaLanguageVersion\.of\((\d+)\)`)
	fromRE     = regexp.MustCompile(`(?im)^FROM[` + pySpaceClass + `]+([^` + pySpaceClass + `]+)`)
	goModRE    = regexp.MustCompile(`(?m)^go[` + pySpaceClass + `]+(\d+\.\d+)[` + pySpaceClass + `]*$`)
	pyReqRE    = regexp.MustCompile(`requires-python[` + pySpaceClass + `]*=[` + pySpaceClass + `]*['"]([^'"]+)['"]`)
	versionRE  = regexp.MustCompile(`(\d+)(?:\.(\d+))?(?:\.(\d+))?`)
	dockerTagV = regexp.MustCompile(`(\d+(?:\.\d+)?)`)
)

var ImageKind = map[string]string{
	"node": "node", "python": "python", "openjdk": "java", "eclipse-temurin": "java",
	"adoptopenjdk": "java", "amazoncorretto": "java", "maven": "maven", "gradle": "gradle",
	"golang": "go", "go": "go", "php": "php", "ruby": "ruby", "dotnet": "dotnet",
}

// RuntimeKeys 是 `compare_requirements` 里走 `env.runtimes` 的四个组件名（其余走 `env.tools`）。
var RuntimeKeys = []string{"java", "node", "python", "go"}

// ── 逐文件解析 ──────────────────────────────────────────────────────────────

// parseNvmrc `_parse_nvmrc`：`.nvmrc` 优先于 `.node-version`（顺序也是契约）。
func (d Deps) ParseNvmrc(root string) []Requirement {
	for _, name := range []string{".nvmrc", ".node-version"} {
		file := joinPath(root, name)
		if !d.DetectFS.IsFile(file) {
			continue
		}
		text, err := d.DetectFS.ReadText(file)
		if err != nil {
			continue
		}
		value := pyStrip(text)
		if value != "" {
			return []Requirement{{Name: "node", Spec: value}}
		}
	}
	return nil
}

func (d Deps) ParsePackageJSON(root string) ([]Requirement, error) {
	file := joinPath(root, "package.json")
	if !d.DetectFS.IsFile(file) {
		return nil, nil
	}
	text, err := d.DetectFS.ReadText(file)
	if err != nil {
		return nil, nil
	}
	decoded, err := pyjson.Decode([]byte(text))
	if err != nil {
		return nil, nil // `except (OSError, ValueError): return {}`
	}
	obj, ok := decoded.(*pyjson.Object)
	if !ok {
		return nil, &OptionsError{Message: "package.json 顶层不是对象（参考实现这里是未捕获的 " +
			"AttributeError：" + ExcMask + "）"}
	}
	engines := getField(obj, "engines")
	if !truthyOf(engines) {
		return nil, nil
	}
	mapping, ok := dictOf(engines)
	if !ok {
		return nil, nil
	}
	out := []Requirement{}
	for _, key := range []string{"node", "npm"} {
		value := mapping[key]
		if truthyOf(value) {
			out = append(out, Requirement{Name: key, Spec: pyStr(value)})
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// parsePom `_parse_pom`：根 `pom.xml` 优先于 `backend/pom.xml`。
func (d Deps) ParsePom(root string) []Requirement {
	for _, file := range []string{joinPath(root, "pom.xml"), joinPath(joinPath(root, "backend"), "pom.xml")} {
		if !d.DetectFS.IsFile(file) {
			continue
		}
		text, err := d.DetectFS.ReadText(file)
		if err != nil {
			continue
		}
		if match := javaVersionRE.FindStringSubmatch(text); match != nil {
			return []Requirement{{Name: "java", Spec: pyStrip(match[1])}}
		}
	}
	return nil
}

// parseGradle `_parse_gradle`：`build.gradle` 优先于 `build.gradle.kts`。
func (d Deps) ParseGradle(root string) []Requirement {
	for _, name := range []string{"build.gradle", "build.gradle.kts"} {
		file := joinPath(root, name)
		if !d.DetectFS.IsFile(file) {
			continue
		}
		text, err := d.DetectFS.ReadText(file)
		if err != nil {
			continue
		}
		if match := gradleSourceRE.FindStringSubmatch(text); match != nil {
			return []Requirement{{Name: "java", Spec: match[1]}}
		}
		if match := gradleToolchainRE.FindStringSubmatch(text); match != nil {
			return []Requirement{{Name: "java", Spec: match[1]}}
		}
	}
	return nil
}

func (d Deps) ParseDockerfiles(root string) []Requirement {
	out := []Requirement{}
	seen := map[string]bool{}
	candidates := []string{joinPath(root, "Dockerfile")}
	candidates = append(candidates, d.DetectFS.Glob(root, "Dockerfile.*")...)
	candidates = append(candidates, d.DetectFS.Glob(root, "Containerfile")...)
	candidates = append(candidates, joinPath(joinPath(root, "docker"), "Dockerfile"))
	for _, file := range candidates {
		if !d.DetectFS.IsFile(file) {
			continue
		}
		text, err := d.DetectFS.ReadText(file)
		if err != nil {
			continue
		}
		for _, match := range fromRE.FindAllStringSubmatch(text, -1) {
			parts := strings.SplitN(match[1], ":", 2)
			base := posixBaseName(strings.ToLower(parts[0]))
			kind, known := ImageKind[base]
			if !known {
				continue
			}
			tag := "latest"
			if len(parts) > 1 {
				tag = parts[1]
			}
			if tag == "latest" {
				continue
			}
			vm := dockerTagV.FindStringSubmatch(tag)
			if vm == nil {
				continue
			}
			if !seen[kind] {
				seen[kind] = true
				out = append(out, Requirement{Name: kind, Spec: vm[1]})
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (d Deps) ExtractRequirements(root *string) ([]Requirement, error) {
	if root == nil {
		return nil, nil
	}
	base := *root
	type source struct {
		items []Requirement
		label string
	}
	pkg, err := d.ParsePackageJSON(base)
	if err != nil {
		return nil, err
	}
	sources := []source{
		{pkg, "package.json engines"},
		{d.ParseNvmrc(base), ".nvmrc"},
		{d.ParsePom(base), "pom.xml"},
		{d.ParseGradle(base), "build.gradle"},
		{d.ParseDockerfiles(base), "Dockerfile FROM"},
	}
	if goMod := joinPath(base, "go.mod"); d.DetectFS.IsFile(goMod) {
		if text, err := d.DetectFS.ReadText(goMod); err == nil {
			if match := goModRE.FindStringSubmatch(text); match != nil {
				sources = append(sources, source{[]Requirement{{Name: "go", Spec: match[1]}}, "go.mod"})
			}
		}
	}
	if pyproject := joinPath(base, "pyproject.toml"); d.DetectFS.IsFile(pyproject) {
		if text, err := d.DetectFS.ReadText(pyproject); err == nil {
			if match := pyReqRE.FindStringSubmatch(text); match != nil {
				sources = append(sources,
					source{[]Requirement{{Name: "python", Spec: match[1]}}, "pyproject.toml"})
			}
		}
	}
	out := []Requirement{}
	index := map[[2]string]int{}
	for _, item := range sources {
		for _, req := range item.items {
			key := [2]string{req.Name, req.Spec}
			if _, present := index[key]; present {
				continue
			}
			index[key] = len(out)
			out = append(out, Requirement{Name: req.Name, Spec: req.Spec, Source: item.label})
		}
	}
	return out, nil
}

func posixBaseName(text string) string {
	if index := strings.LastIndex(text, "/"); index >= 0 {
		return text[index+1:]
	}
	return text
}

// ── 对比 ────────────────────────────────────────────────────────────────────

func VersionTuple(spec string) []int {
	match := versionRE.FindStringSubmatch(spec)
	if match == nil {
		return nil
	}
	out := []int{}
	for _, group := range match[1:] {
		if group == "" {
			continue
		}
		number := 0
		for index := 0; index < len(group); index++ {
			number = number*10 + int(group[index]-'0')
		}
		out = append(out, number)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func Satisfied(needSpec string, haveVer string) bool {
	if haveVer == "" {
		return false
	}
	need := VersionTuple(needSpec)
	have := VersionTuple(haveVer)
	if need == nil || have == nil {
		return false
	}
	if strings.Contains(needSpec, ">=") {
		return pyTupleGE(have, need)
	}
	return pyTupleGE(have[:min(len(need), len(have))], need)
}

func pyTupleGE(left []int, right []int) bool {
	for index := 0; index < len(left) && index < len(right); index++ {
		if left[index] != right[index] {
			return left[index] > right[index]
		}
	}
	return len(left) >= len(right)
}

// runtimeIndex 判断组件名走 `env.runtimes` 还是 `env.tools`。
func runtimeIndex(name string) bool {
	for _, key := range RuntimeKeys {
		if key == name {
			return true
		}
	}
	return false
}

func CompareRequirements(reqs []Requirement, runtimes *pyjson.Object,
	tools *pyjson.Object) []ComparedRequirement {
	out := make([]ComparedRequirement, 0, len(reqs))
	for _, req := range reqs {
		need := req.Spec
		table := tools
		if runtimeIndex(req.Name) {
			table = runtimes
		}
		have := ""
		if table != nil {
			if value, present := table.Get(req.Name); present && truthyOf(value) {
				have = pyStr(value)
			}
		}
		ok := Satisfied(need, have)
		advice := "满足"
		switch {
		case ok:
			advice = "满足"
		case have == "":
			advice = "未安装"
		default:
			advice = "版本低/不一致：需 " + need + "，本机 " + have
		}
		display := have
		if display == "" {
			display = "未安装" // `"have": have or "未安装"`
		}
		out = append(out, ComparedRequirement{
			Name: req.Name, Need: need, Have: display, OK: ok, Advice: advice,
			Source: req.Source,
		})
	}
	return out
}

// IsAbsent `_is_absent`：没装（空串或展示值"未安装"）。
func IsAbsent(have string) bool { return have == "" || have == "未安装" }

func MergeRequirements(rows []ComparedRequirement) []ComparedRequirement {
	merged := []ComparedRequirement{}
	index := map[string]int{}
	missingByRow := [][]string{}
	for _, row := range rows {
		name := row.Name
		position, present := index[name]
		if !present {
			index[name] = len(merged)
			merged = append(merged, row)
			if row.OK {
				missingByRow = append(missingByRow, []string{})
			} else {
				missingByRow = append(missingByRow, []string{row.Need})
			}
			continue
		}
		missing := missingByRow[position]
		current := &merged[position]
		if !slices.Contains(strings.Split(current.Need, " / "), row.Need) {
			current.Need = current.Need + " / " + row.Need
		}
		if IsAbsent(current.Have) && !IsAbsent(row.Have) {
			current.Have = row.Have
		}
		if row.Source != "" && !slices.Contains(strings.Split(current.Source, " · "), row.Source) {
			if current.Source == "" {
				current.Source = row.Source
			} else {
				current.Source = current.Source + " · " + row.Source
			}
		}
		current.OK = current.OK && row.OK
		if !row.OK && !slices.Contains(missing, row.Need) {
			missing = append(missing, row.Need)
		}
		missingByRow[position] = missing
	}
	for position := range merged {
		row := &merged[position]
		missing := missingByRow[position]
		switch {
		case row.OK:
			row.Advice = "满足"
		case IsAbsent(row.Have):
			row.Advice = "未安装"
		default:
			row.Advice = "版本低/不一致：需 " + strings.Join(missing, " / ") + "，本机 " + row.Have
		}
	}
	return merged
}
