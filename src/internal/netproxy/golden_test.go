package netproxy_test

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/netproxy"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

func TestGoldenNetproxy(t *testing.T) {
	cases, expected, err := golden.Load("netproxy")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	allowed, err := golden.LoadAllowed("netproxy")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	used := map[string]bool{}
	// 用例里的 `<TMP>/…` 落在这个临时目录下（掩回来就是 `<TMP>`）。
	root := t.TempDir()

	t.Run("constants", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "constants"))
		compareJSON(t, "DEFAULT_PORTS", intsToAny(netproxy.DefaultPorts),
			golden.Value(want, "DEFAULT_PORTS"))
		compareJSON(t, "DIRECT_TIMEOUT_S", netproxy.DirectTimeoutS,
			golden.Value(want, "DIRECT_TIMEOUT_S"))
		compareJSON(t, "PROXY_TIMEOUT_S", netproxy.ProxyTimeoutS,
			golden.Value(want, "PROXY_TIMEOUT_S"))
		compareJSON(t, "NO_RETRY_MARKERS", stringsToAny(netproxy.NoRetryMarkers),
			golden.Value(want, "NO_RETRY_MARKERS"))
	})

	t.Run("looks_network_error", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "looks_network_error"))
		for _, raw := range golden.Arr(cases, "looks_network_error_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, netproxy.LooksNetworkError(golden.Str(c, "text")),
				golden.Value(want, id))
		}
	})

	t.Run("system_proxy", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "system_proxy"))
		for _, raw := range golden.Arr(cases, "system_proxy_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			deps := caseDeps(c)
			got := deps.SystemProxy(environOf(c))
			compareJSON(t, id, stringsToAny(got), golden.Value(want, id))
		}
	})

	t.Run("env_proxies", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "env_proxies"))
		for _, raw := range golden.Arr(cases, "env_proxies_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := (netproxy.Deps{}).EnvProxies(environOf(c))
			compareJSON(t, id, stringsToAny(got), golden.Value(want, id))
		}
	})

	t.Run("host_candidates", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "host_candidates"))
		for _, raw := range golden.Arr(cases, "host_candidates_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			deps := caseDeps(c)
			got := stringsToAny(deps.HostCandidates())
			reference := golden.Value(want, id)
			extra := differenceEntries("host_candidates", c, allowed)
			if len(extra) > 0 {
				used[id] = true
				checkDifferenceIsLive(t, id, got, reference, extra)
				got = removeStrings(got, extra)
			}
			compareJSON(t, id, got, reference)
		}
	})

	t.Run("host_candidate_sources", func(t *testing.T) {
		knownSources := map[string]bool{netproxy.HostSourceLoopback: true,
			netproxy.HostSourceResolvConf: true, netproxy.HostSourceDefaultRoute: true}
		for _, raw := range golden.Arr(cases, "host_candidates_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			sources := caseDeps(c).HostCandidateSources()
			notes := netproxy.HostCandidateNotes(sources)
			if len(notes) == 0 {
				t.Errorf("%s: 候选表是空的（连 127.0.0.1 都没有）", id)
				continue
			}
			expectGateway, hasGateway := injectedDefaultRoute(c)
			nameservers := injectedNameservers(c)
			label := map[string]string{}
			for _, item := range sources {
				if item.Host == "" || item.Source == "" {
					t.Errorf("%s: 候选 %q 的来源没写出来（来源必须可观测）", id, item.Host)
				}
				if !knownSources[item.Source] {
					t.Errorf("%s: 候选 %s 的来源 %q 不是三个已知来源之一", id, item.Host, item.Source)
				}
				if previous, ok := label[item.Host]; ok {
					t.Errorf("%s: 候选 %s 出现了两次（来源 %q / %q）", id, item.Host, previous, item.Source)
				}
				label[item.Host] = item.Source
			}
			if label["127.0.0.1"] != netproxy.HostSourceLoopback {
				t.Errorf("%s: 127.0.0.1 的来源应是回环，实为 %q", id, label["127.0.0.1"])
			}
			if got := netproxy.HostCandidatesFromSources(sources); !sameStrings(got, caseDeps(c).HostCandidates()) {
				t.Errorf("%s: HostCandidateSources 与 HostCandidates 分叉了：%v vs %v", id, got,
					caseDeps(c).HostCandidates())
			}
			if !golden.Bool(c, "is_linux") {
				if len(sources) != 1 {
					t.Errorf("%s: 非 Linux 只应有回环那一条，实为 %v", id, notes)
				}
				continue
			}
			if hasGateway {
				if label[expectGateway] != netproxy.HostSourceDefaultRoute {
					t.Errorf("%s: 网关 %s 的来源应是默认路由，实为 %q", id, expectGateway, label[expectGateway])
				}
			}
			for _, server := range nameservers {
				if hasGateway && server == expectGateway {
					continue
				}
				if server == "127.0.0.1" {
					continue
				}
				if label[server] != netproxy.HostSourceResolvConf {
					t.Errorf("%s: nameserver %s 的来源应是 resolv.conf，实为 %q", id, server, label[server])
				}
				// 顺序：网关排在 nameserver 前面（`nat` + DNS 隧道下这才是"先试最可能的"）。
				if hasGateway && indexOfHost(sources, expectGateway) > indexOfHost(sources, server) {
					t.Errorf("%s: 网关 %s 应排在 nameserver %s 之前：%v", id, expectGateway, server, notes)
				}
			}
		}
	})

	t.Run("candidate_proxies", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "candidate_proxies"))
		for _, raw := range golden.Arr(cases, "candidate_proxies_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			deps := caseDeps(c)
			opts := netproxy.CandidateOptions{Environ: environOf(c),
				Ports: intSlice(golden.Arr(c, "ports")), Hosts: stringSlice(golden.Arr(c, "hosts"))}
			got := stringsToAny(deps.CandidateProxies(opts))
			reference := golden.Value(want, id)
			extra := differenceEntries("candidate_proxies", c, allowed)
			if len(extra) > 0 {
				used[id] = true
				checkDifferenceIsLive(t, id, got, reference, extra)
				got = removeStrings(got, extra)
			}
			compareJSON(t, id, got, reference)
		}
	})

	t.Run("git_argv", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "git_argv"))
		for _, raw := range golden.Arr(cases, "git_argv_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			dest := subst(golden.Str(c, "dest"), root)
			got := netproxy.GitArgv(golden.Str(c, "url"), dest, golden.Str(c, "proxy"))
			compareJSON(t, id, maskConn(stringsToAny(got), root), golden.Value(want, id))
		}
	})

	t.Run("clone", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "clone"))
		for _, raw := range golden.Arr(cases, "clone_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			deps := caseDeps(c)
			calls := []any{}
			deps.Runner = fakeRunner(c, &calls)
			opts := netproxy.CloneOptions{Say: func(string) {}}
			if golden.Has(c, "candidates") {
				opts.Candidates = stringSlice(golden.Arr(c, "candidates"))
				if golden.Value(c, "candidates") == nil {
					opts.Candidates = nil // 用例写 null = "没给，去探测"
				}
			}
			if golden.Has(c, "direct_timeout") {
				opts.DirectTimeout = time.Duration(golden.Int(c, "direct_timeout")) * time.Second
			}
			if golden.Has(c, "proxy_timeout") {
				opts.ProxyTimeout = time.Duration(golden.Int(c, "proxy_timeout")) * time.Second
			}
			result := deps.Clone(golden.Str(c, "url"), cloneDest(c, root), opts)
			got := map[string]any{
				"result": map[string]any{"ok": result.OK, "proxy": result.Proxy,
					"attempts": attemptsToAny(result.Attempts), "error": result.Err},
				"calls": calls,
			}
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})

	t.Run("git_available", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "git_available"))
		for _, raw := range golden.Arr(cases, "git_available_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			deps := caseDeps(c)
			compareJSON(t, id, deps.GitAvailable(), golden.Value(want, id))
		}
	})

	for id, diff := range allowed {
		if !used[id] {
			t.Errorf("allowed_differences.json 的 %q 没有任何用例用到它（清单过期：要么用例没了，"+
				"要么这条差异已经不存在）", id)
		}
		if strings.TrimSpace(diff.Reason) == "" {
			t.Errorf("allowed_differences.json 的 %q 没写理由", id)
		}
	}
}

