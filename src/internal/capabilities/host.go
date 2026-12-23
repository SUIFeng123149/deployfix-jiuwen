package capabilities

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 宿主 / Shell / 服务管理器探测面 —— `src/deployfix/capabilities.py` 的第三批（前半）：
// `_os_name` / `_is_wsl` / `_short_distro` / `_distro` / `_shell` / `_elevation` / `_host` /
// `_pid1_is_systemd` / `_systemd_available` / `_services` / `_cli_present`（以及它们共用的
// 模块级小工具 `_attr` / `_probed_flag`）。
//
// 这一层回答"这台机器是什么、能不能跑哪些形态"：`host`（os / distro / arch / is_wsl / kernel /
// shell / python / elevation）、服务管理器三态（`services`）、kubectl/helm 在不在（`cli_present`）。
// 上游 `summarize` 的 `_host_bits`、`_forms` 的 systemd / helm / k8s 三个形态都吃这里的结果。
//
// **为什么整层都是注入的**：输出完全由"这台机器此刻的状态"决定（`platform.*`、`shutil.which`、
// `/proc/version`、`/etc/os-release`、`/proc/1/comm`、`/run/systemd/system`、`os.geteuid`）——
// 直接读真机就把跑测试这台机器的状态冻进契约（docs §11.2 的教训，`meta` 金标就因此漂过）。
// 所以注入点全在 `HostDeps` 里，零值 = **装配缺口**（`require()` 直接 panic，§10.4 第 43 条：
// 兜底桩不许静默降级成假结论）。
//
// `env`（环境指纹）与 `_attr` / `_probed_flag` 的语义照抄参考实现：指纹里**已经探过**的字段
// （`env_kind` / `distro` / `systemd` / `launchd` / `windows_scm` / `<name>_version`）优先，
// 缺字段才现探 —— 这正是"假 env 缺字段会读到跑测试这台机器"的防线（`_probed_flag` 的原始理由）。
//
// `env` 只认 `*pyjson.Object` / `map[string]any`（其它类型 → 空表 = 所有字段按"未探"处理），
// 与 `Missing` / `Advisories` 的入参口径一致。

// Which 是"找可执行文件"的注入点（Python `shutil.which`）：找不到返回空串（= None）。
//
// 与 `internal/shellenv.Which` 同形，装配时一行转发即可（那边还带 `LookPath` 默认实现）。
type Which func(name string) string

// HostFS 是"读这台机器"的文件注入点：
//   - `ReadText` 对应 `Path(p).read_text(encoding="utf-8", errors="ignore")`
//     （`/proc/version`、`/etc/os-release`、`/proc/1/comm`）—— 读不到返回 error = 参考实现的
//     `except OSError` 分支；
//   - `IsDir` 对应 `Path("/run/systemd/system").is_dir()`。
type HostFS interface {
	ReadText(path string) (string, error)
	IsDir(path string) bool
}

// PlatformDeps 是 `platform.*` 的注入点（六个函数，零值 = 装配缺口）。
//
// `MacVer` / `Win32Ver` 只取参考实现用到的部分：`platform.mac_ver()[0]`（版本串）与
// `platform.win32_ver()[:2]`（release / version）—— 让注入点比"整条元组"窄一点，
// 少一个"照着 Python 返回形状编"的机会。
type PlatformDeps struct {
	System        func() string
	Machine       func() string
	Release       func() string
	PythonVersion func() string
	MacVer        func() string
	Win32Ver      func() []string
}

// EUIDFunc 对应 `os.geteuid`：返回 `(值, 本机有没有这个属性)`。
//
// 第二项是**必须的**：Windows 上 `getattr(os, "geteuid", None)` 拿不到 → `_elevation` 直接
// `denied`（金标 `elevation_no_geteuid_attribute` 钉住），而"有该属性且值为 0"才是 `available`。
type EUIDFunc func() (int, bool)

