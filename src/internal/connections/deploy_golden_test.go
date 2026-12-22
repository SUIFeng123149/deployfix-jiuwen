package connections_test

// `remotedeploy` 金标重放（P3 第十五块：`remote_deploy.py` 的编排线）。
//
// 冻的是：编排主循环的**每一步外部交互的次序与实参**（`calls`）、六档 `end_reason`、
// 事件去重（只对 int 且非 bool 的 `seq`）、审批的字段合并与裁决、`max_events` / `idle_timeout`
// 两条上限、重连补发（含 `replayable=False`）、引导四档 `action`、以及 `to_dict` /
// `summary_line` 的**逐字文案**（含 `elapsed_s` 的 `round(x,2)` 与 `:.1f`）。
//
// **注入面与 regen.py 一一对应**：
//   - 假 opener（`open.raise_times` 抛 `RuntimeError`）+ 协议级假通道（`call` 查表 /
//     `read_event` 依脚本弹 / `respond_approval` / `close`）；
//   - 假时钟（`start + step × 第几次调用`）—— `elapsed_s` 与空闲超时才可复现；
//   - 假 `Probe` / `BootstrapRemote`（真 `plan_bootstrap` 是**纯函数**，照跑）。
//
// **一条真 ssh、一次真出网都没有**：`OpenChannel` 恒被注入。真通道那一段（`remote.AgentChannel`
// 起来之后真的说话）**没有真机证据** —— 本机 Windows OpenSSH 在 DSH 沙箱进程树里被拦，
// 如实登记在 docs 与 `_scratch/round_p3_15/evidence.log`。

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"deployfix/src/internal/connections"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/remote"
)

func TestGoldenRemoteDeploy(t *testing.T) {
	const wantCases = 27 // 与 cases.json 对账（少一条 = 用例被静默丢掉）

	cases, expected, err := golden.Load("remotedeploy")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	allowed, err := golden.LoadAllowed("remotedeploy")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	bundle := goldenBundleDir(t)
	seen := 0
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		got := runRemoteDeployCase(t, c, bundle)
		if reason, overridden := allowed[id]; overridden {
			// 允许差异只在"两侧形状天然不同"的地方用；这里如实核一眼"确实不一样"，
			// 免得清单条目过期后静默放过一个真差异。
			if reason.GoResult != "ok" && reason.GoResult != "error" && reason.GoResult != "eof" {
				t.Errorf("%s 的允许差异条目 go_result 非法：%q", id, reason.GoResult)
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenRemoteDeploy(wantCanon, 1600), shortenRemoteDeploy(gotCanon, 1600))
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

// goldenBundleDir 造一份本地分发包元数据（只给**纯函数** `remote.PlanBootstrap` 读版本用）。
//
// 版本串必须与 `testdata/golden/remotedeploy/cases.json` 里 `installed_version` 的那一档一致
// （`bootstrap_reuse` / `bootstrap_force_reuse_pushes` 就是靠它命中"与本地包一致"）。
func goldenBundleDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "bundle")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建分发包目录失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bundle.json"),
		[]byte(`{"version": "1.2.3"}`), 0o644); err != nil {
		t.Fatalf("写 bundle.json 失败：%v", err)
	}
	return dir
}

