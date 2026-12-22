package web

// `/api/ask` 的**七个 helper**（参考实现 `src/deployfix/web/app.py` 第 56–232 行）+
// 那一层要碰的文件系统面（`AskPath`）。
//
// 参考实现里这七个都是**模块级私有函数**，`ask` 直接按名字调；Go 侧收在这一个文件里，
// 每个都**薄转发**到已迁的层（`internal/intake` / `internal/reuse` / `internal/containerenv`），
// **不建第二实现**（`go-lessons.md` 第 198 条）：
//
//	_location_state        → 本文件（判据只有"存在 / 是目录"，读盘走 AskPath）
//	_location_warnings     → 本文件（判据是 `_PROJECT_MARKERS` ∩ 目录项 + `.git`）
//	_container_env_warning → `container_env.Env`（`Deps.Probe` 由装配层给）
//	_reuse_report          → `reuse.Inspect` + `reuse.WorthReporting` + `deployed.load`
//	_reuse_hint            → `reuse.SummaryLine`
//	_detect_form           → `intake.Deps.DetectDeployMethod`
//	_same_path             → `hostpath.Str` + `hostpath.IsWindows`（= `os.path.normcase/normpath`）
//
// **`_PROJECT_MARKERS` 是用户可见判据**（"存在但不是项目"那句诚实提醒的触发条件），
// 所以它逐字搬过来并在金标 `constants` 例里冻住：`AskProjectMarkers`。

import (
	"os"
	"strings"

	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/reuse"
)

// AskProjectMarkers 是 `_PROJECT_MARKERS`（app.py:56–62 的 24 个特征文件名，**顺序即契约**）。
//
// 条数口径的订正（第七批合并轮）：这里原文写"25 个"，与三处一手事实都不符 ——
// 真参考实现 `src/deployfix/web/app.py:56–62` **24 条**、金标域 `ask` 的
// `expected.constants.PROJECT_MARKERS`（由真实现生成）**24 条**、本表本身**24 条**。
// `acceptance/311` ④.2 的文案写的也是 24（那一侧本来是对的，未动）。
var AskProjectMarkers = []string{
	"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml",
	"Dockerfile", "package.json", "pom.xml", "build.gradle", "build.gradle.kts",
	"go.mod", "Cargo.toml", "requirements.txt", "pyproject.toml", "setup.py",
	"Makefile", "Chart.yaml", "kustomization.yaml", "deploy.sh", "deploy.ps1",
	"deploy.cmd", "start.sh", "serverless.yml", "vercel.json", "README.md",
}

// AskPath 是参考实现里 `web/app.py` 模块级 `Path` 的替身面。
//
// **只列这一层真正问过的方法**（多一个 = 给假件加一个没人用的面）：
// `expanduser` / `exists` / `is_dir` / `iterdir` / `str` / `name` / `/`。
// 生产实现是 `osAskPath`（`hostpath` + `os.Stat`）；金标重放喂 `askTree` 的假件。
type AskPath interface {
	// Text 复刻 `str(path)`。
	Text() string
	// Name 复刻 `path.name`。
	Name() string
	// Join 复刻 `path / part`（**纯拼接**，pathlib 的 `/` 语义）。
	Join(part string) AskPath
	// ExpandUser 复刻 `path.expanduser()`（`~` 的落点由装配层给）。
	ExpandUser(home string) AskPath
	// Exists 复刻 `path.exists()`。
	Exists() bool
	// IsDir 复刻 `path.is_dir()`。
	IsDir() bool
	// ItDir 复刻 `path.iterdir()`（读不到 → error，调用方按 `OSError` 分支处理）。
	ItDir() ([]AskPath, error)
}

// osAskPath 是生产用的 `AskPath`（真文件系统；**一次写都没有**）。
type osAskPath struct{ value string }

// NewAskPath 造一个生产用的路径（装配层与验收程序用）。
func NewAskPath(value string) AskPath { return osAskPath{value: value} }

func (p osAskPath) Text() string { return p.value }
func (p osAskPath) Name() string { return hostpath.Name(p.value) }
func (p osAskPath) Join(part string) AskPath {
	return osAskPath{hostpath.Concat(p.value, part)}
}
func (p osAskPath) ExpandUser(home string) AskPath {
	return osAskPath{hostpath.ExpandUser(p.value, home)}
}
func (p osAskPath) Exists() bool {
	_, err := os.Stat(p.value)
	return err == nil
}
func (p osAskPath) IsDir() bool {
	info, err := os.Stat(p.value)
	return err == nil && info.IsDir()
}
func (p osAskPath) ItDir() ([]AskPath, error) {
	entries, err := os.ReadDir(p.value)
	if err != nil {
		return nil, err
	}
	out := make([]AskPath, 0, len(entries))
	for _, entry := range entries {
		out = append(out, osAskPath{hostpath.Concat(p.value, entry.Name())})
	}
	return out, nil
}

