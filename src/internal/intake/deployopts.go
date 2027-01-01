package intake

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/reuse"
)

// PortMin / PortMax 端口范围（`PORT_MIN, PORT_MAX = 1, 65535`）。
const (
	PortMin = 1
	PortMax = 65535
)

type OptionsError struct{ Message string }

// Error 实现 error（文案就是 `str(exc)`，用户可见）。
func (e *OptionsError) Error() string { return e.Message }

// StatFunc 是 `normalize_dir` 唯一要碰的文件系统原语（`path.exists()` / `path.is_dir()`）。
type StatFunc func(path string) (exists bool, isDir bool)

// parsePortAliases 是 `parse_port` 里那几个"等于没指定"的字面量（`text.lower() in {...}`）。
var parsePortAliases = map[string]bool{
	"auto": true, "自动": true, "default": true, "默认": true,
	"none": true, "null": true, "-": true,
}

func ParsePort(value any) (*int, error) {
	if value == nil {
		return nil, nil
	}
	if _, isBool := value.(bool); isBool {
		return nil, &OptionsError{Message: "端口必须是数字"}
	}
	if port, ok := pyInteger(value); ok {
		if port < PortMin || port > PortMax {
			return nil, &OptionsError{Message: "端口 " + strconv.Itoa(port) +
				" 超出范围 1-" + strconv.Itoa(PortMax)}
		}
		return &port, nil
	}
	text := stripQuotes(pyStrip(pyStr(value)))
	if text == "" || parsePortAliases[strings.ToLower(text)] {
		return nil, nil
	}
	if !pyIsDigits(text) {
		return nil, &OptionsError{Message: "端口必须是 1-" + strconv.Itoa(PortMax) +
			" 的数字，收到「" + pyStr(value) + "」"}
	}
	port, ok := pyDigitsInt(text)
	if !ok {
		return nil, &OptionsError{Message: "端口 " + text + " 超出范围 1-" + strconv.Itoa(PortMax)}
	}
	if port < PortMin || port > PortMax {
		return nil, &OptionsError{Message: "端口 " + strconv.Itoa(port) +
			" 超出范围 1-" + strconv.Itoa(PortMax)}
	}
	return &port, nil
}

func pyDigitValue(r rune) (int, bool) {
	if r >= '0' && r <= '9' {
		return int(r - '0'), true
	}
	if !unicode.Is(unicode.Nd, r) {
		return 0, false
	}
	for _, item := range unicode.Nd.R16 {
		if r >= rune(item.Lo) && r <= rune(item.Hi) {
			if (int(item.Hi)-int(item.Lo)+1)%10 != 0 {
				return 0, false
			}
			return (int(r) - int(item.Lo)) % 10, true
		}
	}
	for _, item := range unicode.Nd.R32 {
		if r >= rune(item.Lo) && r <= rune(item.Hi) {
			if (int(item.Hi)-int(item.Lo)+1)%10 != 0 {
				return 0, false
			}
			return (int(r) - int(item.Lo)) % 10, true
		}
	}
	return 0, false
}

func pyIsDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, r := range text {
		if _, ok := pyDigitValue(r); !ok {
			return false
		}
	}
	return true
}

func pyDigitsInt(text string) (int, bool) {
	value := 0
	for _, r := range text {
		digit, ok := pyDigitValue(r)
		if !ok {
			return 0, false
		}
		if value > (1 << 40) {
			return 0, false
		}
		value = value*10 + digit
	}
	return value, true
}

func pyInteger(value any) (int, bool) {
	switch item := value.(type) {
	case int:
		return item, true
	case int32:
		return int(item), true
	case int64:
		return int(item), true
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return int(number), true
		}
		return 0, false
	}
	return 0, false
}

func stripQuotes(text string) string { return strings.Trim(text, "\"'") }

func NormalizeDir(value any, baseDir string, expand func(string) string,
	stat StatFunc) (string, error) {
	if value == nil {
		return "", nil
	}
	text := stripQuotes(pyStrip(pyStr(value)))
	if text == "" {
		return "", nil
	}
	path := expand(text)
	if !hostpath.IsAbs(path) && baseDir != "" {
		path = hostpath.Concat(expand(baseDir), path)
	}
	path = hostpath.Str(path)
	if stat != nil {
		exists, isDir := stat(path)
		if exists && !isDir {
			return "", &OptionsError{Message: "部署目录 " + path + " 是一个文件，不能作为目录使用"}
		}
	}
	return path, nil
}

