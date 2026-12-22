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

// 本文件是 `intake/deploy_options.py`（329 行）的**行为等价**迁移。
//
// 参考实现的定位（用户实测痛点）：自然语言入口一句「帮我部署一个 redis」就直接开工 ——
// 部署到哪个目录、哪个端口全由程序默认值决定，用户只能事后去改配置。本模块提供
// "先问、再用"的公共部件：
//
//	suggest()            给出**建议默认值**（工程目录 / 项目探测到的端口），只是建议，需用户确认
//	normalize()          校验用户回答（端口范围、目录是否可用），非法值给出人话原因
//	requirements_block() 把确认后的要求渲染成会话上下文块，写进 bringup 系统提示词
//	apply_scaffold_port() 内置模板新建工程时端口直接落进模板的 `port` 参数
//
// 值统一用 dict 传递：`{"deploy_dir": "/opt/apps/x", "port": 8080}`（端口 nil = 自动）。
//
// # 单一实现（第 198 条）
//
// `normalize` 面（`ParsePort` / `NormalizeDir` / `NormalizeOptions`）原本在
// `internal/web/deployoptions.go` 里有一份"只迁 normalize 用得到的那两个函数"的**部分迁移**
// （P3 第六块为了 `POST /api/sessions` 能起来）。本轮整模块迁到这里之后，`internal/web`
// 那份改成**薄转发**（`type OptionsError = intake.OptionsError` + 四个转发函数）——
// 判据只剩一份实现（`go-lessons.md` 第 198 条："共享原语修对之后，第二实现会立刻变成
// 新的不一致源"）。`agent.RequirementsBlock` 同理（那份注释自己写着"原模块迁进来时必须
// 删掉这一份并把 internal/agent 指过去"）。
//
// # 注入面（全部由 `Deps` 承载；**一次真读盘/真写盘/真探端口都没有**）
//
//	FS.MkdirAll   = `Path.mkdir(parents=True, exist_ok=True)`（`ensure_dir`）
//	FS.ReadText   = `read_meta` 的读（`DetectPort` 先问 meta）
//	DetectFS      = `Path.is_dir/is_file/read_text`（compose / Dockerfile 探测）
//	ExpandUser    = `Path(text).expanduser()`（**读机器**：HOME）
//	PortProbe     = `socket` 的 bind 试探（`probe_port_in_use`；**本层唯一的机器原语**）
//
// `PortProbe` 是"读这台机器"的输入，所以它是注入点而不是写死的 socket 调用：
// 金标/真机验收喂假件（不真探任何端口），生产装配接真实现（`net.Listen` 一下再关掉）。
//
// # 两处照抄参考实现的细节（**不要"顺手修"**）
//
//   - `str.isdigit()` 认 Unicode 十进制数字，本实现只认 ASCII（同
//     `internal/selfcheck.ComposeFacts` 的登记）：只在"用户手打全角端口"这条路上分叉，
//     而那条路两侧都**响亮报错**；
//   - `_PORT_ENTRY` / `_PORTS_KEY` / `_EXPOSE` / `_FROM_RE` 里的 `\s` 是 Python **str** 的
//     Unicode 语义 ⇒ 显式展开成 `pySpaceClass`；`_GRADLE_SOURCE_RE` 的 `\w` 同理展开成
//     `[\p{L}\p{N}\p{M}\p{Pc}]`（Python 的 `\w` = Unicode 单词字符）。

// PortMin / PortMax 端口范围（`PORT_MIN, PORT_MAX = 1, 65535`）。
const (
	PortMin = 1
	PortMax = 65535
)

// OptionsError 对应 `OptionsError`：部署要求非法（端口越界 / 目录被文件占用…）——
// 调用方转成 **400 + 原样文案**（用户看到的就是原因本身）。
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

// ParsePort 复刻 `parse_port(value)`：返回 `(port, error)`；`nil` = 参考实现里的 `None`
// （"用户没指定端口，自动"）。
//
// 逐档照抄的分支（**两条都不许删**，§10.4 第 158 条同族）：
//
//   - `None` → `None`；
//   - **`bool` 先判**（Python 里 `True` 是 `int` 的子类，漏了这档 `True` 会变成端口 1）；
//   - `int` 直取；
//   - 其余走文本档：`str(value).strip().strip("\"'")` → 空/别名 → `None`；**非整数** → 报错；
//   - 最后是范围判定（**`bool` 走不到这里**）。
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
		// 数字串长到溢出（远超端口范围）⇒ 参考实现会算出一个天文数字、再被范围判定拦下。
		return nil, &OptionsError{Message: "端口 " + text + " 超出范围 1-" + strconv.Itoa(PortMax)}
	}
	if port < PortMin || port > PortMax {
		return nil, &OptionsError{Message: "端口 " + strconv.Itoa(port) +
			" 超出范围 1-" + strconv.Itoa(PortMax)}
	}
	return &port, nil
}

