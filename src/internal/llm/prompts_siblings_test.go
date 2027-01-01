package llm

import (
	"os"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

func TestScopeMarkerIsTheSameOnBothSides(t *testing.T) {
	raw, err := os.ReadFile("../../internal/webstatic/static/index.html")
	if err != nil {
		t.Fatalf("读界面源失败：%v", err)
	}
	source := string(raw)
	wantDecl := `const SCOPE_MARKER = "` + SiblingScopeMarker + `";`
	if !strings.Contains(source, wantDecl) {
		t.Errorf("界面源里必须逐字出现 %s（当前 Go 侧标记是 %q）", wantDecl, SiblingScopeMarker)
	}
	if !strings.Contains(source, "rows[0].startsWith(SCOPE_MARKER)") {
		t.Error("界面源里找不到「首项以此标记开头」的那条判据（`splitScope`）—— " +
			"标记写了却没人用，范围那一格永远不会出现")
	}
}

func TestContextMessageWithoutSiblingReposIsByteIdentical(t *testing.T) {
	plain := contentOf(t, promptContextFor())
	emptyList := contentOf(t, promptContextFor(pyjson.F("sibling_repos", []any{})))
	withNil := contentOf(t, promptContextFor(pyjson.F("sibling_repos", nil)))
	if plain != emptyList || plain != withNil {
		t.Errorf("空兄弟仓库清单改动了首条消息：\n--- 无键 ---\n%s\n--- 空数组 ---\n%s\n"+
			"--- null ---\n%s", plain, emptyList, withNil)
	}
	if strings.Contains(plain, "交付范围") {
		t.Error("没有兄弟仓库时不该出现「交付范围」那一段")
	}
	if strings.Contains(plain, SiblingScopeMarker) {
		t.Errorf("没有兄弟仓库时不该出现范围标记 %q", SiblingScopeMarker)
	}
}

func TestContextMessageListsSiblingReposAndScopeDiscipline(t *testing.T) {
	context := promptContextFor(pyjson.F("sibling_repos", []any{
		pyjson.NewObjectFrom(
			pyjson.F("label", "yudao-ui-admin-vue3"),
			pyjson.F("kind", "frontend"),
			pyjson.F("source", "https://gitee.com/yudaocode/yudao-ui-admin-vue3"),
			pyjson.F("evidence", "yudao-ui/yudao-ui-admin-vue3/README.md:3"),
		),
	}))
	text := contentOf(t, context)

	for _, want := range []string{
		"yudao-ui-admin-vue3",
		"https://gitee.com/yudaocode/yudao-ui-admin-vue3",
		"yudao-ui/yudao-ui-admin-vue3/README.md:3",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("首条消息里缺少 %q：\n%s", want, text)
		}
	}
	if !strings.Contains(text, SiblingScopeMarker) {
		t.Errorf("首条消息里必须给出范围标记 %q：\n%s", SiblingScopeMarker, text)
	}
	for _, want := range []string{"第一项必须", "**禁止**", "由用户拍板"} {
		if !strings.Contains(text, want) {
			t.Errorf("交付纪律里缺少 %q：\n%s", want, text)
		}
	}
	if !strings.Contains(text, "按剩余时间决定") {
		t.Errorf("必须把真实事故那句措辞点名为禁止项：\n%s", text)
	}
}

// TestSiblingScopeMarkerIsQuotableInThePrompt 冒烟：标记本身不许带会把提示词/界面搞坏的字符
// （界面按前缀 `startsWith` 判断，标记里若有空白或引号就永远匹配不上）。
func TestSiblingScopeMarkerIsQuotableInThePrompt(t *testing.T) {
	if strings.TrimSpace(SiblingScopeMarker) != SiblingScopeMarker {
		t.Errorf("标记首尾不许有空白：%q", SiblingScopeMarker)
	}
	for _, bad := range []string{"`", "\"", "'", "\n", "|"} {
		if strings.Contains(SiblingScopeMarker, bad) {
			t.Errorf("标记里不许出现 %q：%q", bad, SiblingScopeMarker)
		}
	}
}