func NormalizeOptions(raw *pyjson.Object, baseDir string, expand func(string) string,
	stat StatFunc) (*pyjson.Object, error) {
	var rawDir, rawPort any
	if raw != nil {
		rawDir, _ = raw.Get("deploy_dir")
		rawPort, _ = raw.Get("port")
	}
	dir, err := NormalizeDir(rawDir, baseDir, expand, stat)
	if err != nil {
		return nil, err
	}
	port, err := ParsePort(rawPort)
	if err != nil {
		return nil, err
	}
	var portValue any
	if port != nil {
		portValue = *port
	}
	return pyjson.NewObjectFrom(
		pyjson.F("deploy_dir", dir),
		pyjson.F("port", portValue),
	), nil
}

// ── 端口探测 ────────────────────────────────────────────────────────────────

// portsKeyRE `^ports\s*:\s*$`（`\s` 用 Python 的 Unicode 语义）。
var portsKeyRE = regexp.MustCompile(`^ports[` + pySpaceClass + `]*:[` + pySpaceClass + `]*$`)

// portEntryRE compose ports 条目：
// `["127.0.0.1:8080:80"]` / `["8080:80"]` / `[8080:80]` / `["8080:80/tcp"]`。
var portEntryRE = regexp.MustCompile(`^-[` + pySpaceClass + `]*["']?(?:[0-9.]*:)?([0-9]{1,5}):` +
	`([0-9]{1,5})(?:/(?:tcp|udp))?["']?[` + pySpaceClass + `]*(?:#.*)?$`)

// exposeRE `^\s*EXPOSE\s+([0-9]{1,5})`（IGNORECASE）。
var exposeRE = regexp.MustCompile(`(?i)^[` + pySpaceClass + `]*EXPOSE[` + pySpaceClass + `]+([0-9]{1,5})`)

func ComposeHostPort(text string) *int {
	inPorts := false
	keyIndent := 0
	for _, raw := range pytext.SplitLines(text) {
		line := pyRStrip(raw)
		stripped := pyStrip(line)
		if stripped == "" || strings.HasPrefix(stripped, "#") {
			continue
		}
		indent := pyIndent(line)
		if !inPorts {
			if portsKeyRE.MatchString(stripped) {
				inPorts, keyIndent = true, indent
			}
			continue
		}
		if indent <= keyIndent && !strings.HasPrefix(stripped, "-") {
			inPorts = false
			if portsKeyRE.MatchString(stripped) {
				inPorts, keyIndent = true, indent
			}
			continue
		}
		if match := portEntryRE.FindStringSubmatch(stripped); match != nil {
			if number, err := strconv.Atoi(match[1]); err == nil {
				return &number
			}
		}
	}
	return nil
}

func (d Deps) MetaPort(base string) *int {
	meta := d.ReadMeta(base)
	items, ok := pyIter(getField(meta, "ports"))
	if !ok {
		return nil
	}
	for _, raw := range items {
		port, err := ParsePort(raw)
		if err != nil {
			return nil
		}
		if port != nil {
			return port
		}
	}
	return nil
}

var DockerfileNames = []string{"Dockerfile", "dockerfile"}

func (d Deps) DetectPort(root *string) *int {
	if root == nil || *root == "" {
		return nil
	}
	base := d.ExpandUser(*root)
	if !d.DetectFS.IsDir(base) {
		return nil
	}
	if port := d.MetaPort(base); port != nil {
		return port
	}
	for _, name := range ComposeNames {
		path := joinPath(base, name)
		if !d.DetectFS.IsFile(path) {
			continue
		}
		text, err := d.DetectFS.ReadText(path)
		if err != nil {
			continue
		}
		if port := ComposeHostPort(text); port != nil {
			return port
		}
	}
	for _, name := range DockerfileNames {
		path := joinPath(base, name)
		if !d.DetectFS.IsFile(path) {
			continue
		}
		text, err := d.DetectFS.ReadText(path)
		if err != nil {
			continue
		}
		for _, line := range pytext.SplitLines(text) {
			match := exposeRE.FindStringSubmatch(line)
			if match == nil {
				continue
			}
			if port, err := ParsePort(match[1]); err == nil && port != nil {
				return port
			}
		}
	}
	return nil
}

// PortConflict 端口占用提示（部署前告知，别等 compose 起不来才发现）。
func PortConflict(port *int, portsInUse []int) string {
	if port == nil || *port == 0 {
		return ""
	}
	for _, used := range portsInUse {
		if used == *port {
			return "端口 " + strconv.Itoa(*port) + " 当前已被本机其他进程占用：" +
				"部署时可能需要先停掉占用者，或换一个端口"
		}
	}
	return ""
}

func (d Deps) ProbePortInUse(port *int) bool {
	if port == nil || *port == 0 {
		return false
	}
	if d.PortProbe == nil {
		return false
	}
	return d.PortProbe(*port)
}

// ── 目录 ────────────────────────────────────────────────────────────────