// HostDeps 是宿主探测面的注入点。
//
// `Environ` 是 `os.environ.get` 的等价物（nil = 空环境，**绝不回落到真 os.environ**）；
// 环境变量本来就是字符串，所以这里是 `map[string]string`（与 `ContainerDeps.Environ` 一致）。
//
// `EUID` 可以为 nil —— 那就是"本机没有 geteuid"（Windows），不是装配缺口。
type HostDeps struct {
	Which    Which
	FS       HostFS
	Platform PlatformDeps
	Environ  map[string]string
	EUID     EUIDFunc
}

// require 断言三个"读机器"的部件都接上了（`EUID` 例外：nil 是有意义的状态）。
//
// 装配缺口必须**当场炸**：`Which` 为零值会让 `services.systemd` 恒 false、`cli_present` 恒 false，
// `FS` 为零值会让 distro 恒空 —— 都是"看着像成功"的假结论（§10.4 第 33/43 条）。
func (d HostDeps) require() HostDeps {
	if d.Which == nil || d.FS == nil {
		panic("capabilities: HostDeps 缺 Which/FS（宿主探测面必须注入，不许回落到真机）")
	}
	platform := d.Platform
	if platform.System == nil || platform.Machine == nil || platform.Release == nil ||
		platform.PythonVersion == nil || platform.MacVer == nil || platform.Win32Ver == nil {
		panic("capabilities: HostDeps.Platform 没接全（system/machine/release/python_version/" +
			"mac_ver/win32_ver）—— 装配缺口")
	}
	return d
}

// ── 宿主 ────────────────────────────────────────────────────────────────────

// OSName 把指纹 / 平台串归一成 §2.4 的 os 取值（`_os_name`）：
// `darwin|mac|macos|osx` → darwin，`win*` → windows，`linux*` → linux，
// 认不出就**原样返回小写串**（不猜），空串 → `unknown`。
func OSName(deps HostDeps, env any) string {
	deps = deps.require()
	raw := attr(asTable(env), "system", "")
	if !truthy(raw) {
		raw = deps.Platform.System()
	}
	if !truthy(raw) {
		raw = ""
	}
	text := strings.ToLower(strings.TrimSpace(pyStr(raw)))
	switch {
	case text == "darwin" || text == "mac" || text == "macos" || text == "osx":
		return "darwin"
	case strings.HasPrefix(text, "win"):
		return "windows"
	case strings.HasPrefix(text, "linux"):
		return "linux"
	case text == "":
		return "unknown"
	}
	return text
}

// IsWSL 判定（`_is_wsl`）：指纹 `env_kind` 优先（它本身就是 `/proc` 判定的结论）→
// `WSL_DISTRO_NAME` / `WSL_INTEROP` → `/proc/version` 含 `microsoft`。
//
// 三者是同一件事的三条证据，按可信度排序 —— 前一条命中就**不再读后面的**（金标把"读了几次"也
// 记进契约：`env_kind` 命中时 `/proc/version` 一次都不读）。
func IsWSL(deps HostDeps, env any) bool {
	deps = deps.require()
	raw := attr(asTable(env), "env_kind", "")
	if !truthy(raw) {
		raw = ""
	}
	if kind := strings.ToLower(strings.TrimSpace(pyStr(raw))); kind != "" {
		return kind == "wsl"
	}
	if deps.Environ["WSL_DISTRO_NAME"] != "" || deps.Environ["WSL_INTEROP"] != "" {
		return true
	}
	text, err := deps.FS.ReadText("/proc/version")
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(text), "microsoft")
}

// distroVersionRe 对应 `re.sub(r"(\d+)\.(\d+)\.\d+", r"\1.\2", text)`。
//
// `\d` 在 Python 的 str 模式里是 **Unicode** 十进制数字（`\p{Nd}`），Go 的 `\d` 只有 ASCII
// —— 用 `\p{Nd}` 才对得上（docs §10.4 第 10 条的同一类坑）。
var distroVersionRe = regexp.MustCompile(`(\p{Nd}+)\.(\p{Nd}+)\.\p{Nd}+`)

