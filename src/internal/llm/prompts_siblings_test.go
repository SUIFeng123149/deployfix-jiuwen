package llm

// 交付范围（v0.56.76）：首条上下文消息里的 `sibling_repos` 段。
//
// 两件事一起钉（与 `prompts_components_test.go` 同一套口径）：
//  1. **金标无感**：没有这一格 / 空数组 / null 时，首条消息与加这一段之前**逐字节相同** ——
//     金标域 `llm` 的那些 `prompt` 用例、以及 `agent` 域逐字节记录的**消息序列**，
//     全靠这个前提继续绿；
//  2. **有兄弟仓库时真的把"范围纪律"讲死了**：计划首项必须带固定标记、范围只能由用户拍板、
//     **禁止**把范围交给剩余预算（真实事故里那句「按剩余时间决定」正是要堵的东西）。

import (
	"os"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

// TestScopeMarkerIsTheSameOnBothSides 是**两面对账**：Go 侧写进提示词的「首项必须以此开头」
// 那个标记，与界面侧用来把首项拎出来高亮的前缀，必须是**同一个字符串** —— 各抄一遍就会漂，
// 而漂了之后提示词要求的形状与界面认的形状对不上，两边都"绿"、功能全丢。
//
// 形状照 `TestComponentRolePairIsTheSingleTableBothSidesUse`（同一族的接线判据）。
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

	// ① 交付单元本身与它的证据都要在（模型才能写"文件级依据"）。
	for _, want := range []string{
		"yudao-ui-admin-vue3",
		"https://gitee.com/yudaocode/yudao-ui-admin-vue3",
		"yudao-ui/yudao-ui-admin-vue3/README.md:3",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("首条消息里缺少 %q：\n%s", want, text)
		}
	}
	// ② 固定标记必须在（界面按它把首项渲染成高亮范围框；两侧同源）。
	if !strings.Contains(text, SiblingScopeMarker) {
		t.Errorf("首条消息里必须给出范围标记 %q：\n%s", SiblingScopeMarker, text)
	}
	// ③ 两条硬纪律的原始措辞 —— 少一条这段就白写了。
	for _, want := range []string{"第一项必须", "**禁止**", "由用户拍板"} {
		if !strings.Contains(text, want) {
			t.Errorf("交付纪律里缺少 %q：\n%s", want, text)
		}
	}
	// ④ 反证：真实事故那句"按剩余时间决定"要被明确点名为**不许出现**的措辞
	//    （只有"把这句话列成禁止项"，模型才不会照抄它）。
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