// EnsureDir 确保部署目录存在（不存在则创建）；失败给出人话原因。
func (d Deps) EnsureDir(path string) (string, error) {
	target := d.ExpandUser(pyStr(path))
	if err := d.FS.MkdirAll(target); err != nil {
		return "", &OptionsError{Message: "部署目录 " + target + " 不可用（" +
			excDetail(err) + "）"}
	}
	return target, nil
}

// ── 组装 ────────────────────────────────────────────────────────────────

func LocationKind(location string) string {
	text := pyStrip(location)
	if text == "" {
		return ""
	}
	for _, prefix := range []string{"http://", "https://", "git@", "ssh://"} {
		if strings.HasPrefix(text, prefix) {
			return "git"
		}
	}
	return "path"
}

// IsURLSource 是不是"仓库/网址"来源（= 不能当"部署目录"用，会被克隆到别处）。
func IsURLSource(location *string) bool {
	if location == nil {
		return false
	}
	return LocationKind(*location) == "git"
}

func IsRemote(location *string) bool { return IsURLSource(location) }

// Suggest 建议默认值（仅供确认卡预填；用户可改）。
func (d Deps) Suggest(location *string, scaffoldDir string, scaffoldPort *int) *pyjson.Object {
	deployDir := scaffoldDir
	if deployDir == "" && location != nil && !IsRemote(location) {
		deployDir = *location
	}
	probe := deployDir
	if probe == "" && location != nil {
		probe = *location
	}
	var port *int
	if scaffoldPort != nil && *scaffoldPort != 0 {
		port = scaffoldPort
	} else {
		var root *string
		if probe != "" {
			root = &probe
		}
		port = d.DetectPort(root)
	}
	var portValue any
	if port != nil {
		portValue = *port
	}
	return pyjson.NewObjectFrom(pyjson.F("deploy_dir", deployDir), pyjson.F("port", portValue))
}

func PrimaryPortParam(tpl *Template) string {
	keys := templateParamKeys(tpl)
	for _, key := range keys {
		if key == "port" {
			return "port"
		}
	}
	for _, key := range keys {
		if strings.HasSuffix(key, "port") {
			return key
		}
	}
	return ""
}

// templateParamKeys `[getattr(p, "key", "") for p in getattr(tpl, "params", ()) or ()]`。
func templateParamKeys(tpl *Template) []string {
	if tpl == nil {
		return nil
	}
	out := make([]string, 0, len(tpl.Params))
	for _, param := range tpl.Params {
		out = append(out, param.Key)
	}
	return out
}

// TemplateDefaultPort 模板声明的默认端口（用于确认卡预填）。
func TemplateDefaultPort(tpl *Template) *int {
	key := PrimaryPortParam(tpl)
	if key == "" {
		return nil
	}
	for _, param := range tpl.Params {
		if param.Key != key {
			continue
		}
		port, err := ParsePort(param.Default)
		if err != nil {
			return nil
		}
		return port
	}
	return nil
}

// ApplyScaffoldPort 内置模板工程：把用户确认的端口写进模板的端口参数
// （生成的文件即目标端口）。
func ApplyScaffoldPort(opts *pyjson.Object, params *Params, tpl *Template) *Params {
	merged := NewParams()
	if params != nil {
		for _, key := range params.Keys() {
			merged.Set(key, params.Get(key))
		}
	}
	key := PrimaryPortParam(tpl)
	var port any
	if opts != nil {
		port, _ = opts.Get("port")
	}
	if key != "" && truthyOf(port) {
		merged.Set(key, pyStr(port))
	}
	return merged
}

func IsEmpty(opts *pyjson.Object) bool {
	return !truthyObjectKey(opts, "deploy_dir") && !truthyObjectKey(opts, "port") &&
		!truthyObjectKey(opts, "goal")
}

// truthyObjectKey 取一个键并按 Python 真值判定（缺失 = 假）。
func truthyObjectKey(obj *pyjson.Object, key string) bool {
	if obj == nil {
		return false
	}
	value, _ := obj.Get(key)
	return truthyOf(value)
}

func Summary(opts *pyjson.Object) string {
	parts := []string{}
	if dir := objectValue(opts, "deploy_dir"); truthyOf(dir) {
		parts = append(parts, "部署目录 "+pyStr(dir))
	}
	if port := objectValue(opts, "port"); truthyOf(port) {
		parts = append(parts, "对外端口 "+pyStr(port))
	}
	if goal := objectValue(opts, "goal"); truthyOf(goal) {
		parts = append(parts, "交付要求 "+pyStr(goal))
	}
	if len(parts) == 0 {
		return "使用默认部署参数"
	}
	return strings.Join(parts, "；")
}