// ShortDistro 把 `Ubuntu 22.04.5 LTS` 缩成 `Ubuntu 22.04`（`_short_distro`，UI 一行放得下）。
//
// 三步照抄：`strip()` → `removesuffix(" LTS")` → `strip()`，再**全局**替换三段版本号为两段
// （不是只替第一处：`A 1.2.3 B 4.5.6` → `A 1.2 B 4.5`）。注意 `lts` 小写不算后缀（大小写敏感）。
func ShortDistro(text string) string {
	cleaned := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(text), " LTS"))
	return distroVersionRe.ReplaceAllString(cleaned, "$1.$2")
}

// prettyNameRe 对应 `re.search(r'^PRETTY_NAME="?([^"\n]+)"?', text, re.MULTILINE)`。
var prettyNameRe = regexp.MustCompile("(?m)^PRETTY_NAME=\"?([^\"\n]+)\"?")

// Distro 发行版串（`_distro`）：指纹给了就**原样**用（不 strip！），否则现读
// `/etc/os-release`（Linux）/ `platform.mac_ver()`（macOS）/ `platform.win32_ver()[:2]`（Windows）。
func Distro(deps HostDeps, env any, osName string) string {
	deps = deps.require()
	if raw := attr(asTable(env), "distro", ""); truthy(raw) {
		return pyStr(raw)
	}
	switch osName {
	case "linux":
		text, err := deps.FS.ReadText("/etc/os-release")
		if err != nil {
			text = ""
		}
		if match := prettyNameRe.FindStringSubmatch(text); match != nil {
			return ShortDistro(match[1])
		}
	case "darwin":
		return strings.TrimSpace("macOS " + deps.Platform.MacVer())
	case "windows":
		parts := deps.Platform.Win32Ver()
		if len(parts) > 2 {
			parts = parts[:2]
		}
		kept := make([]string, 0, len(parts))
		for _, part := range parts {
			if part != "" {
				kept = append(kept, part)
			}
		}
		return strings.Join(kept, " ")
	}
	return ""
}

// Shell `$SHELL` 的 basename（Linux/macOS）；Windows 上退到 `COMSPEC` 的 basename（去掉 `.exe`）。
//
// 三条细节照抄参考实现：`SHELL` 非空**优先**（Windows 上也先看它）；`COMSPEC` 缺省是 `cmd.exe`；
// `removesuffix(".exe")` **大小写敏感**。basename 走 `pytext.PathName`（= `PurePosixPath.name`，
// 反斜杠不是分隔符 —— 金标 `shell_windows_backslash_is_not_a_separator` 钉住）。
func Shell(environ map[string]string, osName string) string {
	if raw := environ["SHELL"]; raw != "" {
		return pytext.PathName(raw)
	}
	if osName == "windows" {
		comspec := environ["COMSPEC"]
		if comspec == "" {
			comspec = "cmd.exe"
		}
		return strings.TrimSuffix(pytext.PathName(comspec), ".exe")
	}
	return ""
}

// Elevation 提权可用性（`_elevation`）：默认 `denied`（本项目策略拒 sudo/su）。
//
// `[sandbox].allow_elevation = true` 是显式开关 —— 判据是 Python 的 **`is True`**：
// 字符串 `"true"` / 数字 `1` / 任何其它真值都**不算**（金标 `elevation_allow_int_one_is_not_true`
// 钉住），而且它在 `geteuid` **之前**短路（命中时一次都不问，金标记了 calls）。
//
// 参考实现的 `environ` 形参在函数体里没被用到，所以这里不设该形参。
func Elevation(deps HostDeps, config map[string]any) string {
	if sandbox := config["sandbox"]; truthy(sandbox) {
		if table, ok := dictTable(sandbox); ok {
			if value, present := table.lookupOK("allow_elevation"); present && isTrue(value) {
				return "available"
			}
		}
	}
	if deps.EUID != nil {
		if value, present := deps.EUID(); present && value == 0 {
			return "available"
		}
	}
	return "denied"
}