// askIsURLSource 复刻 `text.startswith(("http://", "https://", "git@", "ssh://"))`
// （转发到已迁的 `intake.LocationKind`，**不重写前缀表**）。
func askIsURLSource(text string) bool { return intake.LocationKind(text) == "git" }

// askLocationState 复刻 `_location_state(location)`：路径/URL 是否可用 + **诚实原因**。
//
// 三种情况分开说（v0.41.0 的用户诉求）：URL 直接可用；不存在 / 是文件各一句**原样文案**；
// 目录为空或没有项目特征 → 可用（只警告不拦，交给 `askLocationWarnings`）。
func askLocationState(deps AskDeps, location string) (bool, string) {
	text := strings.TrimSpace(location)
	if askIsURLSource(text) {
		return true, ""
	}
	path := deps.Path(text).ExpandUser(deps.Home)
	if !path.Exists() {
		return false, "路径不存在：" + text + "（请确认路径拼写，或把它改成要部署的项目目录）"
	}
	if !path.IsDir() {
		return false, text + " 是一个文件，不是项目目录"
	}
	return true, ""
}

// askLocationWarnings 复刻 `_location_warnings(location)`：存在但"不像项目"的诚实提醒。
func askLocationWarnings(deps AskDeps, location string) []string {
	text := strings.TrimSpace(location)
	if askIsURLSource(text) {
		return []string{}
	}
	path := deps.Path(text).ExpandUser(deps.Home)
	if !path.IsDir() {
		return []string{}
	}
	entries, err := path.ItDir()
	if err != nil {
		return []string{"目录无法读取（" + askExcDetail(err) + "）"}
	}
	if len(entries) == 0 {
		return []string{"目录 " + text + " 是空的：里面没有可部署的项目文件"}
	}
	names := map[string]bool{}
	for _, entry := range entries {
		names[entry.Name()] = true
	}
	marker := false
	for _, name := range AskProjectMarkers {
		if names[name] {
			marker = true
			break
		}
	}
	if !marker && !path.Join(".git").Exists() {
		return []string{"目录 " + text + " 里没有检测到项目特征文件" +
			"（compose / Dockerfile / package.json / pom.xml / Makefile / .git 等）：" +
			"如果这不是项目根目录，请改成项目目录"}
	}
	return []string{}
}

// askDirNonEmpty 报告"用户选中的部署目录**已存在且非空**"（v0.56.190）。
//
// 为什么需要它：确认卡上的「装进新建的子文件夹吗」那一行，只有在**目录里已经有东西**时
// 才有意义（空目录 / 不存在 ⇒ 直接就能用，问一句纯属噪音）。改前那一行**永远渲染**，
// 用户看见一个可选输入框却不知道什么时候该填它 —— 这就是"选文件夹逻辑混乱"的一半。
//
// 判据来源必须是**同一份盘上事实**：走 `deps.Path(...).ItDir()`（与 `askLocationWarnings`
// 同一个原语），读不了目录时按"非空"处理（宁可多问一句，也不要把一个会 409 的目录
// 当成空的放过去）。URL 来源不是本机目录 ⇒ 恒 false（克隆目标由 git 自己判）。
func askDirNonEmpty(deps AskDeps, dir string) bool {
	text := strings.TrimSpace(dir)
	if text == "" || askIsURLSource(text) {
		return false
	}
	path := deps.Path(text).ExpandUser(deps.Home)
	if !path.IsDir() {
		return false
	}
	entries, err := path.ItDir()
	if err != nil {
		return true // 读不了 ⇒ 按非空处理（保守：宁可多问一句）
	}
	return len(entries) > 0
}

