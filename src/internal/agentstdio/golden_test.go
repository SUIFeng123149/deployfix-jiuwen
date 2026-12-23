package agentstdio_test

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/agentstdio"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/protocol"
	"deployfix/src/internal/pyjson"
)

// `agentstdio` 金标重放（P3 第五块）。
//
// 冻的是什么（判据 → 冻住的到底是什么）：
//
//   - **帧边界**：8 MiB 单帧上限 / "必须换行结尾" / 坏 JSON / 顶层不是对象 → 一律回 `-32700`
//   - `kind=protocol`，而且**继续服务**（半帧**不是** EOF —— 这正是本包自己拥有行读取的理由）；
//   - **握手**：`env_report` 的字段顺序、`client` 只进能力表不改行为、`-32003` 的
//     `required`/`supported`/`hint` 三格与它的 message 词法（Python repr：`True`/`'1'`/`None`）；
//   - **会话**：会话 id 形状、`template`/`params` 被显式拒、`auto_deploy → mission` 折算、
//     会话清单五键恒在、`limit` 的 clamp 与类型判定；
//   - **事件与 seq**：事件帧形状、`seq > last_seq` 严格过滤、payload 非对象折成 `{}`、
//     队列乱序**不重排**（保持参考实现的行为）、写失败即停（单行不变量在写出前兜底）；
//   - **审批**：`approval.request` 是**无 id 的通知**、`request_id or req_id` 的 `or` 口径、
//     `detail = description or command`、未知请求回 `{"resolved": false}` **不报错**；
//   - **回放**：`since_seq` 按**会话内 seq** 过滤、无缓冲时给 `note` 而不是报错。
//
// **注入面与 regen.py 一一对应**：假 stdin/stdout（内存流，喂字节序列 → 逐字节断言输出帧）、
// 假时钟（`time()` 记 `time_time`、`sleep()` 只记参数）、假 uuid（计数器 → 会话 id 可复现）、
// 假 `Spawn`（**就地跑** ⇒ 整条链单线程、确定性）、假能力表、假自检、假意图判定、假配置、
// 假会话执行器、假 `Store`；机器事实（版本 / pid / 运行时版本）由用例给。
//
// `GateEnv` 一律"全空"—— 金标重放走的是**注入的假件**；"本层没有危险原语 ⇒ 不新增闸门"
// 由 `assembly_test.go` 的守卫单独钉（别在金标里验闸门）。
func TestGoldenAgentstdio(t *testing.T) {
	const wantCases = 99 // 与 cases.json 的 cases 条数对账（少一条 = 用例被静默丢掉）

	cases, expected, err := golden.Load("agentstdio")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = replaceAgentstdioHome(cases)
	allowed, err := golden.LoadAllowed("agentstdio")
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
		got := runAgentstdioCase(t, cases, c)
		if reason, overridden := allowed[id]; overridden {
			t.Errorf("%s 被登记成允许差异（%s），但本域不该有差异", id, reason.Reason)
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenAgentstdio(wantCanon, 1600), shortenAgentstdio(gotCanon, 1600))
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

func shortenAgentstdio(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

// ── `<LIVE_HOME>` / `<REAL_HOME>` 的 Go 侧对位 ──────────────────────────────
//
// regen 侧：`<LIVE_HOME>` → 固定 home、`<REAL_HOME>` → **跑 regen 那台机器**的真 home，
// 掩码之后两者都变成 `<HOME>`。Go 侧把两个占位符都换成 `<HOME>`（**键与值都要换** ——
// 用例的 `normalize` 表就是拿路径当键），于是两侧比的是**掩码之后**的文本。
//
// 为什么必须真有一条用例喂真 home：那是唯一能证明"掩码真的生效过"的办法 ——
// 否则"掩码坏了"与"没有敏感值"长得一模一样（`build()` 的泄漏自查只能证明后者）。
func replaceAgentstdioHome(cases *pyjson.Object) *pyjson.Object {
	return replaceAgentstdioObject(cases, 0)
}

func replaceAgentstdioText(text string) string {
	return strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>").Replace(text)
}

func replaceAgentstdioObject(value any, depth int) *pyjson.Object {
	if depth > 12 {
		return nil
	}
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		out.Set(replaceAgentstdioText(field.Key),
			replaceAgentstdioAny(field.Value, depth+1))
	}
	return out
}

func replaceAgentstdioAny(value any, depth int) any {
	switch typed := value.(type) {
	case string:
		return replaceAgentstdioText(typed)
	case *pyjson.Object:
		return replaceAgentstdioObject(typed, depth+1)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, replaceAgentstdioAny(item, depth+1))
		}
		return out
	}
	return value
}

