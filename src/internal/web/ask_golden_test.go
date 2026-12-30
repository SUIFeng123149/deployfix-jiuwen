package web_test

// `ask` 域金标（P3 第十一块后半：`/api/ask` 本体）—— `internal/web/ask.go` + `askhelpers.go`。
//
// 重放纪律与其它域一致：**用例里的假件由本文件装**（参考侧 `regen.py` 装的是同一批假件），
// `calls` 逐条比（"读了机器"的顺序与实参）、`body` 比值、**`body_text` 逐字节比**
// （成功响应的键序就是契约）、`status` 比状态码。
// 一次真读盘 / 真写盘 / 真 bind / 真出网 / 真子进程都没有（假件全在这一层）。

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/deployed"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/reuse"
	"deployfix/src/internal/web"
)

// TestGoldenAsk 跑 `POST /api/ask` 的 30 条用例。
func TestGoldenAsk(t *testing.T) {
	const wantCases = 30
	cases, expected, err := golden.Load("ask")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = replaceAskHome(cases)
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	// 常量表：`_PROJECT_MARKERS`（"存在但不是项目"那句诚实提醒的触发条件）逐字对账。
	wantConstants := golden.Obj(golden.Value(expected, "constants"))
	gotMarkers := pyjson.CanonicalString(stringsToAny(web.AskProjectMarkers))
	wantMarkers := pyjson.CanonicalString(golden.Value(wantConstants, "PROJECT_MARKERS"))
	if gotMarkers != wantMarkers {
		t.Errorf("PROJECT_MARKERS 不一致：\n got: %s\nwant: %s", gotMarkers, wantMarkers)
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
		got := runAskCase(t, c)
		// v0.56.190：与 agent 域同款的一次性转储开关（`GOLDEN_DUMP=<目录>` 才动）。
		//
		// 为什么现在才加：这次改确认卡，`body`/`body_text`/`calls` 三样一起变，而失败信息只
		// 打印第一处不同 —— 逐条把实际值写出来，才能拿脚本只改该改的那几条，并把"除了预期
		// 的那几处，其余逐字节没动"当成一次可复核的断言（agent 域 `dumpGoldenCase` 的先例）。
		dumpAskCase(t, id, got)
		compareAskRow(t, id, got, want)
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

func TestAskKeepsExplicitCloneTargetPendingConfirmation(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, "fresh", "Hello-World")
	text := "部署这个全新的真实项目，先检查和克隆源码，再完成部署与验证\n" +
		"仓库地址：https://github.com/octocat/Hello-World.git\n" +
		"目标目录：" + target
	fixture := &askFixture{
		home: home,
		r:    &rec{},
		tree: &askTree{kind: map[string]string{}},
	}
	pathOf := func(value string) web.AskPath { return askPath{value, fixture} }
	deps := web.AskDeps{
		Home:       home,
		LoadConfig: func() map[string]any { return map[string]any{} },
		Cwd:        func() string { return home },
		Path:       pathOf,
		ClassifyIntent: func(text string, config map[string]any) intake.IntentDecision {
			location := "https://github.com/octocat/Hello-World.git"
			return intake.IntentDecision{
				Intent: "deploy", Confidence: "rules", Location: &location,
				Note: "deploy fresh clone",
			}
		},
		Templates: intake.SystemRegistry(),
		DefaultWorkspace: func(config map[string]any) web.AskPath {
			return askPath{filepath.Join(home, "deployfix-workspace"), fixture}
		},
		GenerateProject: func(*intake.Template, *intake.Params, string,
			map[string]any, bool) (*intake.ScaffoldResult, error) {
			t.Fatal("generate_project must not run for a git URL")
			return nil, nil
		},
		ReadMeta: func(string) *pyjson.Object { return pyjson.NewObject() },
		PrepareProject: func(string) (*models.ProjectProfile, error) {
			t.Fatal("prepare_project must not run before confirmation")
			return nil, nil
		},
		CollectEnv: func() *envfingerprint.Fingerprint {
			return &envfingerprint.Fingerprint{}
		},
		SelfcheckPayload: func(*envfingerprint.Fingerprint, map[string]any,
			*models.ProjectProfile, string) (any, error) {
			return pyjson.NewObject(), nil
		},
		SpawnSession: func(*string, string, map[string]any, *pyjson.Object,
			string) (string, error) {
			t.Fatal("spawn_session must wait for confirmation")
			return "", nil
		},
		NormalizeOptions: func(raw *pyjson.Object, baseDir string) (*pyjson.Object, error) {
			return intake.NormalizeOptions(raw, baseDir,
				func(path string) string {
					return askExpandHome(path, home)
				},
				func(path string) (bool, bool) {
					info, err := os.Stat(askExpandHome(path, home))
					if err != nil {
						return false, false
					}
					return true, info.IsDir()
				})
		},
		EnsureDir: func(string) (string, error) {
			t.Fatal("ensure_dir must wait for confirmation")
			return "", nil
		},
		ProbePortInUse: func(*int) bool { return false },
		DetectPort:     func(*string) *int { return nil },
		DetectDeployMethod: func(string) (string, string) {
			return "", ""
		},
		PortConflictReport: func(int) *pyjson.Object { return nil },
		SameOrigin:         func(string, *string) bool { return false },
		RemoteOf:           func(string) string { return "" },
		ContainerEnvProbe: func() *containerenv.Env {
			return &containerenv.Env{State: containerenv.Ready}
		},
		LoadDeployed: func() []*registry.Item { return nil },
		ReuseInspect: func(root string, opts reuse.InspectOptions) *pyjson.Object {
			if root != target {
				t.Errorf("reuse inspection must inspect the explicit target: %q", root)
			}
			return nil
		},
		RegisterDeployed: func(deployed.RegisterOptions) (*registry.Item, error) {
			t.Fatal("registration must wait for confirmation")
			return nil, nil
		},
	}
	fixture.tree.put(target, "dir")
	response, err := web.Ask(deps, pyjson.NewObjectFrom(pyjson.F("text", text)))
	if err != nil {
		t.Fatal(err)
	}
	if needsInput, _ := response.Get("needs_input"); needsInput != true {
		t.Fatalf("clone target must wait for confirmation: %v", response)
	}
	questionValue, _ := response.Get("questions")
	questions, ok := questionValue.([]any)
	if !ok {
		t.Fatalf("questions has type %T", questionValue)
	}
	if len(questions) != 1 {
		t.Fatalf("confirmation questions = %d, want 1", len(questions))
	}
	question := questions[0].(*pyjson.Object)
	if value, _ := question.Get("value"); value != target {
		t.Fatalf("confirmation clone target = %v, want %q", value, target)
	}
	if value, _ := response.Get("reuse"); value != nil {
		t.Fatalf("fresh git source silently reused a checkout: %v", value)
	}
}

// dumpAskCase 是**改契约时的一次性工具**（给 `GOLDEN_DUMP=<目录>` 才动）：把每条用例的
// **实际** `{status, body, body_text, calls}` 写成 `<目录>/<id>.json`（与 agent 域同形）。
//
// 平时不设这个环境变量 ⇒ 一个字节都不写。
func dumpAskCase(t *testing.T, id string, got *pyjson.Object) {
	dir := os.Getenv("GOLDEN_DUMP")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	text, err := pyjson.Serialize(got)
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, id+".json"), []byte(text), 0o644)
}

