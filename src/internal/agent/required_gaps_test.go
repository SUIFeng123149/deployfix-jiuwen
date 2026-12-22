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

// serviceGapAgent 建一个只带交付面台账的 Agent —— `unaddressedServices` 只读这几格，
// 不碰 `deps` / `flow`（与 `delivery_test.go::deliveryAgent` 同一种最小构造）。
func serviceGapAgent(kinds ...string) *Agent {
	items := make([]any, 0, len(kinds))
	for _, kind := range kinds {
		items = append(items, pyjson.NewObjectFrom(pyjson.F("kind", kind)))
	}
	return &Agent{ctx: &Context{RequiredServices: items}}
}

// TestUnaddressedServicesIsEmptyWithoutRequiredServices 是**既有行为零变化**的判据：
// 台账为空（所有既有金标用例都走这条）⇒ 恒回 nil ⇒ 终局一个字都不加。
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
		// 关键反证：即使模型自己招了，只要**这台工程没有外部服务交付面**，本闸门不许插嘴
		// —— 否则 agent 金标里那些「未安装」305 次的用例会被大面积误伤。
		a := &Agent{ctx: &Context{}}
		if got := a.unaddressedServices("另需 MySQL 建库，Redis 未配置", "ok"); got != nil {
			t.Fatalf("台账为空时必须回 nil，得到 %#v", got)
		}
	})
}

// TestUnaddressedServicesCatchesTheRealAccident 是**事故现场逐字复现**：
// 项目是 RuoYi-Vue3 前端单仓，台账探测到 `mysql` + `redis` + `backend`（第四证据源给的后端指针），
// 而模型的终局总结正是 `s9a53d4386f` 里那句自认。
func TestUnaddressedServicesCatchesTheRealAccident(t *testing.T) {
	a := serviceGapAgent("mysql", "redis", "backend")
	// 逐字来自真机事故 s9a53d4386f 的 summary 自认 + 那次 verify_probe 的输出（只有前端 200）。
	summary := "前端已成功启动并访问正常。另需 MySQL:3306 建 ry-vue 库导入 SQL + Redis 后方可用，" +
		"后端需另行部署。"
	probe := "验证未发现端口观测目标：本验证仅确认脚本执行路径"
	gaps := a.unaddressedServices(summary, probe)
	want := []string{"mysql", "redis", "backend"}
	if strings.Join(gaps, ",") != strings.Join(want, ",") {
		t.Fatalf("三个交付单元都该被判为「没交代」，want %v got %v", want, gaps)
	}
}

// TestUnaddressedServicesAcceptsRuntimeEvidence 命题 ①②③：**不是模型说的**那三路证据一到，
// 就不许再报缺口（防假警报）。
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

// TestUnaddressedServicesTellDoneFromConfession 是**本闸门的核心区分力**：
// 同一批 kind，模型"说做了"⇒ 放行；模型"说自己没做/还要做"⇒ 报缺口。
// 两句都提到 mysql，差别只在**有没有缺口措辞**。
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

// TestUnaddressedServicesHonoursAnApprovedExclusion 命题 ⑤：
// 用户批准的范围里**明确**写了本轮不做它 ⇒ 不算缺口（与 `delivery.go` 同一口径）。
// 但**必须与 kind 同句**才作数 —— 只写"阶段1 启动中间件"不构成对 Redis 的排除。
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

// TestMarkServiceGapRefusedIsTwoLevel 是**两级护栏**本身的判据：
// 第一次回 false（拒一次、让它接着干），此后恒回 true（转人工）。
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

// TestServiceGapNoticesLeadTheSummary 篇幅判据：
// 转人工理由必须留在 `deployed.json` 的 `last_message`（400 字）那一刀之内，
// 且两个消息都要点名具体是哪几项 —— 只说"有缺口"对用户没有价值。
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
	// 必须给出**下一步怎么做**，而不是只说"不合格" —— 事故里的 agent 正是因为无路可走
	// 才去造 nginx 壳假装成功。
	for _, want := range []string{"docker compose ps", "mark_done", "verify_probe"} {
		if !strings.Contains(note, want) {
			t.Fatalf("拒收消息必须告诉它怎么拿到证据（缺 %q）：%q", want, note)
		}
	}
}