func differenceEntries(group string, c *pyjson.Object, allowed golden.AllowedDifferences) []string {
	id := golden.Str(c, "id")
	if _, registered := allowed[id]; !registered {
		return nil
	}
	gateway, ok := injectedDefaultRoute(c)
	if !ok || !golden.Bool(c, "is_linux") {
		return nil
	}
	switch group {
	case "host_candidates":
		return []string{gateway}
	case "candidate_proxies":
		listening := map[string]bool{}
		for _, item := range golden.Arr(c, "listening") {
			listening[fmt.Sprint(item)] = true
		}
		ports := intSlice(golden.Arr(c, "ports"))
		if ports == nil {
			ports = netproxy.DefaultPorts
		}
		out := []string{}
		for _, port := range ports {
			if !listening[fmt.Sprintf("%s:%d", gateway, port)] {
				continue
			}
			out = append(out, fmt.Sprintf("http://%s:%d", gateway, port),
				fmt.Sprintf("socks5h://%s:%d", gateway, port))
		}
		return out
	}
	return nil
}

func checkDifferenceIsLive(t *testing.T, id string, got any, reference any, extra []string) {
	t.Helper()
	gotList, wantList := toStrings(got), toStrings(reference)
	for _, item := range extra {
		if !containsStringValue(gotList, item) {
			t.Errorf("%s: 登记的差异 %q 不在 Go 结果里（规则没生效？）Go=%v", id, item, gotList)
		}
		if containsStringValue(wantList, item) {
			t.Errorf("%s: 登记的差异 %q 在参考值里也有（这条差异其实不存在）参考=%v", id, item, wantList)
		}
	}
}

