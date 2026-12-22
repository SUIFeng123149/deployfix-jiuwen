package capabilities

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/services"
)

// 载体（容器）后端探测面 —— `src/deployfix/capabilities.py` 的第二批。
//
// 这一层回答"这台机器现在能不能用容器"：逐个后端探守护进程（`docker info` 之类）→ 得到
// `ok|down|absent`；选中的那个再探 compose 兼容层；`remote`（DOCKER_HOST / docker context）
// 是**修饰不是后端**（命中且 docker 可达 → `container.remote = true`）。上游 `forms` 的
// compose/dockerfile 形态、以及 `Missing` 的"容器化形态不可用"都吃这里的结果。
//
// **为什么整层都是注入的**：输出完全由"这台机器此刻什么命令在、返回什么"决定 —— 直接读真机
// 会把跑测试那台机器的状态冻进契约（§11.2 的教训）。所以 `Runner`（探测执行）与 `Environ`
// （环境变量）都是入参；`shutil.which` 那条路这一批一次都不走（参考实现只在
// `_systemd_available` / `_cli_present` 用它）。
//
// 数据表仍是**单一事实来源**：`services/container_backends.toml`（`internal/services` 里
// 与 Python 侧逐字节相同的 embed 副本）—— 选择顺序 = 文件里的先后顺序（docker → podman →
// nerdctl），候选表的顺序也是它（用户可见）。

// ProbeTimeoutS 单次探测上限（`capabilities.PROBE_TIMEOUT_S`）：doctor/setup 是前台交互，不能卡。
const ProbeTimeoutS = 8

// DownNote 是"装了但没跑"的固定后缀（`_DOWN_NOTE`，逐字）。
const DownNote = "（已安装但守护进程不可达：请先启动它）"

// Runner 是"跑一条探测命令"的注入点，与 Python `_run(argv, timeout) -> (rc, out)` 同形。
//
// 返回 `error` = **探测本身炸了**（对应 Python 侧注入的 runner 抛异常）：调用方把异常降级成
// 非零码 + `probe failed: <错误文本>`，绝不上抛 —— 一次探测炸掉不该把 `/api/v1/capabilities`
// 打成 500（参考实现 `_probe` 的原始理由，文案已进金标）。
type Runner func(argv []string, timeout int) (int, string, error)

// ContainerDeps 是容器探测面的两个注入点（= Python `_container_caps(runner, environ)` 的入参）。
//
//   - `Runner` **必填**：本批只做探测面，真实 runner（`_run`：真子进程 + 首行解码）随
//     `build_capabilities` 的装配一起接；没接时**直接 panic**（§10.4 第 43 条：装配缺口不许
//     静默降级成"已安装但守护进程不可达"这种假结论）。
//   - `Environ` 是 `os.environ.get` 的等价物；nil = 空环境 —— **绝不回落到真 `os.environ`**
//     （金标要求"读机器的输入全部注入"）。
type ContainerDeps struct {
	Runner  Runner
	Environ map[string]string
}

// Backends 是 `container_backends.toml` 的解析结果：**`Keys` 的顺序 = 文件里的表顺序**。
type Backends struct {
	Keys  []string
	Specs map[string]map[string]any
}

// LoadBackends 读容器后端表（`load_backends`）：文件坏了 / 没有 → 空表（后续探测全降级成
// "没有"，不抛异常 —— 能力上报的可用性优先于精度）。
//
// Go 侧的表来自 `internal/services` 的 `//go:embed` 副本（与 Python 侧逐字节相同，sha256 已经
// 在 services 域的金标里冻过）；表顺序从 TOML 元数据里按文件顺序取，**不靠 map 迭代**。
func LoadBackends() Backends {
	out := Backends{Keys: []string{}, Specs: map[string]map[string]any{}}
	text, ok := services.Resources["container_backends.toml"]
	if !ok {
		return out
	}
	var raw map[string]any
	md, err := toml.Decode(text, &raw)
	if err != nil {
		return out
	}
	seen := map[string]bool{}
	for _, key := range md.Keys() { // 顶层表：`{docker}` → `{docker, title}` → …（文件顺序）
		if len(key) != 1 || seen[key[0]] {
			continue
		}
		seen[key[0]] = true
		spec, ok := raw[key[0]].(map[string]any)
		if !ok { // 非表的值：Python 的 `isinstance(v, dict)` 过滤掉，这里一样
			continue
		}
		out.Keys = append(out.Keys, key[0])
		out.Specs[key[0]] = spec
	}
	return out
}

