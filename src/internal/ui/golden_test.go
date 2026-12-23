package ui_test

// `ui` 金标重放（P4 第八块 —— `src/deployfix/ui/` 455 行整层迁移）。
//
// **多组域**（按"共享假件面"拆三组，同 `clientshell` 的先例）：
//
//	console_cases（46）—— 编码降级链 + 写给 Writer 的字节
//	render_cases （68）—— 交给 Console 的 markup 原文（渲染层是"人看的界面"，不是证据）
//	approve_cases（45）—— 审批问答的每一问 + 三条降级路
//
// **注入面与 regen.py 一一对应**（每一条都是"读机器 / 写机器 / 等时间"）：
//
//	`TargetEncoding` ← 假 stdout 的 `encoding`（**有没有这个属性**由用例决定：重定向档）
//	`CanEncode`      ← 用例声明的 codec 表（哪些非 ASCII 字符能被哪个编码表示）
//	`ReadFile`       ← 假文件系统（只有 `read_text` 进 `calls`；读不到 = 没有这个文件）
//	`Sleep`          ← 假睡（进 `calls`；真睡会让回放用例跑成分钟级）
//	`Stdout`         ← 记账 Writer（逐次 `write` 都进 `calls`）
//
// 宿主 Console 走本文件的**假件**（`Printer` 的五个方法），`MarkupError` 与"非 markup 的失败"
// 由用例开关控制。**闸门不在本文件里**：本层没有原语（只有"往调用方给的 Writer 写字"），
// 零落痕那一条由 `assembly_test.go` 的结构面守卫与真机 `acceptance/54` ② 单独钉。
//
// 长串字段用 `{"repeat": 单元, "times": n, "prefix": …, "suffix": …}` 表达（`expandCase`），
// `<LIVE_HOME>` / `<REAL_HOME>` 的 Go 侧对位成 `<HOME>`（参考侧是"换成真 home 再掩码"）。

import (
	"errors"
	"io"
	"io/fs"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/events"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/ui"
)

// 与 cases.json 逐组对账（少一条 = 用例被静默丢掉）。
const (
	wantConsoleCases = 46
	wantRenderCases  = 69
	wantApproveCases = 45
)

func TestGoldenUI(t *testing.T) {
	cases, expected, err := golden.Load("ui")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	codecs := loadCodecs(cases)
	home := golden.Str(cases, "home")
	allowed, err := golden.LoadAllowed("ui")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	if len(allowed) != 0 {
		t.Logf("注意：本域带了 %d 条允许差异", len(allowed))
	}
	// **逐条用例一个子测试**：反证脚本靠 `-run 'TestGoldenUI/<组>/<id>'` 精确打一处判据
	// （范围开大 = 别处红了也算过，见 `_scratch/templates/README.md` §5）。
	for _, group := range goldenGroups() {
		rows := golden.Arr(cases, group.name)
		bucket := golden.Obj(golden.Value(expected, group.name))
		if bucket == nil {
			t.Fatalf("金标里没有 %s", group.name)
		}
		t.Run(group.name, func(t *testing.T) {
			for _, raw := range rows {
				item := expandCase(golden.Obj(raw), home)
				id := golden.Str(item, "id")
				want := golden.Obj(golden.Value(bucket, id))
				if want == nil {
					t.Fatalf("用例 %s 在金标里没有期望值", id)
				}
				t.Run(id, func(t *testing.T) {
					got := runUICase(t, item, codecs)
					if reason, overridden := allowed[id]; overridden {
						if reason.GoResult == "error" && !isErrorRow(got) {
							t.Errorf("%s 已批准差异（%s），但 Go 没有报错", id, reason.Reason)
						}
						return
					}
					gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
					if gotCanon != wantCanon {
						t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
							shortenUI(wantCanon, 1200), shortenUI(gotCanon, 1200))
					}
				})
			}
		})
	}
}

