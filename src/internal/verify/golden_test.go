package verify_test

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/verify"
)

// `verify/engine.py`（825 行）金标重放（P2 第二十一块）。
//
// 这是"**部署到底算不算成功**"那套判据的逐字节复刻（`prompt.md` §3.6：8 种策略，
// 成功判据写死）。冻的是四类东西：
//
//  1. **8 种策略的成功判据**（compose / dockerfile / script / local / services+systemd /
//     k8s / helm）—— 一条都不许放宽（"只到进程还在"不算成功）；
//  2. **端口/HTTP 探测的失败形状**（`失败: http:ConnectionRefusedError`、`HTTP 200`）；
//  3. **轮询/重试次数与超时**（假时钟把 `monotonic` / `sleep` 也写进 `calls`）；
//  4. 全部可观察原语（compose ps 解析 / 重启计数 / EXPOSE / Pod 状态 / 事件语义化）。
//
// **注入面**（与 regen 侧一一对应）：假 `Run`（argv + cwd + 整数秒超时逐字进 `calls`）/
// 假 `Connect`（TCP）/ 假 `HTTP` 工厂 / 假 `FreePort` / **假时钟** / 假 which / 假 winhost
// 与 winservice / 假 `IsDir`。**一次真子进程、一次真连接、一次真探端口、一次真写盘都没有** ——
// 生产的四个原语自己挂闸门，由 `assembly_test.go` 的哨兵单测单独钉。
func TestGoldenVerify(t *testing.T) {
	cases, expected, err := golden.Load("verify")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	// cases.json 里有 `<LIVE_HOME>` 占位符（"掩码真的被喂过一次"，§10.4 第 124 条）：
	// Go 侧把它换成 `<HOME>`（= 掩码之后的形态），两侧比的是**掩码之后**的文本。
	cases = liveHomeReplace(cases)
	allowed, err := golden.LoadAllowed("verify")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	seen := 0
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		got := runVerifyCase(t, c)
		if reason, overridden := allowed[id]; overridden {
			if reason.GoResult == "error" && got != nil {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错", id, reason.Reason)
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id, shortenVerify(wantCanon, 1200),
				shortenVerify(gotCanon, 1200))
		}
	}
	if seen != 158 {
		t.Errorf("金标里共有 158 条用例，实际遍历到 %d 条", seen)
	}
}

// TestVerifyConstants 常量表也是契约（事件建议表 / 集群不可达片段 / https 回退的异常类名）。
func TestVerifyConstants(t *testing.T) {
	_, expected, err := golden.Load("verify")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	wantRow := golden.Obj(golden.Value(golden.Obj(golden.Value(expected, "cases")), "constants"))
	if wantRow == nil {
		t.Fatal("金标里没有 constants")
	}
	want := golden.Obj(golden.Value(wantRow, "result"))
	if want == nil {
		t.Fatal("constants 结果不是对象")
	}
	got := verifyConstants()
	for _, field := range want.Fields() {
		value, present := got[field.Key]
		if !present {
			t.Errorf("常量表缺了 %s（金标里有）", field.Key)
			continue
		}
		if pyjson.CanonicalString(value) != pyjson.CanonicalString(field.Value) {
			t.Errorf("常量 %s 与参考实现不一致\n  参考: %s\n  Go  : %s", field.Key,
				pyjson.CanonicalString(field.Value), pyjson.CanonicalString(value))
		}
	}
	if len(got) != len(want.Fields()) {
		t.Errorf("常量表的键数不一致：got %d want %d", len(got), len(want.Fields()))
	}
}

func verifyConstants() map[string]any {
	return map[string]any{
		"http_retry_https":       verify.HTTPRetryHTTPS,
		"event_actions":          verifyEventActions(),
		"kubectl_connect_errors": verify.KubectlConnectErrors,
		"helm_connect_errors":    verify.HelmConnectErrors,
	}
}

func verifyEventActions() *pyjson.Object {
	actions := pyjson.NewObjectFrom()
	for _, row := range verify.EventActions {
		actions.Set(row.Reason, row.Action)
	}
	return actions
}

