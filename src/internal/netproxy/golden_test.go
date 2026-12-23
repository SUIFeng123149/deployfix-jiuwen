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

// 代理探测与克隆回落（`netproxy.py`）的金标（P1 第十二包）。
//
// **三条纪律在这里**：**直连优先**（只有"看起来是网络问题"才去试代理）、**代理不进全局配置**
// （只用 `-c` 临时参数）、**如实回报**（用了哪个代理、试过哪些、失败原因是什么）。
//
// 机器读全部注入：环境变量 / 平台 / 注册表 / TCP 探测 / `resolv.conf` / `which` / 子进程执行。
func TestGoldenNetproxy(t *testing.T) {
	cases, expected, err := golden.Load("netproxy")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	// 登记在案的有意差异（D51 补的那条候选来源）：见 `allowed_differences.json` 与下面
	// `differenceEntries` / `checkDifferenceIsLive` 的注释。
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
		// **来源可观测**（D51）：地址列表之外再钉"每条是从哪来的"。
		//
		// 这一组**不进金标**（参考实现没有"来源"这个概念），判据是**逐用例从输入推导**的
		// 不变式（不是手抄第二份期望值 —— §10.4 第 224 / 226 条）：
		//
		//	① 每个候选的 Host / Source 都非空，且 Source **只能是那三个常量之一**
		//	   （凭空多出第四种来源 = 有一条候选没被点名出处）；
		//	② `HostCandidateSources` 的地址序列与 `HostCandidates()` 逐字相同
		//	   （两个公开面不许分叉）；
		//	③ **标签必须与它的输入一致**：用例的 `default_route`（Linux）那一条必须挂
		//	   `HostSourceDefaultRoute`；用例 `resolv_conf` 里的每个 nameserver（不是网关的）
		//	   必须挂 `HostSourceResolvConf`；非 Linux 只许有回环那一条；
		//	④ **顺序**：网关排在 nameserver 前面（NAT + DNS 隧道下这才是"先试最可能的"）。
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
				// 网关与回环都**先到先得**：同一个地址只保留第一次出现的来源
				// （`linux_dup_localhost` 就是"nameserver 写的正是 127.0.0.1"这一档）。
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

	// 登记表不许过期（§10.4 第 224 条同族）：写进去的每一条都必须在某个用例上**真的被用到**，
	// 否则它就是一条"看门狗已经睡着的差异"（下一轮的人会以为那条差异还有人守）。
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

// ── 登记在案的有意差异（`allowed_differences.json`，D51 补的候选来源）──────────
//
// 参考实现（`netproxy.py::host_candidates`）只有 ① 回环 + ③ `/etc/resolv.conf` 的
// nameserver；**② 默认路由的网关**是本轨按 `DECISIONS` D51 补的（NAT + DNS 隧道下
// nameserver 只答 DNS）。`src/**` 冻结（D52）⇒ 这条差额只能走"登记 + 换算"，
// 口径与 `internal/diag` 同一形状（两句话）：
//
//	① **换算**：把 Go 结果里"这条差异多出来的条目"摘掉之后，才与参考值逐字节比
//	   ⇒ 参考值侧一个字都不用改，`regen.py --check` 照旧通过；
//	② **活性判据**（§10.4 第 220 条）：摘之前先断言这些条目**确实在 Go 结果里**、
//	   且**确实不在参考值里** —— 否则"换算"对两侧对称，把 Go 侧那半功能删掉会
//	   两侧一起退化、照样逐字节相等（那条差异就白登记了）。

// differenceEntries 按用例算出"本轨有意多出来的条目"（逐字；**没登记就返回 nil**）。
//
// 只认两种形状（这就是本域全部的有意差异）：宿主候选多一个地址、以及"因为多探了一个
// 地址"而多出来的两条代理 URL。**登记表里没有的用例一律返回 nil** ⇒ 它们照旧逐字对账。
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

// checkDifferenceIsLive 断言这条登记差异**对被测对象敏感**（§10.4 第 220 条）：
// 每一条 extra 都必须在 Go 结果里、且**不在**参考值里。反过来（不在 Go 里 / 参考值里也有）
// 说明"规则没生效"或"这条差异其实不存在"——两种都必须红，不能悄悄换算过去。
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

// removeStrings 从 Go 结果里摘掉登记的差异条目（摘完才与参考值比）。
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

// injectedDefaultRoute 用例注入的默认路由网关（没写 / 写了 null → false）。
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

// injectedNameservers 用例 `resolv_conf` 文本里的 nameserver（与实现同一个解析口径）。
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
		// **默认路由也要注入**（§10.4 第 9 条：注入点漏一个，真机状态就进金标）——
		// 用例没写 `default_route` 时**恒"读不到"**，绝不去读跑测试那台机器的 `/proc/net/route`。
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

// fakeRunner 按顺序消费罐头回复（**argv 与 env 都记下来**：那是契约）。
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
			return netproxy.RunResult{Code: 1}, nil // 罐头用完了（参考实现同款兜底）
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

// cloneDest 克隆目标目录：用例没给 `dest` 时按参考实现的默认（`<TMP>/clone`）。
func cloneDest(c *pyjson.Object, root string) string {
	dest := subst(golden.Str(c, "dest"), root)
	if dest == "" {
		dest = root + "/clone"
	}
	return dest
}

// maskConn 把临时目录 / 真实家目录 / 异常类名掩掉（与 regen 的 `mask` 同口径）。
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