func RequirementsBlock(opts *pyjson.Object) string {
	lines := []string{}
	deployDir := objectValue(opts, "deploy_dir")
	if truthyOf(deployDir) {
		lines = append(lines,
			"- 部署目录（用户指定）："+pyStr(deployDir),
			"  · compose/项目工作目录请指向它（`--project-directory` 或 cd 到该目录）；"+
				"文件落地、数据卷相对路径都按它算；目录不存在请先创建。",
			"  · 不要把项目部署到其它目录（用户已明确指定）；确有必要改，先说明原因。",
		)
	}
	port := objectValue(opts, "port")
	if truthyOf(port) {
		text := pyStr(port)
		lines = append(lines,
			"- 对外端口（用户指定）："+text,
			"  · 必须让服务**实际监听 "+text+"**：改 compose 的 ports 映射（"+
				"`\""+text+":<容器端口>\"`）、启动参数（`--port`）或配置文件；",
			"  · 验证要给出证据（`docker compose ps` / `ss -ltnp` / 探测该端口的输出）；",
			"  · 端口被占用时先查占用者并说明，**不允许静默换端口**；确实无法满足 → mark_stuck。",
			"  · 若占用者是**妙手已登记的项目**（「我的项目」里那条，或 ~/.deployfix/procs.json"+
				" 里记的进程），**必须先让用户选**（停掉旧项目 / 换端口 / 取消），"+
				"**不许直接 taskkill** —— 那是另一个项目正在跑的服务；用户没答复就用别的端口"+
				"或 mark_stuck，不要替他决定。",
		)
	}
	goal := objectValue(opts, "goal")
	if truthyOf(goal) {
		lines = append(lines,
			"- 交付要求（用户原话）："+pyStr(goal),
			"  · 这是用户**这一轮到底要什么**的原话。逐条对着它收工，不要按「看起来跑起来了」收工；",
			"  · 它提到的东西**一件都不能默认跳过**：数据库/缓存这类中间件要真的起、真的能连"+
				"（建库、导 SQL、应用日志里没有连不上），前后端这类多仓要真的都起来；",
			"  · 需要别的仓库或外部服务才能满足它时，**先跟用户确认**再动手，不要因为「仓库里没有」"+
				"就当它不存在；",
			"  · 收工时逐条交代下场（做到 / 没做到 + 原因）。「另需 MySQL」「需另行部署后端」"+
				"这类说法出现在总结里，就说明**没做完**。",
		)
	}
	parts := []string{}
	if len(lines) > 0 {
		parts = append(parts, strings.Join(append(
			[]string{"# 用户指定的部署要求（硬性，优先于项目默认值）"}, lines...), "\n"))
	}
	if block := reuseSection(objectValue(opts, "reuse")); block != "" {
		parts = append(parts, block)
	}
	return strings.Join(parts, "\n\n")
}

func reuseSection(report any) string {
	obj, ok := report.(*pyjson.Object)
	if !ok || obj == nil || obj.Len() == 0 {
		return ""
	}
	return reuse.Render(obj)
}

// ── Python 语义小工具（端口/文本那几档）──────────────────────────────────────

func pySpaceRune(r rune) bool {
	switch {
	case r < 0x80:
		return r == ' ' || (r >= 0x09 && r <= 0x0d) || (r >= 0x1c && r <= 0x1f)
	case r == 0x85 || r == 0xA0 || r == 0x1680:
		return true
	case r >= 0x2000 && r <= 0x200A:
		return true
	case r == 0x2028 || r == 0x2029 || r == 0x202F || r == 0x205F || r == 0x3000:
		return true
	}
	return unicode.IsSpace(r)
}

func pyStrip(text string) string  { return pyRStrip(pyLStrip(text)) }
func pyLStrip(text string) string { return strings.TrimLeftFunc(text, pySpaceRune) }
func pyRStrip(text string) string { return strings.TrimRightFunc(text, pySpaceRune) }

func pyIndent(line string) int {
	count := 0
	for _, r := range line {
		if !pySpaceRune(r) {
			break
		}
		count++
	}
	return count
}

func pyIter(value any) ([]any, bool) {
	if !truthyOf(value) {
		return nil, true
	}
	switch item := value.(type) {
	case string:
		out := make([]any, 0, len([]rune(item)))
		for _, r := range item {
			out = append(out, string(r))
		}
		return out, true
	case map[string]any:
		keys := make([]string, 0, len(item))
		for key := range item {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out := make([]any, 0, len(keys))
		for _, key := range keys {
			out = append(out, key)
		}
		return out, true
	case bool, int, int64, float64, json.Number:
		return nil, false
	}
	if items := listOf(value); items != nil {
		return items, true
	}
	if obj, ok := value.(*pyjson.Object); ok && obj != nil {
		out := make([]any, 0, obj.Len())
		for _, field := range obj.Fields() {
			out = append(out, field.Key)
		}
		return out, true
	}
	return nil, false
}

func objectValue(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}