// ── 解码器措辞的掩码（与 regen.py 的 `_mask_parse_error` **同一处口径**）──────
//
// `json.JSONDecodeError` 的措辞是 CPython 的实现细节，Go 的 `encoding/json` 必然不同；
// 冻的是"回 `-32700` + `kind=protocol` + 继续服务"这条语义，不是解码器文案。
var agentstdioParseError = regexp.MustCompile(`帧无法解析: [^"]*`)

func maskAgentstdioParseError(value any) any {
	switch typed := value.(type) {
	case string:
		return agentstdioParseError.ReplaceAllString(typed, "帧无法解析: <JSONERR>")
	case *pyjson.Object:
		out := pyjson.NewObject()
		for _, field := range typed.Fields() {
			out.Set(field.Key, maskAgentstdioParseError(field.Value))
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, maskAgentstdioParseError(item))
		}
		return out
	}
	return value
}

// ── 世界（假件 + 记账）────────────────────────────────────────────────────────

type agentstdioWorld struct {
	calls          []any
	workerSpecs    []any
	nextWorker     int
	uuidNext       int
	now            float64
	capsMode       string
	caps           any
	storeRows      []any
	classifyIntent string
	classifyLoc    any
	selfcheckValue any
	selfcheckPanic bool
	normalize      *pyjson.Object
	configValue    any
	loadConfig     any
	version        string
	pid            int
	runtimeVersion string
	stdout         bytes.Buffer
	stderr         bytes.Buffer
}

func (w *agentstdioWorld) record(fields ...pyjson.Field) {
	w.calls = append(w.calls, pyjson.NewObjectFrom(fields...))
}

func newAgentstdioWorld(c *pyjson.Object, cases *pyjson.Object) *agentstdioWorld {
	world := &agentstdioWorld{
		calls:          []any{},
		workerSpecs:    golden.Arr(c, "workers"),
		uuidNext:       1,
		now:            1234.5,
		capsMode:       "object",
		caps:           golden.Value(cases, "caps"), // 顶层的共用假能力表（与 regen 侧同一个来源）
		storeRows:      golden.Arr(c, "store"),
		classifyIntent: golden.Str(c, "classify_intent"),
		classifyLoc:    golden.Value(c, "classify_location"),
		selfcheckValue: golden.Value(c, "selfcheck"),
		selfcheckPanic: golden.Bool(c, "selfcheck_error"),
		normalize:      golden.Obj(golden.Value(c, "normalize")),
		configValue:    golden.Value(c, "config"),
		loadConfig:     golden.Value(c, "load_config"),
		version:        "9.9.9",
		pid:            4242,
		runtimeVersion: "3.11.4",
	}
	if value := golden.Value(c, "caps"); value != nil {
		world.caps = value
	}
	if text := golden.Str(c, "caps_mode"); text != "" {
		world.capsMode = text
	}
	if value := golden.Value(c, "now"); value != nil {
		world.now = toFloat(value)
	}
	if text := golden.Str(c, "version"); text != "" {
		world.version = text
	}
	if value := golden.Int(c, "pid"); value != 0 {
		world.pid = int(value)
	}
	if text := golden.Str(c, "runtime_version"); text != "" {
		world.runtimeVersion = text
	}
	return world
}

