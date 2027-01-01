package agent

import (
	"os"
	"strings"
	"testing"

	"deployfix/src/internal/llm"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

func serviceGapAgent(kinds ...string) *Agent {
	items := make([]any, 0, len(kinds))
	for _, kind := range kinds {
		items = append(items, pyjson.NewObjectFrom(pyjson.F("kind", kind)))
	}
	return &Agent{ctx: &Context{RequiredServices: items}}
}

func TestUnaddressedServicesIsEmptyWithoutRequiredServices(t *testing.T) {
	t.Run("nil 上下文", func(t *testing.T) {
		if got := (&Agent{}).unaddressedServices("随便", "随便"); got != nil {
			t.Fatalf("ctx 为 nil 时必须回 nil，得到 %#v", got)
		}
	})
	t.Run("空台账", func(t *testing.T) {
		a := &Agent{ctx: &Context{}}
		if got := a.unaddressedServices("后端与 MySQL 都已就绪", "ok"); got != nil {
			t.Fatalf("台账为空时必须回 nil，得到 %#v", got)
		}
	})
	t.Run("台账为空但总结里写了缺口", func(t *testing.T) {
		a := &Agent{ctx: &Context{}}
		if got := a.unaddressedServices("另需 MySQL 建库，Redis 未配置", "ok"); got != nil {
			t.Fatalf("台账为空时必须回 nil，得到 %#v", got)
		}
	})
}

func TestUnaddressedServicesCatchesTheRealAccident(t *testing.T) {
	a := serviceGapAgent("mysql", "redis", "backend")
	summary := "前端已成功启动并访问正常。另需 MySQL:3306 建 ry-vue 库导入 SQL + Redis 后方可用，" +
		"后端需另行部署。"
	probe := "验证未发现端口观测目标：本验证仅确认脚本执行路径"
	gaps := a.unaddressedServices(summary, probe)
	want := []string{"mysql", "redis", "backend"}
	if strings.Join(gaps, ",") != strings.Join(want, ",") {
		t.Fatalf("三个交付单元都该被判为「没交代」，want %v got %v", want, gaps)
	}
}

func TestUnaddressedServicesAcceptsRuntimeEvidence(t *testing.T) {
	t.Run("compose ps 列出服务名", func(t *testing.T) {
		a := serviceGapAgent("mysql", "redis")
		probe := "compose ps:\nNAME  SERVICE  STATUS\nx  mysql  Up 2 minutes\ny  redis  Up 2 minutes"
		if got := a.unaddressedServices("部署完成", probe); got != nil {
			t.Fatalf("compose 已经起了这两个服务，不该报缺口：%v", got)
		}
	})
	t.Run("DepsReady 里有 kind:port", func(t *testing.T) {
		a := serviceGapAgent("mysql")
		a.ctx.DepsReady = []string{"mysql:3306（ry-vue）"}
		if got := a.unaddressedServices("部署完成", ""); got != nil {
			t.Fatalf("DepsReady 已经等到了 3306，不该报缺口：%v", got)
		}
	})
	t.Run("已接入组件里有后端", func(t *testing.T) {
		a := serviceGapAgent("backend")
		a.ctx.Components = []any{pyjson.NewObjectFrom(
			pyjson.F("label", "后端服务"), pyjson.F("port", 8080))}
		if got := a.unaddressedServices("部署完成", ""); got != nil {
			t.Fatalf("组件已经接进来了，不该报缺口：%v", got)
		}
	})
}

func TestUnaddressedServicesTellDoneFromConfession(t *testing.T) {
	cases := []struct {
		name    string
		summary string
		want    []string
	}{
		{
			name:    "说做了",
			summary: "MySQL 已建库并导入 ry-vue 的 SQL，Redis 已启动，后端在 8080 起好并返回真实数据。",
			want:    nil,
		},
		{
			name:    "自认另需",
			summary: "前端已启动。另需 MySQL 建库导入 SQL，Redis 稍后配置。",
			want:    []string{"mysql", "redis", "backend"},
		},
		{
			name:    "自认未部署后端",
			summary: "后端未部署（不在本仓库内）。",
			want:    []string{"mysql", "redis", "backend"},
		},
		{
			name: "混在一句但被逗号切开",
			// 关键：mysql 那半句是干净的，只有 redis 那半句带"另需"。
			// 切逗号就是为了不让 mysql 被连坐（假警报）。
			summary: "MySQL 已建库并导入成功，redis 另需手动配。",
			want:    []string{"redis", "backend"},
		},
		{
			name:    "提了但等于没提",
			summary: "前端已部署完成。",
			want:    []string{"mysql", "redis", "backend"},
		},
		{
			name:    "空总结",
			summary: "",
			want:    []string{"mysql", "redis", "backend"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := serviceGapAgent("mysql", "redis", "backend")
			got := a.unaddressedServices(tc.summary, "")
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("want %v got %v", tc.want, got)
			}
		})
	}
}

