package agent

import (
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// msg 建一条对话消息（`{"role": …, "content": …}`）。
func msg(role string, content string) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("role", role),
		pyjson.F("content", content),
	)
}

// appendMsg 就是 `messages.append(x)`（Go 的切片要经指针才能"原地"长）。
func appendMsg(msgs *[]any, items ...any) {
	*msgs = append(*msgs, items...)
}

func appendFields(target *pyjson.Object, source *pyjson.Object) {
	if target == nil || source == nil {
		return
	}
	for _, field := range source.Fields() {
		target.Set(field.Key, field.Value)
	}
}

func messageContent(item any) string {
	obj, ok := item.(*pyjson.Object)
	if !ok {
		return ""
	}
	value, ok := obj.Get("content")
	if !ok || isFalsy(value) {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return pyStr(value)
}

func messageRole(item any) string {
	obj, ok := item.(*pyjson.Object)
	if !ok {
		return ""
	}
	value, _ := obj.Get("role")
	text, _ := value.(string)
	return text
}

func messagesTotal(items []any) int {
	total := 0
	for _, item := range items {
		total += len([]rune(messageContent(item)))
	}
	return total
}

func (a *Agent) MaybeCompress(messages []any, iteration int) []any {
	total := messagesTotal(messages)
	if total <= a.maxContextChars {
		return messages
	}
	if a.compressed && total <= a.lastCompressTotal*2 {
		return messages
	}
	cut := -1
	for i := len(messages) - 1; i > 0; i-- {
		if messageRole(messages[i]) == "user" {
			cut = i
			break
		}
	}
	if cut < 2 || len(messages)-cut < 2 {
		return messages // 无安全剪切点 / 保留段过短：不压缩
	}

	tail := append([]any{}, messages[cut:]...)
	if len(tail) > a.contextKeep {
		keepFrom := len(tail) - a.contextKeep
		for j := keepFrom; j < len(tail); j++ {
			role := messageRole(tail[j])
			if role == "user" || role == "assistant" {
				keepFrom = j
				break
			}
		}
		tail = append([]any{}, tail[keepFrom:]...)
	}
	toolCount := 0
	for _, item := range messages[:cut] {
		if messageRole(item) == "tool" {
			toolCount++
		}
	}
	digestText := "（系统）较早的对话已压缩：此前共 " + itoa(len(messages[:cut])) +
		" 条消息（约 " + itoa(toolCount) + " 次工具调用）不再逐条保留。关键信息：\n"
	if a.firstFailureOutput != "" {
		digestText += "- 首个失败命令输出（节选）: " + pytext.TruncateRunes(a.firstFailureOutput, 500) + "\n"
	}
	digestText += "- 若需回溯历史细节，可查看会话 transcripts/report。"
	digest := msg("user", digestText)

	newMessages := []any{}
	if len(messages) > 1 {
		newMessages = append(newMessages, messages[0], messages[1])
	} else {
		newMessages = append(newMessages, messages[0])
	}
	newMessages = append(newMessages, digest)
	newMessages = append(newMessages, tail...)

	if !MessagesValid(newMessages) {
		a.compressed = true
		a.lastCompressTotal = total
		return messages
	}
	a.compressed = true
	a.lastCompressTotal = messagesTotal(newMessages)
	a.deps.Emit("state_warning", pyjson.NewObjectFrom(pyjson.F("message",
		"对话过长（"+itoa(total)+" 字符），已压缩较早轮次，保留最后 "+itoa(len(tail))+
			" 条消息（第 "+itoa(iteration)+" 次工具调用）")))
	return newMessages
}

func orderToolResultsFirst(messages []any, base int) []any {
	if base < 0 || base >= len(messages) || len(messages)-base < 2 {
		return messages
	}
	tail := messages[base:]
	tools := make([]any, 0, len(tail))
	others := make([]any, 0, len(tail))
	for _, item := range tail {
		if messageRole(item) == "tool" {
			tools = append(tools, item)
			continue
		}
		others = append(others, item)
	}
	if len(tools) == 0 || len(others) == 0 {
		return messages // 全是 tool / 全是其它：本来就不需要分区
	}
	leading := 0
	for leading < len(tail) && messageRole(tail[leading]) == "tool" {
		leading++
	}
	if leading == len(tools) {
		return messages
	}
	out := make([]any, 0, len(messages))
	out = append(out, messages[:base]...)
	out = append(out, tools...)
	out = append(out, others...)
	return out
}

func RepairToolPairing(messages []any) ([]any, string, bool) {
	if MessagesValid(messages) {
		return messages, "", false
	}

	repaired := make([]any, 0, len(messages))
	reordered, dropped, stripped := 0, 0, 0
	for index := 0; index < len(messages); index++ {
		item := messages[index]
		role := messageRole(item)

		if role == "tool" {
			dropped++
			continue
		}
		obj, ok := item.(*pyjson.Object)
		expected := 0
		if role == "assistant" && ok {
			if value, present := obj.Get("tool_calls"); present && !isFalsy(value) {
				expected = toolCallCount(value)
			}
		}
		if expected == 0 {
			repaired = append(repaired, item)
			continue
		}
		tools := make([]any, 0, expected)
		pending := make([]any, 0, 2)
		next := index + 1
		for ; next < len(messages) && len(tools) < expected; next++ {
			candidate := messages[next]
			if messageRole(candidate) == "tool" {
				tools = append(tools, candidate)
				continue
			}
			pending = append(pending, candidate)
		}
		index = next - 1
		if len(pending) > 0 {
			reordered++
		}
		if len(tools) < expected {
			repaired = append(repaired, withoutToolCalls(item))
			pending = append(pending, tools...) // 摘掉调用之后，这些 tool 响应成了孤立的
			dropped += len(pending)
			stripped++
			continue
		}
		repaired = append(repaired, item)
		repaired = append(repaired, tools...)
		repaired = append(repaired, pending...)
	}
	note := ""
	notes := make([]string, 0, 3)
	if reordered > 0 {
		notes = append(notes, "把 "+itoa(reordered)+" 条插在工具调用中间的提示挪到了结果之后")
	}
	if dropped > 0 {
		notes = append(notes, "丢掉了 "+itoa(dropped)+" 条无归属的工具结果")
	}
	if stripped > 0 {
		notes = append(notes, "摘掉了 "+itoa(stripped)+" 条回音不全的工具调用")
	}
	if len(notes) > 0 {
		note = "（系统）消息顺序自检修复：" + strings.Join(notes, "；") +
			" —— 否则服务端会回 HTTP 400（tool_calls 后必须紧跟 tool 消息）。"
	}
	return repaired, note, true
}

func withoutToolCalls(item any) any {
	obj, ok := item.(*pyjson.Object)
	if !ok {
		return item
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		if field.Key == "tool_calls" {
			continue
		}
		out.Set(field.Key, field.Value)
	}
	return out
}

func MessagesValid(messages []any) bool {
	expectTool := 0
	for _, item := range messages {
		role := messageRole(item)
		if expectTool > 0 {
			if role != "tool" {
				return false
			}
			expectTool--
			continue
		}
		if role == "tool" {
			return false // 孤立 tool
		}
		if role == "assistant" {
			if obj, ok := item.(*pyjson.Object); ok {
				if value, present := obj.Get("tool_calls"); present && !isFalsy(value) {
					expectTool = toolCallCount(value)
				}
			}
		}
	}
	return expectTool == 0
}

func toolCallCount(value any) int {
	if calls, ok := value.([]any); ok {
		return len(calls)
	}
	return 1
}

func indexOfNewline(text string) int { return strings.Index(text, "\n") }