// TestGoldenUICaseCounts 条数对账**不依赖子测试的执行**（`-run` 会筛掉别的用例，
// 把"跑了多少条"当判据会在反证脚本里假红）。
func TestGoldenUICaseCounts(t *testing.T) {
	cases, expected, err := golden.Load("ui")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	seen := map[string]string{}
	total := 0
	for _, group := range goldenGroups() {
		rows := golden.Arr(cases, group.name)
		bucket := golden.Obj(golden.Value(expected, group.name))
		if len(rows) != group.want {
			t.Errorf("%s：cases.json 有 %d 条、期望 %d 条", group.name, len(rows), group.want)
		}
		if bucket == nil {
			t.Errorf("金标里没有 %s", group.name)
			continue
		}
		for _, raw := range rows {
			id := golden.Str(golden.Obj(raw), "id")
			if other, dup := seen[id]; dup {
				t.Errorf("用例 id 跨组重名：%s（%s / %s）", id, other, group.name)
			}
			seen[id] = group.name
			total++
			if !golden.Has(bucket, id) {
				t.Errorf("%s 在金标里没有期望值", id)
			}
		}
	}
	if total != wantConsoleCases+wantRenderCases+wantApproveCases {
		t.Errorf("金标里共有 %d 条用例，期望 %d 条", total,
			wantConsoleCases+wantRenderCases+wantApproveCases)
	}
}

// goldenGroups 三组的名字与条数（**与 cases.json / regen.py 逐字对账**）。
type goldenGroup struct {
	name string
	want int
}

func goldenGroups() []goldenGroup {
	return []goldenGroup{
		{"console_cases", wantConsoleCases},
		{"render_cases", wantRenderCases},
		{"approve_cases", wantApproveCases},
	}
}

func isErrorRow(row any) bool {
	obj := golden.Obj(row)
	if obj == nil {
		return false
	}
	result := golden.Value(obj, "result")
	inner := golden.Obj(result)
	return inner != nil && golden.Has(inner, "error")
}

