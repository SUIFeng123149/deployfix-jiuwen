package web

import (
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

func scopeUnit(label string, source string) *pyjson.Object {
	item := pyjson.NewObjectFrom(pyjson.F("label", label))
	if source != "" {
		item.Set("source", source)
	}
	return item
}

func TestScopeProbeIsLazyAndCached(t *testing.T) {
	session := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())

	if got := session.scopeUnitsOrNil(); got != nil {
		t.Errorf("没装探针时应当是 nil，实际 %#v", got)
	}

	calls := 0
	session.SetScopeProbe(func() []*pyjson.Object {
		calls++
		return []*pyjson.Object{scopeUnit("yudao-ui-admin-vue3", "https://gitee.com/yudaocode/yudao-ui-admin-vue3")}
	})
	first := session.scopeUnitsOrNil()
	if len(first) != 1 || calls != 1 {
		t.Fatalf("第一次应当现探一次并拿到 1 条，实际 len=%d calls=%d", len(first), calls)
	}
	second := session.scopeUnitsOrNil()
	if calls != 1 {
		t.Errorf("第二次不该再探（要缓存），实际 calls=%d", calls)
	}
	if len(second) != 1 {
		t.Errorf("缓存之后仍应拿到同一条，实际 %#v", second)
	}
}

func TestApprovalSelectionIsTakenOnceAndOnlyWhenNonEmpty(t *testing.T) {
	session := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())

	session.SetApprovalSelection("r1", nil)
	session.SetApprovalSelection("", []string{"x"})
	if got := session.takeApprovalSelection("r1"); len(got) != 0 {
		t.Errorf("空勾选不该被记下来，实际 %#v", got)
	}

	session.SetApprovalSelection("r1", []string{"后端服务", "yudao-ui-admin-vue3"})
	got := session.takeApprovalSelection("r1")
	if len(got) != 2 || got[1] != "yudao-ui-admin-vue3" {
		t.Fatalf("应当保序取回 2 条，实际 %#v", got)
	}
	// 取走语义：拿过一次就没了（Agent 每轮抽干，不能重复喂）。
	if again := session.takeApprovalSelection("r1"); len(again) != 0 {
		t.Errorf("取走之后不该还在，实际 %#v", again)
	}
}

func TestApprovalSelectionMessageNamesWhatWasNotChosen(t *testing.T) {
	units := []*pyjson.Object{
		scopeUnit("后端服务", ""),
		scopeUnit("yudao-ui-admin-vue3", "https://gitee.com/yudaocode/yudao-ui-admin-vue3"),
		scopeUnit("yudao-ui-mall-uniapp", "https://gitee.com/yudaocode/yudao-mall-uniapp"),
	}
	text := approvalSelectionMessage([]string{"后端服务"}, units)
	for _, want := range []string{"✅ 后端服务", "yudao-ui-admin-vue3", "yudao-ui-mall-uniapp",
		"没有勾选", "不要克隆"} {
		if !strings.Contains(text, want) {
			t.Errorf("消息里缺少 %q：\n%s", want, text)
		}
	}
	// 勾上的不该被列进"没勾选"那半句。
	if strings.Contains(strings.SplitN(text, "没有勾选", 2)[1], "后端服务") {
		t.Errorf("勾过的单元不该出现在未勾选清单里：\n%s", text)
	}
}

func TestPlanApprovalCardCarriesScopeUnits(t *testing.T) {
	session := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	session.SetScopeProbe(func() []*pyjson.Object {
		return []*pyjson.Object{scopeUnit("yudao-ui-admin-vue3", "https://gitee.com/yudaocode/yudao-ui-admin-vue3")}
	})
	done := make(chan bool, 1)
	go func() {
		done <- session.RequestApproval(tools.ApprovalRequest{
			Kind: "plan", Description: "确认修复计划",
			PlanSteps: []string{"【本次交付范围】✅ 后端；⏸ 未纳入：yudao-ui-admin-vue3"},
		})
	}()
	card := waitForApprovalCard(t, session)
	if _, present := card.Get("scope_units"); !present {
		t.Errorf("计划卡上必须有 scope_units（探到了才加），实际卡片=%s", pyjson.CanonicalString(card))
	}
	// 放行，并带上"用户勾了它"。
	reqID, _ := card.Get("req_id")
	session.SetApprovalSelection(reqID.(string), []string{"yudao-ui-admin-vue3"})
	if !session.ResolveApproval(reqID.(string), true) {
		t.Fatal("ResolveApproval 应当认这条挂起中的请求")
	}
	select {
	case approved := <-done:
		if !approved {
			t.Error("点了允许却回了拒绝")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RequestApproval 没在 5 秒内返回")
	}
	msgs := session.TakeUserMessages()
	if len(msgs) != 1 || !strings.Contains(msgs[0], "确认了**本次部署范围**") {
		t.Errorf("勾选必须进待喂队列，实际 %#v", msgs)
	}
}

func TestPlanApprovalCardHasNoScopeKeyWithoutProbe(t *testing.T) {
	session := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	done := make(chan bool, 1)
	go func() {
		done <- session.RequestApproval(tools.ApprovalRequest{
			Kind: "plan", Description: "确认修复计划", PlanSteps: []string{"步骤一"},
		})
	}()
	card := waitForApprovalCard(t, session)
	if _, present := card.Get("scope_units"); present {
		t.Error("没装探针时卡片上不许出现 scope_units（否则 webapi 金标会红）")
	}
	reqID, _ := card.Get("req_id")
	session.ResolveApproval(reqID.(string), true)
	<-done
	if msgs := session.TakeUserMessages(); len(msgs) != 0 {
		t.Errorf("没有勾选就不该往待喂队列里塞东西，实际 %#v", msgs)
	}
}

// waitForApprovalCard 等挂起卡片出现并把它取回来（内部测试可直接读未导出状态）。
func waitForApprovalCard(t *testing.T, session *LiveSession) *pyjson.Object {
	t.Helper()
	for i := 0; i < 200; i++ {
		session.mu.Lock()
		for _, reqID := range session.approvalOrder {
			if card := session.approvalCurrent[reqID]; card != nil {
				session.mu.Unlock()
				return card
			}
		}
		session.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("审批卡一直没出现")
	return nil
}
