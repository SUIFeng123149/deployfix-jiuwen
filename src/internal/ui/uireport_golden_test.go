package ui_test

// `uireport` 金标重放（F2：`deployfix report` 的会话报告文档）。
//
// 为什么**新开一域**而不是扩已注册的 `ui` 域（教训 226 的反面用法）：`ui` 域冻的是
// `console_safe` / `render`（面板与回放）的判据，**一键三组**已经注册；`report` 这条
// 命令体（Markdown 报告 + `_tokens_text` + `_patch_diff_summary`）是**另一批判据**，
// 塞进 `ui` 只会让"注入面重叠"那类兜底问题更难量。
//
// **判据面与 regen.py 一一对应**：
//
//	`tokens_text`         ← `cli.main._tokens_text`（会话库 tokens 列的文本 → 展示文本）
//	`patch_diff_summary`  ← `cli.main._patch_diff_summary`（首三条增删行、每行 ≤80 码点）
//	`session_report`      ← **真的** `cli.main.report`（假 console / 假子进程 / 假 KB；
//	                         `session_report_real_db_argv_text` 那一条用**真的**会话库）
//
// **比对口径**：只逐条比 `result`（`{"markdown": …}` / `{"text": …}` / `{"error": "<EXC>"}`）。
// `calls` 是参考实现侧的现场证据（`SessionStore` / `subprocess.run` / `KBStore.list_cases`
// 的实参）——那些调用属于 CLI 接线层（`internal/cli`，H 轨独占），本层只做"交给 Console
// 的那段文本"。**证据不许凭空消失**：`assertUIReportEvidence` 按 `fn` 钉住该出现的调用。

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/ui"
)

// 与 cases.json 逐条对账（少一条 = 用例被静默丢掉）。
const wantUIReportCases = 35

func TestGoldenUIReport(t *testing.T) {
	cases, expected, err := golden.Load("uireport")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	rows := golden.Arr(cases, "cases")
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases 这一格")
	}
	for _, raw := range rows {
		item := uireportExpandCase(golden.Obj(raw))
		id := golden.Str(item, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		t.Run(id, func(t *testing.T) {
			assertUIReportEvidence(t, id, golden.Str(item, "fn"), golden.Bool(item, "use_real_db"),
				golden.Arr(want, "calls"), golden.Value(want, "result"))
			got := uireportRun(t, item)
			gotText := pyjson.CanonicalString(got)
			wantText := pyjson.CanonicalString(golden.Value(want, "result"))
			if gotText != wantText {
				t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
					uireportShorten(wantText, 900), uireportShorten(gotText, 900))
			}
		})
	}
}

