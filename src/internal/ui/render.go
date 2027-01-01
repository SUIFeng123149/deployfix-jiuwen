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

const (
	toolTailLimit     = 220 // `tool_call` 的 output_tail
	logLineLimit      = 500 // `log_line` 的 line
	replayLLMLimit    = 100 // 回放里 LLM 正文 / 工具实参
	replayToolLimit   = 120 // 回放里工具输出尾巴
	replaySleepSecond = 0.15
)

var markupEscapeRe = regexp.MustCompile(`(\\*)(\[[a-z#/@][^[]*?\])`)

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

func orEmpty(value any) any {
	if !pyTruthy(value) {
		return ""
	}
	return value
}

func orZero(value any) any {
	if !pyTruthy(value) {
		return 0
	}
	return value
}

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
				return nil
			}
			return console.Print("      [dim]┃ " + line + "[/dim]")
		},
	}
}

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

func ReplayTranscript(deps Deps, console *SafeConsole, sessionDir string,
	fast bool) (int, error) {
	path := agent.TranscriptPath(sessionDir)
	data, err := deps.ReadFile(path)
	items := []*pyjson.Object{}
	if err == nil {
		text := string([]rune(string(data)))
		for _, line := range pytext.SplitLines(text) {
			if pyTrimSpace(line) == "" {
				continue
			}
			value, decodeErr := pyjson.Decode([]byte(line))
			if decodeErr != nil {
				continue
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

func replayOne(deps Deps, console *SafeConsole, record *pyjson.Object, fast bool) error {
	if err := renderReplayRecord(console, record); err != nil {
		return err
	}
	if !fast {
		deps.Sleep(replaySleepSecond)
	}
	return nil
}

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

func pyGetWithDefault(obj *pyjson.Object, key string, fallback any) any {
	if obj == nil {
		return fallback
	}
	if value, ok := obj.Get(key); ok {
		return value
	}
	return fallback
}

func orEmptyList(value any) any {
	if !pyTruthy(value) {
		return []any{}
	}
	return value
}

func pyListOf(value any) ([]any, error) {
	if items, ok := value.([]any); ok {
		return items, nil
	}
	return nil, errNotAnObject(pyStr(value))
}

func errNotAnInteger(key string) error {
	return errUI("usage 里的 " + key + " 不是整数（参考实现在这里抛 ValueError）")
}

func errNotAnObject(text string) error {
	return errUI("回放记录的 tool_calls / 行内容不是对象（参考实现在这里抛 AttributeError）：" + pySliceHead(text, 80))
}

func errUI(message string) error { return &uiError{message: message} }

type uiError struct{ message string }

func (e *uiError) Error() string { return "internal/ui：" + e.message }