func verifyConstantsObject() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("http_retry_https", verifyStrings(verify.HTTPRetryHTTPS)),
		pyjson.F("event_actions", verifyEventActions()),
		pyjson.F("kubectl_connect_errors", verifyStrings(verify.KubectlConnectErrors)),
		pyjson.F("helm_connect_errors", verifyStrings(verify.HelmConnectErrors)),
	)
}

// ── 逐条用例分发（与 regen 的 `DISPATCH` 一一对应）──────────────────────────

func runVerifyCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	fake := newVerifyFake(t, c)
	fn := golden.Str(c, "fn")
	result, calls := dispatchVerify(t, fake, c, fn)
	return pyjson.NewObjectFrom(
		pyjson.F("result", result),
		pyjson.F("calls", maskVerify(calls)),
	)
}

func dispatchVerify(t *testing.T, f *verifyFake, c *pyjson.Object, fn string) (any, []any) {
	t.Helper()
	okLines := func(ok bool, lines []string, err error) any {
		if err != nil {
			return pyjson.NewObjectFrom(pyjson.F("error", err.Error()))
		}
		return pyjson.NewObjectFrom(pyjson.F("ok", ok), pyjson.F("lines", verifyStrings(lines)))
	}
	switch fn {
	case "compose_healthy":
		ok, bad := verify.ComposeHealthy(partsText(c, "text"))
		return pyjson.NewObjectFrom(pyjson.F("ok", ok), pyjson.F("bad", verifyStrings(bad))), f.callsAny()
	case "restart_counts":
		return verifyCalls(f, verify.ParseRestartCounts(partsText(c, "text")).ToObject())
	case "wait_window":
		return verifyCalls(f, pyjson.NewObjectFrom(
			pyjson.F("window", verify.WaitWindow(verifyTable(c, "cfg")))))
	case "port_reachable":
		ok, err := verify.PortReachable(f.deps(), int(golden.Int(c, "port")),
			verifyStrOr(c, "host", "127.0.0.1"), verifyFloatOr(c, "timeout", 3.0))
		if err != nil {
			t.Fatalf("port_reachable 出错：%v", err)
		}
		return verifyCalls(f, pyjson.NewObjectFrom(pyjson.F("ok", ok)))
	case "http_status":
		status, err := verify.HTTPStatus(f.deps(), int(golden.Int(c, "port")),
			verifyStrOr(c, "path", "/"), verifyFloatOr(c, "timeout", 5.0))
		if err != nil {
			t.Fatalf("http_status 出错：%v", err)
		}
		return verifyCalls(f, pyjson.NewObjectFrom(pyjson.F("status", status)))
	case "free_host_port":
		port, err := verify.FreeHostPort(f.deps())
		if err != nil {
			t.Fatalf("free_host_port 出错：%v", err)
		}
		return verifyCalls(f, pyjson.NewObjectFrom(pyjson.F("port", port)))
	case "image_exposed":
		ports, err := verify.ImageExposedTCPPorts(f.deps(), golden.Str(c, "image"))
		if err != nil {
			t.Fatalf("image_exposed 出错：%v", err)
		}
		return verifyCalls(f, pyjson.NewObjectFrom(pyjson.F("ports", verifyInts(ports))))
	case "systemd_running":
		running, err := verify.SystemdRunning(f.deps())
		if err != nil {
			t.Fatalf("systemd_running 出错：%v", err)
		}
		return verifyCalls(f, pyjson.NewObjectFrom(pyjson.F("running", running)))
	case "windows_service_state":
		state, exists, note, err := verify.WindowsServiceState(f.deps(), golden.Str(c, "unit"))
		if err != nil {
			t.Fatalf("windows_service_state 出错：%v", err)
		}
		return verifyCalls(f, pyjson.NewObjectFrom(pyjson.F("state", state),
			pyjson.F("exists", exists), pyjson.F("note", note)))
	case "pid_alive":
		return verifyCalls(f, pyjson.NewObjectFrom(
			pyjson.F("alive", verify.PidAlive(f.deps(), int(golden.Int(c, "pid"))))))
	case "pod_states":
		pods := verify.ParsePodStates(partsText(c, "text"))
		rows := []any{}
		for _, pod := range pods {
			rows = append(rows, pod.ToDict())
		}
		return verifyCalls(f, pyjson.NewObjectFrom(pyjson.F("pods", rows)))
	case "match_pods":
		pods := []verify.PodState{}
		for _, raw := range golden.Arr(c, "pods") {
			row := golden.Obj(raw)
			state := verify.PodState{Pod: golden.Str(row, "pod"), Labels: map[string]string{}}
			state.Ready = golden.Bool(row, "ready")
			state.Restarts = int(golden.Int(row, "restarts"))
			state.WaitingReason = golden.Str(row, "waiting_reason")
			state.Phase = golden.Str(row, "phase")
			if labels := golden.Obj(golden.Value(row, "labels")); labels != nil {
				for _, field := range labels.Fields() {
					state.Labels[field.Key] = verifyStringOf(field.Value)
					state.LabelOrder = append(state.LabelOrder, field.Key)
				}
			}
			pods = append(pods, state)
		}
		matched := verify.MatchPods(pods, golden.Str(c, "app"))
		rows := []any{}
		for _, pod := range matched {
			rows = append(rows, pod.ToDict())
		}
		return verifyCalls(f, pyjson.NewObjectFrom(pyjson.F("pods", rows)))
	case "events_semantic":
		return verifyCalls(f, pyjson.NewObjectFrom(
			pyjson.F("lines", verifyStrings(verify.EventsSemantic(partsText(c, "text"))))))
	case "verify_compose":
		ok, lines, err := verify.VerifyCompose(f.deps(), verifyStrOr(c, "root", "/proj"),
			verifyTargets(c), verifyTable(c, "cfg"), verifyOptional(c, "compose_file"),
			verifyEnsure(c))
		return verifyOkLines(f, okLines(ok, lines, err))
	case "verify_dockerfile":
		ok, lines, err := verify.VerifyDockerfile(f.deps(), verifyStrOr(c, "root", "/proj"),
			verifyOptional(c, "dockerfile"), verifyEnsure(c))
		return verifyOkLines(f, okLines(ok, lines, err))
	case "verify_script":
		ok, lines, err := verify.VerifyScript(f.deps(), verifyTargets(c))
		return verifyOkLines(f, okLines(ok, lines, err))
	case "verify_local":
		ok, lines, err := verify.VerifyLocal(f.deps(), verifyTargets(c), golden.Str(c, "hint"),
			verifyIntList(c, "bg_pids"))
		return verifyOkLines(f, okLines(ok, lines, err))
	case "verify_services":
		ok, lines, err := verify.VerifyServices(f.deps(), verifyTargets(c))
		return verifyOkLines(f, okLines(ok, lines, err))
	case "verify_systemd":
		ok, lines, err := verify.VerifySystemd(f.deps(), verifyTargets(c))
		return verifyOkLines(f, okLines(ok, lines, err))
	case "verify_k8s":
		ok, lines, err := verify.VerifyK8s(f.deps(), verifyTargets(c))
		return verifyOkLines(f, okLines(ok, lines, err))
	case "verify_helm":
		ok, lines, err := verify.VerifyHelm(f.deps(), verifyTargets(c))
		return verifyOkLines(f, okLines(ok, lines, err))
	case "k8s_events":
		ok, lines, err := verify.K8sEvents(f.deps(), verifyStrOr(c, "namespace", "default"))
		return verifyOkLines(f, okLines(ok, lines, err))
	case "wait_k8s_pods":
		ok, lines, err := verify.WaitK8sPods(f.deps(), golden.Str(c, "app"),
			verifyOptional(c, "namespace"), verifyFloatOr(c, "timeout_s", 180.0),
			verifyFloatOr(c, "poll_s", 5.0))
		return verifyOkLines(f, okLines(ok, lines, err))
	case "wait_port_ready":
		ok, lines, err := verify.WaitPortReady(f.deps(), int(golden.Int(c, "port")),
			verifyStrOr(c, "host", "127.0.0.1"), verifyFloatOr(c, "timeout_s", 60.0),
			verifyFloatOr(c, "poll_s", 3.0))
		return verifyOkLines(f, okLines(ok, lines, err))
	case "constants":
		return verifyCalls(f, verifyConstantsObject())
	}
	t.Fatalf("未知 fn：%s", fn)
	return nil, nil
}

