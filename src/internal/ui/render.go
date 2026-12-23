package ui

import (
	"os"
	"regexp"
	"strconv"
	"strings"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/events"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// ── `render.py`（诊断过程与报告的渲染）───────────────────────────────────────
//
// **渲染层是"人看的界面"，不是证据** —— 界面出问题绝不能吃掉证据或终止排障。
// 两条真机教训（v0.46.0）在代码里各有落点：
//
//  1. **一切来自工具输出 / 日志 / 模型文本的内容都必须 escape**（`EscapeMarkup`）——
//     日志里 `Circular view path [/templates/...]` 这种片段会被 Rich 当成闭合标签；
//  2. 打印失败要**降级为纯文本重试**（`SafeConsole.Print` 里那一次重试）。
//
// 截断**按码点**（Python 的 `text[-220:]` / `[:100]`）：`go-lessons` 里"按字节切"会把
// 一个汉字劈成半个，用户看到的就是乱码（金标有 CJK 边界用例，反证 ② 打的就是这一处）。

// 截断宽度（参考实现里的裸字面量；**顺序是契约**：先截断、再 escape）。
const (
	toolTailLimit     = 220 // `tool_call` 的 output_tail
	logLineLimit      = 500 // `log_line` 的 line
	replayLLMLimit    = 100 // 回放里 LLM 正文 / 工具实参
	replayToolLimit   = 120 // 回放里工具输出尾巴
	replaySleepSecond = 0.15
)

// markupEscapeRe 复刻 `rich.markup.escape` 的默认正则 `RE_TAGS`：
// **前导反斜杠 + 一个"像标签"的方括号段**（`[` 后面必须紧跟 `[a-z#/@]` 之一，且段内不含 `[`）。
// 所以 `[PLAN]`（大写）**不**被转义、`[bad]` 被转义 —— 这一格最容易写成"给每个 `[` 加反斜杠"。
var markupEscapeRe = regexp.MustCompile(`(\\*)(\[[a-z#/@][^[]*?\])`)

// EscapeMarkup 复刻 `rich.markup.escape`（rich 15.0.0 的**逐字节**口径）。
//
// 三条判据（都是从真 rich 量出来的，量法见 `_scratch/round_p4_8/_probe_escape.sh`）：
//
//  1. 只转义**像标签**的方括号段：`[` 后必须紧跟 `[a-z#/@]`，段内不许再出现 `[`
//     （`'[PLAN]'` → 原样、`'[bad]'` → `'\\[bad]'`、`'[1]'` / `'[!]'` / `'[Red]'` 原样）；
//  2. 已有的前导反斜杠**翻倍**（`'\\[bold]'` → `'\\\\\\[bold]'`）—— 不是幂等；
//  3. 收尾：结果若以**奇数个**反斜杠结尾，再补一个（`'…\\'` → `'…\\\\'`）。
//
// `internal/cli/rich.go` 只有反方向的 `StripMarkup`，而依赖方向是 cli → ui
// ⇒ 这一条留在本包，由金标逐字节冻住（它与"截断"的**次序**也是判据：先截断、再 escape）。
func EscapeMarkup(markup string) string {
	out := markupEscapeRe.ReplaceAllStringFunc(markup, func(match string) string {
		index := strings.Index(match, "[")
		backslashes := match[:index]
		return backslashes + backslashes + `\` + match[index:]
	})
	if strings.HasSuffix(out, `\`) && !strings.HasSuffix(out, `\\`) {
		return out + `\`
	}
	return out
}

// pySliceTail 是 Python 的 `text[-limit:]`（**按码点**，不是按字节）。
func pySliceTail(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[len(runes)-limit:])
}

// pySliceHead 是 Python 的 `text[:limit]`（**按码点**）。
func pySliceHead(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// orEmpty 复刻 `value or ""`（None / 0 / "" / 空容器都折成空串）。
func orEmpty(value any) any {
	if !pyTruthy(value) {
		return ""
	}
	return value
}

// orZero 复刻 `value or 0`。
func orZero(value any) any {
	if !pyTruthy(value) {
		return 0
	}
	return value
}

// MakeRenderers 对应 `render.make_renderers(console)`：事件类型 → 渲染函数。
//
// 返回 `error` 而不是像参考实现那样让它抛：`events.Subscriber` 是 `func(Event)`，
// **没有 error 通道** ⇒ 由接线方决定怎么把失败变成响亮的（见 `docs_section.md` 的接线点表；
// 参考实现是"订阅者抛错向上传播"，所以**绝不许**在这里静默吞掉）。
func MakeRenderers(console *SafeConsole) map[string]func(events.Event) error {
	return map[string]func(events.Event) error{
		"state_changed": func(event events.Event) error {
			return console.Print("[dim]状态 →[/dim] " + pyStr(pyGet(event.Payload, "state")))
		},
		"state_warning": func(event events.Event) error {
			message := EscapeMarkup(pyStr(orEmpty(pyGet(event.Payload, "message"))))
			return console.Print("[yellow]状态机告警: " + message + "[/yellow]")
		},
		"tool_call": func(event events.Event) error {
			name := pyStr(pyGet(event.Payload, "name"))
			ok := pyTruthy(pyGet(event.Payload, "ok"))
			tail := EscapeMarkup(pySliceTail(
				strings.ReplaceAll(pyStr(orEmpty(pyGet(event.Payload, "output_tail"))), "\n", " ⏎ "),
				toolTailLimit))
			marker := "[red]✗[/red]"
			if ok {
				marker = "[green]✓[/green]"
			}
			return console.Print("  " + marker + " [bold]" + name + "[/bold] " + tail)
		},
		"verify_result": func(event events.Event) error {
			if pyTruthy(pyGet(event.Payload, "ok")) {
				return console.Print("  [green]✓ 验证通过[/green]")
			}
			return console.Print("  [red]✗ 验证未通过[/red]")
		},
		"case_harvested": func(event events.Event) error {
			return console.Print("  [dim]📦 已沉淀案例 " + pyStr(pyGet(event.Payload, "case_id")) +
				"（签名 " + pyStr(pyGet(event.Payload, "sig_hash")) + "）[/dim]")
		},
		"log_line": func(event events.Event) error {
			line := EscapeMarkup(pySliceTail(pyStr(orEmpty(pyGet(event.Payload, "line"))), logLineLimit))
			if pyTrimSpace(line) == "" {
				return nil // 空行 / 纯空白：一个字都不打（参考实现 `if line.strip()`）
			}
			return console.Print("      [dim]┃ " + line + "[/dim]")
		},
	}
}

// RenderReport 对应 `render.render_report(console, report)`。
//
// 两条分支的**正文逐字**是契约（金标 `render_cases` 的面板记录就是它）：
// 终态 `HARVEST` → "修复完成并验证通过"（绿框），否则 → `verdict_title(...)` 或默认标题（黄框）。
func RenderReport(console *SafeConsole, report agent.Report) error {
	summary := EscapeMarkup(pyStr(report.Summary)) // 模型输出可能含 `[/xxx]` 片段
	if report.FinalState == agent.StateHarvest {
		usage, err := UsageText(report.Usage)
		if err != nil {
			return err
		}
		return console.Print(Panel{
			Body: summary + "\n\n" +
				"工具调用: " + strconv.Itoa(len(report.ToolCalls)) + " 次 | 迭代: " +
				strconv.Itoa(report.Iterations) + " | 会话: " + report.SessionID + "\n" +
				"tokens: " + usage + "\n" +
				"会话审计见 ~/.deployfix/sessions/" + report.SessionID + "/；修复案例已自动沉淀" +
				"（deployfix kb case 查看，kb review/vote 人工管理）。",
			Title:       "✅ 修复完成并验证通过",
			BorderStyle: "green",
		})
	}
	usage, err := UsageText(report.Usage)
	if err != nil {
		return err
	}
	title := "⚠ 需要人工介入"
	if found, ok := VerdictTitle(report.Summary); ok {
		title = found
	}
	return console.Print(Panel{
		Body: summary + "\n\n" +
			"会话: " + report.SessionID + "（状态 " + string(report.FinalState) + "）| tokens: " + usage + "\n" +
			"可运行 deployfix resume <会话ID> 续诊，或 deployfix status 查看会话。",
		Title:       title,
		BorderStyle: "yellow",
	})
}

// VerdictTitle 对应 `render.verdict_title(summary)`：从会话摘要提取判定标题。
//
// 返回 `(标题, true)`；识别不出 → `("", false)`（= 参考实现的 `None`，沿用默认标题）。
// 四选一标签**先命中先赢**，全没命中才看 `mark_stuck` 的同义表达。
func VerdictTitle(summary string) (string, bool) {
	if summary == "" {
		return "", false
	}
	for _, item := range VerdictTitles {
		if strings.Contains(summary, item.Tag) {
			return item.Title, true
		}
	}
	for _, word := range UnreproKeywords {
		if strings.Contains(summary, word) {
			return VerdictTitles[1].Title, true
		}
	}
	return "", false
}

// UsageText 对应 `render._usage_text(usage)`：`prompt_tokens + completion_tokens` 的展示。
//
// 三档：没有用量 → `—`；≥1000 → `1.5k`（**一位小数，Python 的 `f"{x:.1f}"`**，Go 的
// `FormatFloat(f,'f',1,64)` 在**银行家进位**上与它逐字节一致 —— 实测 1.25→`1.2`、
// 1.75→`1.8`、12.35→`12.3`）；否则 → 原样十进制。
//
// `int(value or 0)` 那一档是判据（`None` / `""` / `False` / `0` 都当 0；字符串数字要能转）。
// 转不动 → 回 error（参考实现抛 `ValueError` ⇒ 金标里是 `<EXC>`）。
func UsageText(usage *pyjson.Object) (string, error) {
	prompt, ok := pyIntOr(orZero(pyGet(usage, "prompt_tokens")), 0)
	if !ok {
		return "", errNotAnInteger("prompt_tokens")
	}
	completion, ok := pyIntOr(orZero(pyGet(usage, "completion_tokens")), 0)
	if !ok {
		return "", errNotAnInteger("completion_tokens")
	}
	total := prompt + completion
	if total == 0 {
		return "—", nil
	}
	if total >= 1000 {
		return strconv.FormatFloat(float64(total)/1000, 'f', 1, 64) + "k", nil
	}
	return strconv.Itoa(total), nil
}

// ReplayTranscript 对应 `render.replay_transcript(console, session_dir, fast=False)`：
// 按 `transcript.jsonl` 的时间序重演诊断轨迹（与 Web 回放**同源**）。
//
//   - 文件不存在 / 没有一条合法记录 → 打"无回放轨迹"、回 0；
//   - `fast=false` 时每条之间 `deps.Sleep(0.15)`（默认；`fast=true` 一次都不睡）；
//   - 返回值 = 回放了几条（参考实现里它也回 `shown`）。
//
// **行的解析**走 `pytext.SplitLines`（= Python `str.splitlines()`，分隔符集合比 Go 宽）；
// 坏行 `continue`；**合法 JSON 但不是对象** ⇒ 参考实现在 `rec.get` 上抛 `AttributeError`
// ⇒ Go 侧如实回 error（金标 `transcript_non_dict_line` 钉这一条）。
func ReplayTranscript(deps Deps, console *SafeConsole, sessionDir string,
	fast bool) (int, error) {
	// 路径拼接**只有一处**（`agent.TranscriptPath` = `Path(session_dir) / "transcript.jsonl"`
	// 的**宿主语义**；换成 `pytext.PosixPathJoin` 会在 Windows 上分叉成 `/`）。
	// 同一个函数也是 `replay` 命令存在性预检读的那一份 —— 两处永远不会指向不同文件。
	path := agent.TranscriptPath(sessionDir)
	data, err := deps.ReadFile(path)
	items := []*pyjson.Object{}
	if err == nil {
		text := string([]rune(string(data))) // `errors="replace"` 的等价物（坏字节 → U+FFFD）
		for _, line := range pytext.SplitLines(text) {
			if pyTrimSpace(line) == "" {
				continue
			}
			value, decodeErr := pyjson.Decode([]byte(line))
			if decodeErr != nil {
				continue // `json.JSONDecodeError` → 跳过坏行
			}
			record, ok := value.(*pyjson.Object)
			if !ok {
				return 0, errNotAnObject(line)
			}
			items = append(items, record)
		}
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	if len(items) == 0 {
		return 0, console.Print("[yellow]无回放轨迹（会话没有 transcript.jsonl）[/yellow]")
	}

	shown := 0
	for _, record := range items {
		if err := replayOne(deps, console, record, fast); err != nil {
			return shown, err
		}
		shown++
	}
	return shown, console.Print("[dim]── 共 " + strconv.Itoa(shown) + " 条记录回放完毕 ──[/dim]")
}

// replayOne 渲染一条回放记录，**再**按节奏睡一觉（参考实现的次序：渲染 → `shown += 1` → sleep）。
//
// ⚠ 那一觉**不能**写在 `switch` 的分支里（早 return 会把它吃掉）—— 真机金标第一版就是这么红的。
func replayOne(deps Deps, console *SafeConsole, record *pyjson.Object, fast bool) error {
	if err := renderReplayRecord(console, record); err != nil {
		return err
	}
	if !fast {
		deps.Sleep(replaySleepSecond)
	}
	return nil
}

// renderReplayRecord 按 `kind` 渲染一条记录（未识别的 `kind` **什么都不打**）。
func renderReplayRecord(console *SafeConsole, record *pyjson.Object) error {
	switch pyGet(record, "kind") {
	case "run_start":
		return console.Print("[dim]── 会话 " +
			pyStr(pyGetWithDefault(record, "session_id", "?")) + " · 项目 " +
			pyStr(pyGetWithDefault(record, "project", "?")) + " ──[/dim]")
	case "llm":
		content := EscapeMarkup(pySliceHead(strings.ReplaceAll(
			pyStr(orEmpty(pyGet(record, "content"))), "\n", " "), replayLLMLimit))
		if content == "" {
			content = "（纯文本）"
		}
		if err := console.Print("[cyan]LLM[/cyan] " + content); err != nil {
			return err
		}
		calls, callErr := pyListOf(orEmptyList(pyGet(record, "tool_calls")))
		if callErr != nil {
			return callErr
		}
		for _, raw := range calls {
			call, ok := raw.(*pyjson.Object)
			if !ok {
				continue
			}
			value := pyGet(call, "args") // `tc.get("args") or tc.get("arguments") or ""`
			if !pyTruthy(value) {
				value = pyGet(call, "arguments")
			}
			argument := pyStr(orEmpty(value))
			if err := console.Print("      [yellow]→ " + pyStr(pyGet(call, "name")) + "[/yellow] " +
				EscapeMarkup(pySliceHead(argument, replayLLMLimit))); err != nil {
				return err
			}
		}
	case "tool":
		mark := "[red]✗[/red]"
		if pyTruthy(pyGet(record, "ok")) {
			mark = "[green]✓[/green]"
		}
		tail := EscapeMarkup(pySliceTail(strings.ReplaceAll(
			pyStr(orEmpty(pyGet(record, "output_tail"))), "\n", " ⏎ "), replayToolLimit))
		return console.Print("  " + mark + " [default]" + pyStr(pyGet(record, "name")) +
			"[/default] " + tail)
	}
	return nil
}

// pyGetWithDefault 复刻 `dict.get(key, default)`：**只有键不存在时才用默认值**
// （键存在但值是 `None` ⇒ 打出 `None` —— 这一格最容易写成"空值也用默认值"）。
func pyGetWithDefault(obj *pyjson.Object, key string, fallback any) any {
	if obj == nil {
		return fallback
	}
	if value, ok := obj.Get(key); ok {
		return value
	}
	return fallback
}

// orEmptyList 复刻 `x or []`（None / 0 / "" / 空表 → 空表）。
func orEmptyList(value any) any {
	if !pyTruthy(value) {
		return []any{}
	}
	return value
}

// pyListOf 复刻"迭代 `x or []`"这一档：真 `list` → 原表；
// **其它（dict / 字符串 / 数字）在参考实现里会抛**（`tc.get` 的 `AttributeError`、
// 或 `for` 本身的 `TypeError`）⇒ Go 侧如实回 error，**不静默当成空表**
// （静默 = "看起来回放完了"，而参考实现是崩在那儿）。
func pyListOf(value any) ([]any, error) {
	if items, ok := value.([]any); ok {
		return items, nil
	}
	return nil, errNotAnObject(pyStr(value))
}

// ── 三个"参考实现会抛"的小错 ────────────────────────────────────────────────

func errNotAnInteger(key string) error {
	return errUI("usage 里的 " + key + " 不是整数（参考实现在这里抛 ValueError）")
}

func errNotAnObject(text string) error {
	return errUI("回放记录的 tool_calls / 行内容不是对象（参考实现在这里抛 AttributeError）：" + pySliceHead(text, 80))
}

func errUI(message string) error { return &uiError{message: message} }

// uiError 是本层"参考实现会抛"的那些错误的统一形状（金标里一律掩码成 `<EXC>`）。
type uiError struct{ message string }

func (e *uiError) Error() string { return "internal/ui：" + e.message }