// Host §2.4 的 `host` 对象（`_host`）。
//
// **取值顺序是契约**（金标记录每一次 `platform.*` / 文件读取，按发生顺序）：os_name →
// distro → arch → is_wsl → kernel → shell → python → elevation；`machine` / `kernel` 只在指纹
// 里没有该字段时才问 `platform`（`or` 短路）。
//
// 键序 = 参考实现 dict 字面量的顺序，会原样进 `/api/v1/capabilities`。
func Host(deps HostDeps, env any, config map[string]any) *pyjson.Object {
	deps = deps.require()
	fingerprint := asTable(env)
	osName := OSName(deps, env)
	distro := Distro(deps, env, osName)
	arch := textOrPlatform(fingerprint, "machine", deps.Platform.Machine)
	isWSL := IsWSL(deps, env)
	kernel := textOrPlatform(fingerprint, "kernel", deps.Platform.Release)
	shell := Shell(deps.Environ, osName)
	python := deps.Platform.PythonVersion()
	elevation := Elevation(deps, config)
	return pyjson.NewObjectFrom(
		pyjson.F("os", osName),
		pyjson.F("distro", distro),
		pyjson.F("arch", arch),
		pyjson.F("is_wsl", isWSL),
		pyjson.F("kernel", kernel),
		pyjson.F("shell", shell),
		pyjson.F("python", python),
		pyjson.F("elevation", elevation),
	)
}

// textOrPlatform 复刻 `str(_attr(env, name, "") or probe() or "")`：指纹里有真值就用它，
// 否则**才**问平台（`probe` 只在需要时被调用 —— 调用顺序进契约）。
func textOrPlatform(env table, name string, probe func() string) string {
	value := attr(env, name, "")
	if !truthy(value) {
		value = probe()
	}
	if !truthy(value) {
		return ""
	}
	return pyStr(value)
}

// ── 服务管理器 ──────────────────────────────────────────────────────────────

// PID1IsSystemd `PID1` 是不是 systemd（读 `/proc/1/comm`，读了才 strip，大小写敏感）。
func PID1IsSystemd(deps HostDeps) bool {
	text, err := deps.require().FS.ReadText("/proc/1/comm")
	if err != nil {
		return false
	}
	return strings.TrimSpace(text) == "systemd"
}

// SystemdAvailable `systemctl` 存在且**真的在跑 systemd**：`/run/systemd/system` 是目录，
// 或者 PID1 是 systemd（双检）。
//
// 顺序是契约：`which("systemctl")` 找不到 → 直接 false，**不看** `/run/systemd/system`、
// 也不读 `/proc/1/comm`（金标 `systemd_available_without_systemctl` 的 calls 是空的）。
func SystemdAvailable(deps HostDeps) bool {
	deps = deps.require()
	if deps.Which("systemctl") == "" {
		return false
	}
	return deps.FS.IsDir("/run/systemd/system") || PID1IsSystemd(deps)
}

// Services 平台服务管理器三态（`_services`）：指纹里**探过**的结论优先（`_probed_flag`：
// True/False = 探过；字段不存在 = 未探 → 现探），否则 systemd 现探、launchd / windows_scm 按 os 推。
func Services(deps HostDeps, env any, osName string) *pyjson.Object {
	deps = deps.require()
	fingerprint := asTable(env)
	systemd, hasSystemd := probedFlag(fingerprint, "systemd")
	launchd, hasLaunchd := probedFlag(fingerprint, "launchd")
	scm, hasSCM := probedFlag(fingerprint, "windows_scm")
	if !hasSystemd {
		systemd = SystemdAvailable(deps)
	}
	if !hasLaunchd {
		launchd = osName == "darwin"
	}
	if !hasSCM {
		scm = osName == "windows"
	}
	return pyjson.NewObjectFrom(
		pyjson.F("systemd", systemd),
		pyjson.F("launchd", launchd),
		pyjson.F("windows_scm", scm),
	)
}