func TestUnaddressedServicesHonoursAnApprovedExclusion(t *testing.T) {
	t.Run("同句明确排除", func(t *testing.T) {
		a := serviceGapAgent("redis")
		a.approvedPlan = []string{"阶段1 启动 MySQL", "阶段2 Redis 未纳入本次范围（用户未选择）"}
		if got := a.unaddressedServices("前端已部署", ""); got != nil {
			t.Fatalf("用户批准了不做，不该报缺口：%v", got)
		}
	})
	t.Run("只提了别的服务不算排除", func(t *testing.T) {
		a := serviceGapAgent("redis")
		a.approvedPlan = []string{"阶段1 启动 MySQL 与中间件"}
		got := a.unaddressedServices("前端已部署", "")
		if strings.Join(got, ",") != "redis" {
			t.Fatalf("计划里没点名 Redis，不该被免罪：%v", got)
		}
	})
}

// TestUnaddressedServicesDedupesByKind 保序去重：同一个 kind 出现两次只报一次。
func TestUnaddressedServicesDedupesByKind(t *testing.T) {
	a := &Agent{ctx: &Context{RequiredServices: []any{
		pyjson.NewObjectFrom(pyjson.F("kind", "redis"), pyjson.F("source", "a")),
		pyjson.NewObjectFrom(pyjson.F("kind", "mysql"), pyjson.F("source", "b")),
		pyjson.NewObjectFrom(pyjson.F("kind", "redis"), pyjson.F("source", "c")),
	}}}
	got := a.unaddressedServices("什么都没做", "")
	if strings.Join(got, ",") != "redis,mysql" {
		t.Fatalf("保序去重失败：%v", got)
	}
}

func TestMarkServiceGapRefusedIsTwoLevel(t *testing.T) {
	a := &Agent{}
	if a.markServiceGapRefused() {
		t.Fatal("第一次拒时不许报「已经拒过了」")
	}
	if !a.markServiceGapRefused() {
		t.Fatal("第二次必须报「已经拒过了」—— 这正是转人工的触发条件")
	}
	if !a.markServiceGapRefused() {
		t.Fatal("第三次仍须报 true（单调）")
	}
}

func TestServiceGapNoticesLeadTheSummary(t *testing.T) {
	gaps := []string{"mysql", "redis", "backend"}
	reason := serviceGapReason(gaps)
	if !strings.HasPrefix(reason, "交付面未到齐") {
		t.Fatalf("转人工理由必须顶格说清是交付面的事：%q", reason)
	}
	for _, kind := range gaps {
		if !strings.Contains(reason, kind) {
			t.Fatalf("理由里必须点名 %q：%q", kind, reason)
		}
	}
	// `internal/web/backfill.go::lastMessageRuneLimit` = 400；理由本身要远小于它，
	// 因为 `report.Summary` 后面还会接模型自己那段总结。
	if n := len([]rune(reason)); n > 200 {
		t.Fatalf("转人工理由 %d 个码点，超出留给总结的额度", n)
	}
	note := serviceGapMessage(gaps)
	if !strings.Contains(note, "先别收工") {
		t.Fatalf("拒收消息必须明确说「先别收工」：%q", note)
	}
	for _, want := range []string{"docker compose ps", "mark_done", "verify_probe"} {
		if !strings.Contains(note, want) {
			t.Fatalf("拒收消息必须告诉它怎么拿到证据（缺 %q）：%q", want, note)
		}
	}
}

// TestServiceGapNoticesSurviveALongGapList 长缺口清单：`enumeratedNames` 的 60 字预算
// 仍要压得住，理由不许被撑爆（否则会挤掉模型自己的结论）。
func TestServiceGapNoticesSurviveALongGapList(t *testing.T) {
	gaps := []string{
		"mysql", "redis", "elasticsearch", "rabbitmq", "clickhouse", "prometheus", "grafana",
	}
	reason := serviceGapReason(gaps)
	if n := len([]rune(reason)); n > 200 {
		t.Fatalf("长清单下理由 %d 个码点，超出额度：%q", n, reason)
	}
	if !strings.Contains(reason, "…等") {
		t.Fatalf("超预算时必须折成「…等 N 个」：%q", reason)
	}
	if !strings.Contains(reason, "7 项") {
		t.Fatalf("折行后**总数**仍要如实说（不能只说点出来的那几个）：%q", reason)
	}
}