func verifyOkLines(f *verifyFake, result any) (any, []any) {
	return result, f.callsAny()
}

func verifyCalls(f *verifyFake, result any) (any, []any) {
	return result, f.callsAny()
}

// ── 用例字段取值 ────────────────────────────────────────────────────────────

func verifyStringOf(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func verifyStrOr(c *pyjson.Object, key string, fallback string) string {
	if !golden.Has(c, key) {
		return fallback
	}
	value := golden.Str(c, key)
	if value == "" {
		return fallback
	}
	return value
}

func verifyFloatOr(c *pyjson.Object, key string, fallback float64) float64 {
	value := golden.Value(c, key)
	switch typed := value.(type) {
	case json.Number:
		if parsed, err := typed.Float64(); err == nil {
			return parsed
		}
	case float64:
		return typed
	case int64:
		return float64(typed)
	case int:
		return float64(typed)
	}
	return fallback
}

func verifyOptional(c *pyjson.Object, key string) *string {
	if !golden.Has(c, key) {
		return nil
	}
	value := golden.Value(c, key)
	if value == nil {
		return nil
	}
	text, ok := value.(string)
	if !ok {
		return nil
	}
	return &text
}

func verifyEnsure(c *pyjson.Object) bool {
	if !golden.Has(c, "ensure") {
		return true
	}
	return golden.Bool(c, "ensure")
}

func verifyIntList(c *pyjson.Object, key string) []int {
	out := []int{}
	for _, raw := range golden.Arr(c, key) {
		switch typed := raw.(type) {
		case json.Number:
			if parsed, err := typed.Int64(); err == nil {
				out = append(out, int(parsed))
			}
		case float64:
			out = append(out, int(typed))
		}
	}
	return out
}

func verifyTable(c *pyjson.Object, key string) map[string]any {
	obj := golden.Obj(golden.Value(c, key))
	if obj == nil {
		return nil
	}
	out := map[string]any{}
	for _, field := range obj.Fields() {
		out[field.Key] = field.Value
	}
	return out
}

func verifyTargets(c *pyjson.Object) []models.HealthTarget {
	raw := golden.Value(c, "health_targets")
	if raw == nil {
		return nil
	}
	out := []models.HealthTarget{}
	for _, item := range golden.Arr(c, "health_targets") {
		row := golden.Obj(item)
		target := models.NewHealthTarget()
		if row == nil {
			out = append(out, target)
			continue
		}
		if value := golden.Value(row, "compose_service"); value != nil {
			text := verifyStringOf(value)
			target.ComposeService = &text
		}
		if value := golden.Value(row, "port"); value != nil {
			port := int(golden.Int(row, "port"))
			target.Port = &port
		}
		if value := golden.Value(row, "http_path"); value != nil {
			text := verifyStringOf(value)
			target.HTTPPath = &text
		}
		target.UseHealthcheck = golden.Bool(row, "use_healthcheck")
		if value := golden.Value(row, "service_unit"); value != nil {
			text := verifyStringOf(value)
			target.ServiceUnit = &text
		}
		if value := golden.Value(row, "k8s_app"); value != nil {
			text := verifyStringOf(value)
			target.K8sApp = &text
		}
		if value := golden.Value(row, "k8s_namespace"); value != nil {
			text := verifyStringOf(value)
			target.K8sNamespace = &text
		}
		target.Origin = golden.Str(row, "origin")
		out = append(out, target)
	}
	return out
}

// partsText 复刻 regen 的 `parts()`：长文本用 `[["字符", 次数]]` 表达。
func partsText(c *pyjson.Object, key string) string {
	value := golden.Value(c, key)
	if items, ok := value.([]any); ok {
		builder := strings.Builder{}
		for _, item := range items {
			pair, _ := item.([]any)
			if len(pair) != 2 {
				continue
			}
			text, _ := pair[0].(string)
			count := int(golden.Int(pyjson.NewObjectFrom(pyjson.F("n", pair[1])), "n"))
			builder.WriteString(strings.Repeat(text, count))
		}
		return builder.String()
	}
	text, _ := value.(string)
	return text
}

func verifyStrings(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func verifyInts(items []int) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func shortenVerify(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// ── 假件 ────────────────────────────────────────────────────────────────────

type verifyFake struct {
	which        map[string]string
	runs         map[string]verifyRun
	runRaise     map[string]string
	openPorts    map[string]bool
	connectRaise map[string]string
	connectAfter map[string]int
	connectSeen  map[string]int
	httpSpec     map[string]int
	httpRaise    map[string]string
	composeBase  []string
	freePort     int
	nativeWin    bool
	pids         map[int]bool
	pidsKnown    map[int]bool
	elevated     bool
	elevatedSet  bool
	serviceState map[string]verifyService
	dirs         map[string]bool
	clock        float64
	calls        []*pyjson.Object
}

type verifyRun struct {
	code   int
	stdout string
	stderr string
}

type verifyService struct {
	state  string
	exists bool
}

func newVerifyFake(t *testing.T, c *pyjson.Object) *verifyFake {
	t.Helper()
	f := &verifyFake{
		which: map[string]string{}, runs: map[string]verifyRun{}, runRaise: map[string]string{},
		openPorts: map[string]bool{}, connectRaise: map[string]string{},
		connectAfter: map[string]int{}, connectSeen: map[string]int{},
		httpSpec: map[string]int{}, httpRaise: map[string]string{},
		pids: map[int]bool{}, pidsKnown: map[int]bool{}, serviceState: map[string]verifyService{},
		dirs: map[string]bool{}, freePort: 49152,
	}
	if table := golden.Obj(golden.Value(c, "which")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			if text != "" {
				f.which[field.Key] = text
			}
		}
	}
	if table := golden.Obj(golden.Value(c, "run")); table != nil {
		for _, field := range table.Fields() {
			row := golden.Obj(field.Value)
			f.runs[field.Key] = verifyRun{code: int(golden.Int(row, "rc")),
				stdout: golden.Str(row, "stdout"), stderr: golden.Str(row, "stderr")}
		}
	}
	if table := golden.Obj(golden.Value(c, "run_raise")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			f.runRaise[field.Key] = text
		}
	}
	for _, raw := range golden.Arr(c, "open_ports") {
		if text, ok := raw.(string); ok {
			f.openPorts[text] = true
		}
	}
	if table := golden.Obj(golden.Value(c, "connect_raise")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			f.connectRaise[field.Key] = text
		}
	}
	if table := golden.Obj(golden.Value(c, "connect_after")); table != nil {
		for _, field := range table.Fields() {
			f.connectAfter[field.Key] = int(golden.Int(pyjson.NewObjectFrom(
				pyjson.F("n", field.Value)), "n"))
		}
	}
	if table := golden.Obj(golden.Value(c, "http")); table != nil {
		for _, field := range table.Fields() {
			row := golden.Obj(field.Value)
			f.httpSpec[field.Key] = int(golden.Int(row, "status"))
		}
	}
	if table := golden.Obj(golden.Value(c, "http_raise")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			f.httpRaise[field.Key] = text
		}
	}
	f.composeBase = golden.StrList(c, "compose_base")
	if len(f.composeBase) == 0 {
		f.composeBase = []string{"docker", "compose"}
	}
	if golden.Has(c, "free_port") {
		f.freePort = int(golden.Int(c, "free_port"))
	}
	f.nativeWin = golden.Bool(c, "native_windows")
	if golden.Has(c, "elevated") && golden.Value(c, "elevated") != nil {
		f.elevatedSet = true
		f.elevated = golden.Bool(c, "elevated")
	}
	if table := golden.Obj(golden.Value(c, "pids")); table != nil {
		for _, field := range table.Fields() {
			pid, err := strconv.Atoi(field.Key)
			if err != nil {
				continue
			}
			f.pids[pid] = golden.Bool(pyjson.NewObjectFrom(pyjson.F("v", field.Value)), "v")
			f.pidsKnown[pid] = true
		}
	}
	if table := golden.Obj(golden.Value(c, "service_state")); table != nil {
		for _, field := range table.Fields() {
			row := golden.Obj(field.Value)
			f.serviceState[field.Key] = verifyService{state: golden.Str(row, "state"),
				exists: golden.Bool(row, "exists")}
		}
	}
	for _, raw := range golden.Arr(c, "dirs") {
		if text, ok := raw.(string); ok {
			f.dirs[text] = true
		}
	}
	f.clock = verifyFloatOr(c, "now", 0)
	return f
}

