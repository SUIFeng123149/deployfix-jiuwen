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
		return pyjson.NewObjectFrom(
			pyjson.F("result", agentstdio.Constants()),
			pyjson.F("calls", []any{}))

	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil
	}
}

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