func TestActionsGatesTerminalOnUnaddressedServices(t *testing.T) {
	raw, err := os.ReadFile("actions.go")
	if err != nil {
		t.Fatalf("读 actions.go 失败：%v", err)
	}
	source := string(raw)
	for _, anchor := range []string{
		"a.unaddressedServices(summary, probe.Output)",
		"a.markServiceGapRefused()",
		"serviceGapReason(gaps)",
		"a.escalate(report, msgs, reason, false)",
		"appendMsg(msgs, msg(\"user\", serviceGapMessage(gaps)))",
	} {
		if !strings.Contains(source, anchor) {
			t.Errorf("`actions.go` 里找不到 %q —— 交付面闸门没接到终局上", anchor)
		}
	}
	gate := strings.Index(source, "a.unaddressedServices(summary, probe.Output)")
	success := strings.Index(source, "a.flow.Go(StateSuccess, a.ctx.SessionID, nil)")
	if gate < 0 || success < 0 || gate > success {
		t.Fatalf("闸门必须排在 StateSuccess 之前（gate=%d success=%d）", gate, success)
	}
}

func TestServiceGapRefusalDoesNotStealUndelivered(t *testing.T) {
	raw, err := os.ReadFile("actions.go")
	if err != nil {
		t.Fatalf("读 actions.go 失败：%v", err)
	}
	if got := strings.Count(string(raw), "report.Undelivered = pending"); got < 2 {
		t.Fatalf("两处终局都要交出对账结果，只找到 %d 处", got)
	}
}

// gapStore 是只记账的 `Store`（本组判据不碰真库）。
type gapStore struct {
	summaries []string
	states    []string
}

func (s *gapStore) Create(string, string, string, *pyjson.Object) {}
func (s *gapStore) SetState(_ string, state string, _ *int)       { s.states = append(s.states, state) }
func (s *gapStore) SetSummary(_ string, summary string)           { s.summaries = append(s.summaries, summary) }
func (s *gapStore) SetTokens(string, *pyjson.Object)              {}
func (s *gapStore) SetProjectFacts(string, *pyjson.Object)        {}
func (s *gapStore) Commands(string) []*pyjson.Object              { return nil }
func (s *gapStore) Patches(string) []*pyjson.Object               { return nil }

type gapRegistry struct {
	probe     tools.ToolResult
	probeArgs *[]*pyjson.Object
}

func (r gapRegistry) Schemas() []any { return nil }
func (r gapRegistry) Execute(name string, args *pyjson.Object, _ *Context) tools.ToolResult {
	if name == "verify_probe" {
		if r.probeArgs != nil {
			*r.probeArgs = append(*r.probeArgs, args)
		}
		return r.probe
	}
	return tools.ToolResult{OK: false, Output: "未注册的工具: " + name}
}

func gapAgent(kinds []string, probeOK bool, probeOutput string) (*Agent, *gapStore, *[]string) {
	items := make([]any, 0, len(kinds))
	for _, kind := range kinds {
		items = append(items, pyjson.NewObjectFrom(pyjson.F("kind", kind)))
	}
	store := &gapStore{}
	events := &[]string{}
	emit := func(kind string, _ *pyjson.Object) { *events = append(*events, kind) }
	deps := Deps{
		Registry: gapRegistry{probe: tools.ToolResult{OK: probeOK, Output: probeOutput}},
		Store:    store,
		Emit:     emit,
		RefreshFacts: func(project models.ProjectProfile) (models.ProjectProfile, *pyjson.Object, error) {
			return project, pyjson.NewObjectFrom(), nil
		},
		HarvestCase:  func(HarvestInput) (*pyjson.Object, error) { return pyjson.NewObjectFrom(), nil },
		HarvestIndex: func(*pyjson.Object) error { return nil },
	}
	ctx := &Context{
		SessionID:        "s-test",
		Project:          models.ProjectProfile{Root: "/proj", Stack: "node", DeployMethod: "unknown"},
		RequiredServices: items,
		ToolOutputChars:  4000,
	}
	a := &Agent{
		deps:            deps,
		ctx:             ctx,
		flow:            NewStateFlow(StateDiagnose, store, emit),
		usage:           map[string]int{"prompt_tokens": 0, "completion_tokens": 0},
		verdictEnabled:  false,
		toolOutputChars: 4000,
	}
	return a, store, events
}

// gapToolCall 造一次 `mark_done` 调用（summary 是模型自己写的那份）。
func gapToolCall(summary string) llm.ToolCall {
	return llm.ToolCall{
		ID:              "call-1",
		Name:            "mark_done",
		Arguments:       "{}",
		ParsedArguments: pyjson.NewObjectFrom(pyjson.F("summary", summary)),
	}
}

// pushedText 把这一轮推给模型的消息拼起来（用来断言"说了什么"）。
func pushedText(msgs []any) string {
	parts := make([]string, 0, len(msgs))
	for _, item := range msgs {
		parts = append(parts, messageContent(item))
	}
	return strings.Join(parts, "\n")
}