func (f *verifyFake) record(fields ...pyjson.Field) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(fields...))
}

func (f *verifyFake) callsAny() []any {
	out := make([]any, 0, len(f.calls))
	for _, item := range f.calls {
		out = append(out, item)
	}
	return out
}

func (f *verifyFake) deps() verify.Deps {
	return verify.Deps{
		Run:     f.run,
		Which:   f.whichLookup,
		Connect: f.connect,
		HTTP:    f.httpFactory,
		FreePort: func() (int, error) {
			f.record(pyjson.F("bind", []any{"127.0.0.1", 0}))
			f.record(pyjson.F("getsockname", true))
			f.record(pyjson.F("sock_close", true))
			return f.freePort, nil
		},
		Sleep: func(seconds float64) {
			f.record(pyjson.F("sleep", seconds))
			f.clock += seconds
		},
		Monotonic: func() float64 {
			f.record(pyjson.F("monotonic", f.clock))
			return f.clock
		},
		IsDir: func(path string) bool {
			f.record(pyjson.F("is_dir", path))
			return f.dirs[path]
		},
		NativeWindows: func() bool {
			f.record(pyjson.F("native_windows", f.nativeWin))
			return f.nativeWin
		},
		PidAlive: func(pid int) bool {
			f.record(pyjson.F("pid_alive", pid))
			return f.pids[pid]
		},
		Kill: func(pid int) error {
			if !f.pidsKnown[pid] {
				// 不在用例声明的 pid 表里 → 走真实现（regen 侧也是"转发真 os.kill"）。
				return nil
			}
			f.record(pyjson.F("os_kill", []any{pid, 0}))
			if !f.pids[pid] {
				return fmt.Errorf("ProcessLookupError: [Errno 3] No such process")
			}
			return nil
		},
		ServiceState: func(name string) (string, bool) {
			f.record(pyjson.F("service_state", name))
			entry, present := f.serviceState[name]
			if !present {
				return "unknown", false
			}
			return entry.state, entry.exists
		},
		IsElevated: func() (bool, bool) {
			f.record(pyjson.F("is_elevated", true))
			return f.elevated, f.elevatedSet
		},
		PlanInstall: f.planInstall,
		ResolveCompose: func() []string {
			f.record(pyjson.F("resolve_compose", true))
			return f.composeBase
		},
	}
}