func toFloat(value any) float64 {
	if number, ok := value.(interface{ Float64() (float64, error) }); ok {
		if parsed, err := number.Float64(); err == nil {
			return parsed
		}
	}
	return 0
}

// deps 按用例建一整套假件（**一次真机器读都没有**）。
func (w *agentstdioWorld) deps(stdin []byte) agentstdio.Deps {
	return agentstdio.Deps{
		Stdin:  bytes.NewReader(stdin),
		Stdout: &w.stdout,
		Stderr: &w.stderr,

		Version:        w.version,
		PID:            func() int { w.record(pyjson.F("getpid", true)); return w.pid },
		RuntimeVersion: func() string { return w.runtimeVersion },
		Clock: &agentstdio.Clock{
			Now:   func() float64 { w.record(pyjson.F("time_time", true)); return w.now },
			Sleep: func(seconds float64) { w.record(pyjson.F("sleep", seconds)) },
		},
		UUID: func() string {
			w.record(pyjson.F("uuid4", true))
			text := fmt.Sprintf("%08x", w.uuidNext)
			w.uuidNext++
			return strings.Repeat(text, 4)
		},
		Spawn: func(run func()) { w.record(pyjson.F("spawn", true)); run() },

		WorkerFactory: func(sessionID, location, mission string, autoDeploy bool) (agentstdio.Worker, error) {
			w.record(pyjson.F("worker_factory",
				[]any{sessionID, location, mission, autoDeploy}))
			spec := pyjson.NewObject()
			if w.nextWorker < len(w.workerSpecs) {
				spec = golden.Obj(w.workerSpecs[w.nextWorker])
			}
			w.nextWorker++
			return &agentstdioFakeWorker{world: w, sid: sessionID, spec: spec}, nil
		},
		Store: &agentstdioFakeStore{world: w},

		Capabilities: func() any {
			w.record(pyjson.F("capabilities", true))
			if w.capsMode == "raise" {
				panic("能力探测炸了（假件）")
			}
			if w.capsMode == "non_object" {
				return []any{"not", "an", "object"}
			}
			return w.caps
		},
		NormalizeLocation: func(location string) string {
			w.record(pyjson.F("normalize_location", location))
			if w.normalize != nil {
				if value, found := w.normalize.Get(location); found {
					if text, ok := value.(string); ok {
						return text
					}
				}
			}
			return location
		},
		Classify: func(text string, cfg any) (string, *string, error) {
			w.record(pyjson.F("classify", []any{text, cfg}))
			if w.classifyLoc == nil {
				return w.classifyIntent, nil, nil
			}
			if location, ok := w.classifyLoc.(string); ok {
				return w.classifyIntent, &location, nil
			}
			return w.classifyIntent, nil, nil
		},
		Selfcheck: func(location string, fix bool) (*pyjson.Object, error) {
			w.record(pyjson.F("selfcheck", []any{location, fix}))
			if w.selfcheckPanic {
				panic("自检炸了（假件）")
			}
			return golden.Obj(w.selfcheckValue), nil
		},
		GateEnv: func(string) string { return "" },
		Config:  func() any { return w.configValue },
		LoadConfig: func() map[string]any {
			w.record(pyjson.F("load_config", true))
			return objectAsMap(w.loadConfig)
		},
	}
}

// objectAsMap 把金标里的对象折成 map（值保持原始形状）。
func objectAsMap(value any) map[string]any {
	out := map[string]any{}
	obj := golden.Obj(value)
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		out[field.Key] = field.Value
	}
	return out
}

// ── 假件 ────────────────────────────────────────────────────────────────────

type agentstdioFakeWorker struct {
	world *agentstdioWorld
	sid   string
	spec  *pyjson.Object
	queue []*pyjson.Object
	done  bool
	ready bool
}

func (f *agentstdioFakeWorker) load() {
	if f.ready {
		return
	}
	f.ready = true
	f.done = true
	if f.spec == nil {
		return
	}
	if value, found := f.spec.Get("done"); found {
		if flag, ok := value.(bool); ok {
			f.done = flag
		}
	}
	for _, item := range golden.Arr(f.spec, "queue") {
		if obj := golden.Obj(item); obj != nil {
			f.queue = append(f.queue, obj)
		}
	}
}

