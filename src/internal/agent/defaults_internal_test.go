package agent

import (
	"testing"

	"deployfix/src/internal/config"
	"deployfix/src/internal/pyjson"
)

// 这一条钉的是"缺这一格时的兜底 = config 的默认值"。
//
// 2026-10-23（架构审查 R5-③）之前：`agent.go` 的兜底写的是 **8**，而 `config.Defaults()`
// 里 `[agent].max_iterations` 是 **30** —— 生产装配（走 `LoadConfig`，默认值被合并进来）
// 拿到 30 轮，而"没有默认值的配置表"（单测 / 验收 / 老调用方自己拼的表）只有 8 轮。
// 同一句话两种行为，谁都不会在代码里看见。
//
// 现在兜底直接引用这个常量；**两处相等由本文件守住**。
func TestDefaultMaxIterationsMatchesConfig(t *testing.T) {
	table := config.Defaults()
	section, _ := table["agent"].(map[string]any)
	raw, present := section["max_iterations"]
	if !present {
		t.Fatal("config.Defaults() 里没有 [agent].max_iterations —— 默认配置模板被改了？")
	}
	var got int
	switch typed := raw.(type) {
	case int:
		got = typed
	case int64:
		got = int(typed)
	case int32:
		got = int(typed)
	case float64:
		got = int(typed)
	default:
		t.Fatalf("默认值的类型不认识：%T（%v）", raw, raw)
	}
	if got != defaultMaxIterations {
		t.Fatalf("agent.defaultMaxIterations = %d，而 config.Defaults() 的 [agent].max_iterations = %d",
			defaultMaxIterations, got)
	}
}

// TestToolOutputCharsRejectsNonPositive 钉住「配置写成 0 或负数 ⇒ 按没配处理」。
//
// 2026-11-03 收敛之前，这一格是 == 0 才兜底：负数会**原样**进
// pytext.TruncateRunes(output, n)。收敛后负数在那边是「不截」（不再 panic），
// 但后果同样不对 —— 整段工具输出（可能是几 MB 的构建日志）会被塞进上下文，
// 预算当场爆掉，而报错只会说「预算用尽」。所以这一格必须是 <= 0。
func TestToolOutputCharsRejectsNonPositive(t *testing.T) {
	cases := []struct {
		name    string
		value   any
		mission string
		want    int
	}{
		{"负数（排障）", -5, "troubleshoot", 12000},
		{"负数（部署托底）", -5, "bringup", 4000},
		{"零（排障）", 0, "troubleshoot", 12000},
		{"零（部署托底）", 0, "bringup", 4000},
		{"正数原样生效", 777, "troubleshoot", 777},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			ctx := &Context{
				SessionID: "s-guard",
				Mission:   item.mission,
				Config:    map[string]any{"agent": map[string]any{"tool_output_chars": item.value}},
				Events:    func(string, *pyjson.Object) {},
			}
			deps := System(SystemOptions{GateEnv: func(string) string { return "" }})
			instance := New(deps, ctx, Options{})
			if instance.toolOutputChars != item.want {
				t.Fatalf("tool_output_chars=%v（%s）→ %d，期望 %d",
					item.value, item.mission, instance.toolOutputChars, item.want)
			}
			if ctx.ToolOutputChars != item.want {
				t.Fatalf("ctx.ToolOutputChars 也必须同步：%d，期望 %d", ctx.ToolOutputChars, item.want)
			}
		})
	}
}