func (f *verifyFake) whichLookup(name string) string {
	f.record(pyjson.F("which", name))
	return f.which[name]
}

func (f *verifyFake) run(argv []string, cwd string, timeoutSeconds int) (*verify.RunResult, error) {
	key := strings.Join(argv, " ")
	var cwdValue any
	if cwd != "" {
		cwdValue = cwd
	}
	f.record(pyjson.F("run", verifyStrings(argv)), pyjson.F("cwd", cwdValue),
		pyjson.F("timeout", timeoutSeconds), pyjson.F("check", false),
		pyjson.F("errors", "replace"))
	if kind, present := f.runRaise[key]; present {
		switch kind {
		case "timeout":
			return nil, verify.ErrRunTimeout
		default:
			return nil, fmt.Errorf("OSError: %s", kind)
		}
	}
	spec, present := f.runs[key]
	if !present {
		return &verify.RunResult{Code: 0}, nil
	}
	return &verify.RunResult{Code: spec.code, Stdout: spec.stdout, Stderr: spec.stderr}, nil
}

func (f *verifyFake) connect(host string, port int, timeoutSeconds float64) error {
	f.record(pyjson.F("connect", []any{host, port, timeoutSeconds}))
	key := fmt.Sprintf("%s:%d", host, port)
	switch f.connectRaise[key] {
	case "refused":
		return &verify.PyNetError{Name: "ConnectionRefusedError", Msg: "Connection refused"}
	case "timeout":
		return &verify.PyNetError{Name: "TimeoutError", Msg: "timed out"}
	}
	if after, present := f.connectAfter[key]; present {
		f.connectSeen[key]++
		if f.connectSeen[key] < after {
			return &verify.PyNetError{Name: "ConnectionRefusedError", Msg: "Connection refused"}
		}
		return nil
	}
	if f.openPorts[key] {
		return nil
	}
	return &verify.PyNetError{Name: "ConnectionRefusedError", Msg: "Connection refused"}
}