// askContainerEnvWarning 复刻 `_container_env_warning(app_cfg=None)`：
// 容器环境**没就绪**才给一块警示（就绪 / 未探明都返回 nil）。
//
// ⚠ 参考实现的 `except Exception: return None` 对应"`Probe` 自己绝不上抛"
// （`containerenv.Deps.Probe` 的契约）——所以这里没有 error 分支，也不该有。
func askContainerEnvWarning(deps AskDeps) *pyjson.Object {
	env := deps.ContainerEnvProbe()
	if env == nil || env.Ready() || env.State == containerenv.Unknown {
		return nil
	}
	return pyjson.NewObjectFrom(
		pyjson.F("state", env.State),
		pyjson.F("headline", env.Headline),
		pyjson.F("steps", pyjson.AsList(env.Steps)),
		pyjson.F("actions", pyjson.AsList(env.Actions)),
		pyjson.F("wsl_available", env.WSLAvailable),
		pyjson.F("desktop_installed", env.DesktopInstalled),
	)
}

// askReuseReport 复刻 `_reuse_report(path, *, location="")`：部署前扫一眼目标目录的**复用事实**。
//
// 三条判据照抄：
//   - 空路径 / 不是目录 → `nil`（"探测失败当没有"，**不发明事实**）；
//   - 登记行按 `str(r.root)` 展开后与目标目录**逐字相等**捞出（`deployed.load()` 的读面）；
//   - 只有 `reuse.WorthReporting` 为真的报告才返回（干净目录一个字都不说，免得噪声）。
func askReuseReport(deps AskDeps, path string, location string) *pyjson.Object {
	text := strings.TrimSpace(path)
	if text == "" {
		return nil
	}
	base := deps.Path(text).ExpandUser(deps.Home)
	if !base.IsDir() {
		return nil
	}
	var row *registry.Item
	for _, candidate := range deps.LoadDeployed() {
		root := candidate.Str("root")
		if root == "" {
			continue
		}
		if deps.Path(root).ExpandUser(deps.Home).Text() == base.Text() {
			row = candidate
			break
		}
	}
	report := deps.ReuseInspect(base.Text(),
		reuse.InspectOptions{Row: AskReuseRow(row), Source: location})
	if !reuse.WorthReporting(report) {
		return nil
	}
	return report
}

// AskReuseRow 把一行登记（`*registry.Item`）折成 `*reuse.Row`。
//
// **为什么需要它**（`§13.15 ①` 第 10 条的登记）：`reuse.RowFacts` 只读
// `name/session_id/port/ports/start_cmd/start_cmds/env_patches`，而那两个包之间**没有**
// 转换点（`internal/reuse` 不认识 `registry.Item`）—— 所以接线的那一层自己转。
// 这是**数据适配**，不是第二实现：判据（`RowFacts` 的合并与去重）仍然只在 `internal/reuse` 里。
func AskReuseRow(item *registry.Item) *reuse.Row {
	if item == nil {
		return nil
	}
	row := &reuse.Row{
		Name:      item.Str("name"),
		SessionID: item.Str("session_id"),
		Port:      item.Int("port"),
	}
	if value, present := item.Get("ports"); present {
		row.Ports = askIntsOf(value)
	}
	if value, present := item.Get("start_cmd"); present {
		row.StartCmd = askStringListOf(value)
	}
	if value, present := item.Get("start_cmds"); present {
		row.StartCmds = askStringListsOf(value)
	}
	if value, present := item.Get("env_patches"); present {
		row.EnvPatches = askAnyList(value)
	}
	return row
}

// askIntsOf 复刻 `list[int]`（非列表 / 不可解析的元素丢掉）。
func askIntsOf(value any) []int {
	out := []int{}
	for _, item := range askAnyList(value) {
		if number, ok := askIntOK(item); ok {
			out = append(out, number)
		}
	}
	return out
}

// askIntOK 读一个整数（照 `int(x or 0)` 的容错：不可解析 → false）。
func askIntOK(value any) (int, bool) {
	if !pyTruthy(value) {
		return 0, false
	}
	switch value.(type) {
	case int, int64, float64, string:
		return pyIntOrZero(value), true
	}
	return 0, false
}

// askStringListOf 复刻 `list[str]`。
func askStringListOf(value any) []string {
	out := []string{}
	for _, item := range askAnyList(value) {
		out = append(out, pyStrOr(item))
	}
	return out
}

// askStringListsOf 复刻 `list[list[str]]`。
func askStringListsOf(value any) [][]string {
	out := [][]string{}
	for _, item := range askAnyList(value) {
		out = append(out, askStringListOf(item))
	}
	return out
}