func removeStrings(value []any, extra []string) []any {
	out := make([]any, 0, len(value))
	for _, item := range value {
		if text, isText := item.(string); isText && containsStringValue(extra, text) {
			continue
		}
		out = append(out, item)
	}
	return out
}

func injectedDefaultRoute(c *pyjson.Object) (string, bool) {
	if !golden.Has(c, "default_route") || golden.Value(c, "default_route") == nil {
		return "", false
	}
	gateway := golden.Str(c, "default_route")
	if strings.TrimSpace(gateway) == "" || gateway == "0.0.0.0" {
		return "", false
	}
	return gateway, true
}

func injectedNameservers(c *pyjson.Object) []string {
	if !golden.Has(c, "resolv_conf") || golden.Value(c, "resolv_conf") == nil {
		return nil
	}
	out := []string{}
	for _, line := range pytext.SplitLines(golden.Str(c, "resolv_conf")) {
		if !strings.HasPrefix(strings.TrimSpace(line), "nameserver") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		out = append(out, fields[1])
	}
	return out
}

func toStrings(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, fmt.Sprint(item))
	}
	return out
}

func containsStringValue(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func sameStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func indexOfHost(items []netproxy.HostCandidateSource, host string) int {
	for index, item := range items {
		if item.Host == host {
			return index
		}
	}
	return len(items)
}

// ── 按用例造注入点 ───────────────────────────────────────────────────────────

// caseDeps 把 case 里的机器读全换成可控值（与 regen 的 `patched` 一一对应）。
func caseDeps(c *pyjson.Object) netproxy.Deps {
	environ := environOf(c)
	listening := map[string]bool{}
	for _, item := range golden.Arr(c, "listening") {
		listening[fmt.Sprint(item)] = true
	}
	resolvConf := golden.Str(c, "resolv_conf")
	hasResolv := golden.Has(c, "resolv_conf") && golden.Value(c, "resolv_conf") != nil
	gateway, hasGateway := injectedDefaultRoute(c)
	which := golden.Str(c, "which")
	registry := golden.Obj(golden.Value(c, "registry"))
	return netproxy.Deps{
		Environ:   func() map[string]string { return environ },
		IsWindows: func() bool { return golden.Bool(c, "is_windows") },
		IsLinux:   func() bool { return golden.Bool(c, "is_linux") },
		ResolvConf: func() (string, bool) {
			return resolvConf, hasResolv
		},
		DefaultRoute: func() (string, bool) { return gateway, hasGateway },
		ProbeTCP: func(host string, port int, _ time.Duration) bool {
			return listening[fmt.Sprintf("%s:%d", host, port)]
		},
		Which: func(string) bool { return which != "" },
		SystemProxyValues: func() (bool, string, bool) {
			if registry == nil {
				return false, "", false
			}
			if golden.Str(registry, "error") != "" {
				return false, "", false
			}
			enabled := golden.Int(registry, "enabled")
			return enabled != 0, golden.Str(registry, "server"), true
		},
	}
}

func fakeRunner(c *pyjson.Object, calls *[]any) func([]string, time.Duration, map[string]string) (netproxy.RunResult, error) {
	queue := golden.Arr(c, "replies")
	index := 0
	return func(argv []string, timeout time.Duration, env map[string]string) (netproxy.RunResult, error) {
		*calls = append(*calls, map[string]any{
			"argv": stringsToAny(argv), "env": stringMapToAny(env),
			"timeout": int(timeout.Seconds()),
			"check":   false, "capture_output": true, "text": true,
		})
		if index >= len(queue) {
			index++
			return netproxy.RunResult{Code: 1}, nil
		}
		reply := golden.Obj(queue[index])
		index++
		if golden.Has(reply, "timeout") {
			return netproxy.RunResult{}, netproxy.ErrTimeout
		}
		if golden.Has(reply, "oserror") {
			return netproxy.RunResult{}, &plainError{Message: golden.Str(reply, "oserror")}
		}
		return netproxy.RunResult{Code: int(golden.Int(reply, "code")),
			Stdout: golden.Str(reply, "out"), Stderr: golden.Str(reply, "err")}, nil
	}
}

type plainError struct{ Message string }

func (e *plainError) Error() string { return e.Message }

// ── 小工具 ───────────────────────────────────────────────────────────────────

// excPrefixRe 与 regen 的 `EXC_PREFIX_RE` 同一条规则（只掩异常类名，保留分隔符）。
var excPrefixRe = regexp.MustCompile(`(^|[：:])[A-Za-z_*][A-Za-z0-9_.*]*: `)

func environOf(c *pyjson.Object) map[string]string {
	out := map[string]string{}
	spec := golden.Obj(golden.Value(c, "environ"))
	if spec == nil {
		return out
	}
	for _, field := range spec.Fields() {
		out[field.Key] = golden.Str(spec, field.Key)
	}
	return out
}

func subst(text, root string) string {
	return strings.ReplaceAll(text, "<TMP>", root)
}

func cloneDest(c *pyjson.Object, root string) string {
	dest := subst(golden.Str(c, "dest"), root)
	if dest == "" {
		dest = root + "/clone"
	}
	return dest
}

func maskConn(value any, root string) any {
	switch item := value.(type) {
	case string:
		out := strings.ReplaceAll(item, root, "<TMP>")
		if home, err := os.UserHomeDir(); err == nil && home != "" && home != "/" {
			out = strings.ReplaceAll(out, home, "<HOME>")
		}
		return excPrefixRe.ReplaceAllString(out, "${1}<ERR>: ")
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

func attemptsToAny(attempts []netproxy.Attempt) []any {
	out := make([]any, 0, len(attempts))
	for _, item := range attempts {
		out = append(out, map[string]any{"proxy": item.Proxy, "ok": item.OK,
			"detail": item.Detail})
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

func intsToAny(items []int) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func stringSlice(items []any) []string {
	if items == nil {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, fmt.Sprint(item))
	}
	return out
}

func intSlice(items []any) []int {
	if items == nil {
		return nil
	}
	out := make([]int, 0, len(items))
	for _, item := range items {
		switch value := item.(type) {
		case json.Number:
			number, _ := value.Int64()
			out = append(out, int(number))
		case int64:
			out = append(out, int(value))
		case int:
			out = append(out, value)
		default:
			out = append(out, 0)
		}
	}
	return out
}

func stringMapToAny(table map[string]string) map[string]any {
	out := map[string]any{}
	for key, value := range table {
		out[key] = value
	}
	return out
}

func compareJSON(t *testing.T, label string, got any, want any) {
	t.Helper()
	gotText := pyjson.CanonicalString(got)
	wantText := pyjson.CanonicalString(want)
	if gotText == wantText {
		return
	}
	t.Errorf("%s 与参考实现不一致\n  参考: %s\n  Go  : %s", label, wantText, gotText)
}