// TestGoldenUIReportCaseCounts 条数对账**不依赖子测试的执行**（`-run` 会筛掉别的用例）。
func TestGoldenUIReportCaseCounts(t *testing.T) {
	cases, expected, err := golden.Load("uireport")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	rows := golden.Arr(cases, "cases")
	if len(rows) != wantUIReportCases {
		t.Errorf("cases.json 有 %d 条、期望 %d 条", len(rows), wantUIReportCases)
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil || bucket.Len() != len(rows) {
		t.Errorf("expected.json 的条数与 cases.json 不一致")
	}
	seen := map[string]bool{}
	for _, raw := range rows {
		id := golden.Str(golden.Obj(raw), "id")
		if seen[id] {
			t.Errorf("用例 id 重名：%s", id)
		}
		seen[id] = true
	}
}

// assertUIReportEvidence 是**可达清单不变式**（教训 224）：证据里该出现的调用一个都不能少。
//
// 两条例外（都是参考实现的**真实形状**，不是放宽）：
//   - 假会话库那一路才记得到 `store_get`（真库那一档用的是真 `SessionStore`，没有记账层）；
//   - 期望是 `<EXC>` 的用例（缺键 ⇒ `KeyError`）在**第一步就响亮退场**，
//     后面的 `print` / `subprocess.run` 本来就走不到。
func assertUIReportEvidence(t *testing.T, id string, fn string, realDB bool, calls []any,
	wantResult any) {
	t.Helper()
	has := func(op string) bool {
		for _, raw := range calls {
			if obj := golden.Obj(raw); obj != nil && golden.Has(obj, op) {
				return true
			}
		}
		return false
	}
	loud := false
	if obj := golden.Obj(wantResult); obj != nil {
		loud = golden.Has(obj, "error")
	}
	switch fn {
	case "tokens_text", "patch_diff_summary":
		if len(calls) != 0 {
			t.Errorf("%s：这两个函数是纯函数，参考侧不该有机器调用，实测 %d 条", id, len(calls))
		}
	case "session_report":
		if loud {
			if !has("store_get") && !realDB {
				t.Errorf("%s：响亮退场之前也必须先读过会话行", id)
			}
			return
		}
		if !has("print") {
			t.Errorf("%s：报告正文必须走到 console.print（否则这一条没被验过）", id)
		}
		if !has("store_get") && !realDB {
			t.Errorf("%s：report 第一步必须读会话行", id)
		}
		if !has("subprocess_run") {
			t.Errorf("%s：git diff --stat 那一步必须被跑到（哪怕是假的）", id)
		}
	}
}

// ── 逐条用例（`fn` 分派：与 regen.py 的 DISPATCH **一一对应**）────────────────

func uireportRun(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	switch fn := golden.Str(c, "fn"); fn {
	case "tokens_text":
		return pyjson.NewObjectFrom(pyjson.F("text", ui.TokensText(golden.Value(c, "raw"))))

	case "patch_diff_summary":
		return pyjson.NewObjectFrom(
			pyjson.F("text", ui.PatchDiffSummary(golden.Str(c, "diff"))))

	case "session_report":
		input := uireportInput(t, c)
		markdown, err := ui.SessionReport(input)
		if err != nil {
			return pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
		}
		return pyjson.NewObjectFrom(pyjson.F("markdown", markdown))

	default:
		t.Fatalf("未知 fn：%s（regen.py 的 DISPATCH 里没有它）", fn)
		return nil
	}
}

func uireportInput(t *testing.T, c *pyjson.Object) ui.SessionReportInput {
	t.Helper()
	sessionID := golden.Str(c, "session_id")
	if sessionID == "" {
		sessionID = "s-report-1"
	}
	input := ui.SessionReportInput{
		SessionID: sessionID,
		Record:    golden.Obj(golden.Value(c, "record")),
	}
	realDB := golden.Bool(c, "use_real_db")
	for _, raw := range golden.Arr(c, "command_rows") {
		row, _ := raw.([]any)
		if len(row) != 5 {
			t.Fatalf("command_rows 的行必须是五格 [argv, tier, approval, exit_code, ts]：%v", raw)
		}
		argv := row[0]
		if realDB {
			// 真库那一格是 **JSON 文本**（`sqlite3` 的 TEXT 原样返回）—— 复刻 `json.dumps(list)`。
			argv = uireportJSONText(t, row[0])
		}
		input.Commands = append(input.Commands, pyjson.NewObjectFrom(
			pyjson.F("argv", argv),
			pyjson.F("tier", row[1]),
			pyjson.F("approval", row[2]),
			pyjson.F("exit_code", row[3]),
			pyjson.F("ts", row[4]),
		))
	}
	for _, raw := range golden.Arr(c, "patch_rows") {
		row, _ := raw.([]any)
		if len(row) != 4 {
			t.Fatalf("patch_rows 的行必须是四格 [path, approved, diff, ts]：%v", raw)
		}
		input.Patches = append(input.Patches, pyjson.NewObjectFrom(
			pyjson.F("path", row[0]),
			pyjson.F("approved", row[1]),
			pyjson.F("diff", row[2]),
			pyjson.F("ts", row[3]),
		))
	}
	if golden.Has(c, "diff_stat") {
		spec := golden.Obj(golden.Value(c, "diff_stat"))
		if !golden.Bool(spec, "raise") && golden.Int(spec, "returncode") == 0 {
			input.DiffStat = strings.TrimSpace(golden.Str(spec, "stdout"))
		}
	}
	if golden.Has(c, "kb_case") {
		// `next((c for c in list_cases(100) if c.session_id == session_id), None)`
		// ——**只认第一条匹配的**（不匹配就等于没关联上）。
		kb := golden.Obj(golden.Value(c, "kb_case"))
		if golden.Str(kb, "session_id") == sessionID {
			input.Case = &ui.ReportCase{
				ID:        golden.Str(kb, "id"),
				Status:    golden.Str(kb, "status"),
				RootCause: golden.Str(kb, "root_cause"),
			}
		}
	}
	return input
}

// uireportJSONText 复刻 `json.dumps(list)`（默认分隔符 `, `；只服务 ASCII 实参 —— 用例里
// 只有 `["git", "status"]` 这一种，写成通用的 Python 序列化就是另一件事）。
func uireportJSONText(t *testing.T, value any) string {
	t.Helper()
	items, ok := value.([]any)
	if !ok {
		t.Fatalf("argv 必须是列表，实测 %T", value)
	}
	parts := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			t.Fatalf("argv 的元素必须是字符串，实测 %T", item)
		}
		if uireportHasNonASCII(text) {
			t.Fatalf("真库那一条只支持 ASCII argv（否则要复刻 json.dumps 的转义）：%q", text)
		}
		parts = append(parts, strconv.Quote(text))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// uireportHasNonASCII 是"这段文本里有非 ASCII 码点吗"（真库 argv 那一档的护栏）。
func uireportHasNonASCII(text string) bool {
	for _, char := range text {
		if char > 0x7e {
			return true
		}
	}
	return false
}

// ── 用例字段的展开（`repeat` 约定 + `<REAL_HOME>` 的 Go 侧对位）────────────────

func uireportExpandCase(c *pyjson.Object) *pyjson.Object {
	if c == nil {
		return pyjson.NewObject()
	}
	return uireportExpandValue(c).(*pyjson.Object)
}

func uireportExpandValue(value any) any {
	switch item := value.(type) {
	case string:
		return uireportMaskText(item)
	case *pyjson.Object:
		if text, ok := uireportRepeatText(item); ok {
			return uireportMaskText(text)
		}
		out := pyjson.NewObject()
		for _, field := range item.Fields() {
			out.Set(field.Key, uireportExpandValue(field.Value))
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, elem := range item {
			out = append(out, uireportExpandValue(elem))
		}
		return out
	default:
		return value
	}
}

func uireportMaskText(text string) string {
	out := strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>").Replace(text)
	if home := uireportRealHome(); home != "" {
		out = strings.ReplaceAll(out, home, "<HOME>")
	}
	return out
}

func uireportRealHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

func uireportRepeatText(obj *pyjson.Object) (string, bool) {
	if !golden.Has(obj, "repeat") {
		return "", false
	}
	unit := golden.Str(obj, "repeat")
	times := 0
	if value := golden.Value(obj, "times"); value != nil {
		number, ok := value.(interface{ Int64() (int64, error) })
		if !ok {
			return "", false
		}
		parsed, err := number.Int64()
		if err != nil {
			return "", false
		}
		times = int(parsed)
	}
	prefix := ""
	if golden.Has(obj, "prefix") {
		prefix = golden.Str(obj, "prefix")
	}
	suffix := ""
	if golden.Has(obj, "suffix") {
		suffix = golden.Str(obj, "suffix")
	}
	return prefix + strings.Repeat(unit, times) + suffix, true
}

func uireportShorten(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}