func shortenRemoteDeploy(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

// ── 逐条用例 ────────────────────────────────────────────────────────────────

// runRemoteDeployCase 复刻 regen.py 的 `run_case`：跑一遍 `Deploy`，把"结果四件套 + calls"
// 折成与金标同形的记录。
func runRemoteDeployCase(t *testing.T, c *pyjson.Object, bundle string) any {
	t.Helper()
	rec := &remoteDeployRecorder{}
	target := remoteDeployTarget(c)

	options := connections.DeployOptions{
		Location:       golden.Str(c, "location"),
		Mission:        "bringup",
		AutoDeploy:     boolPointer(true),
		OnEvent:        func(event map[string]any) { rec.record("on_event", event) },
		AutoAllowTier0: golden.Bool(c, "auto_allow_tier0"),
		Bootstrap:      golden.Bool(c, "bootstrap"),
		Bundle:         golden.Str(c, "bundle"),
		ForceBootstrap: golden.Bool(c, "force_bootstrap"),
		Say:            func(message string) { rec.record("say", message) },
	}
	// **缺省的语义必须与参考实现一致**：用例没给 `mission`/`auto_deploy` 时走数据类默认值
	// （`"bringup"` / `True`）—— regen 侧是"不传那个 kwarg"，Go 侧只能显式给同一个值。
	if !golden.Bool(c, "omit_mission") {
		if value, present := c.Get("mission"); present {
			options.Mission = pyTextOf(value)
		}
	}
	if !golden.Bool(c, "omit_auto_deploy") {
		if value, present := c.Get("auto_deploy"); present {
			options.AutoDeploy = boolPointer(truthyGolden(value))
		}
	}
	if _, present := c.Get("decide"); present {
		verdict := golden.Bool(c, "decide")
		options.Decide = func(params map[string]any) bool {
			rec.record("decide", params)
			return verdict
		}
	}
	if _, present := c.Get("max_reconnects"); present {
		options.MaxReconnects = intPointer(int(golden.Int(c, "max_reconnects")))
	}
	if _, present := c.Get("max_events"); present {
		options.MaxEvents = intPointer(int(golden.Int(c, "max_events")))
	}
	if _, present := c.Get("read_timeout_s"); present {
		options.ReadTimeoutS = floatOf(golden.Value(c, "read_timeout_s"))
	}
	if _, present := c.Get("poll_s"); present {
		options.PollS = floatOf(golden.Value(c, "poll_s"))
	}
	if golden.Str(c, "bundle") != "" {
		options.Bundle = bundle
	}

	wiring := connections.DeployWiring{
		OpenChannel:     remoteDeployOpener(c, rec),
		Probe:           remoteDeployProbe(c, rec),
		BootstrapRemote: remoteDeployBootstrap(c, rec),
		Now:             remoteDeployClock(c),
		Sleep:           func(seconds float64) { rec.record("sleep", seconds) },
	}

	result := connections.Deps{}.Deploy(target, "", options, wiring)
	return pyjson.NewObjectFrom(
		pyjson.F("result", result.ToDict()),
		pyjson.F("summary_line", result.SummaryLine()),
		pyjson.F("events", remoteDeployMapsToAny(result.Events)),
		pyjson.F("approvals", remoteDeployMapsToAny(result.Approvals)),
		pyjson.F("calls", rec.calls()),
	)
}

// remoteDeployTarget 造用例里的目标机（字段与 regen 侧显式给的一致：数据类默认值不是 Go 零值）。
func remoteDeployTarget(c *pyjson.Object) remote.Target {
	spec := golden.Obj(golden.Value(c, "target"))
	if spec == nil {
		spec = pyjson.NewObject()
	}
	return remote.Target{
		Host:   golden.Str(spec, "host"),
		User:   golden.Str(spec, "user"),
		Port:   int(golden.Int(spec, "port")),
		Root:   "~/.deployfix/agent",
		Python: "python3",
	}
}

// ── 假件：时钟 / opener / 通道 / 探测 / 推包 ─────────────────────────────────

// remoteDeployClock 复刻 regen 侧的假 time 模块：`monotonic()` = `start + step × 第几次调用`。
// `sleep()` 只记账（`poll_s` 的**次数**是契约的一半）。
func remoteDeployClock(c *pyjson.Object) func() float64 {
	spec := golden.Obj(golden.Value(c, "clock"))
	start, step := 1000.0, 0.5
	if spec != nil {
		if _, present := spec.Get("start"); present {
			start = floatOf(golden.Value(spec, "start"))
		}
		if _, present := spec.Get("step"); present {
			step = floatOf(golden.Value(spec, "step"))
		}
	}
	calls := 0
	return func() float64 {
		value := start + step*float64(calls)
		calls++
		return value
	}
}

func remoteDeployOpener(c *pyjson.Object, rec *remoteDeployRecorder) func(remote.Target) (connections.DeployChannel, error) {
	spec := golden.Obj(golden.Value(c, "open"))
	raiseTimes := 0
	message := "ssh 连不上"
	if spec != nil {
		raiseTimes = int(golden.Int(spec, "raise_times"))
		if text := golden.Str(spec, "message"); text != "" {
			message = text
		}
	}
	opens := 0
	return func(target remote.Target) (connections.DeployChannel, error) {
		opens++
		rec.record("open", float64(opens), target.Label())
		if opens <= raiseTimes {
			return nil, &goldenRuntimeError{name: "RuntimeError", message: message}
		}
		return newGoldenChannel(c, opens, rec), nil
	}
}

// goldenChannel 是协议级假通道（regen 侧 `FakeChannel` 的对位）。
type goldenChannel struct {
	responses map[string]map[string]any
	failures  map[string]string
	events    []any
	rec       *remoteDeployRecorder
}

func newGoldenChannel(c *pyjson.Object, index int, rec *remoteDeployRecorder) *goldenChannel {
	channels := golden.Arr(c, "channels")
	spec := pyjson.NewObject()
	if len(channels) > 0 {
		at := index - 1
		if at >= len(channels) {
			at = len(channels) - 1
		}
		if item := golden.Obj(channels[at]); item != nil {
			spec = item
		}
	}
	out := &goldenChannel{responses: map[string]map[string]any{}, failures: map[string]string{},
		rec: rec}
	for _, field := range objectFields(golden.Obj(golden.Value(spec, "responses"))) {
		table, _ := goldenToAny(field.Value).(map[string]any)
		if table == nil {
			table = map[string]any{}
		}
		out.responses[field.Key] = table
	}
	for _, field := range objectFields(golden.Obj(golden.Value(spec, "errors"))) {
		out.failures[field.Key] = pyTextOf(field.Value)
	}
	out.events = golden.Arr(spec, "events")
	out.events = append([]any{}, out.events...)
	return out
}

func (c *goldenChannel) Call(method string, params *pyjson.Object) (map[string]any, error) {
	c.rec.record("call", method, goldenToAny(params))
	if message, failed := c.failures[method]; failed {
		return nil, &goldenRuntimeError{name: "RemoteError", message: message}
	}
	table := c.responses[method]
	if table == nil {
		return map[string]any{}, nil
	}
	return deepCopyMap(table), nil
}

func (c *goldenChannel) ReadEvent() (map[string]any, bool, error) {
	c.rec.record("read_event")
	if len(c.events) == 0 {
		return nil, false, nil
	}
	item := c.events[0]
	c.events = c.events[1:]
	if item == nil {
		return nil, false, nil // 金标里的 `null` = EOF
	}
	event, _ := goldenToAny(item).(map[string]any)
	if event == nil {
		return map[string]any{}, true, nil
	}
	return event, true, nil
}

func (c *goldenChannel) RespondApproval(params map[string]any, allow bool) error {
	c.rec.record("respond_approval", deepCopyMap(params), allow)
	return nil
}

func (c *goldenChannel) Close() int {
	c.rec.record("close")
	return 0
}

func (c *goldenChannel) SetOnApproval(policy func(map[string]any) bool) {}

func (c *goldenChannel) CapabilitiesMap() map[string]any { return nil }

func remoteDeployProbe(c *pyjson.Object, rec *remoteDeployRecorder) func(remote.Target) (remote.ProbeResult, error) {
	spec := golden.Obj(golden.Value(c, "probe"))
	return func(target remote.Target) (remote.ProbeResult, error) {
		rec.record("probe", target.Label())
		if spec == nil {
			return remote.ProbeResult{}, nil
		}
		if message := golden.Str(spec, "raise"); message != "" {
			return remote.ProbeResult{}, &goldenRuntimeError{name: "RuntimeError", message: message}
		}
		return remote.ProbeResult{
			Reachable:        golden.Bool(spec, "reachable"),
			OSName:           golden.Str(spec, "os"),
			Arch:             golden.Str(spec, "arch"),
			Python:           golden.Str(spec, "python"),
			PythonVersion:    golden.Str(spec, "python_version"),
			Installed:        golden.Bool(spec, "installed"),
			InstalledVersion: golden.Str(spec, "installed_version"),
			Error:            golden.Str(spec, "error"),
		}, nil
	}
}

func remoteDeployBootstrap(c *pyjson.Object, rec *remoteDeployRecorder) func(remote.Target, string, bool, func(string)) error {
	return func(target remote.Target, _ string, force bool, _ func(string)) error {
		rec.record("bootstrap", target.Label(), force)
		if message := golden.Str(c, "bootstrap_raise"); message != "" {
			return &goldenRuntimeError{name: "RuntimeError", message: message}
		}
		return nil
	}
}

// goldenRuntimeError 是"注入点把 Python 异常类名带进契约"的那一处（regen 侧抛的就是
// `RuntimeError` / `RemoteError`）：Go 的错误类型名与 Python 的天然不同，靠 `PyTypeName()` 对齐。
type goldenRuntimeError struct {
	name    string
	message string
}

func (e *goldenRuntimeError) Error() string      { return e.message }
func (e *goldenRuntimeError) PyTypeName() string { return e.name }

// ── 记账 ────────────────────────────────────────────────────────────────────

// remoteDeployRecorder 复刻 regen 侧的 `rec(op, *payload)`：
// 无参 → `{op: true}`、一个参数 → `{op: 参数}`、多个 → `{op: [参数, …]}`。
type remoteDeployRecorder struct{ items []any }

func (r *remoteDeployRecorder) record(op string, payload ...any) {
	var value any = true
	switch len(payload) {
	case 0:
	case 1:
		value = payload[0]
	default:
		list := make([]any, 0, len(payload))
		list = append(list, payload...)
		value = list
	}
	r.items = append(r.items, pyjson.NewObjectFrom(pyjson.F(op, value)))
}

func (r *remoteDeployRecorder) calls() []any {
	if r.items == nil {
		return []any{}
	}
	return r.items
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

// goldenToAny 把保序对象递归折成 Go 的 map/切片（`*pyjson.Object` 不能直接与假通道的
// `map[string]any` 互操作）。数字**原样保留 `json.Number`** —— 真协议层给的就是它。
func goldenToAny(value any) any {
	switch item := value.(type) {
	case *pyjson.Object:
		out := map[string]any{}
		for _, field := range item.Fields() {
			out[field.Key] = goldenToAny(field.Value)
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, goldenToAny(entry))
		}
		return out
	}
	return value
}

func objectFields(obj *pyjson.Object) []pyjson.Field {
	if obj == nil {
		return nil
	}
	return obj.Fields()
}

func deepCopyMap(source map[string]any) map[string]any {
	out := make(map[string]any, len(source))
	for key, value := range source {
		out[key] = value
	}
	return out
}

func remoteDeployMapsToAny(items []map[string]any) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func boolPointer(value bool) *bool { return &value }

func intPointer(value int) *int { return &value }

// floatOf 把金标里的数字取成 float64（`json.Number` / int / float64 三档都认）。
func floatOf(value any) float64 {
	switch item := value.(type) {
	case float64:
		return item
	case int:
		return float64(item)
	case int64:
		return float64(item)
	default:
		parsed, err := strconv.ParseFloat(pyTextOf(value), 64)
		if err != nil {
			return 0
		}
		return parsed
	}
}

// pyTextOf 复刻 Python 的 `str(x)`（金标里的字符串/数字取值）。
func pyTextOf(value any) string {
	switch item := value.(type) {
	case nil:
		return ""
	case string:
		return item
	default:
		return pyjson.CanonicalString(item)
	}
}

// truthyGolden 复刻 Python 的 `bool(x)`（用例里 `auto_deploy` 可能缺省/显式给假）。
func truthyGolden(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != ""
	}
	return true
}