// compareAskRow 比一份 `{status, body, body_text, calls}` 信封。
func compareAskRow(t *testing.T, id string, got *pyjson.Object, want *pyjson.Object) {
	t.Helper()
	if gotStatus, wantStatus := golden.Int(got, "status"), golden.Int(want, "status"); gotStatus != wantStatus {
		t.Errorf("[%s] status 不一致：got %d want %d", id, gotStatus, wantStatus)
	}
	gotBody := maskGoldenValue(golden.Value(got, "body"))
	wantValue := windowsGoldenScalar(golden.Value(want, "body"))
	wantBody := maskGoldenValue(wantValue)
	if gotBody != wantBody {
		t.Errorf("[%s] body 不一致：\n got: %s\nwant: %s", id, shorten(gotBody, 900), shorten(wantBody, 900))
	}
	gotText := maskPaths(golden.Str(got, "body_text"))
	wantText := maskPaths(golden.Str(want, "body_text"))
	if gotText != wantText {
		t.Errorf("[%s] body_text 不一致（**键序就是契约**）：\n got: %s\nwant: %s", id,
			shorten(gotText, 900), shorten(wantText, 900))
	}
	gotCalls := maskGoldenValue(golden.Value(got, "calls"))
	wantCallValue := windowsGoldenScalar(golden.Value(want, "calls"))
	wantCalls := maskGoldenValue(wantCallValue)
	if gotCalls != wantCalls {
		t.Errorf("[%s] calls 不一致（读了哪些机器、按什么顺序）：\n got: %s\nwant: %s", id,
			shorten(gotCalls, 900), shorten(wantCalls, 900))
	}
}