// CLIPresent kubectl / helm 是否可用（`_cli_present`）：
// 指纹字段 `<name>_version`（`collect_env` 已探过）→ 指纹 `tools[name]` → `shutil.which(name)`。
//
// **注意 `_probed_flag` 的语义**：`helm_version` 这个键**存在但值为 null** 也是"探过且为假"
// → 直接返回 false，**不查 PATH**（金标 `cli_present_version_null_is_probed_false` 钉住）。
func CLIPresent(deps HostDeps, env any, name string) bool {
	deps = deps.require()
	fingerprint := asTable(env)
	if probed, known := probedFlag(fingerprint, name+"_version"); known {
		return probed
	}
	tools := attr(fingerprint, "tools", map[string]any{})
	if !truthy(tools) {
		tools = map[string]any{}
	}
	if table, isDict := dictTable(tools); isDict {
		if value, present := table.lookupOK(name); present && truthy(value) {
			return true
		}
	}
	return deps.Which(name) != ""
}

// ── `_attr` / `_probed_flag` / `str()` / `isinstance(x, dict)` 的忠实翻译 ──────

// attr 等价 `_attr(env, name, default)`：dict 走 `.get(name, default)`，对象走
// `getattr(env, name, default)` —— 两者都**只对"字段不存在"生效**（存在但为 None → 返回 None）。
func attr(env table, name string, fallback any) any {
	if value, ok := env.lookupOK(name); ok {
		return value
	}
	return fallback
}

// lookupOK 取字段并区分"没这个字段"与"字段是 null"（`name in env` / `hasattr`）。
func (t table) lookupOK(key string) (any, bool) {
	value, ok := t.lookup[key]
	return value, ok
}

// probedFlag 等价 `_probed_flag`：`(结论, 探过没有)`。
//
// 为什么要区分"探过且为假"与"没探"：注入的假 env 若缺字段，直接看 `shutil.which` 会读到
// **跑测试这台机器**的真实状态 —— 同一个用例在不同机器上结论不同（参考实现的原始理由）。
func probedFlag(env table, name string) (bool, bool) {
	value, ok := env.lookupOK(name)
	if !ok {
		return false, false
	}
	return truthy(value), true
}

// dictTable 把"Python 里的 dict"折成保序小表：`*pyjson.Object` / `map[string]any` 算 dict，
// 其余（nil、nil 指针、bool、数字、字符串、list）不算 —— 与 `isinstance(value, dict)` 同义。
func dictTable(value any) (table, bool) {
	switch item := value.(type) {
	case *pyjson.Object:
		if item == nil {
			return table{}, false
		}
		return asTable(item), true
	case map[string]any:
		return asTable(item), true
	}
	return table{}, false
}

// isTrue 复刻 Python 的 `x is True`（**不是** `bool(x)`）：只有真布尔 true 才算。
func isTrue(value any) bool {
	flag, ok := value.(bool)
	return ok && flag
}

// pyStr 复刻 Python 的 `str(x)`（本包用到的**标量**子集）：
// `None` → `"None"`（注意与 `textOf` 的 `nil → ""` 不同 —— 那边是 `x or ""` 的语义）、
// 布尔 → `True`/`False`、数字按 Python 的打印规则。容器 / 列表不在本批的字段形态里。
func pyStr(value any) string {
	switch item := value.(type) {
	case nil:
		return "None"
	case string:
		return item
	case bool:
		if item {
			return "True"
		}
		return "False"
	case json.Number:
		return item.String()
	case float64:
		return pyjson.FormatFloat(item)
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	}
	return ""
}
