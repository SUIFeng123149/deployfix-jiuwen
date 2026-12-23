package llm

// 第 2 条（前后端分离两仓）：首条上下文消息里的 `components` 段。
//
// 两件事一起钉：
//  1. **金标无感**：没有 `components` 这一格 / 这一格是空数组时，首条消息与加这一段之前
//     **逐字节相同**（金标域 `llm` 的那些 `prompt` 用例就是靠这个前提继续绿的）；
//  2. **有组件时真的写清楚了用户要的那三件**：各自落位、前端指向后端实际端口、
//     两个端口都验证 —— 用户原话是「启动的时候前后端一起启动，且前后端的端口能连通」。

import (
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

func promptContextFor(extra ...pyjson.Field) *pyjson.Object {
	fields := []pyjson.Field{
		pyjson.F("project_root", "/proj/app"),
		pyjson.F("deploy_method", "local"),
	}
	return pyjson.NewObjectFrom(append(fields, extra...)...)
}

func contentOf(t *testing.T, context *pyjson.Object) string {
	t.Helper()
	message, err := BuildContextMessage(context)
	if err != nil {
		t.Fatalf("BuildContextMessage 出错：%v", err)
	}
	value, _ := message.Get("content")
	text, ok := value.(string)
	if !ok {
		t.Fatalf("content 不是字符串：%#v", value)
	}
	return text
}

func TestContextMessageWithoutComponentsIsByteIdentical(t *testing.T) {
	plain := contentOf(t, promptContextFor())
	emptyList := contentOf(t, promptContextFor(pyjson.F("components", []any{})))
	withNil := contentOf(t, promptContextFor(pyjson.F("components", nil)))
	if plain != emptyList || plain != withNil {
		t.Errorf("空组件清单改动了首条消息：\n--- 无键 ---\n%s\n--- 空数组 ---\n%s\n"+
			"--- null ---\n%s", plain, emptyList, withNil)
	}
	if strings.Contains(plain, "前后端分离") {
		t.Error("没有组件时不该出现「前后端分离」那一段")
	}
}

func TestContextMessageListsComponentsAndAssemblyRequirements(t *testing.T) {
	frontend := pyjson.NewObjectFrom(
		pyjson.F("role", "frontend"),
		pyjson.F("location", "https://github.com/x/yudao-ui-admin-vue3"),
		pyjson.F("root", "/proj/yudao-ui-admin-vue3"),
		pyjson.F("port", 1024),
	)
	backend := pyjson.NewObjectFrom(
		pyjson.F("role", "backend"),
		pyjson.F("location", "/proj/yudao-vue-pro"),
		pyjson.F("root", "/proj/yudao-vue-pro"),
	)
	text := contentOf(t, promptContextFor(pyjson.F("components", []any{frontend, backend})))

	for _, anchor := range []string{
		"# 前后端分离项目（本会话有多个仓库，都要跑起来）",
		"- 角色: 前端（frontend）",
		"- 角色: 后端（backend）",
		"地址: https://github.com/x/yudao-ui-admin-vue3",
		"根目录: /proj/yudao-ui-admin-vue3",
		"端口: 1024",
		"根目录: /proj/yudao-vue-pro",
		"装配要求",
		"1. 每个组件各自落位",
		"2. **前端 → 后端的连通**",
		"3. 起完**两个端口都要验证**",
		"4. 终局回报里**按组件**列",
	} {
		if !strings.Contains(text, anchor) {
			t.Errorf("组件段里缺 %q：\n%s", anchor, text)
		}
	}
	// 组件清单的**顺序**就是接入顺序（前端先接 → 前端先列）。
	if strings.Index(text, "前端（frontend）") > strings.Index(text, "后端（backend）") {
		t.Error("组件清单应当按接入顺序列（这里前端接得早，应当排在前面）")
	}
}

func TestContextMessageKeepsUnknownRolesVerbatim(t *testing.T) {
	gateway := pyjson.NewObjectFrom(
		pyjson.F("role", "网关"),
		pyjson.F("root", "/proj/gw"),
	)
	text := contentOf(t, promptContextFor(pyjson.F("components", []any{gateway})))
	if !strings.Contains(text, "- 角色: 网关（网关）") {
		t.Errorf("认不出的角色应当原样回显（不猜、不翻译）：\n%s", text)
	}
}

// TestComponentRolePairIsTheSingleTableBothSidesUse 是**两面对账**：`internal/web` 拼
// 「追加组件」那条用户消息时走的是同一个函数（`web.AttachMessage` 调 `ComponentRolePair`），
// 所以这张表只许有一份 —— 这里把三个分支都钉住。
func TestComponentRolePairIsTheSingleTableBothSidesUse(t *testing.T) {
	cases := []struct{ role, label, text string }{
		{"backend", "后端", "backend"},
		{"back", "后端", "backend"},
		{"  Frontend  ", "前端", "frontend"},
		{"web", "前端", "frontend"},
		{"", "组件", "component"},
		{"网关", "网关", "网关"},
	}
	for _, item := range cases {
		label, text := ComponentRolePair(item.role)
		if label != item.label || text != item.text {
			t.Errorf("ComponentRolePair(%q) = (%q, %q)，期望 (%q, %q)",
				item.role, label, text, item.label, item.text)
		}
	}
}