// askReuseHint 复刻 `_reuse_hint(report)`：确认卡/CLI 上的一句复用提示。
func askReuseHint(report *pyjson.Object) string {
	if report == nil {
		return ""
	}
	if value, _ := report.Get("reuse"); !pyTruthy(value) {
		return ""
	}
	return reuse.SummaryLine(report)
}

// askDetectForm 复刻 `_detect_form(location)`：**便宜**的形态探测（只读本地目录）。
//
// 绝不 clone git URL、不起会话、不跑 docker —— 它用在"确认之前"的冲突判定上。
func askDetectForm(deps AskDeps, location string) string {
	text := strings.TrimSpace(location)
	if text == "" || askIsURLSource(text) {
		return ""
	}
	path := deps.Path(text).ExpandUser(deps.Home)
	if !path.IsDir() {
		return ""
	}
	method, _ := deps.DetectDeployMethod(path.Text())
	return method
}

// askSamePath 复刻 `_same_path(left, right)`：两条路径是不是**同一个位置**。
//
// 为什么不用 `abspath(a) != abspath(b)`：它在 Windows 上**保留大小写**
// （`D:\test` 与 `d:\test\` 判不等）→ 用户明明部署在原目录，却被提示"部署目录与项目目录不同"
// （v0.56.52 用户问的那句话）。`normcase` 在 POSIX 上不做大小写折叠（正确），
// 在 Windows 上折叠 → 两边语义都对。
func askSamePath(left string, right string) bool {
	return askNormcase(askAbspath(left)) == askNormcase(askAbspath(right))
}

// askNormcase 复刻 `os.path.normcase`：Windows 上**折叠大小写**（分隔符由 `hostpath.Str` 归一），
// POSIX 上是恒等。
func askNormcase(path string) string {
	text := hostpath.Str(path)
	if hostpath.IsWindows() {
		return strings.ToLower(text)
	}
	return text
}

// askAbspath 复刻 `os.path.abspath`（相对路径接到 `os.getcwd()` 上；纯词法，不碰盘）。
func askAbspath(path string) string {
	if hostpath.IsAbs(path) {
		return hostpath.Str(path)
	}
	dir, err := os.Getwd()
	if err != nil {
		dir = ""
	}
	return hostpath.Str(hostpath.Join(dir, path))
}

// AskPortOwner 把 `deployed.PortConflictReport` 的 map 折成**参考实现的键序**的保序对象。
//
// 为什么要在装配层做：Python 的 `port_conflict_report` 返回的是一个 **dict 字面量**
// （`port / owners / registered / project / root / pid / message`，`owners` 的每一行是
// `pid / cmdline / local / registered / project / root`），而 Go 侧那一层返回的是
// `map[string]any`（键序在序列化时会被排序）—— 键序是响应体字节的一部分，
// 所以"谁装配谁定序"（`§13.15 ①` 第 8 条登记的那个"调用方组装"缺口就在这里收口）。
//
// 空表 = 没探到占用者 → 返回 nil（参考实现的 `{}` 是假值，`ask` 不进 `port_owner` 那段）。
func AskPortOwner(report map[string]any) *pyjson.Object {
	if len(report) == 0 {
		return nil
	}
	owners := []any{}
	if rows, ok := report["owners"].([]map[string]any); ok {
		for _, row := range rows {
			owners = append(owners, pyjson.NewObjectFrom(
				pyjson.F("pid", row["pid"]),
				pyjson.F("cmdline", row["cmdline"]),
				pyjson.F("local", row["local"]),
				pyjson.F("registered", row["registered"]),
				pyjson.F("project", row["project"]),
				pyjson.F("root", row["root"])))
		}
	}
	return pyjson.NewObjectFrom(
		pyjson.F("port", report["port"]),
		pyjson.F("owners", owners),
		pyjson.F("registered", report["registered"]),
		pyjson.F("project", report["project"]),
		pyjson.F("root", report["root"]),
		pyjson.F("pid", report["pid"]),
		pyjson.F("message", report["message"]))
}

// askExcDetail 复刻 `f"{type(exc).__name__}: {exc}"` 里 Go 能诚实给出的那一半。
//
// 只在一处用到（`_location_warnings` 的"目录无法读取"那句）——**金标不冻这一句的正文**
// （Python 给的是 CPython 的异常类名 + errno 正文，Go 不可能逐字节复现），冻的是
// 那一句的**前缀**（`目录无法读取（…）`）。这是**有意差异**，由 `docs_section.md` 登记。
func askExcDetail(err error) string {
	if err == nil {
		return "<EXC>"
	}
	return err.Error()
}