// pyDigitValue 取一个字符的**十进制数字值**（Python `str.isdigit()` 认的那一档里
// 能直接进 `int()` 的部分：Unicode 类别 Nd）。
//
// 为什么必须认 Unicode：参考实现的 `text.isdigit()` + `int(text)` 对全角 / 阿拉伯-
// 印度数字（`"８０８０"` / `"٤٤"`）**都成立** ⇒ `parse_port("８０８０")` 在参考实现里是
// **8080**，不是报错。（`²` 那种"isdigit 为真但 `int()` 抛 ValueError"的 No 档不在本实现
// 覆盖范围内 —— 参考实现在那条路上是**未捕获的 ValueError**，Go 侧回一句人话错误；
// 登记在 `docs/dev/go-architecture.md` §13.14 ⑦。）
func pyDigitValue(r rune) (int, bool) {
	if r >= '0' && r <= '9' {
		return int(r - '0'), true
	}
	if !unicode.Is(unicode.Nd, r) {
		return 0, false
	}
	// Nd 的每个区段都是"连续的 10 个数字"（0–9 一段）⇒ (码位 - 段起点) % 10 就是数字值。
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

// pyIsDigits 复刻 `str.isdigit()` 的 Nd 档（**非空且每个字符都是十进制数字**）。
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

// pyDigitsInt 复刻 Nd 数字串上的 `int(text)`；溢出（远超端口范围）→ `ok=false`。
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

// pyInteger 认 `int` 那几档（`isinstance(value, int)`）：Go 侧的 `int` / `int64` /
// 整数形状的 `json.Number`。**浮点不算**（`8080.0` 在参考实现里走文本档 → 报错）。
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

// stripQuotes 复刻 `text.strip("\"'")`（**两端都剥**，且是"任意组合"）。
func stripQuotes(text string) string { return strings.Trim(text, "\"'") }

// NormalizeDir 复刻 `normalize_dir(value, base_dir=...)`：用户给的部署目录 → 绝对路径
// 字符串（空值 = `""` 表示用默认）。
//
// `expand` 对应 `Path(...).expanduser()` 的 `~` 展开（生产 = 进程家目录；金标喂固定值）。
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

// NormalizeOptions 复刻 `normalize(raw, base_dir=...)`：校验前端传来的部署要求 →
// 干净的 `{deploy_dir, port}`（**键序是契约**：`deploy_dir` 在前）。
//
// `raw` 为空 / nil 等同 `dict(raw or {})` → 两个键都在，值分别是 `""` 与 `None`。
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

// ComposeHostPort 从 compose 文件里取第一个宿主端口（只看 `ports:` 段，避免误抓 command 参数）。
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

// MetaPort 复刻 `_meta_port(base)`：DeployFix 生成工程的 meta 里记录的端口（读不到 → nil）。
//
// 例外一律吞掉（参考实现把整段包在 `try/except Exception`）：`parse_port` 对**任一**元素
// 报错 → 整体 nil（不是 continue），`ports` 不是可迭代对象 → 同样 nil。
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

// DockerfileNames 是 `detect_port` 的 Dockerfile 名字候选（**顺序也是契约**：先 `Dockerfile`）。
var DockerfileNames = []string{"Dockerfile", "dockerfile"}

// DetectPort 探测项目默认对外端口：DeployFix 生成工程的 meta → compose ports → Dockerfile EXPOSE。
//
// 探测不到返回 nil（**不猜**：让用户/Agent 决定，而不是写死 8080 假装知道）。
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

// ProbePortInUse 轻量端口占用探测（bind 试探，毫秒级、不起子进程 —— v0.41.0 确认卡当场用）。
//
// 比 `collect_env()`（要跑 docker/node/ss 一堆子进程）便宜得多：确认部署参数时
// **不能**为了报一句占用提示把环境指纹全采一遍。
//
// **本层唯一的机器原语**：走注入的 `Deps.PortProbe`（金标/验收喂假件，一次真 bind 都没有）。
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

// LocationKind location 的**来源类型**（v0.56.46）：`"git"`（仓库/网址，本机会克隆）| `"path"` | `""`。
//
// **为什么单独有这个函数**（用户报的原话）：「从远程仓库克隆的项目不应该被误认为是目录
// 在对方机器上、输入对方机器上的路径」。根因就是以前只有 `is_remote()` 一个名字，而
// "remote" 在界面里被读成了"另一台机器"。两个概念必须分开：
//
//   - **来源是 URL**（本函数 = `"git"`）：部署目录仍在本机，浏览器/选择器照样能用；
//   - **目标是另一台机器**（远程目标）：那走 `connections` / `remote_deploy`
//     （`/api/v1/remote/*`），与本函数无关，也**不该**由 location 是不是 URL 来判断。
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

// IsRemote （历史名，语义 = `IsURLSource`）保留给老调用方/老文档，新代码请用 `IsURLSource`。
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

// PrimaryPortParam 模板里代表"对外端口"的参数名：优先 `port`，否则第一个以 port 结尾的
// （如 flink 的 `ui_port`）。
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

// IsEmpty 部署要求是不是"什么都没指定"（`not deploy_dir and not port`）。
//
// v0.56.103（P1-⑤）：`goal`（用户原话里的**交付要求**）也算"指定了" —— 只写了要求、
// 没写目录端口时，那是"有要求"而不是"什么都没说"（CLI 的确认提示据此换文案）。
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

// Summary 一行摘要（CLI 打印 / 前端时间线用）。
//
// **两处 `str()`**：Python 的 f-string 会把任何真值渲染成 `str(value)`
// （`deploy_dir=123` → `部署目录 123`），所以这里不能当"非字符串 = 空"处理。
//
// v0.56.103（P1-⑤）：`goal` 也进摘要（用户要的是"前后端都起来"这类话，
// 它比目录/端口更能代表这次要干什么）。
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

// RequirementsBlock 渲染成会话上下文块（写进首条用户消息；空要求返回 ""）。
//
// v0.56.49：再加上**复用事实/环境补丁**段（`opts["reuse"]`，来自 `intake/reuse.py`）——
// 同一个项目重复部署时，Agent 先看到"上次的成果还在不在、上次的环境怎么配的"。
// 两段各自独立：没有部署目录/端口时，只有复用段也能单独成立。
//
// v0.56.103（P1-⑤）：再加上**用户原话里的交付要求**段（`opts["goal"]`）。
// 真机事故 `s9a53d4386f`：用户写的"前后端全都部署完成"，`/api/ask` 只拿它做意图分类，
// **一个字节都没进会话** ⇒ 模型只看到路径、按"把页面跑起来"收工，mysql/redis 一个没配。
// 这一段就是那句话的落点（`opts` 里没有 `goal` 键时**整段不出现** ⇒ 既有金标逐字节不变）。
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
			// v0.56.47 真机现场：部署新项目时把**另一个已登记项目**的服务 taskkill 掉。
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

// reuseSection 复刻 `_reuse_section(report)`：不是 dict / 空 → `""`；渲染失败也 `""`。
//
// 渲染本体走**已迁移的** `internal/reuse.Render`（单一事实来源，不重造一份）。
func reuseSection(report any) string {
	obj, ok := report.(*pyjson.Object)
	if !ok || obj == nil || obj.Len() == 0 {
		return ""
	}
	return reuse.Render(obj)
}

// ── Python 语义小工具（端口/文本那几档）──────────────────────────────────────

// pySpaceRune 复刻 Python `str.isspace()` 的码位集合（比 Go 的 `unicode.IsSpace` 多
// `\x1c`–`\x1f` 四个 —— 文件/分组/记录/单元分隔符，Python 认它们是空白）。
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

// pyStrip / pyLStrip / pyRStrip 复刻 `str.strip()` / `str.lstrip()` / `str.rstrip()`。
func pyStrip(text string) string  { return pyRStrip(pyLStrip(text)) }
func pyLStrip(text string) string { return strings.TrimLeftFunc(text, pySpaceRune) }
func pyRStrip(text string) string { return strings.TrimRightFunc(text, pySpaceRune) }

// pyIndent 复刻 `len(line) - len(line.lstrip())` —— **按码位**数（不是字节）。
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

// pyIter 复刻 `for x in (value or [])` 的可迭代语义：
// `ok=false` 表示参考实现会抛 `TypeError`（调用方按"整段失败"处理）。
//
// 三档都要认：字符串按**码位**迭代、dict 迭代**键**、其余列表；数字/布尔不可迭代。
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

// objectValue 取一个键（缺失 / 不是对象 → nil）。
func objectValue(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}