func (f *agentstdioFakeWorker) SessionID() string {
	f.load()
	return f.sid
}

func (f *agentstdioFakeWorker) Queue() []*pyjson.Object {
	f.load()
	return f.queue
}

func (f *agentstdioFakeWorker) Done() bool {
	f.load()
	return f.done
}

func (f *agentstdioFakeWorker) Start() {
	f.world.record(pyjson.F("worker_start", f.sid))
}

func (f *agentstdioFakeWorker) Cancel() bool {
	f.world.record(pyjson.F("worker_cancel", f.sid))
	if value, found := f.spec.Get("cancel"); found {
		if flag, ok := value.(bool); ok {
			return flag
		}
	}
	return true
}

func (f *agentstdioFakeWorker) ResolveApproval(requestID string, allow bool) bool {
	f.world.record(pyjson.F("resolve_approval", []any{requestID, allow}))
	table := golden.Obj(golden.Value(f.spec, "resolve"))
	if table == nil {
		return false
	}
	if byID := golden.Obj(golden.Value(table, "by_id")); byID != nil {
		if value, found := byID.Get(requestID); found {
			if flag, ok := value.(bool); ok {
				return flag
			}
		}
	}
	if value, found := table.Get("default"); found {
		if flag, ok := value.(bool); ok {
			return flag
		}
	}
	return false
}

type agentstdioFakeStore struct{ world *agentstdioWorld }

func (s *agentstdioFakeStore) List(limit int) ([]*pyjson.Object, error) {
	s.world.record(pyjson.F("store_list", limit))
	out := make([]*pyjson.Object, 0, len(s.world.storeRows))
	for _, row := range s.world.storeRows {
		if obj := golden.Obj(row); obj != nil {
			out = append(out, obj)
		}
	}
	return out, nil
}

// ── 逐条用例（`fn` 分派：与 regen.py 的 DISPATCH **一一对应**）────────────────
func runAgentstdioCase(t *testing.T, cases *pyjson.Object, c *pyjson.Object) any {
	t.Helper()
	world := newAgentstdioWorld(c, cases)
	switch fn := golden.Str(c, "fn"); fn {
	case "run":
		agent := agentstdio.New(world.deps(agentstdioStdin(t, c)))
		rc := agent.Run()
		result := pyjson.NewObjectFrom(
			pyjson.F("rc", rc),
			pyjson.F("stdout", world.stdout.String()),
		)
		if golden.Bool(c, "mask_parse_error") {
			result = golden.Obj(maskAgentstdioParseError(result))
		}
		return pyjson.NewObjectFrom(
			pyjson.F("result", result),
			pyjson.F("calls", world.calls))

	case "constants":
		// 常量表不碰机器 → `calls` 必须为空表（与 regen 侧 `_c_constants` 对齐）。
		return pyjson.NewObjectFrom(
			pyjson.F("result", agentstdio.Constants()),
			pyjson.F("calls", []any{}))

	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil
	}
}

// agentstdioStdin 拼出与 regen 侧**逐字节相同**的输入：frames（用参考实现自己的编解码器
// 序列化）→ raw → stdin_fill。
func agentstdioStdin(t *testing.T, c *pyjson.Object) []byte {
	t.Helper()
	var out bytes.Buffer
	for _, frame := range golden.Arr(c, "frames") {
		text, err := protocol.Dumps(golden.Obj(frame))
		if err != nil {
			t.Fatalf("序列化用例帧失败：%v", err)
		}
		out.WriteString(text)
	}
	out.WriteString(golden.Str(c, "raw"))
	if fill := golden.Obj(golden.Value(c, "stdin_fill")); fill != nil {
		char := golden.Str(fill, "char")
		if char == "" {
			char = "a"
		}
		out.WriteString(strings.Repeat(char, int(golden.Int(fill, "count"))))
	}
	return out.Bytes()
}