// verifyDoer 是假 opener（`build_opener(...).open(...)` 那一半）。
type verifyDoer struct {
	fake *verifyFake
}

func (d *verifyDoer) Open(url string, timeoutSeconds float64) (int, error) {
	timeout := any(timeoutSeconds)
	d.fake.record(pyjson.F("http_open", []any{url, timeout}))
	if kind, present := d.fake.httpRaise[url]; present {
		return 0, &verify.PyNetError{Name: verifyHTTPExceptionName(kind), Msg: "fake"}
	}
	status := d.fake.httpSpec[url]
	if status == 0 {
		status = 200
	}
	if status >= 300 {
		// **照 CPython 默认 opener**：3xx/4xx/5xx 一律抛 HTTPError。
		return 0, &verify.PyNetError{Name: "HTTPError", Msg: "HTTP " + fmt.Sprint(status)}
	}
	return status, nil
}

func verifyHTTPExceptionName(kind string) string {
	switch kind {
	case "badstatus":
		return "BadStatusLine"
	case "remote_disconnected":
		return "RemoteDisconnected"
	case "incomplete_read":
		return "IncompleteRead"
	case "reset":
		return "ConnectionResetError"
	case "closed":
		return "ConnectionClosedError"
	case "refused":
		return "ConnectionRefusedError"
	default:
		return "ProxyError"
	}
}

