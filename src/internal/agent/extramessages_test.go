package agent_test

import (
	"os"
	"regexp"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/pyjson"
)

const probeText = "（用户在本会话又接入了一个仓库）前端在 https://github.com/x/yudao-ui-admin-vue3"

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

func TestRunSessionWiresTheAttachChannelIntoTheAgentContext(t *testing.T) {
	raw, err := os.ReadFile("../../internal/web/run.go")
	if err != nil {
		t.Fatalf("读 run.go 失败：%v", err)
	}
	source := string(raw)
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
