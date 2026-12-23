package agent

// `ask_user` 白盒判据（v0.56.190，用户第 2 条：「万一用户有专门的需求就是这个项目只能用
// 6300-6400 范围的端口，但是模型自己随便搞了一个 10000 的端口」）。
//
// 为什么这几条必须存在：金标只覆盖"工具清单与系统提示词"这两层（`ask_user` 一旦被模型调用，
// 结果取决于那个假件的 `AskUser` 装没装），而**三个分支的语气决定模型下一步干什么**：
//   · 答了 → 答案原样进上下文，模型照办；
//   · 没答（这个环境问不了 / 用户跳过 / 超时）→ 必须**如实**说"没答"，并给出路，
//     否则模型会把"没人答"当成"用户说要空"，或卡在原地把同一个问题重问三遍；
//   · question 为空 → 发不出去，得告诉它怎么改。
// 少任何一条，这个功能就是"代码写了、没人走"。

import (
	"os"
	"strings"
	"testing"

	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
)

// askUserCall 造一次 `ask_user` 调用（`ParsedArguments` 就是注册中心解析后的那格）。
func askUserCall(id string, args *pyjson.Object) llm.ToolCall {
	return llm.ToolCall{ID: id, Name: "ask_user", Arguments: pyjson.CanonicalString(args),
		ParsedArguments: args}
}

// newAskUserAgent 造一个**只够跑 `onAskUser`** 的 Agent（不装配、不联网）。
func newAskUserAgent(ctx *Context, deps Deps) *Agent {
	return &Agent{ctx: ctx, deps: deps, toolOutputChars: 4000}
}

// messagesText 把本轮追加的消息串成一段，方便按"模型看到什么"断言。
func messagesText(msgs []any) string {
	var parts []string
	for _, item := range msgs {
		obj, ok := item.(*pyjson.Object)
		if !ok {
			continue
		}
		parts = append(parts, objectStr(obj, "role")+":"+objectStr(obj, "content"))
	}
	return strings.Join(parts, "\n")
}

// TestAskUserAnsweredCarriesTheAnswerVerbatim：用户答什么，模型就看到什么。
//
// 「原样」是契约的一部分：`ask_user` 的答案常常是"6300-6400 这个范围"这种**约束原文**，
// 任何"理解一下再转述"都会让模型按自己脑补的范围去干。
func TestAskUserAnsweredCarriesTheAnswerVerbatim(t *testing.T) {
	seenQuestion, seenOptions := "", []string(nil)
	var emitted []testEmit
	agent := newAskUserAgent(&Context{
		AskUser: func(question string, options []string) (string, bool) {
			seenQuestion, seenOptions = question, options
			return "只能用 6300-6400 这个范围", true
		},
	}, Deps{Emit: func(kind string, payload *pyjson.Object) {
		emitted = append(emitted, testEmit{kind: kind, payload: payload})
	}})
	msgs := []any{}
	got := agent.onAskUser(askUserCall("c1", pyjson.NewObjectFrom(
		pyjson.F("question", "  这个项目用哪个端口？  "),
		pyjson.F("options", []any{"6300-6400", " 10000 ", ""}),
	)), &msgs, 7)
	if got != 8 {
		t.Fatalf("ask_user 算 1 次工具调用（7 → 8），实得 %d", got)
	}
	if seenQuestion != "这个项目用哪个端口？" {
		t.Errorf("问题要去掉首尾空白再问用户，实得 %q", seenQuestion)
	}
	if strings.Join(seenOptions, "|") != "6300-6400|10000" {
		t.Errorf("候选答案要保持模型给的顺序、只去掉空白与空项，实得 %#v", seenOptions)
	}
	text := messagesText(msgs)
	for _, want := range []string{"用户回答：只能用 6300-6400 这个范围",
		"用户回答了你刚才的提问「这个项目用哪个端口？」", "请按这个回答继续"} {
		if !strings.Contains(text, want) {
			t.Errorf("答复要原样进上下文（含 %q），实得：\n%s", want, text)
		}
	}
	if len(emitted) != 1 || emitted[0].kind != "user_answered" {
		t.Fatalf("答完之后要发一条 user_answered 事件，实得 %#v", emitted)
	}
	if question, _ := emitted[0].payload.Get("question"); question != "这个项目用哪个端口？" {
		t.Errorf("事件里要带问题原文，实得 %v", question)
	}
	if answer, _ := emitted[0].payload.Get("answer"); answer != "只能用 6300-6400 这个范围" {
		t.Errorf("事件里要带答案原文，实得 %v", answer)
	}
}