// Dump 折成保序对象（键序 = 文件顺序；金标对账用）。
func (b Backends) Dump() *pyjson.Object {
	obj := pyjson.NewObject()
	for _, key := range b.Keys {
		obj.Set(key, b.Specs[key])
	}
	return obj
}

// VersionOf 从探测输出里取版本号（`version_re` 第 1 组；解析不到就取首个 token，绝不抛）。
//
// **登记在案的有意差异**：Python 侧若正则"有捕获组但该组没参与匹配"（如 `(a)|b` 命中 `b`），
// `match.group(1)` 是 `None` → `None.strip()` 抛 AttributeError；Go 这边 RE2 给的是空串
// → 返回 `""`。容器后端表里的两条 `version_re`（`(\S+)` / `version\s+(\S+)`）都不会命中
// 该形态，所以没进金标。
func VersionOf(spec map[string]any, out string) string {
	pattern := textOf(spec["version_re"])
	if pattern != "" {
		// 编译失败（Python 的 `re.error` / RE2 不支持的写法）→ 同一条兜底路径。
		if re, err := regexp.Compile(pattern); err == nil {
			if match := re.FindStringSubmatch(out); match != nil {
				if len(match) > 1 {
					return strings.TrimSpace(match[1])
				}
				return strings.TrimSpace(match[0])
			}
		}
	}
	trimmed := strings.TrimSpace(out)
	if trimmed == "" {
		return ""
	}
	return strings.Fields(trimmed)[0]
}

// BackendState 探测一个后端 → `(state, version)`；state ∈ `ok|down|absent`。
//
//   - `absent`：命令不存在（rc 127 / "command not found"）—— 没装；
//   - `down`：命令在但守护进程没起来（或探测超时 / 探测本身炸了）—— 装了没跑；
//   - `ok`：守护进程可达（rc 0）；`probe` 的输出解析不出版本时再探一次 `version_probe`。
func BackendState(spec map[string]any, run Runner) (string, string) {
	argv := strListOf(spec["probe"])
	if len(argv) == 0 {
		return "absent", ""
	}
	rc, out := probe(run, argv)
	if rc == 0 {
		version := VersionOf(spec, out)
		vprobe := strListOf(spec["version_probe"])
		if len(vprobe) > 0 && version == "" {
			rc2, out2 := probe(run, vprobe)
			if rc2 == 0 && strings.TrimSpace(out2) != "" {
				version = VersionOf(spec, out2)
			}
		}
		return "ok", version
	}
	if rc == 127 || strings.Contains(strings.ToLower(out), "command not found") {
		return "absent", ""
	}
	return "down", ""
}

// ComposeState compose 兼容层 → `(可用, 版本串)`；版本串解析不到不影响"可用"。
//
// **走统一解析器**（v0.25.0）：依次试 `docker compose`（插件）→ `docker-compose`（standalone）
// → podman/nerdctl。真 Windows 实测：Docker Desktop 的 CLI 插件没接上时 `docker compose` 报
// `unknown command`，而 PATH 上的 `docker-compose` 是好的 —— 只探插件会让能力表**误报
// compose 不可用**（UI 因此藏起容器化部署）。能力表与部署侧必须同一份事实。
func ComposeState(spec map[string]any, run Runner) (bool, string) {
	if detected, version := probeComposeRunner(run); detected {
		return true, version
	}
	// 解析器没探到 → 再兜一次 backends 表里声明的探针（保持数据表仍是权威配置）。
	// 用真表时这里探的 argv 刚在候选清单里失败过，所以**兜不出成功**（金标把这个重复探测
	// 也记下来了）；成功分支的解析口径由 `compose_state_spec_probe_fallback_*` 那条合成用例冻住。
	if argv := strListOf(spec["compose_probe"]); len(argv) > 0 {
		if rc, out := probe(run, argv); rc == 0 {
			if match := composeVersionRe.FindStringSubmatch(out); match != nil {
				return true, match[1]
			}
			return true, ""
		}
	}
	return false, ""
}