func shortenUI(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

// ── 用例字段的展开（`repeat` 约定 + home 占位符的 Go 侧对位）──────────────────

func expandCase(c *pyjson.Object, home string) *pyjson.Object {
	if c == nil {
		return pyjson.NewObject()
	}
	return expandValue(c, home).(*pyjson.Object)
}

func expandValue(value any, home string) any {
	switch item := value.(type) {
	case string:
		// Go 侧不跑 regen 的掩码（那是 Python 侧的事），所以这里直接把两个占位符**与那一份
		// 固定的 `home`** 都折成 `<HOME>` —— 与参考侧"换成真 home 再掩码"的结果逐字节一致
		// （`read_text` 的路径、`session_dir`、`fs.files` 的键都靠这一步对齐）。
		replacer := strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>")
		out := replacer.Replace(item)
		if home != "" {
			out = strings.ReplaceAll(out, home, "<HOME>")
		}
		return out
	case *pyjson.Object:
		if text, ok := repeatText(item); ok {
			if home != "" {
				text = strings.ReplaceAll(text, home, "<HOME>")
			}
			return strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>").Replace(text)
		}
		out := pyjson.NewObject()
		for _, field := range item.Fields() {
			// **键也要展开**：假文件系统的键就是路径（`fs.files` 的键必须与
			// `PosixPathJoin(session_dir, …)` 算出来的那一份逐字节相同）。
			key := field.Key
			if expanded, ok := expandValue(field.Key, home).(string); ok {
				key = expanded
			}
			out.Set(key, expandValue(field.Value, home))
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, elem := range item {
			out = append(out, expandValue(elem, home))
		}
		return out
	default:
		return value
	}
}

// repeatText 展开 `{"repeat": 单元, "times": n, "prefix": …, "suffix": …}`。
func repeatText(obj *pyjson.Object) (string, bool) {
	unit := golden.Str(obj, "repeat")
	if unit == "" || !golden.Has(obj, "times") {
		return "", false
	}
	return golden.Str(obj, "prefix") + strings.Repeat(unit, int(golden.Int(obj, "times"))) +
		golden.Str(obj, "suffix"), true
}

// caseText 取一个字符串字段（已经过 `expandCase`，所以长串与 home 都到位了）。
func caseText(obj *pyjson.Object, key string) string { return golden.Str(obj, key) }

// ── 逐条用例（`fn` 分派：与 regen.py 的 DISPATCH **一一对应**）────────────────

func runUICase(t *testing.T, c *pyjson.Object, codecs codecTable) any {
	t.Helper()
	calls := []any{}
	world := newFakeWorld(c, codecs, &calls)
	console := world.console()
	switch fn := golden.Str(c, "fn"); fn {
	case "constants":
		return goldenRow(&calls, ui.Constants())

	case "target_encoding":
		return goldenRow(&calls, ui.TargetEncoding(world.deps(), "stdout"))

	case "can_encode":
		return goldenRow(&calls, ui.CanEncode(world.deps(), caseText(c, "text"),
			caseText(c, "encoding")))

	case "safe_text":
		return goldenRow(&calls, ui.SafeText(world.deps(), caseText(c, "text"),
			caseText(c, "encoding")))

	case "safe_print":
		objects := golden.Arr(c, "objects")
		err := ui.SafePrint(world.deps(), world.stdout(), objects...)
		return resultRow(&calls, nil, err)

	case "make_console":
		safe := ui.MakeConsole(world.deps(), console)
		return resultRow(&calls, nil, safe.Print(caseText(c, "text")))

	case "console_print":
		safe := ui.MakeConsole(world.deps(), console)
		return resultRow(&calls, nil, safe.Print(golden.Arr(c, "objects")...))

	case "console_print_json":
		safe := ui.MakeConsole(world.deps(), console)
		return resultRow(&calls, nil, safe.PrintJSON(caseText(c, "json")))

	case "console_print_panel":
		safe := ui.MakeConsole(world.deps(), console)
		return resultRow(&calls, nil, safe.Print(panelOf(c)))

	case "renderer":
		renderers := ui.MakeRenderers(ui.MakeConsole(world.deps(), console))
		kind := golden.Str(c, "event_type")
		render, ok := renderers[kind]
		if !ok {
			t.Fatalf("未知事件类型：%s（参考实现的 make_renderers 里没有它）", kind)
		}
		return resultRow(&calls, nil, render(eventOf(c)))

	case "render_report":
		return resultRow(&calls, nil, ui.RenderReport(ui.MakeConsole(world.deps(), console),
			reportOf(c)))

	case "verdict_title":
		title, ok := ui.VerdictTitle(caseText(c, "summary"))
		if !ok {
			return goldenRow(&calls, nil)
		}
		return goldenRow(&calls, title)

	case "usage_text":
		text, err := ui.UsageText(golden.Obj(golden.Value(c, "usage")))
		return resultRow(&calls, text, err)

	case "replay_transcript":
		shown, err := ui.ReplayTranscript(world.deps(), ui.MakeConsole(world.deps(), console),
			caseText(c, "session_dir"), golden.Bool(c, "fast"))
		return resultRow(&calls, shown, err)

	case "interactive_approver":
		allowed, err := ui.InteractiveApprover(world.deps(), ui.MakeConsole(world.deps(), console),
			world.ask)(approvalOf(c))
		return resultRow(&calls, allowed, err)

	case "yes_approver":
		allowed, err := ui.YesApprover(ui.MakeConsole(world.deps(), console))(approvalOf(c))
		return resultRow(&calls, allowed, err)

	case "diff_block":
		return goldenRow(&calls, ui.DiffBlock(caseText(c, "diff")))

	case "budget_line":
		return goldenRow(&calls, ui.BudgetLine(golden.Obj(golden.Value(c, "info"))))

	case "interactive_budget":
		choice, err := ui.InteractiveBudget(ui.MakeConsole(world.deps(), console),
			golden.Obj(golden.Value(c, "info")))
		return resultRow(&calls, choice, err)

	case "yes_budget":
		choice, err := ui.YesBudget(ui.MakeConsole(world.deps(), console),
			golden.Obj(golden.Value(c, "info")))
		return resultRow(&calls, choice, err)

	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil
	}
}

// goldenRow 是每一条用例的形状：`{"result": …, "calls": […]}`（与 regen 侧同款）。
func goldenRow(calls *[]any, result any) any {
	return pyjson.NewObjectFrom(
		pyjson.F("result", result),
		pyjson.F("calls", *calls))
}

// resultRow 把 `(结果, error)` 折成一行：error 非 nil ⇒ `{"error": "<EXC>"}`（与参考实现的
// 异常分支同一形状 —— 金标冻的是"这一条会**响亮报错**"，不是异常正文）。
func resultRow(calls *[]any, result any, err error) any {
	if err != nil {
		return goldenRow(calls, pyjson.NewObjectFrom(pyjson.F("error", "<EXC>")))
	}
	return goldenRow(calls, result)
}

// record 是 `calls` 记账宏：一条调用 = `{op: 参数}`（一个参数）或 `{op: [参数, …]}`（多个）。
func record(calls *[]any, op string, payload ...any) {
	switch len(payload) {
	case 0:
		*calls = append(*calls, pyjson.NewObjectFrom(pyjson.F(op, true)))
	case 1:
		*calls = append(*calls, pyjson.NewObjectFrom(pyjson.F(op, payload[0])))
	default:
		*calls = append(*calls, pyjson.NewObjectFrom(pyjson.F(op, payload)))
	}
}

// ── 注入面（与 regen.py 的假件一一对应）──────────────────────────────────────

// codecTable 是用例声明的"这台机器上这些编码能表示哪些非 ASCII 字符"。
type codecTable map[string]string

func loadCodecs(cases *pyjson.Object) codecTable {
	out := codecTable{}
	table := golden.Obj(golden.Value(cases, "codecs"))
	if table == nil {
		return out
	}
	for _, field := range table.Fields() {
		if text, ok := field.Value.(string); ok {
			out[field.Key] = text
		}
	}
	return out
}

// canEncode 复刻 regen 的 `_table_can_encode`：**名字不认识 ⇒ false**（连 ASCII 也 false，
// 那是 CPython 的 LookupError 档）。
func (t codecTable) canEncode(text string, encoding string) bool {
	allowed, known := t[encoding]
	if !known {
		return false
	}
	for _, r := range text {
		if r < 128 {
			continue
		}
		if !strings.ContainsRune(allowed, r) {
			return false
		}
	}
	return true
}

type fakeWorld struct {
	c          *pyjson.Object
	codecs     codecTable
	calls      *[]any
	answers    []string
	answerAt   int
	out        *strings.Builder
	markupFail bool
	printFail  string
	inner      *fakeConsole
}

func newFakeWorld(c *pyjson.Object, codecs codecTable, calls *[]any) *fakeWorld {
	answers := []string{}
	for _, item := range golden.Arr(c, "answers") {
		if text, ok := item.(string); ok {
			answers = append(answers, text)
		}
	}
	return &fakeWorld{
		c: c, codecs: codecs, calls: calls, answers: answers,
		out:        &strings.Builder{},
		markupFail: golden.Bool(c, "markup_error"),
		printFail:  golden.Str(c, "print_error"),
	}
}

func (w *fakeWorld) deps() ui.Deps {
	return ui.Deps{
		TargetEncoding: func(stream string) string {
			// `encoding` **缺键** = 这条流没有这个属性（重定向 / 非 TTY）⇒ 参考实现那边
			// 连一次属性读都不会发生，所以**不记账**；给了 `null` = 有属性、值是 None ⇒ 记账。
			if !golden.Has(w.c, "stdout_encoding") {
				return ""
			}
			value := golden.Value(w.c, "stdout_encoding")
			record(w.calls, "stream_encoding", value)
			if text, ok := value.(string); ok {
				return text
			}
			return ""
		},
		CanEncode: func(text string, encoding string) bool {
			record(w.calls, "can_encode", text, encoding)
			return w.codecs.canEncode(text, encoding)
		},
		ReadFile: func(path string) ([]byte, error) {
			content, found := w.fileContent(path)
			if !found {
				return nil, fs.ErrNotExist // 参考侧 `Path.exists()` 为假 ⇒ 连 read_text 都不调
			}
			record(w.calls, "read_text", path)
			return []byte(content), nil
		},
		Sleep: func(seconds float64) { record(w.calls, "sleep", seconds) },
		Stdout: func() io.Writer {
			return w.stdout()
		},
	}
}

func (w *fakeWorld) fileContent(path string) (string, bool) {
	fsObj := golden.Obj(golden.Value(w.c, "fs"))
	if fsObj == nil {
		return "", false
	}
	files := golden.Obj(golden.Value(fsObj, "files"))
	if files == nil {
		return "", false
	}
	for _, field := range files.Fields() {
		if field.Key == path {
			if text, ok := field.Value.(string); ok {
				return text, true
			}
		}
	}
	return "", false
}

func (w *fakeWorld) stdout() io.Writer { return &recordingWriter{world: w} }

// recordingWriter 复刻假 stdout 的 `write`：**逐次**进 `calls`（CPython 的 print 就是
// "逐个参数写、中间写 sep、最后写 end" 多次 write）。
type recordingWriter struct{ world *fakeWorld }

func (w *recordingWriter) Write(data []byte) (int, error) {
	record(w.world.calls, "write", string(data))
	return len(data), nil
}

func (w *fakeWorld) console() *fakeConsole {
	if w.inner == nil {
		w.inner = &fakeConsole{world: w, markupFail: w.markupFail, printFail: w.printFail}
	}
	return w.inner
}

// nextAnswerRaw 复刻 regen 的 `_next_answer`：脚本用完或给 `<EOF>` ⇒ `ErrEOF`。
func (w *fakeWorld) nextAnswerRaw() (string, error) {
	if w.answerAt >= len(w.answers) {
		return "", ui.ErrEOF
	}
	answer := w.answers[w.answerAt]
	w.answerAt++
	if answer == "<EOF>" {
		return "", ui.ErrEOF
	}
	return answer, nil
}

// ask 复刻 regen 的假 `Prompt.ask`（= rich 的归一与重问口径）：
// `strip` → 空串且有默认值 ⇒ 回默认值 → 不带 choices ⇒ 回 strip 后的原串（**不小写**）
// → 带 choices ⇒ 大小写不敏感匹配、回**表里那一项**；不匹配 ⇒ 重问（本层看不见）。
//
// 注：这里用 `strings.TrimSpace`（Python 的 `str.strip()` 还认几个额外空白码点）——
// 金标里的答案全是 ASCII，两侧一致。
func (w *fakeWorld) ask(prompt string, choices []string, def string) (string, error) {
	var choicesValue any
	if len(choices) > 0 {
		items := make([]any, 0, len(choices))
		for _, choice := range choices {
			items = append(items, choice)
		}
		choicesValue = items
	}
	var defaultValue any
	if def != "" {
		defaultValue = def
	}
	record(w.calls, "ask", pyjson.NewObjectFrom(
		pyjson.F("prompt", prompt),
		pyjson.F("choices", choicesValue),
		pyjson.F("default", defaultValue)))
	for {
		value, err := w.nextAnswerRaw()
		if err != nil {
			return "", err
		}
		value = strings.TrimSpace(value)
		if value == "" && def != "" {
			return def, nil
		}
		if len(choices) == 0 {
			return value, nil
		}
		lowered := strings.ToLower(value)
		for _, choice := range choices {
			if lowered == strings.ToLower(choice) {
				return choice, nil
			}
		}
		record(w.calls, "invalid_choice", value)
	}
}

// fakeConsole 是宿主 Console 的假件（`Printer` 的五个方法）。
type fakeConsole struct {
	world      *fakeWorld
	markupFail bool
	printFail  string
}

func (c *fakeConsole) maybeFail() error {
	if c.printFail != "" {
		message := c.printFail
		c.printFail = ""
		return errors.New(message)
	}
	if c.markupFail {
		c.markupFail = false
		return ui.ErrMarkup
	}
	return nil
}

func (c *fakeConsole) Print(markup string) error {
	if err := c.maybeFail(); err != nil {
		return err
	}
	record(c.world.calls, "print", markup)
	return nil
}

func (c *fakeConsole) PrintNoMarkup(text string) error {
	if err := c.maybeFail(); err != nil {
		return err
	}
	record(c.world.calls, "print_no_markup", text)
	return nil
}

func (c *fakeConsole) PrintPanel(panel ui.Panel) error {
	if err := c.maybeFail(); err != nil {
		return err
	}
	var title, border any
	if panel.Title != "" {
		title = panel.Title
	}
	if panel.BorderStyle != "" {
		border = panel.BorderStyle
	}
	record(c.world.calls, "panel", pyjson.NewObjectFrom(
		pyjson.F("body", panel.Body),
		pyjson.F("title", title),
		pyjson.F("border_style", border)))
	return nil
}

func (c *fakeConsole) PrintJSON(data string) error {
	if err := c.maybeFail(); err != nil {
		return err
	}
	record(c.world.calls, "print_json", data)
	return nil
}

func (c *fakeConsole) Input(prompt string) (string, error) {
	record(c.world.calls, "input", prompt)
	return c.world.nextAnswerRaw()
}

// ── 用例字段 → 入参 ─────────────────────────────────────────────────────────

func panelOf(c *pyjson.Object) ui.Panel {
	spec := golden.Obj(golden.Value(c, "panel"))
	if spec == nil {
		return ui.Panel{}
	}
	return ui.Panel{
		Body:        caseText(spec, "body"),
		Title:       caseText(spec, "title"),
		BorderStyle: caseText(spec, "border_style"),
	}
}

func eventOf(c *pyjson.Object) events.Event {
	return events.NewEvent(golden.Str(c, "event_type"), golden.Obj(golden.Value(c, "payload")))
}

func reportOf(c *pyjson.Object) agent.Report {
	spec := golden.Obj(golden.Value(c, "report"))
	if spec == nil {
		spec = pyjson.NewObject()
	}
	return agent.Report{
		SessionID:  golden.Str(spec, "session_id"),
		FinalState: agent.State(golden.Str(spec, "final_state")),
		Summary:    caseText(spec, "summary"),
		Iterations: int(golden.Int(spec, "iterations")),
		ToolCalls:  golden.StrList(spec, "tool_calls"),
		Usage:      golden.Obj(golden.Value(spec, "usage")),
	}
}

func approvalOf(c *pyjson.Object) tools.ApprovalRequest {
	spec := golden.Obj(golden.Value(c, "request"))
	if spec == nil {
		spec = pyjson.NewObject()
	}
	return tools.ApprovalRequest{
		Kind:        golden.Str(spec, "kind"),
		Tier:        int(golden.Int(spec, "tier")),
		Danger:      golden.Bool(spec, "danger"),
		Description: caseText(spec, "description"),
		Command:     caseText(spec, "command"),
		Diff:        caseText(spec, "diff"),
		PlanSteps:   golden.StrList(spec, "plan_steps"),
	}
}
