package containerenv_test

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
)

// 容器环境探测（`container_env.py`）的金标（P1 第十二包）。
//
// **两条纪律在这里**：**绝不抛**（探不到就标未知）、**不猜**（Docker Desktop 是否存在看
// **安装痕迹**，不看 PATH）。第七个状态 `wsl_missing` 是 v0.45.0 用户实测场景的核心：
// 一台既没 WSL 也没装 Docker Desktop 的 Windows 上，"安装 Docker Desktop 并在 WSL Integration
// 勾选发行版"这句话缺了硬前置（`wsl --install` 要管理员 + 重启）。
//
// **路径分隔符**：金标在 Linux 上生成（`filepath.Join` 给 `/`），Go 在 Windows 上跑测试时是 `\`
// —— 比较前把 JSON 文本里的 `\\` 归一成 `/`（两边都归一，只有真路径会受影响）。
func TestGoldenContainerenv(t *testing.T) {
	cases, expected, err := golden.Load("container_env")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	root := t.TempDir()

	t.Run("constants", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "constants"))
		compareJSON(t, "state", map[string]any{"READY": containerenv.Ready,
			"DAEMON_DOWN":        containerenv.DaemonDown,
			"WINDOWS_CONTAINERS": containerenv.WindowsContainers,
			"CLI_MISSING":        containerenv.CLIMissing,
			"DESKTOP_MISSING":    containerenv.DesktopMissing,
			"WSL_MISSING":        containerenv.WSLMissing,
			"UNKNOWN":            containerenv.Unknown},
			map[string]any{"READY": golden.Str(want, "READY"),
				"DAEMON_DOWN":        golden.Str(want, "DAEMON_DOWN"),
				"WINDOWS_CONTAINERS": golden.Str(want, "WINDOWS_CONTAINERS"),
				"CLI_MISSING":        golden.Str(want, "CLI_MISSING"),
				"DESKTOP_MISSING":    golden.Str(want, "DESKTOP_MISSING"),
				"WSL_MISSING":        golden.Str(want, "WSL_MISSING"),
				"UNKNOWN":            golden.Str(want, "UNKNOWN")})
		compareJSON(t, "STATE_HEADLINE", golden.Obj(golden.Value(want, "STATE_HEADLINE")),
			stringMapToAny(containerenv.StateHeadline))
		compareJSON(t, "CACHE_TTL_S", containerenv.CacheTTLS,
			golden.Value(want, "CACHE_TTL_S"))
	})

	t.Run("decide_state", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "decide_state"))
		for _, raw := range golden.Arr(cases, "decide_state_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			env := envOf(c)
			compareJSON(t, id, containerenv.DecideState(env), golden.Value(want, id))
		}
	})

	t.Run("steps", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "steps"))
		for _, raw := range golden.Arr(cases, "steps_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			env := envOf(c)
			steps, actions := containerenv.StepsFor(golden.Str(c, "state"), env)
			got := map[string]any{"steps": stringsToAny(substList(steps, root)),
				"actions": stringsToAny(actions)}
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})

	t.Run("desktop_paths", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "desktop_paths"))
		for _, raw := range golden.Arr(cases, "desktop_paths_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			deps := caseDeps(c, root, nil)
			got := deps.WindowsDesktopPaths()
			compareJSON(t, id, maskConn(stringsToAny(got), root), golden.Value(want, id))
		}
	})

	t.Run("desktop_from_docker_path", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "desktop_from_docker_path"))
		for _, raw := range golden.Arr(cases, "desktop_from_docker_path_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			deps := caseDeps(c, root, nil)
			got := containerenv.DesktopFromDockerPath(subst(golden.Str(c, "docker_path"), root),
				deps.IsFile)
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})

	t.Run("registry_names", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "registry_names"))
		for _, raw := range golden.Arr(cases, "registry_names_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := containerenv.UninstallNames(fakeRegistryLister(c))
			compareJSON(t, id, stringsToAny(got), golden.Value(want, id))
		}
	})

	t.Run("probe_desktop", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "probe_desktop"))
		for _, raw := range golden.Arr(cases, "probe_desktop_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			deps := caseDeps(c, root, nil)
			installed, path := deps.ProbeDesktop(subst(golden.Str(c, "docker_path"), root))
			got := map[string]any{"installed": installed, "path": path}
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})

	t.Run("probe_wsl", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "probe_wsl"))
		for _, raw := range golden.Arr(cases, "probe_wsl_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			calls := []any{}
			deps := caseDeps(c, root, &calls)
			available, detail := deps.ProbeWSL()
			got := map[string]any{"available": available, "detail": detail, "calls": calls}
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})

	t.Run("probe", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "probe"))
		for _, raw := range golden.Arr(cases, "probe_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			calls := []any{}
			deps := caseDeps(c, root, &calls)
			env := deps.Probe(containerenv.ProbeOptions{Force: true, NoCache: true})
			got := map[string]any{"env": env.ToDict(), "headline": env.Headline,
				"steps": stringsToAny(env.Steps), "actions": stringsToAny(env.Actions),
				"ready": env.Ready(), "calls": calls}
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})

	t.Run("summary", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "summary"))
		for _, raw := range golden.Arr(cases, "summary_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			deps := caseDeps(c, root, nil)
			env := deps.Probe(containerenv.ProbeOptions{Force: true, NoCache: true})
			got := containerenv.SummaryForUI(env)
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})

	t.Run("launch_desktop", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "launch_desktop"))
		for _, raw := range golden.Arr(cases, "launch_desktop_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			calls := []any{}
			deps := caseDeps(c, root, &calls)
			env := &containerenv.Env{DesktopPath: subst(golden.Str(c, "desktop_path"), root)}
			launched, message := deps.LaunchDesktop(env, deps.Run)
			got := map[string]any{"launched": launched, "message": message, "calls": calls}
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})

	t.Run("cache", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "cache"))
		for _, raw := range golden.Arr(cases, "cache_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			containerenv.ResetCache()
			clock := 1000.0
			count := 0
			deps := caseDeps(c, root, nil)
			deps.Now = func() float64 { return clock }
			deps.Run = func(_ []string, _ int) (int, string) {
				count++
				return 0, fmt.Sprintf("linux|v%d", count)
			}
			first := deps.Probe(containerenv.ProbeOptions{})
			second := deps.Probe(containerenv.ProbeOptions{})
			callsAfterSecond := count
			clock += containerenv.CacheTTLS + 1
			afterTTL := deps.Probe(containerenv.ProbeOptions{})
			forced := deps.Probe(containerenv.ProbeOptions{Force: true})
			got := map[string]any{"first": first.ServerVersion, "second": second.ServerVersion,
				"calls_after_second": callsAfterSecond, "after_ttl": afterTTL.ServerVersion,
				"forced": forced.ServerVersion, "total_calls": count}
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
			containerenv.ResetCache()
		}
	})
}