// composeCandidates 候选（顺序即优先级）—— 一字不差地来自 `services/compose.py::_candidates()`。
//
// 同一份清单在 `internal/deployed` 里也有一份（它只为"用哪个命令"服务）；能力表这一份还要版本串，
// 所以两边暂时各自持有，单一事实来源仍是 `services/compose.py`。
var composeCandidates = [][]string{
	{"docker", "compose"},
	{"docker-compose"},
	{"podman", "compose"},
	{"nerdctl", "compose"},
}

var composeVersionRe = regexp.MustCompile(`v?(\d+\.\d+[\w.+-]*)`)

// probeComposeRunner 复刻 `services/compose.py::probe_compose(runner=adapter)` 的探法。
//
// 注意 adapter 把 `probe_compose` 传下来的 20s 丢掉、统一走 `_probe` 的 `PROBE_TIMEOUT_S` ——
// 所以金标里记录的 timeout 全是 8。
func probeComposeRunner(run Runner) (bool, string) {
	for _, base := range composeCandidates {
		probes := [][]string{
			append(append([]string{}, base...), "version", "--short"),
			append(append([]string{}, base...), "version"),
		}
		if base[0] == "nerdctl" {
			probes = [][]string{append(append([]string{}, base...), "--help")} // 没有 compose version 子命令
		}
		for _, argv := range probes {
			if rc, out := probe(run, argv); rc == 0 {
				if match := composeVersionRe.FindStringSubmatch(out); match != nil {
					return true, match[1]
				}
				return true, ""
			}
		}
	}
	return false, ""
}

// RemoteHint 是否配置了"用远程 Docker"：`env:DOCKER_HOST` 之类的 detect 规则，或非 default 的
// context。环境变量命中时**不再探 context**（与参考实现一致：一次子进程都不起）。
func RemoteHint(spec map[string]any, run Runner, environ map[string]string) bool {
	for _, rule := range strListOf(spec["detect"]) {
		if strings.HasPrefix(rule, "env:") && environ[strings.TrimSpace(rule[4:])] != "" {
			return true
		}
	}
	if argv := strListOf(spec["context_probe"]); len(argv) > 0 {
		if rc, out := probe(run, argv); rc == 0 {
			trimmed := strings.TrimSpace(out)
			if trimmed != "" && trimmed != "default" {
				return true
			}
		}
	}
	return false
}

// CandidateNote 候选后端的一句话说明（`note`，缺就用 `licensing`）。
//
// 两条分支顺序是契约：`remote` **先**判（远程是修饰，它的 "down" 不拼"守护进程不可达"）。
func CandidateNote(key string, spec map[string]any, state string, remoteHint bool) string {
	base := textOf(spec["note"])
	if base == "" {
		base = textOf(spec["licensing"])
	}
	if key == "remote" {
		if remoteHint {
			return base + "（已检测到远程指向，但需它可达）"
		}
		return base
	}
	if state == "down" {
		return base + DownNote
	}
	return base
}