func TestOnMarkDoneRefusesTheFirstGapAndEscalatesTheSecond(t *testing.T) {
	a, store, _ := gapAgent(
		[]string{"mysql", "redis", "backend"},
		true,
		"验证未发现端口观测目标：本验证仅确认脚本执行路径",
	)
	accident := "前端已成功启动并访问正常。另需 MySQL:3306 建 ry-vue 库导入 SQL + " +
		"Redis 后方可用，后端需另行部署。"

	msgs := []any{}
	report := &Report{SessionID: "s-test"}
	if got := a.onMarkDone(gapToolCall(accident), &msgs, 7, report); got != nil {
		t.Fatalf("第一次带缺口必须回 nil（＝继续跑），却回了终态 %v", got.FinalState)
	}
	if a.flow.State != StateDiagnose {
		t.Errorf("拒收后必须回 DIAGNOSE 让它接着干，实际 %v", a.flow.State)
	}
	said := pushedText(msgs)
	for _, kind := range []string{"mysql", "redis", "backend"} {
		if !strings.Contains(said, kind) {
			t.Errorf("拒收消息必须点名 %q：%q", kind, said)
		}
	}
	if !strings.Contains(said, "先别收工") {
		t.Errorf("拒收消息必须明确说「先别收工」：%q", said)
	}
	if len(store.summaries) != 0 {
		t.Errorf("拒收时**不许**往 sessions.summary 写成功结论：%v", store.summaries)
	}

	msgs = []any{}
	report = &Report{SessionID: "s-test"}
	final := a.onMarkDone(gapToolCall(accident), &msgs, 8, report)
	if final == nil {
		t.Fatal("第二次仍带缺口必须转人工，却回了 nil（＝会一直空转）")
	}
	if final.FinalState != StateEscalate {
		t.Errorf("第二次必须落在 ESCALATE，实际 %v", final.FinalState)
	}
	if !strings.HasPrefix(final.Summary, "交付面未到齐") {
		t.Errorf("转人工理由必须顶格说清是交付面的事：%q", final.Summary)
	}
	for _, kind := range []string{"mysql", "redis", "backend"} {
		if !strings.Contains(final.Summary, kind) {
			t.Errorf("转人工理由必须点名 %q：%q", kind, final.Summary)
		}
	}
	if !strings.Contains(final.Summary, accident) {
		t.Errorf("模型自己那段总结不该被丢掉：%q", final.Summary)
	}
	if len(store.summaries) != 1 {
		t.Fatalf("转人工也要落库（会话记录与报告同一支），实际 %d 笔：%v",
			len(store.summaries), store.summaries)
	}
	if store.summaries[0] != final.Summary {
		t.Errorf("两个落点必须是同一段文本（v0.56.99 P0-② 的口径）:\n库=%q\n报告=%q",
			store.summaries[0], final.Summary)
	}
}

func TestOnMarkDonePassesWhenEverythingIsAddressed(t *testing.T) {
	a, store, _ := gapAgent([]string{"mysql", "redis", "backend"}, true, "ok")
	done := "MySQL 已建库并导入 ry-vue 的 SQL，Redis 已启动，后端在 8080 起好并返回真实数据。"

	msgs := []any{}
	report := &Report{SessionID: "s-test"}
	final := a.onMarkDone(gapToolCall(done), &msgs, 7, report)
	if final == nil {
		t.Fatal("交付面到齐时必须正常收工，却回了 nil")
	}
	if final.FinalState != StateHarvest {
		t.Errorf("应落在 HARVEST，实际 %v", final.FinalState)
	}
	if !strings.Contains(final.Summary, done) {
		t.Errorf("结论不该被改写：%q", final.Summary)
	}
	if strings.Contains(final.Summary, "交付面未到齐") {
		t.Errorf("没有缺口时不许插嘴：%q", final.Summary)
	}
	if len(store.summaries) != 1 {
		t.Fatalf("成功路径要落一次结论，实际 %d 笔", len(store.summaries))
	}
}

func TestOnMarkDoneKeepsOldBehaviourWithoutRequiredServices(t *testing.T) {
	a, _, _ := gapAgent(nil, true, "ok")
	selfAdmitted := "另需 MySQL 建库，Redis 未配置，后端需另行部署。"

	msgs := []any{}
	report := &Report{SessionID: "s-test"}
	final := a.onMarkDone(gapToolCall(selfAdmitted), &msgs, 7, report)
	if final == nil {
		t.Fatal("台账为空时闸门不许介入（会让既有金标全红）")
	}
	if final.FinalState != StateHarvest {
		t.Errorf("台账为空时必须照旧收工，实际 %v", final.FinalState)
	}
	if final.Summary != selfAdmitted {
		t.Errorf("台账为空时结论必须一字不改：%q", final.Summary)
	}
}