// ── 按用例造注入点 ───────────────────────────────────────────────────────────

func caseDeps(c *pyjson.Object, root string, calls *[]any) containerenv.Deps {
	environ := map[string]string{}
	if spec := golden.Obj(golden.Value(c, "environ")); spec != nil {
		for _, field := range spec.Fields() {
			environ[field.Key] = subst(golden.Str(spec, field.Key), root)
		}
	}
	files := map[string]bool{}
	for _, item := range golden.Arr(c, "files") {
		files[subst(fmt.Sprint(item), root)] = true
	}
	which := map[string]string{}
	if spec := golden.Obj(golden.Value(c, "which")); spec != nil {
		for _, field := range spec.Fields() {
			if value := golden.Str(spec, field.Key); value != "" {
				which[field.Key] = subst(value, root)
			}
		}
	}
	replies := golden.Arr(c, "replies")
	deps := containerenv.Deps{
		Environ:         func() map[string]string { return environ },
		Platform:        func() string { return platformOf(c) },
		OSName:          func() string { return osNameOf(c) },
		PlatformRelease: func() string { return golden.Str(c, "platform_release") },
		Which:           func(name string) string { return which[name] },
		IsFile:          func(path string) bool { return files[path] },
		RegistryUninstallNames: func() []string {
			return stringSlice(golden.Arr(c, "registry"))
		},
	}
	deps.Run = func(argv []string, timeout int) (int, string) {
		if calls != nil {
			*calls = append(*calls, map[string]any{"argv": stringsToAny(argv), "timeout": timeout})
		}
		return replyFor(replies, argv)
	}
	return deps
}

// replyFor 按"参数里出现的子串"挑罐头回复（与 regen 的 `fake_runner` 同规则）。
func replyFor(replies []any, argv []string) (int, string) {
	joined := strings.Join(argv, " ")
	for _, raw := range replies {
		reply := golden.Obj(raw)
		contains := golden.Str(reply, "contains")
		if contains != "" && strings.Contains(joined, contains) {
			return int(golden.Int(reply, "rc")), golden.Str(reply, "out")
		}
	}
	fallback := map[string]any{}
	if len(replies) > 0 {
		fallback = mapOf(golden.Obj(replies[len(replies)-1]))
	}
	return intOf(fallback["rc"], 1), stringOf(fallback["out"])
}