// TestServiceGapNoticesSurviveALongGapList 长缺口清单：`enumeratedNames` 的 60 字预算
// 仍要压得住，理由不许被撑爆（否则会挤掉模型自己的结论）。
func TestServiceGapNoticesSurviveALongGapList(t *testing.T) {
	// 名字要长到真的超过 `noticeListBudget`=60 —— 短名字（mysql/redis/…）加起来才 55，
	// 那样测的是"刚好放得下"，碰不到折行那一支。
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

// TestActionsGatesTerminalOnUnaddressedServices 是**接线守卫**：
// 判据再准，只要 `onMarkDone` 里没接这一句，整个 P2-⑥ 就是"一个没人调用的函数"。
//
// ⚠ 强度上限（如实登记）：这是**源码字符串**判据，把这几句写成 `if false {}` 里的死代码
// 照样能绿。它拦的是"删掉接线"与"改回只贴报告"这两类倒退，不证明闸门真的生效
// —— 生效与否由上面那组真值表判据钉。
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
	// 闸门必须在 `probe.OK` 那一支里、且**先于** SUCCESS（否则等于没拦）。
	gate := strings.Index(source, "a.unaddressedServices(summary, probe.Output)")
	success := strings.Index(source, "a.flow.Go(StateSuccess, a.ctx.SessionID, nil)")
	if gate < 0 || success < 0 || gate > success {
		t.Fatalf("闸门必须排在 StateSuccess 之前（gate=%d success=%d）", gate, success)
	}
}

// TestServiceGapRefusalDoesNotStealUndelivered 回归守卫：
// P2-⑥ 插进 `onMarkDone` 之后，`report.Undelivered = pending` 必须仍在**两处终局**各出现一次
// —— `internal/web/run.go::terminalIncomplete` 读的就是它（决定 `last_result` 是不是 `partial`）。
func TestServiceGapRefusalDoesNotStealUndelivered(t *testing.T) {
	raw, err := os.ReadFile("actions.go")
	if err != nil {
		t.Fatalf("读 actions.go 失败：%v", err)
	}
	if got := strings.Count(string(raw), "report.Undelivered = pending"); got < 2 {
		t.Fatalf("两处终局都要交出对账结果，只找到 %d 处", got)
	}
}

// ── 真跑 `onMarkDone` 的行为判据 ─────────────────────────────────────────────
//
// 上面那条接线守卫只是**源码字符串**，把闸门写成 `if false {}` 里的死代码照样绿。
// 这一组真调 `onMarkDone`：台账有缺口时**第一次必须回 nil**（＝主循环继续，
// `agent.go:426-433` 那句 `if final := a.onMarkDone(...); final != nil` 才决定退不退），
// 第二次必须带着缺口转人工。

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

// gapRegistry 让内部那次 `verify_probe` 回一个可指定的结果。
//
// `probeArgs`（v0.56.110 起）非 nil 时把**这次 verify_probe 收到的参数**逐份记下来：
// P0-② 的判据要证明 `mark_done` 里写的验证目标真的透到了工具入口，而不是只改了 schema。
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

// gapAgent 组装一个够跑完 `onMarkDone` 两个分支的 Agent（**绕开 `New`**：
// 这里的判据只关心闸门，不需要走 `Require()` 的 19 点注入面）。
//
// `verdict_on_escalate=false`：终局判定是另一次 LLM 调用，与本闸门无关，
// 关掉它才能让「第二次转人工」这条路的判据不依赖任何 LLM 假件。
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
		// 成功那条路会走到沉淀案例（`harvestCase`）：本组判据只关心闸门，
		// 给一对空实现即可 —— 落地案例本身由别的判据钉。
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

// TestOnMarkDoneRefusesTheFirstGapAndEscalatesTheSecond 是本闸门的**行为判据**：
// 事故现场（mysql/redis/backend 全没交代）走一遍 `onMarkDone`。
//
//   - 第一次：必须回 nil（＝主循环继续，agent 还有预算去真的把服务配上），
//     状态回 DIAGNOSE，且推给模型的那句话里点名了三个缺口、并给出"怎么拿运行时证据"。
//   - 第二次：必须回一份终态为 ESCALATE 的报告，理由顶格点名缺口，
//     且 `sessions.summary` 那本账跟着一起变（不能只改报告）。
func TestOnMarkDoneRefusesTheFirstGapAndEscalatesTheSecond(t *testing.T) {
	a, store, _ := gapAgent(
		[]string{"mysql", "redis", "backend"},
		true, // ← 关键：verify_probe **回 ok**（事故里正是"服务能打开"骗过了终局）
		"验证未发现端口观测目标：本验证仅确认脚本执行路径",
	)
	accident := "前端已成功启动并访问正常。另需 MySQL:3306 建 ry-vue 库导入 SQL + " +
		"Redis 后方可用，后端需另行部署。"

	// ── 第一次：拒 ──────────────────────────────────────────────────────────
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

	// ── 第二次：转人工 ──────────────────────────────────────────────────────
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

// TestOnMarkDonePassesWhenEverythingIsAddressed 是**反证**：同样的三件交付单元，
// 只要模型在总结里逐条交代了、且没有自陈缺口，闸门一个字都不许插嘴
// —— 终局必须照旧走到 SUCCESS/HARVEST，报告文本里不许出现"交付面未到齐"。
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

// TestOnMarkDoneKeepsOldBehaviourWithoutRequiredServices 是**既有行为零变化**的行为反证：
// 台账为空（所有既有金标用例的形状）时，即使模型自己在总结里招了，
// 终局也必须照旧 SUCCESS/HARVEST、结论一字不改
// —— `agent` 域 90 条金标逐字节不变的前提就是这一条。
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
