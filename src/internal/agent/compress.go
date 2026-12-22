package agent

import (
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 上下文压缩（成本二期）：超过 `max_context_chars` 时裁掉较早轮次
// （保留首部 + 末尾若干条），中间替换为一条"压缩摘要"（含关键失败证据）。
//
// **顺序与取舍都进契约**：
//
//   - 剪切点选在**最后一个 user 消息**（轮边界）—— 保证保留段内
//     `assistant(tool_calls)` 与 `tool` 响应消息**配对完整**（DeepSeek/OpenAI 协议硬约束）；
//   - 保留段仍超长 → 只留最后 `context_keep` 条，并**对齐到"轮起点"**
//     （user 或 assistant），否则可能裁出孤立 tool 消息 → DeepSeek HTTP 400；
//   - 已压缩过且对话**未翻倍** → 不再重复压缩（避免每轮重建的开销）；
//   - 压缩后**自检消息协议**，不合法就放弃压缩（保留原对话 —— 避免带坏消息重试
//     导致 LLM 400 连环失败）。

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

// appendFields 把另一个保序对象的字段**追加**到目标（`{**a, **b}` 的 `a` 侧）。
func appendFields(target *pyjson.Object, source *pyjson.Object) {
	if target == nil || source == nil {
		return
	}
	for _, field := range source.Fields() {
		target.Set(field.Key, field.Value)
	}
}

// messageContent 取一条消息的 `content`（复刻 `str(m.get("content") or "")`）。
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

// messageRole 取一条消息的 `role`（缺失 / 非字符串 → `""`）。
func messageRole(item any) string {
	obj, ok := item.(*pyjson.Object)
	if !ok {
		return ""
	}
	value, _ := obj.Get("role")
	text, _ := value.(string)
	return text
}

// messagesTotal 复刻 `sum(len(str(m.get("content") or "")) for m in messages)`。
//
// `len()` 在 Python 里数的是**码位**，所以 Go 侧也按 rune 数
// （§10.4 第 61 条同族：字节长度与码位长度是两档）。
func messagesTotal(items []any) int {
	total := 0
	for _, item := range items {
		total += len([]rune(messageContent(item)))
	}
	return total
}

// MaybeCompress 复刻 `_maybe_compress`。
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

// orderToolResultsFirst v0.56.106：把一个**回合内**追加的消息做一次稳定分区 ——
// `tool` 响应整体提到其它消息（`user` 系统提醒）之前，两组各自保持原序。
//
// # 为什么是"每个回合"而不是"每个处理器"
//
// 一行 assistant 可以带**多个** tool_calls（真机：`submit_plan` + `exec_command`）。
// 处理器是逐个跑的，谁先谁后由模型决定；只要其中**任何一个**往消息里插一条
// `role=user` 的系统提醒，排在它后面的 tool 响应就会变成
// `assistant(tool_calls) → user → tool` —— 协议硬约束是"tool_calls 后面必须紧跟
// tool 消息"，服务端直接回
// `HTTP 400: An assistant message with 'tool_calls' must be followed by tool messages`。
//
// 逐处理器去修（把提醒挪到末尾）是治标：新增一个注入点就再踩一次。这里在**循环层**
// 统一收口：本回合新增的这一段里，tool 响应原序在前、其它消息原序在后。因为分区是
// **稳定**的，单 tool_call 的回合（绝大多数）本来就已经是"tool 在前"，这里**原样返回**
// （不复制、不重排 ⇒ 既有金标零影响）。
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
	// 精确判据：开头连续的 tool 条数 == tools 总数 ⇒ 已经合法，**一个字节都不动**
	// （绝大多数回合都是这个形状 ⇒ 不复制、不重排）。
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

// RepairToolPairing v0.56.106：**发送前的最后一道协议闸门**（`MessagesValid` 只判不改，
// 这里负责把不合法的序列**改成合法的**）。
//
// # 为什么必须有这一格
//
// `MessagesValid` 原先是**压缩专用**的自检（`MaybeCompress` 里那处），主循环每轮发请求前
// **从不校验**。于是任何一处把消息顺序写错，坏序列就会一路带到服务端：DeepSeek 回
// `HTTP 400: An assistant message with 'tool_calls' must be followed by tool messages`，
// 而重试分支（`agent.go` 的 `chatErr` 那一段）只 `Sleep` + `continue`、**消息数组一字不改**
// ⇒ 同一份非法历史连发 4 次、全部 400 ⇒ 会话永久卡死（真机事故 `s492ac7e53a`：
// 10+20+40+80 秒空转后转人工，用户看到的就是「LLM 暂时不可用…重试（4/4）」）。
//
// 顺序的写法已经修了（`actions.go::onToolCall`），但**"一处写错 = 整个会话不可恢复"这个
// 性质本身**不该留着：任何未来新增的消息注入点都能再踩一次。所以加这道**兜底**：
// 不合法就地修好再发，并回一句可复制的说明（`note`）让上层告警。
//
// # 修法（三档，都**保序、保内容**，不丢工具结果）
//
//	① 交错：`assistant(tool_calls) → user(系统提醒) → tool` ⇒ 把那条 user 挪到配对块**之后**
//	   （内容一个字不改，模型照旧读到；协议上合法）；
//	② 孤立 `tool`（前面没有期待它的 `assistant(tool_calls)`）⇒ 丢掉这一条
//	   （它没有 `tool_call_id` 的归属，留着必 400）；
//	③ `assistant(tool_calls)` 后面**一条 tool 都没有**（走到队尾了）⇒ 摘掉它的 `tool_calls`
//	   键、保留 content —— 那等于"模型说了句话但没调工具"，比整轮丢掉更少信息损失。
//
// 返回修好的序列、给用户看的说明（没修就是空串）、是否改动过。
func RepairToolPairing(messages []any) ([]any, string, bool) {
	if MessagesValid(messages) {
		return messages, "", false
	}

	repaired := make([]any, 0, len(messages))
	reordered, dropped, stripped := 0, 0, 0
	for index := 0; index < len(messages); index++ {
		item := messages[index]
		role := messageRole(item)

		// ② 走到这里的 `tool` 都是**孤立**的：有人等它的话，下面那个 assistant 分支会
		// 连带把它的 tool 响应一起收进去（并把 index 推到它们之后）。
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
		// ① 该 assistant 后面应有的 K 条 tool 响应：先往后扫，插在中间的非 tool 消息攒进 pending，
		// 配对补齐后再原序补回去（内容一个字不改，只是位置挪到配对块之后）。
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
			// ③ 回音不全：这一条自己就会 400（服务端要求"每个 tool_call_id 都要有回应"）。
			// 摘掉 tool_calls、保留正文 —— 等于"模型说了句话但没调工具"，信息损失最小。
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

// withoutToolCalls 复制一条消息并去掉 `tool_calls`（**不改原对象**：历史消息在别处还有人读，
// 就地改写会让"这一轮发出去的历史"与"落盘的记录"对不上）。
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

// MessagesValid 复刻 `_messages_valid`：OpenAI/DeepSeek 协议自检。
//
// # 判据（v0.56.106 更正为 **N 对 N**）
//
//	assistant 带 K 个 `tool_calls` ⇒ 紧随其后必须有 **K 条** `tool` 消息（一一对应）；
//	`tool` 消息出现在"没有人等它"的位置 ⇒ 非法。
//
// ⚠ v0.56.105 及以前这里是**布尔开关**（`expectTool bool`），只认"一条 tool 就够" ——
// 于是一轮里调了 2 个以上工具的**合法**序列会被判成非法（金标 `guard_tiers_one_turn`
// 一轮 7 个调用）。它当时只被压缩自检用，所以症状是"多工具轮次的会话永远不压缩"；
// v0.56.106 把它提到**发送前**当兜底后，这个错就必须先修 —— 否则兜底会把合法序列
// 当成坏的来回改（真机 400 是"少了一条 tool"，不是"多了"）。
//
// 服务端原文：`An assistant message with 'tool_calls' must be followed by tool messages
// responding to each 'tool_call_id'.` —— 每个 id 都要有回音。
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

// toolCallCount 数一条 assistant 消息里挂了几个工具调用。
//
// 非切片（历史数据 / 手写用例里的异常形状）按 **1** 算 —— 保守：宁可要求一条回音，
// 也不要把"有一个调用"当成"没有调用"而把真问题放过去。
func toolCallCount(value any) int {
	if calls, ok := value.([]any); ok {
		return len(calls)
	}
	return 1
}

// indexOfNewline 是 `strings.Index` 的短别名（读起来更贴近参考实现）。
func indexOfNewline(text string) int { return strings.Index(text, "\n") }
