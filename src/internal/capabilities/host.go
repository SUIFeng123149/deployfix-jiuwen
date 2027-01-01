package capabilities

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// Which 是"找可执行文件"的注入点（Python `shutil.which`）：找不到返回空串（= None）。
//
// 与 `internal/shellenv.Which` 同形，装配时一行转发即可（那边还带 `LookPath` 默认实现）。
type Which func(name string) string

type HostFS interface {
	ReadText(path string) (string, error)
	IsDir(path string) bool
}

type PlatformDeps struct {
	System        func() string
	Machine       func() string
	Release       func() string
	PythonVersion func() string
	MacVer        func() string
	Win32Ver      func() []string
}

type EUIDFunc func() (int, bool)

type HostDeps struct {
	Which    Which
	FS       HostFS
	Platform PlatformDeps
	Environ  map[string]string
	EUID     EUIDFunc
}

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

var distroVersionRe = regexp.MustCompile(`(\p{Nd}+)\.(\p{Nd}+)\.\p{Nd}+`)

func ShortDistro(text string) string {
	cleaned := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(text), " LTS"))
	return distroVersionRe.ReplaceAllString(cleaned, "$1.$2")
}

// prettyNameRe 对应 `re.search(r'^PRETTY_NAME="?([^"\n]+)"?', text, re.MULTILINE)`。
var prettyNameRe = regexp.MustCompile("(?m)^PRETTY_NAME=\"?([^\"\n]+)\"?")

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

func SystemdAvailable(deps HostDeps) bool {
	deps = deps.require()
	if deps.Which("systemctl") == "" {
		return false
	}
	return deps.FS.IsDir("/run/systemd/system") || PID1IsSystemd(deps)
}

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

func probedFlag(env table, name string) (bool, bool) {
	value, ok := env.lookupOK(name)
	if !ok {
		return false, false
	}
	return truthy(value), true
}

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

func isTrue(value any) bool {
	flag, ok := value.(bool)
	return ok && flag
}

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
