package web_test

// 交付范围那条链的**结构面判据**（v0.56.76）。
//
// 为什么需要它（`go-lessons` 第 218 条：**判据在、分支没被走到**）：`SiblingRepos` 自己、
// 提示词那一段、`agent.Context` 那一格，都各有判据 —— 但"**会话起跑时真的调了它、真的把结果
// 交给了 Agent 上下文**"这件事**没有任何运行时判据**（跑一次真会话要 LLM 与网络，本机跑不了）。
// 少这一句，前面所有判据就都变成"只测了一个没人用的接口" —— 那正是这次事故的形状。
//
// 判据强度上限（如实登记，与 `backfill_wiring_test.go` 同一条）：这是**调用名 + 字段名**判据，
// 把调用写成 `if false { ... }`（死代码）时照样绿。它拦的是"谁把这条接线删了/漏了"。

import (
	"os"
	"strings"
	"testing"
)

func TestRunSessionWiresSiblingReposIntoTheAgentContext(t *testing.T) {
	const runSource = "../../internal/web/run.go"

	calls := calledNames(t, runSource)
	if calls["SiblingRepos"] == 0 {
		t.Error("`run.go` 里找不到 `SiblingRepos(` 调用 —— 交付面探测没接上，" +
			"「计划首项列交付范围」那整套就全落空了")
	}

	raw, err := os.ReadFile(runSource)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", runSource, err)
	}
	source := string(raw)
	if !strings.Contains(source, "SiblingRepos:") {
		t.Error("`run.go` 里找不到 `SiblingRepos:` 那一格 —— 探到了却没交给 Agent 上下文")
	}
	// 交付单元是**探测出来的**，不是写死的：必须真的用 `profile.Root` 当根去探。
	if !strings.Contains(source, "opts.Intake.SiblingRepos(profile.Root)") {
		t.Error("交付面必须以 `profile.Root` 为根探测（否则扫的不是这个工程）")
	}
	// v0.56.77：**计划审批那一刻再探一次**的探针也必须真的装上 —— 少这一句，
	// "真的要你勾选"就又退化成起跑时那一次，而那时目录常常还是空的
	// （2026-10-01 实测 `dir D:\yudao-test` = 0 个文件 ⇒ 一个前端都列不出来，
	//   用户原话「前端一个都没选择」）。探针也真的会调它：
	//   `LiveSession` 那一侧由 `scope_pick_internal_test.go` 判。
	if !strings.Contains(source, "session.SetScopeProbe(") {
		t.Error("`run.go` 里找不到 `session.SetScopeProbe(` —— 计划审批那一刻没人再探，" +
			"勾选框就永远不会出现")
	}
}

// TestRunSessionWiresRequiredServicesIntoTheAgentContext —— P0-④（v0.56.103）
// 「待交付的外部服务」那条链的**结构面判据**。
//
// 为什么需要它（与上面那条同一个理由，`go-lessons` 第 218 条：**判据在、分支没被走到**）：
// `agent.RequiredServices`（合成器）、`deps.ProbeServices`（只读探测）、
// `intake.ProxyTargets` / `intake.CapabilityEvidence`（另外两路证据）、
// `CollectRequiredServices`，每一件都各有判据 —— 但"**会话起跑真的算了它、真的把它交给了
// Agent 上下文**"以及"**源码落地那一刻真的有人再算一次**"这两件事，没有任何运行时判据
// （跑一次真会话要 LLM 与网络，本机跑不了）。少这两句，前面所有判据就都变成
// "只测了一个没人用的接口" —— 那正是这次事故的形状。
//
// 判据强度上限（如实登记，与同文件上一条逐字同口径）：这是**调用名 + 字段名**判据，
// 把调用写成 `if false { ... }`（死代码）时照样绿。它拦的是"谁把这条接线删了/漏了"。
// 真跑起来的那两条在 `requiredservices_internal_test.go`（源码落地 ⇒ 恰好推一条；
// 空目录 ⇒ 一条都不推）。
func TestRunSessionWiresRequiredServicesIntoTheAgentContext(t *testing.T) {
	const runSource = "../../internal/web/run.go"

	calls := calledNames(t, runSource)
	if calls["CollectRequiredServices"] == 0 {
		t.Error("`run.go` 里找不到 `CollectRequiredServices(` 调用 —— " +
			"「这个工程还需要哪些外部服务」根本没被算过，中间件就不会进到模型眼前")
	}
	if calls["requiredServicesLanded"] == 0 {
		t.Error("`run.go` 里找不到 `requiredServicesLanded(` —— " +
			"「源码落地才重探」那道便宜闸没接上（每 15 秒 RGlob 一次 Spring 配置是不可接受的）")
	}

	raw, err := os.ReadFile(runSource)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", runSource, err)
	}
	source := string(raw)
	if !strings.Contains(source, "RequiredServices:") {
		t.Error("`run.go` 里找不到 `RequiredServices:` 那一格 —— 算出来了却没交给 Agent 上下文（首条消息那一半）")
	}
	// 第二条探针必须在 `StartScopeWatcher` 的**构造参数**里（晚装会撞上"第一拍就收工"，见
	// `scopewatch.go::StartScopeWatcher` 的注释）—— 所以源码里那一处必须能看到落地判据
	// 与合成器同时出现在 `StartScopeWatcher(` 之后。
	if !strings.Contains(source, "StartScopeWatcher(session, func() []*pyjson.Object {") {
		t.Error("`run.go` 里 `StartScopeWatcher(` 的调用形状变了 —— " +
			"第二条探针（源码落地后重探）必须作为**构造参数**传入")
	}
}