func (f *verifyFake) httpFactory() verify.HTTPDoer {
	f.record(pyjson.F("http_opener", pyjson.NewObjectFrom(
		pyjson.F("ignore_proxy", true), pyjson.F("handler_count", 1))))
	return &verifyDoer{fake: f}
}

func (f *verifyFake) planInstall(name string, command string, platform string, elevated bool,
	prefer string) (verify.WindowsPlan, error) {
	f.record(pyjson.F("plan_install", pyjson.NewObjectFrom(
		pyjson.F("name", name), pyjson.F("command", command), pyjson.F("platform", platform),
		pyjson.F("elevated", elevated), pyjson.F("prefer", prefer))))
	mechanism := prefer
	if mechanism == "" {
		if elevated {
			mechanism = verify.MechanismSCM
		} else {
			mechanism = verify.MechanismStartup
		}
	}
	plan := verify.WindowsPlan{Mechanism: mechanism}
	if mechanism == verify.MechanismSCM {
		if prefer == verify.MechanismSCM {
			plan.ElevatedSteps = [][]string{{"sc", "create", name, "binPath=", command, "start=", "auto"}}
		} else {
			plan.ElevatedSteps = [][]string{{"sc", "create", name, "binPath=", command, "start=", "auto"}}
		}
	} else {
		plan.Files = []string{"/startup/deployfix-" + name + ".cmd"}
	}
	return plan, nil
}

// ── `<LIVE_HOME>` 占位符与掩码（§10.4 第 124 条）────────────────────────────

const verifyLiveHome = "/home/tester"

// liveHomeReplace 把 cases.json 里的 `<LIVE_HOME>` 换成 `<HOME>`
// （两侧比的是"掩码之后"的文本 —— 与 tools 域同一手法）。
func liveHomeReplace(cases *pyjson.Object) *pyjson.Object {
	replaced := replaceInValue(cases, "<LIVE_HOME>", "<HOME>")
	obj, _ := replaced.(*pyjson.Object)
	return obj
}

func replaceInValue(value any, needle string, replacement string) any {
	switch typed := value.(type) {
	case string:
		return strings.ReplaceAll(typed, needle, replacement)
	case *pyjson.Object:
		out := pyjson.NewObjectFrom()
		for _, field := range typed.Fields() {
			out.Set(field.Key, replaceInValue(field.Value, needle, replacement))
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, replaceInValue(item, needle, replacement))
		}
		return out
	default:
		return value
	}
}

// maskVerify 把 `/home/tester` 掩成 `<HOME>`（复刻 regen 的 `_mask_obj` 中与 home 有关的那一半）。
func maskVerify(value any) any {
	switch typed := value.(type) {
	case *pyjson.Object:
		out := pyjson.NewObjectFrom()
		for _, field := range typed.Fields() {
			out.Set(field.Key, maskVerify(field.Value))
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, maskVerify(item))
		}
		return out
	case string:
		return strings.ReplaceAll(typed, verifyLiveHome, "<HOME>")
	default:
		return value
	}
}
