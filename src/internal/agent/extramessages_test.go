package agent_test

// 第 2 条（前后端分离两仓）：会话**进行中**追加的用户消息（`agent.Context.ExtraMessages`）。
//
// 这是"在同一个会话里继续输入项目地址"那条要求的落点：attach 把一条用户消息塞进会话，
// Agent 每轮开工前抽干一次、接到对话末尾。
//
// 判据要**双向开合**：
//   - 没有这条通道（nil，= CLI / 金标 / 老装配）⇒ 一次都不调用，消息列表与以前逐字相同；
//   - 装了通道 ⇒ 那条消息真的出现在**发给模型**的消息里，而且**只出现一次**（抽干语义，
//     不是每轮重复喂）。

import (
	"os"
	"regexp"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/pyjson"
)

const probeText = "（用户在本会话又接入了一个仓库）前端在 https://github.com/x/yudao-ui-admin-vue3"

// mailboxCase 造一个**最小可用**的用例（一次 chat、无工具调用）。
func mailboxCase(t *testing.T) *pyjson.Object {
	t.Helper()
	return pyjson.NewObjectFrom(
		pyjson.F("session_id", "s0123456789"),
		pyjson.F("project", pyjson.NewObjectFrom(
			pyjson.F("root", "/proj/app"),
			pyjson.F("deploy_method", "local"),
		)),
		pyjson.F("chat", []any{pyjson.NewObjectFrom(
			pyjson.F("content", "先看现场。"),
			pyjson.F("provider", "api"),
		)}),
		pyjson.F("stream_llm", false),
	)
}

// chatMessages 取出第 index 次 `chat` 调用里的 messages（`fake.recorded()` 的载荷）。
func chatMessages(t *testing.T, calls []any, index int) []any {
	t.Helper()
	count := 0
	for _, raw := range calls {
		entry, ok := raw.(*pyjson.Object)
		if !ok {
			continue
		}
		payload, present := entry.Get("chat")
		if !present {
			continue
		}
		parts, ok := payload.([]any)
		if !ok || len(parts) == 0 {
			t.Fatalf("chat 调用的载荷形状不对：%#v", payload)
		}
		if count == index {
			messages, ok := parts[0].([]any)
			if !ok {
				t.Fatalf("messages 不是数组：%#v", parts[0])
			}
			return messages
		}
		count++
	}
	t.Fatalf("没找到第 %d 次 chat 调用（共记录 %d 条）", index, len(calls))
	return nil
}

// countUserMessages 数"内容是这条探针"的 user 消息条数。
func countUserMessages(messages []any, text string) int {
	found := 0
	for _, raw := range messages {
		item, ok := raw.(*pyjson.Object)
		if !ok {
			continue
		}
		role, _ := item.Get("role")
		content, _ := item.Get("content")
		if role == "user" && content == text {
			found++
		}
	}
	return found
}

func TestAgentWithoutExtraMessagesNeverCallsTheChannel(t *testing.T) {
	c := mailboxCase(t)
	fake := newAgentFake(t, c)
	ctx := agentContext(t, c, fake)
	if ctx.ExtraMessages != nil {
		t.Fatal("金标/老装配路径上不该有 ExtraMessages（nil = 没这条通道）")
	}
	if _, err := agent.New(fake.deps(), ctx, agent.Options{}).Run("s0123456789"); err != nil {
		t.Fatalf("Run 出错：%v", err)
	}
	messages := chatMessages(t, fake.recorded(), 0)
	if countUserMessages(messages, probeText) != 0 {
		t.Error("没装通道却出现了那条消息 —— 老行为被改了")
	}
	// 阴性对照：`messages` 里必须真的**有** user 消息（否则上面那条判断是空转）。
	if countUserMessages(messages, "") == 0 && !hasAnyUserMessage(messages) {
		t.Fatal("上下文里一条 user 消息都没有 —— 这个用例本身不成立")
	}
}

func hasAnyUserMessage(messages []any) bool {
	for _, raw := range messages {
		if item, ok := raw.(*pyjson.Object); ok {
			if role, _ := item.Get("role"); role == "user" {
				return true
			}
		}
	}
	return false
}

func TestAgentDrainsExtraMessagesIntoTheNextTurn(t *testing.T) {
	c := mailboxCase(t)
	fake := newAgentFake(t, c)
	ctx := agentContext(t, c, fake)
	pending := []string{probeText}
	calls := 0
	ctx.ExtraMessages = func() []string {
		calls++
		out := pending
		pending = nil // 抽干语义：拿到就没了
		return out
	}
	if _, err := agent.New(fake.deps(), ctx, agent.Options{}).Run("s0123456789"); err != nil {
		t.Fatalf("Run 出错：%v", err)
	}
	if calls == 0 {
		t.Fatal("ExtraMessages 一次都没被调用 —— 通道没接在循环上")
	}
	messages := chatMessages(t, fake.recorded(), 0)
	if countUserMessages(messages, probeText) != 1 {
		t.Errorf("第一次 chat 里那条消息应当出现 1 次，实际 %d 次：%#v",
			countUserMessages(messages, probeText), messages)
	}
	// **抽干**：后面每一轮的 messages 里它仍然在（对话历史），但**没有第二份副本**。
	allCalls := fake.recorded()
	last := chatMessages(t, allCalls, countChatCalls(allCalls)-1)
	if got := countUserMessages(last, probeText); got != 1 {
		t.Errorf("最后一轮里那条消息应当是 1 份（抽干语义），实际 %d 份", got)
	}
	// 内容也要对得上（不是只塞了个空壳）。
	for _, raw := range messages {
		item, ok := raw.(*pyjson.Object)
		if !ok {
			continue
		}
		if content, _ := item.Get("content"); content == probeText {
			return
		}
	}
	t.Errorf("probe 文本没进消息列表：%#v", messages)
}

func countChatCalls(calls []any) int {
	count := 0
	for _, raw := range calls {
		if entry, ok := raw.(*pyjson.Object); ok {
			if _, present := entry.Get("chat"); present {
				count++
			}
		}
	}
	return count
}

// TestRunSessionWiresTheAttachChannelIntoTheAgentContext 是**接线守卫**：
// `internal/web` 那一步（把会话的组件与"中途插话"通道交给 Agent 上下文）少一句，
// 上面两条判据就都变成了"只测了一个没人用的接口"。
func TestRunSessionWiresTheAttachChannelIntoTheAgentContext(t *testing.T) {
	raw, err := os.ReadFile("../../internal/web/run.go")
	if err != nil {
		t.Fatalf("读 run.go 失败：%v", err)
	}
	source := string(raw)
	// ⚠ 这些锚点**有意不逐字符比空白**：`gofmt` 会把同一段连续的结构体字面量字段的冒号
	// 对齐到同一列，而在这一组里**加一个字段**（v0.56.103 的 `RequiredServices`）就会把
	// 后面每个字段的补齐空格数改掉 —— 逐字符比会把「加了一格」误报成「接线断了」。
	// 判据的意图是「这一句在不在」，不是「缩进几个空格」，所以用 `\s+`。
	for _, anchor := range []*regexp.Regexp{
		regexp.MustCompile(`session\.SetProjectRoot\(profile\.Root, ctx\.RootSet\)`),
		regexp.MustCompile(`Components:\s+componentList\(session\)`),
		regexp.MustCompile(`ExtraMessages:\s+session\.TakeUserMessages`),
	} {
		if !anchor.MatchString(source) {
			t.Errorf("`internal/web/run.go` 里找不到 %q —— 组件/插话通道没接上", anchor)
		}
	}
}