// TestAskUserUnansweredNeverFakesAnAnswer：**没问到就如实说没问到**，并给出路。
//
// 三种"没答"（这个装配里没有通道 / 用户点了跳过 / 超时）对模型是同一件事。这里最容易犯的错
// 是"回一个空串当成用户说随便"——那等于替用户拍板，而冒烟测试里没人盯着。
func TestAskUserUnansweredNeverFakesAnAnswer(t *testing.T) {
	cases := []struct {
		id   string
		ctx  *Context
		deps Deps
	}{
		// ① CLI / agentstdio / 金标假件：装配里压根没有这条路。
		{id: "no_channel", ctx: &Context{}, deps: Deps{}},
		// ② 有通道，但用户跳过（或超时）—— 通道回了 answered=false。
		{id: "skipped", ctx: &Context{AskUser: func(string, []string) (string, bool) {
			return "", false
		}}, deps: Deps{}},
	}
	for _, item := range cases {
		t.Run(item.id, func(t *testing.T) {
			emitted := 0
			deps := item.deps
			deps.Emit = func(string, *pyjson.Object) { emitted++ }
			agent := newAskUserAgent(item.ctx, deps)
			msgs := []any{}
			agent.onAskUser(askUserCall("c1", pyjson.NewObjectFrom(
				pyjson.F("question", "要不要保留旧数据卷？"),
			)), &msgs, 0)
			text := messagesText(msgs)
			for _, want := range []string{"用户没有回答这个问题：", "要不要保留旧数据卷？",
				"可回滚", "mark_stuck"} {
				if !strings.Contains(text, want) {
					t.Errorf("没问到时要如实说清并给出路（含 %q），实得：\n%s", want, text)
				}
			}
			// 「用户回答：」那半句一旦出现，模型就会当真 —— 没答时绝不许出现。
			if strings.Contains(text, "用户回答：") {
				t.Errorf("没答就不许出现「用户回答：」：\n%s", text)
			}
			if emitted != 0 {
				t.Errorf("没答就不该发 user_answered（前端会把它当成用户说过话），实得 %d 条", emitted)
			}
		})
	}
}

// TestAskUserEmptyQuestionIsRejectedLocally：空问题**发不出去**（没有通道时更不能凭空造一张卡）。
func TestAskUserEmptyQuestionIsRejectedLocally(t *testing.T) {
	called := false
	agent := newAskUserAgent(&Context{AskUser: func(string, []string) (string, bool) {
		called = true
		return "x", true
	}}, Deps{})
	msgs := []any{}
	if got := agent.onAskUser(askUserCall("c1", pyjson.NewObjectFrom(
		pyjson.F("question", "   "))), &msgs, 3); got != 4 {
		t.Fatalf("空问题也占 1 次工具调用（3 → 4），实得 %d", got)
	}
	if called {
		t.Error("空问题不许去打扰用户")
	}
	text := messagesText(msgs)
	for _, want := range []string{"question 为空", "mark_stuck"} {
		if !strings.Contains(text, want) {
			t.Errorf("要告诉模型怎么改（含 %q），实得：\n%s", want, text)
		}
	}
}

// TestAskUserOptionsTolerateBadShapes：`options` 是**可选**的，模型可能给字符串、给 null、给对象。
//
// 一个 `options` 形状不对就把整次求助打成 ERROR，等于让模型"想问而问不出来"——
// 这里只要求"能取到的候选照样能用，取不到就当没有候选"。
func TestAskUserOptionsTolerateBadShapes(t *testing.T) {
	cases := []struct {
		id      string
		value   any
		wantOpt string
	}{
		{id: "missing", value: nil, wantOpt: ""},
		{id: "string", value: "只用一个", wantOpt: ""},
		{id: "object", value: pyjson.NewObjectFrom(pyjson.F("a", 1)), wantOpt: ""},
		// 容器里的数字按 `str(x)` 走（Python 口径：`str(8080.0)` = "8080.0"），
		// 不做"聪明"的整数化 —— schema 已经声明 items 是字符串，这里只保证不炸。
		{id: "numbers", value: []any{6379, float64(8080)}, wantOpt: "6379|8080.0"},
	}
	for _, item := range cases {
		t.Run(item.id, func(t *testing.T) {
			var options []string
			agent := newAskUserAgent(&Context{AskUser: func(_ string, opts []string) (string, bool) {
				options = opts
				return "好", true
			}}, Deps{})
			args := pyjson.NewObjectFrom(pyjson.F("question", "怎么部署？"))
			if item.value != nil {
				args.Set("options", item.value)
			}
			msgs := []any{}
			agent.onAskUser(askUserCall("c1", args), &msgs, 0)
			if got := strings.Join(options, "|"); got != item.wantOpt {
				t.Fatalf("候选答案解析不符：want %q，got %q", item.wantOpt, got)
			}
		})
	}
}

// TestAskUserIsWired 是**接线判据**（同 D87 / `unverified_internal_test.go` 的形状）：
// 这三处缺一处，`ask_user` 就是一个"模型能看见名字、点了没人接"的死工具。
func TestAskUserIsWired(t *testing.T) {
	checks := []struct {
		file  string
		wants []string
	}{
		{file: "constants.go", wants: []string{
			`"ask_user"`,
			`pyjson.F("name", "ask_user")`,
			"ask_user 问用户",
		}},
		{file: "agent.go", wants: []string{
			`case "ask_user":`,
			"a.onAskUser(call, &messages, iteration)",
		}},
		{file: "actions.go", wants: []string{
			"func (a *Agent) onAskUser(call llm.ToolCall, msgs *[]any, iteration int) int {",
			"a.ctx.AskUser != nil",
		}},
	}
	for _, check := range checks {
		data, err := os.ReadFile(check.file)
		if err != nil {
			t.Fatalf("读不到 %s：%v", check.file, err)
		}
		source := string(data)
		for _, want := range check.wants {
			if !strings.Contains(source, want) {
				t.Errorf("%s 少了这句接线：%s", check.file, want)
			}
		}
	}
}

// testEmit 收一条事件（kind + 负载原样）。
type testEmit struct {
	kind    string
	payload *pyjson.Object
}