// fakeRegistryLister 假的卸载注册表枚举（非 Windows 上恒空，与参考实现同口径）。
func fakeRegistryLister(c *pyjson.Object) func(string) ([]string, error) {
	if osNameOf(c) != "nt" {
		return func(string) ([]string, error) { return nil, nil }
	}
	spec := golden.Obj(golden.Value(c, "registry_winreg"))
	roots := golden.Obj(golden.Value(spec, "roots"))
	errorRoots := stringSlice(golden.Arr(spec, "error_roots"))
	errorValues := stringSlice(golden.Arr(spec, "error_values"))
	return func(root string) ([]string, error) {
		if containsString(errorRoots, root) {
			return nil, errors.New("打不开")
		}
		items := golden.Obj(golden.Value(roots, root))
		if items == nil {
			return nil, errors.New("没有这个子键")
		}
		out := []string{}
		for _, field := range items.Fields() {
			if containsString(errorValues, field.Key) {
				continue // 读不到这一项就跳过（参考实现如此）
			}
			out = append(out, golden.Str(items, field.Key))
		}
		return out, nil
	}
}

// envOf 按用例给的字段造一个探测结果（只喂 `DecideState` / `StepsFor` 用）。
func envOf(c *pyjson.Object) *containerenv.Env {
	spec := golden.Obj(golden.Value(c, "env"))
	env := &containerenv.Env{}
	if spec == nil {
		return env
	}
	env.Platform = golden.Str(spec, "platform")
	env.InWSL = golden.Bool(spec, "in_wsl")
	env.DockerCLI = golden.Bool(spec, "docker_cli")
	env.DockerPath = golden.Str(spec, "docker_path")
	env.DaemonOK = golden.Bool(spec, "daemon_ok")
	env.OSType = golden.Str(spec, "ostype")
	env.ServerVersion = golden.Str(spec, "server_version")
	env.DesktopInstalled = golden.Bool(spec, "desktop_installed")
	env.DesktopPath = golden.Str(spec, "desktop_path")
	env.WSLAvailable = golden.Bool(spec, "wsl_available")
	env.WSLDetail = golden.Str(spec, "wsl_detail")
	return env
}

func platformOf(c *pyjson.Object) string {
	if value := golden.Str(c, "sys_platform"); value != "" {
		return value
	}
	return "linux"
}

func osNameOf(c *pyjson.Object) string {
	if value := golden.Str(c, "os_name"); value != "" {
		return value
	}
	return "posix"
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func subst(text, root string) string { return strings.ReplaceAll(text, "<TMP>", root) }

func substList(items []string, root string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, subst(item, root))
	}
	return out
}

// maskConn 把临时目录 / 真实家目录掩掉（与 regen 的 `mask` 同口径）。
func maskConn(value any, root string) any {
	switch item := value.(type) {
	case string:
		out := strings.ReplaceAll(item, root, "<TMP>")
		if home, err := os.UserHomeDir(); err == nil && home != "" && home != "/" {
			out = strings.ReplaceAll(out, home, "<HOME>")
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for key, entry := range item {
			out[key] = maskConn(entry, root)
		}
		return out
	case *pyjson.Object:
		out := pyjson.NewObject()
		for _, field := range item.Fields() {
			out.Set(field.Key, maskConn(field.Value, root))
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, maskConn(entry, root))
		}
		return out
	}
	return value
}

// compareJSON 逐字段比对；**路径分隔符归一**后再比（见文件头注释）。
func compareJSON(t *testing.T, label string, got any, want any) {
	t.Helper()
	gotText := normalizeSeparators(pyjson.CanonicalString(got))
	wantText := normalizeSeparators(pyjson.CanonicalString(want))
	if gotText == wantText {
		return
	}
	t.Errorf("%s 与参考实现不一致\n  参考: %s\n  Go  : %s", label, wantText, gotText)
}

// normalizeSeparators 把 JSON 文本里的 `\\`（一个转义的反斜杠）归一成 `/`。
func normalizeSeparators(text string) string {
	return strings.ReplaceAll(text, `\\`, "/")
}

func mapOf(obj *pyjson.Object) map[string]any {
	out := map[string]any{}
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		out[field.Key] = field.Value
	}
	return out
}

func intOf(value any, fallback int) int {
	switch item := value.(type) {
	case int:
		return item
	case int64:
		return int(item)
	case float64:
		return int(item)
	}
	return fallback
}

func stringOf(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func stringMapToAny(table map[string]string) map[string]any {
	out := map[string]any{}
	for key, value := range table {
		out[key] = value
	}
	return out
}

func stringsToAny(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func stringSlice(items []any) []string {
	out := []string{}
	for _, item := range items {
		out = append(out, fmt.Sprint(item))
	}
	return out
}

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}
