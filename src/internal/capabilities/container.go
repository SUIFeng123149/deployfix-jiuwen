package capabilities

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/services"
)

// ProbeTimeoutS 单次探测上限（`capabilities.PROBE_TIMEOUT_S`）：doctor/setup 是前台交互，不能卡。
const ProbeTimeoutS = 8

// DownNote 是"装了但没跑"的固定后缀（`_DOWN_NOTE`，逐字）。
const DownNote = "（已安装但守护进程不可达：请先启动它）"

type Runner func(argv []string, timeout int) (int, string, error)

type ContainerDeps struct {
	Runner  Runner
	Environ map[string]string
}

type Backends struct {
	Keys  []string
	Specs map[string]map[string]any
}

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
	for _, key := range md.Keys() {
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

func (b Backends) Dump() *pyjson.Object {
	obj := pyjson.NewObject()
	for _, key := range b.Keys {
		obj.Set(key, b.Specs[key])
	}
	return obj
}

func VersionOf(spec map[string]any, out string) string {
	pattern := textOf(spec["version_re"])
	if pattern != "" {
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

func ComposeState(spec map[string]any, run Runner) (bool, string) {
	if detected, version := probeComposeRunner(run); detected {
		return true, version
	}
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

var composeCandidates = [][]string{
	{"docker", "compose"},
	{"docker-compose"},
	{"podman", "compose"},
	{"nerdctl", "compose"},
}

var composeVersionRe = regexp.MustCompile(`v?(\d+\.\d+[\w.+-]*)`)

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
	for _, key := range order {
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

func candidateDump(key string, spec map[string]any, state string, present bool, remoteHint bool) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("backend", key),
		pyjson.F("present", present),
		pyjson.F("install", installOf(spec)),
		pyjson.F("note", CandidateNote(key, spec, state, remoteHint)),
	)
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func probe(run Runner, argv []string) (int, string) {
	rc, out, err := run(append([]string{}, argv...), ProbeTimeoutS)
	if err != nil {
		return 1, "probe failed: " + err.Error()
	}
	return rc, out
}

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

func installOf(spec map[string]any) map[string]any {
	source, _ := spec["install"].(map[string]any)
	out := make(map[string]any, len(source))
	for key, value := range source {
		out[key] = value
	}
	return out
}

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