// ── `<LIVE_HOME>` / `<REAL_HOME>` 的 Go 侧对位 ──────────────────────────────
//
// regen 侧：`<LIVE_HOME>` → 固定 home、`<REAL_HOME>` → **跑 regen 那台机器**的真 home，
// 掩码之后两者都变成 `<HOME>`。Go 侧把两个占位符都换成 `<HOME>`（**键与值都要换** ——
// 假目录树的键就是路径本身），于是两侧比的是**掩码之后**的文本。
func replaceAskHome(cases *pyjson.Object) *pyjson.Object {
	return replaceAskObject(cases, 0)
}

func replaceAskText(text string) string {
	if runtime.GOOS != "windows" {
		if strings.HasPrefix(text, "src/testdata/") {
			text = filepath.Join("D:", "deployfix-jiuwen", text)
		} else if strings.Contains(text, `src\testdata\`) {
			text = filepath.Join("D:", "deployfix-jiuwen", "src", "testdata") +
				strings.ReplaceAll(text[strings.Index(text, `src\testdata\`)+len(`src\testdata\`):], `\`, "/")
		} else if strings.HasPrefix(text, `D:\deployfix-jiuwen\src/testdata`) {
			text = filepath.Join("D:", "deployfix-jiuwen", "src/testdata") +
				strings.ReplaceAll(strings.TrimPrefix(text, `D:\deployfix-jiuwen\src/testdata`), `\`, "/")
		} else if strings.HasPrefix(text, "src/testdata/") {
			text = filepath.Join("D:", "deployfix-jiuwen", text)
		} else if strings.HasPrefix(text, `D:\deployfix-jiuwen\src\`) {
			text = "/deployfix-jiuwen/src" + strings.ReplaceAll(
				strings.TrimPrefix(text, `D:\deployfix-jiuwen\src`), `\`, "/")
		} else if strings.HasPrefix(text, `D:\deployfix-jiuwen\`) {
			text = "/deployfix-jiuwen" + strings.ReplaceAll(
				text[len(`D:\deployfix-jiuwen`):], `\`, "/")
		}
	}
	if hostpath.IsWindows() {
		text = strings.ReplaceAll(text, "<LIVE_HOME>", `D:\deployfix-jiuwen\src\test-home`)
		text = strings.ReplaceAll(text, "<REAL_HOME>", `D:\deployfix-jiuwen\src\test-home`)
		return goldenFixturePath(text)
	}
	// ⚠ 换成**这台机器的真 home**（不是字面量 `<HOME>`）：Go 侧要用真绝对路径，
	// 否则 `Path.is_absolute()` 判假、`normalize_dir` 会给路径接上 `base_dir`（假红）。
	// 比对上再统一走 `maskPaths`（它把真 home 与 `/home/tester` 都掩成 `<HOME>`）。
	home := realHome()
	if hostpath.IsWindows() {
		if strings.Contains(text, "provider=") {
			text = strings.ReplaceAll(text, "provider=DeepSeek", "provider=openJiuwen")
		}
		if strings.HasPrefix(text, "/") {
			return "<HOME>" + strings.ReplaceAll(text, "/", `\`)
		}
		return text
	}
	return strings.NewReplacer("<LIVE_HOME>", home, "<REAL_HOME>", home).Replace(text)
}

func replaceAskObject(value any, depth int) *pyjson.Object {
	if depth > 12 {
		return nil
	}
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		out.Set(replaceAskText(field.Key), replaceAskAny(field.Value, depth+1))
	}
	return out
}

func replaceAskAny(value any, depth int) any {
	switch typed := value.(type) {
	case string:
		return replaceAskText(typed)
	case *pyjson.Object:
		return replaceAskObject(typed, depth+1)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, replaceAskAny(item, depth+1))
		}
		return out
	}
	return value
}

// ── 假件 ────────────────────────────────────────────────────────────────────

// askFixture 一条用例的全部状态（假目录树 + 记账 + 用例输入）。
type askFixture struct {
	c      *pyjson.Object
	r      *rec
	tree   *askTree
	home   string
	config map[string]any
	ports  map[int]bool
}

// maskRegisterWarning 与 regen 侧的 `_mask_register_warning` 同形（**两侧一起掩**）：
// `「我的项目」登记失败（不影响部署）：<异常详情>` 只冻**前缀**。
func maskRegisterWarning(text string) string {
	const head = "「我的项目」登记失败（不影响部署）："
	if strings.HasPrefix(text, head) {
		return head + "<EXC>"
	}
	return text
}

func maskAskWarnings(value any) any {
	switch typed := value.(type) {
	case *pyjson.Object:
		if typed == nil {
			return nil
		}
		out := pyjson.NewObject()
		for _, field := range typed.Fields() {
			out.Set(field.Key, maskAskWarnings(field.Value))
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, maskAskWarnings(item))
		}
		return out
	case string:
		return maskRegisterWarning(typed)
	}
	return value
}

func runAskCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	f := newAskFixture(t, c, &rec{})
	deps := f.deps(t)
	body := golden.Obj(golden.Value(c, "body"))
	if body == nil {
		body = pyjson.NewObject()
	}
	payload, err := web.Ask(deps, body)
	status := 200
	if err != nil {
		status = 500
		if typed, ok := err.(interface{ HTTPStatus() int }); ok {
			status = typed.HTTPStatus()
		}
		payload = pyjson.NewObjectFrom(pyjson.F("detail", err.Error()))
	}
	payload = maskAskWarnings(payload).(*pyjson.Object)
	text, err := pyjson.SerializeCompact(payload)
	if err != nil {
		t.Fatalf("%s：序列化响应体失败：%v", golden.Str(c, "id"), err)
	}
	// `calls` 也走一遍同一个掩码（注册失败那条 warning 落在 warnings 里，不在 calls）。
	calls := maskAskWarnings(pyjsonValue(f.r.calls))
	return pyjson.NewObjectFrom(
		pyjson.F("status", status),
		pyjson.F("body", payload),
		pyjson.F("body_text", text),
		pyjson.F("calls", calls))
}

func newAskFixture(t *testing.T, c *pyjson.Object, r *rec) *askFixture {
	t.Helper()
	home := golden.Str(c, "home")
	if home == "" {
		home = goldenHome()
	} else {
		home = goldenPathAny(home).(string)
	}
	f := &askFixture{c: c, r: r, tree: newAskTree(c), home: home,
		config: caseConfig(c), ports: map[int]bool{}}
	for _, item := range golden.Arr(c, "ports_in_use") {
		f.ports[int(intOf(item))] = true
	}
	if hostpath.IsWindows() {
		f.normalizeTree()
	}
	return f
}

// askTree 是用例声明的假目录树。
type askTree struct {
	kind  map[string]string
	order []string
}

func newAskTree(c *pyjson.Object) *askTree {
	tree := &askTree{kind: map[string]string{}}
	spec := golden.Obj(golden.Value(c, "fs"))
	if spec == nil {
		return tree
	}
	for _, item := range golden.Arr(spec, "dirs") {
		tree.put(goldenFixturePath(goldenPath(replaceAskText(pyText(item)))), "dir")
	}
	if files := golden.Obj(golden.Value(spec, "files")); files != nil {
		for _, field := range files.Fields() {
			tree.put(goldenPath(field.Key), "file")
		}
	}
	return tree
}

func (t *askTree) put(path string, kind string) {
	path = strings.TrimRight(path, `/\`)
	if path == "" {
		path = "/"
	}
	if _, present := t.kind[path]; !present {
		t.order = append(t.order, path)
	}
	t.kind[path] = kind
}

func (t *askTree) children(base string) []string {
	separator := "/"
	if hostpath.IsWindows() {
		separator = `\`
	}
	prefix := strings.TrimRight(base, `/\`) + separator
	out := []string{}
	for _, item := range t.order {
		if strings.HasPrefix(item, prefix) && !strings.Contains(item[len(prefix):], separator) {
			out = append(out, item)
		}
	}
	return out
}

func (f *askFixture) normalizeTree() {
	kind := map[string]string{}
	order := make([]string, 0, len(f.tree.order))
	put := func(path string, entryKind string) {
		path = hostpath.Str(path)
		if kind[path] == "file" {
			return
		}
		if _, present := kind[path]; !present {
			order = append(order, path)
		}
		kind[path] = entryKind
	}
	for _, path := range f.tree.order {
		entryKind := f.tree.kind[path]
		normalized := hostpath.Str(goldenFixturePath(path))
		put(normalized, entryKind)
		if entryKind != "file" {
			for parent := filepath.Dir(normalized); parent != normalized; parent = filepath.Dir(parent) {
				put(parent, "dir")
				normalized = parent
			}
		}
	}
	f.tree.kind = kind
	f.tree.order = order
}

// askPath 是 `web.AskPath` 的假件（记账口径与 regen 侧的 `FakePath` 逐条对齐）。
type askPath struct {
	value string
	f     *askFixture
}

func (p askPath) Text() string { return p.value }
func (p askPath) Name() string {
	return filepath.Base(p.value)
}
func (p askPath) Join(part string) web.AskPath {
	separator := "/"
	if hostpath.IsWindows() {
		separator = `\`
	}
	if strings.HasSuffix(p.value, separator) {
		return askPath{p.value + part, p.f}
	}
	return askPath{p.value + separator + part, p.f}
}
func (p askPath) ExpandUser(home string) web.AskPath {
	// **记的是展开前的那一份**（Python 的 `FakePath.expanduser` 也这么记）。
	p.f.r.add("expanduser", p.value)
	return askPath{askExpandHome(p.value, home), p.f}
}
func (p askPath) Exists() bool {
	value := goldenFixturePath(p.value)
	p.f.r.add("exists", value)
	_, present := p.f.tree.kind[value]
	return present
}
func (p askPath) IsDir() bool {
	value := goldenFixturePath(p.value)
	p.f.r.add("is_dir", value)
	return p.f.tree.kind[value] == "dir"
}
func (p askPath) ItDir() ([]web.AskPath, error) {
	value := goldenFixturePath(p.value)
	p.f.r.add("iterdir", value)
	children := p.f.tree.children(value)
	out := make([]web.AskPath, 0, len(children))
	for _, item := range children {
		out = append(out, askPath{item, p.f})
	}
	return out, nil
}

// askExpandHome 复刻 `Path.expanduser()`（用例一律用绝对路径，只有 `default_workspace`
// 的默认值 `~/deployfix-workspace` 会走到这里）。
func askExpandHome(text string, home string) string {
	if text == "~" {
		return home
	}
	if strings.HasPrefix(text, "~/") {
		return home + text[1:]
	}
	return text
}

func (f *askFixture) expand(text string) string {
	f.r.add("expanduser", text)
	return askExpandHome(text, f.home)
}

// stat 复刻 `path.exists() and not path.is_dir()` 的**短路记账**。
func (f *askFixture) stat(path string) (bool, bool) {
	f.r.add("exists", path)
	kind, present := f.tree.kind[path]
	if !present {
		return false, false
	}
	f.r.add("is_dir", path)
	return true, kind == "dir"
}

// askFakeFS 是 `intake.FS` 的替身（本层只用到 `MkdirAll`）。
type askFakeFS struct{ f *askFixture }

func (s askFakeFS) Exists(path string) bool               { return false }
func (s askFakeFS) IsDir(path string) bool                { return false }
func (s askFakeFS) ListDir(path string) ([]string, error) { return nil, nil }
func (s askFakeFS) MkdirAll(path string) error {
	s.f.r.add("mkdir", path)
	s.f.tree.put(path, "dir")
	return nil
}
func (s askFakeFS) WriteText(path, content string) error { return nil }
func (s askFakeFS) ReadText(path string) (string, error) {
	return "", errors.New("no such file or directory")
}
func (s askFakeFS) RemoveAll(path string) error { return nil }

// askFakeGateway 是 `intake.Gateway` 的替身（**逐字记 messages + temperature**）。
type askFakeGateway struct{ f *askFixture }

func (g askFakeGateway) Chat(messages []intake.ChatMessage, temperature float64) (string, error) {
	items := make([]any, 0, len(messages))
	for _, message := range messages {
		items = append(items, pyjson.NewObjectFrom(
			pyjson.F("role", message.Role),
			pyjson.F("content", goldenFixturePath(message.Content))))
	}
	g.f.r.add("chat", pyjson.NewObjectFrom(
		pyjson.F("messages", items), pyjson.F("temperature", temperature)))
	if raise := golden.Str(g.f.c, "llm_raise"); raise != "" {
		return "", errors.New(raise)
	}
	content := golden.Str(g.f.c, "llm_content")
	if hostpath.IsWindows() {
		content = strings.ReplaceAll(content, `\`, `\\`)
	}
	return content, nil
}

// deps 装出这一条用例的 `web.AskDeps`（每一项都是假件，逐条对应 regen 侧的注入面）。
func (f *askFixture) deps(t *testing.T) web.AskDeps {
	t.Helper()
	pathOf := func(value string) web.AskPath { return askPath{value, f} }
	return web.AskDeps{
		Home: f.home,
		LoadConfig: func() map[string]any {
			f.r.add("load_config")
			if f.config == nil {
				return map[string]any{}
			}
			return f.config
		},
		Cwd: func() string {
			f.r.add("getcwd")
			return goldenPath(orDefaultAsk(golden.Str(f.c, "cwd"), "/work"))
		},
		Path: pathOf,
		ClassifyIntent: func(text string, config map[string]any) intake.IntentDecision {
			builder := func(cfg map[string]any) (intake.Gateway, error) {
				var recorded any
				if cfg != nil {
					recorded = cfg
				}
				f.r.add("build", pyjson.NewObjectFrom(
					pyjson.F("config", recorded), pyjson.F("retries_per_provider", 1)))
				if raise := golden.Str(f.c, "build_raise"); raise != "" {
					return nil, errors.New(raise)
				}
				return askFakeGateway{f: f}, nil
			}
			deps := intake.Deps{ClassifyGateway: builder}
			return deps.ClassifyIntent(text, intake.ClassifyOptions{Config: config})
		},
		Templates: intake.SystemRegistry(),
		DefaultWorkspace: func(config map[string]any) web.AskPath {
			raw := ""
			if section, ok := config["scaffold"].(map[string]any); ok {
				raw = pyText(section["workspace"])
			}
			if raw == "" {
				raw = "~/deployfix-workspace"
			}
			f.r.add("default_workspace", raw)
			return askPath{askExpandHome(raw, f.home), f}
		},
		GenerateProject: func(tpl *intake.Template, params *intake.Params, outDir string,
			config map[string]any, force bool) (*intake.ScaffoldResult, error) {
			f.r.add("generate_project", pyjson.NewObjectFrom(
				pyjson.F("template", tpl.Key),
				pyjson.F("params", askParamsValue(params)),
				pyjson.F("out_dir", outDir),
				pyjson.F("force", force)))
			if raise := golden.Str(f.c, "generate_raise"); raise != "" {
				return nil, &askFileExistsError{message: raise}
			}
			spec := golden.Obj(golden.Value(f.c, "generate"))
			var generatePort *int
			if value := golden.Value(spec, "port"); value != nil {
				number := int(intOf(value))
				generatePort = &number
			}
			result := &intake.ScaffoldResult{
				Root: outDir,
				Project: intake.NewRendered(nil, askStrList(spec, "images"), generatePort,
					askStr(spec, "health_url"), 0, 0, nil),
				Files:      askStrList(spec, "files"),
				SecretVars: askStrList(spec, "secret_vars"),
				StartHint:  askStr(spec, "start_hint"),
				SaveHint:   askStr(spec, "save_hint"),
			}
			if path := askStr(spec, "secrets_path"); path != "" {
				result.SecretsPath = &path
			}
			return result, nil
		},
		ReadMeta: func(root string) *pyjson.Object {
			f.r.add("read_meta", root)
			return askObjectOf(f.c, "meta")
		},
		PrepareProject: func(location string) (*models.ProjectProfile, error) {
			f.r.add("prepare_project", location)
			if raise := golden.Str(f.c, "prepare_raise"); raise != "" {
				return nil, errors.New(raise)
			}
			profile := golden.Obj(golden.Value(f.c, "profile"))
			return &models.ProjectProfile{Root: askStr(profile, "root")}, nil
		},
		CollectEnv: func() *envfingerprint.Fingerprint {
			f.r.add("collect_env", golden.Value(f.c, "env"))
			return &envfingerprint.Fingerprint{}
		},
		SelfcheckPayload: func(env *envfingerprint.Fingerprint, config map[string]any,
			profile *models.ProjectProfile, deployMode string) (any, error) {
			var profileRoot any
			if profile != nil && profile.Root != "" {
				profileRoot = profile.Root
			}
			f.r.add("selfcheck_payload", pyjson.NewObjectFrom(
				pyjson.F("profile_root", profileRoot),
				pyjson.F("deploy_mode", deployMode)))
			return askObjectOf(f.c, "selfcheck"), nil
		},
		SpawnSession: func(location *string, mission string, config map[string]any,
			options *pyjson.Object, deployMode string) (string, error) {
			var recorded any
			if location != nil {
				recorded = *location
			}
			f.r.add("spawn_session", pyjson.NewObjectFrom(
				pyjson.F("location", recorded),
				pyjson.F("mission", mission),
				pyjson.F("deploy_options", options),
				pyjson.F("deploy_mode", deployMode)))
			return orDefaultAsk(golden.Str(f.c, "session_id"), "s0000000000"), nil
		},
		NormalizeOptions: func(raw *pyjson.Object, baseDir string) (*pyjson.Object, error) {
			return intake.NormalizeOptions(raw, baseDir, f.expand, f.stat)
		},
		EnsureDir: func(path string) (string, error) {
			deps := intake.Deps{
				FS:         askFakeFS{f: f},
				ExpandUser: f.expand,
			}
			return deps.EnsureDir(path)
		},
		ProbePortInUse: func(port *int) bool {
			var recorded any
			if port != nil {
				recorded = *port
			}
			f.r.add("probe_port_in_use", recorded)
			return port != nil && f.ports[*port]
		},
		DetectPort: func(root *string) *int {
			var recorded any
			if root != nil {
				recorded = *root
			}
			f.r.add("detect_port", recorded)
			if value := golden.Value(f.c, "detected_port"); value != nil {
				number := int(intOf(value))
				return &number
			}
			return nil
		},
		DetectDeployMethod: func(root string) (string, string) {
			f.r.add("detect_deploy_method", root)
			spec := golden.Obj(golden.Value(f.c, "detect"))
			return askStr(spec, "method"), askStr(spec, "compose")
		},
		PortConflictReport: func(port int) *pyjson.Object {
			f.r.add("port_conflict_report", port)
			return askObjectOf(f.c, "port_owner")
		},
		SameOrigin: func(root string, url *string) bool {
			var recorded any
			if url != nil {
				recorded = *url
			}
			f.r.add("same_origin", []any{root, recorded})
			return golden.Bool(f.c, "same_origin")
		},
		RemoteOf: func(root string) string {
			f.r.add("remote_of", root)
			return golden.Str(f.c, "remote_of")
		},
		ContainerEnvProbe: func() *containerenv.Env {
			f.r.add("container_env_probe")
			spec := golden.Obj(golden.Value(f.c, "container_env"))
			if spec == nil {
				return &containerenv.Env{State: containerenv.Ready}
			}
			return &containerenv.Env{
				State:            askStr(spec, "state"),
				Headline:         askStr(spec, "headline"),
				Steps:            askStrList(spec, "steps"),
				Actions:          askStrList(spec, "actions"),
				WSLAvailable:     golden.Bool(spec, "wsl_available"),
				DesktopInstalled: golden.Bool(spec, "desktop_installed"),
			}
		},
		LoadDeployed: func() []*registry.Item {
			f.r.add("deployed_load")
			rows := []*registry.Item{}
			for _, raw := range golden.Arr(f.c, "deployed_rows") {
				row := registry.NewItem(registry.Deployed)
				spec := golden.Obj(raw)
				row.Set("root", askStr(spec, "root"))
				row.Set("name", askStr(spec, "name"))
				rows = append(rows, row)
			}
			return rows
		},
		ReuseInspect: func(root string, opts reuse.InspectOptions) *pyjson.Object {
			var rowName any
			if opts.Row != nil {
				rowName = opts.Row.Name
			}
			f.r.add("inspect", pyjson.NewObjectFrom(
				pyjson.F("root", root), pyjson.F("row_name", rowName),
				pyjson.F("source", opts.Source)))
			return askObjectOf(f.c, "reuse")
		},
		RegisterDeployed: func(opts deployed.RegisterOptions) (*registry.Item, error) {
			f.r.add("register", pyjson.NewObjectFrom(
				pyjson.F("root", opts.Root),
				pyjson.F("form", opts.Form),
				pyjson.F("entry", opts.Entry),
				pyjson.F("port", opts.Port),
				pyjson.F("images", stringsToAny(opts.Images)),
				pyjson.F("source", opts.Source),
				pyjson.F("session_id", opts.SessionID),
				pyjson.F("last_result", opts.LastResult),
				pyjson.F("last_message", opts.LastMessage)))
			if raise := golden.Str(f.c, "register_raise"); raise != "" {
				return nil, errors.New(raise)
			}
			return nil, nil
		},
	}
}

// askFileExistsError 让"目录已存在且非空"那条错误**带得上参考实现的后缀**
// （Go 侧的分类器按后缀认它 —— 见 `askGenerateNotEmptyClassifierMatchesIntake`）。
type askFileExistsError struct{ message string }

func (e *askFileExistsError) Error() string { return e.message }

func askObjectOf(c *pyjson.Object, key string) *pyjson.Object {
	object := golden.Obj(golden.Value(c, key))
	if object == nil {
		return pyjson.NewObject()
	}
	return object
}

// askStr / askStrList 是**nil 安全**的取值（`golden.Str` 对 nil 对象会 panic）。
func askStr(object *pyjson.Object, key string) string {
	if object == nil {
		return ""
	}
	return golden.Str(object, key)
}

func askStrList(object *pyjson.Object, key string) []string {
	if object == nil {
		return []string{}
	}
	return golden.StrList(object, key)
}

func askParamsValue(params *intake.Params) any {
	if params == nil || params.Len() == 0 {
		return nil
	}
	return params.Object()
}

func orDefaultAsk(value string, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