// ContainerCaps 逐个探测容器后端 → §2.4 的 `container` 对象，外加内部的"compose 可用"布尔。
//
// 返回的 `*pyjson.Object` **键序 = 参考实现的 dict 顺序**（backend / version / compose /
// daemon / remote / candidates）—— 它最终会原样进 `/api/v1/capabilities` 的 JSON。
func ContainerCaps(deps ContainerDeps) (*pyjson.Object, bool) {
	run := deps.Runner
	if run == nil {
		panic("capabilities: ContainerCaps 缺 Runner（装配缺口；探测面必须注入 runner）")
	}
	table := LoadBackends()
	remoteSpec, hasRemote := table.Specs["remote"]
	remoteHint := hasRemote && RemoteHint(remoteSpec, run, deps.Environ)

	states := map[string]string{}
	versions := map[string]string{}
	order := []string{}
	for _, key := range table.Keys {
		if key == "remote" {
			continue // 远程是修饰，不是后端（见数据表说明）
		}
		state, version := BackendState(table.Specs[key], run)
		states[key], versions[key] = state, version
		order = append(order, key)
	}

	selected := ""
	for _, key := range order { // 取**第一个守护进程可用**的（顺序 = 表顺序）
		if states[key] == "ok" {
			selected = key
			break
		}
	}
	composeOK := false
	composeVersion := ""
	if selected != "" {
		composeOK, composeVersion = ComposeState(table.Specs[selected], run)
	}

	// 远程可达性：docker 探测本身就是走 DOCKER_HOST/context 的，故复用它的结论。
	remotePresent := remoteHint && states["docker"] == "ok"

	candidates := []any{}
	for _, key := range table.Keys {
		if key == selected {
			continue
		}
		spec := table.Specs[key]
		if key == "remote" {
			state := "absent"
			if remotePresent {
				state = "ok"
			}
			candidates = append(candidates, candidateDump(key, spec, state, remotePresent, remoteHint))
			continue
		}
		candidates = append(candidates, candidateDump(key, spec, states[key], states[key] != "absent",
			remoteHint))
	}

	backend := selected
	if backend == "" {
		backend = "none"
	}
	version := ""
	compose := ""
	if selected != "" {
		version = versions[selected]
		compose = composeVersion
	}
	container := pyjson.NewObjectFrom(
		pyjson.F("backend", backend),
		pyjson.F("version", version),
		pyjson.F("compose", compose),
		pyjson.F("daemon", selected != ""),
		pyjson.F("remote", selected == "docker" && remoteHint && remotePresent),
		pyjson.F("candidates", candidates),
	)
	return container, selected != "" && composeOK
}

// candidateDump 一条候选：键序与参考实现的 dict 字面量一致（backend/present/install/note）。
func candidateDump(key string, spec map[string]any, state string, present bool, remoteHint bool) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("backend", key),
		pyjson.F("present", present),
		pyjson.F("install", installOf(spec)),
		pyjson.F("note", CandidateNote(key, spec, state, remoteHint)),
	)
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

// probe 统一调用注入的 runner：把"探测失败"降级成非零码，绝不冒泡（参考实现 `_probe`）。
func probe(run Runner, argv []string) (int, string) {
	rc, out, err := run(append([]string{}, argv...), ProbeTimeoutS)
	if err != nil {
		return 1, "probe failed: " + err.Error()
	}
	return rc, out
}

// strListOf 复刻 `[str(a) for a in (spec.get(key) or ())]`：缺键 / 非列表 → 空。
func strListOf(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return []string{}
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, textOf(item))
	}
	return out
}

// installOf 复刻 `dict(spec.get("install") or {})`（缺省空表；浅拷贝，别让调用方改到资源表）。
func installOf(spec map[string]any) map[string]any {
	source, _ := spec["install"].(map[string]any)
	out := make(map[string]any, len(source))
	for key, value := range source {
		out[key] = value
	}
	return out
}

// textOf 是 Python `str(x)` 的**标量子集**（表里的值只会是 str/bool/数字/null）：
// `None` → `""`（参考实现在这些位置写的都是 `x or ""`，None 与空串同义）。
func textOf(value any) string {
	switch item := value.(type) {
	case nil:
		return ""
	case string:
		return item
	case bool:
		if item {
			return "True"
		}
		return "False"
	case float64:
		return pyjson.FormatFloat(item)
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	}
	return ""
}
