package intake

import (
	"regexp"
	"slices"
	"strings"

	"deployfix/src/internal/pyjson"
)

// 本文件是 `intake/env_requirements.py`（277 行）的**行为等价**迁移：项目环境需求提取。
//
// 需求源（**只解析机器可读文件，README 这类自然语言不猜 —— 诚实清单**）：
//
//	package.json         → engines.node / engines.npm
//	.nvmrc / .node-version → node 需求（裸版本号）
//	pom.xml              → <java.version> / maven.compiler.source 属性
//	build.gradle(.kts)   → sourceCompatibility / toolchain languageVersion
//	Dockerfile / Containerfile / Dockerfile.* → FROM <base>:<tag>
//	                       （node/python/openjdk/eclipse-temurin/adoptopenjdk/maven/gradle/go…）
//	go.mod               → go 1.x
//	pyproject.toml       → requires-python
//
// 版本语义（宽松诚实）：需求"1.8"表示系列，本机 "1.8.0_312" 判定满足（同主次）；
// "22" 系列 → 本机 22.x 满足、18.x 不满足；支持 `>=X` 前缀。
//
// 它是 CLI `doctor` / preflight（`cli/main.py:716`）的底座，也是"部署前体检"那张表的
// 唯一数据源。
//
// # 注入面
//
// 只有**只读文件系统**（`Deps.DetectFS` 的 `IsFile` / `ReadText` / `Glob`）——
// 不写盘、不起子进程、不出网、不看时钟。所以本层**没有原语可挂、也不新增闸门**
// （docs §10.4 第 176 / 193 条）。
//
// # 两处照抄的 Python 语义 + 一处如实登记的差异
//
//   - `_GRADLE_SOURCE_RE` 的 `\w` 展开成 `[\p{L}\p{N}\p{M}\p{Pc}]`（Python str 正则是
//     Unicode 语义，Go 的 `\w` 只有 ASCII）；`\s` 一律展开成 `pySpaceClass`；
//   - `_version_tuple` 的 `\d` 在 Python 里也认 Unicode 十进制数字（`int("٤")` == 4）——
//     **本实现只认 ASCII**（同 `str.isdigit()` 那处登记）：只在"需求里写全角/阿拉伯数字"
//     这条路上分叉，而那条路两侧都判"解析不出来 → 按缺口提示（人工核对）"；
//   - **一处如实登记的差异**：参考实现的 `_parse_package_json` 在 `package.json` 顶层
//     不是对象时会抛 `AttributeError`（`list.get` 不存在，**没被 catch** ⇒ 调用方直接崩）。
//     Go 侧不制造 panic，改成返回 error（`ExtractRequirements` 的第二个返回值）交调用方
//     —— 不静默当空对象（那是"看起来成功"的假结论）。

// Requirement 一条环境需求（`{name, spec, source}`；键序 = 参考实现的 dict 字面量）。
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
	// Have 本机版本（空 → 展示成"未安装"）。
	Have string
	// OK 是否满足（宽松系列语义）。
	OK bool
	// Advice 缺口/建议（用户可见文案）。
	Advice string
	// Source 出处。
	Source string
}

// Object 渲染成六键对象（键序 = 参考实现的 dict 字面量：name/need/have/ok/advice/source）。
//
// **不在这里做任何归一化**：`have` 的 `or "未安装"` 是 `compare_requirements` 建行时那一步
// （参考实现的 `"have": have or "未安装"`）；`merge_requirements` 拿到什么就原样保留
// （它只在自己那一层判 `_is_absent`）。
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

// ImageKind Dockerfile 基础镜像 → 组件名（`_IMAGE_KIND`；**只有这张表里的镜像算数**）。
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

// parsePackageJSON `_parse_package_json`：`engines.node` / `engines.npm`（node 在前）。
//
// 顶层不是对象 ⇒ 参考实现抛 `AttributeError`（未捕获）⇒ 这里如实返回 error（见文件头）。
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

// parseDockerfiles `_parse_dockerfiles`：四个候选（**顺序也是契约**）→ 每个 `FROM` 的
// 镜像名查 `ImageKind`，**同一组件只记第一个**（先出现的赢）。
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
			// 规范化版本段："8-jdk-jammy" → "8"；"22-alpine" → "22"；"3.11-slim" → "3.11"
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

// ExtractRequirements 返回 `[{name, spec, source}]`；`source` 说明出处（用户可核对）。
//
// 去重键是 `(name, spec)`：**同一个 (组件, 版本) 只留第一次出现的出处**，
// 顺序 = 各需求源的声明序（package.json → .nvmrc → pom.xml → build.gradle → Dockerfile
// → go.mod → pyproject.toml）。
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
				continue // `reqs[(n,s)] = reqs.get((n,s), src)` —— 第一次的出处赢
			}
			index[key] = len(out)
			out = append(out, Requirement{Name: req.Name, Spec: req.Spec, Source: item.label})
		}
	}
	return out, nil
}

// posixBaseName 复刻 `image.split("/")[-1]`：**只按正斜杠切**（与平台无关 ——
// `filepath.Base` 在 Windows 上不认 `/`，那样同一份 Dockerfile 两侧会得出不同的组件名）。
func posixBaseName(text string) string {
	if index := strings.LastIndex(text, "/"); index >= 0 {
		return text[index+1:]
	}
	return text
}

// ── 对比 ────────────────────────────────────────────────────────────────────

// VersionTuple `_version_tuple`：从需求/本机版本串提取 (主, 次…) 数值元组；失败 → nil。
//
// **只认 ASCII 数字**（参考实现的 `\d` 是 Unicode 十进制 —— 见文件头登记）。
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

// Satisfied `_satisfied`：宽松系列语义 —— 需要 1.8 → 本机 1.8.0_312 满足（主次一致或更新）；
// 需要 `>=22` → 本机 ≥22；无本机版本 → False。
func Satisfied(needSpec string, haveVer string) bool {
	if haveVer == "" {
		return false
	}
	need := VersionTuple(needSpec)
	have := VersionTuple(haveVer)
	if need == nil || have == nil {
		return false // 无法解析 → 按缺口提示（人工核对）
	}
	if strings.Contains(needSpec, ">=") {
		return pyTupleGE(have, need)
	}
	// 系列语义：需求主次为下限（1.8 系列 → 1.8.x；22 → 22.x）
	return pyTupleGE(have[:min(len(need), len(have))], need)
}

// pyTupleGE 复刻 Python 的元组比较 `a >= b`（逐项比；全等时更长的更大）。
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

// CompareRequirements 需求 → 本机指纹对比。返回 `[{name, need, have, ok, advice, source}]`。
//
// `runtimes` / `tools` 是环境指纹里的两张表（`env.runtimes` / `env.tools`）。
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

// MergeRequirements 同一组件的多来源需求合并为一行（preflight 展示用）。
//
// `CompareRequirements` 保持"一来源一行"的原始契约（便于逐条审计），展示层再合并，
// 避免 package.json engines / .nvmrc / Dockerfile FROM 都指向 node 时表格出现三行。
//
// 合并语义（逐条照抄）：
//
//   - `need`：各来源需求按出现顺序去重后以 `" / "` 连接（出处仍可核对）；
//   - `have`：取第一个非空（非"未安装"）的本机版本；
//   - `ok`：**全部来源满足才为 True**（任一缺口即整体判缺口）；
//   - `advice`：全满足 → `"满足"`；否则只列未满足的需求；本机未装 → `"未安装"`；
//   - `source`：各来源去重后以 `" · "` 连接。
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
