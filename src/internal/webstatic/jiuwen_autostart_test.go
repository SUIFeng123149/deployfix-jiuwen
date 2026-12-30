package webstatic_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/webstatic"
)

func TestJiuwenHasNoManualStartControl(t *testing.T) {
	data, err := webstatic.System(systemOptions(nil)).Index()
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	for _, unwanted := range []string{
		"jiuwenStartBtn",
		"startJiuwenWorkflow",
		"运行四 Agent 检查",
		"重新运行四 Agent 检查",
	} {
		if strings.Contains(page, unwanted) {
			t.Errorf("openJiuwen 应在项目接入后自动运行，界面不应保留 %q", unwanted)
		}
	}
	if !strings.Contains(page, "接入项目后自动运行") {
		t.Error("界面应明确告知 openJiuwen 在接入项目后自动运行")
	}
}

func TestOptionalJiuwenFeaturesDoNotKeepHealthPending(t *testing.T) {
	data, err := webstatic.System(systemOptions(nil)).Index()
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	start := strings.Index(page, "function renderHealthButton() {")
	end := strings.Index(page[start:], "/* 首屏检查：")
	if start < 0 || end < 0 {
		t.Fatal("missing top-bar health renderer")
	}
	body := page[start : start+end]
	for _, optional := range []string{"jiuwen.sandbox", "jiuwen.memory"} {
		if strings.Contains(body, optional) {
			t.Errorf("optional feature %s must not keep the authenticated model on 待处理", optional)
		}
	}
	cardStart := strings.Index(page, "function renderJiuwenSettingsCard(body) {")
	cardEnd := strings.Index(page[cardStart:], "/* 存储位置")
	if cardStart < 0 || cardEnd < 0 {
		t.Fatal("missing openJiuwen settings card")
	}
	card := page[cardStart : cardStart+cardEnd]
	for _, required := range []string{
		`featureState(data.sandbox, "未连接")`,
		`featureState(data.memory, "本地降级")`,
		`<div class="k">状态</div><div>${esc(overallState)}</div>`,
	} {
		if !strings.Contains(card, required) {
			t.Errorf("optional feature status should stay separate from model readiness; missing %q",
				required)
		}
	}
	if strings.Contains(card, "unavailable.length ? \"待处理\"") {
		t.Error("optional sandbox/memory availability must not overwrite the overall model status")
	}
}

func TestSavedLLMSettingsRefreshPendingConfiguration(t *testing.T) {
	data, err := webstatic.System(systemOptions(nil)).Index()
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	save := strings.Index(page, "async function saveSettings()")
	refresh := strings.Index(page, "await checkLlmFirstRun();")
	end := strings.Index(page, "$(\"setSave\").onclick = saveSettings;")
	if save < 0 || refresh < 0 || end < 0 || !(save < refresh && refresh < end) {
		t.Error("保存模型设置后必须重新读取 /llm 并刷新顶栏待处理提示")
	}
	verify := strings.Index(page[save:end], "await verifyLlmConfiguration();")
	if verify < 0 || !strings.Contains(page, `title: _llmVerified === false ? "模型认证失败" : "配置模型"`) {
		t.Error("保存模型设置后必须验证认证，并在失败时明确显示认证失败")
	}
}

func TestProjectReadyRefreshesJiuwenInspector(t *testing.T) {
	data, err := webstatic.System(systemOptions(nil)).Index()
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	ready := strings.Index(page, "case \"project_ready\":")
	end := strings.Index(page, "case \"project_facts\":")
	refreshAt := -1
	if ready >= 0 && end > ready {
		relative := strings.Index(page[ready:end], "refreshJiuwenStatus(false);")
		if relative >= 0 {
			refreshAt = ready + relative
		}
	}
	if ready < 0 || refreshAt < 0 || end < 0 ||
		!(ready < refreshAt && refreshAt < end) {
		t.Error("项目接入后必须刷新 openJiuwen 右侧状态，不能停在接入前快照")
	}
}

func TestJiuwenReconnectUsesStatusProgressAndSessionScopedCursor(t *testing.T) {
	data, err := webstatic.System(systemOptions(nil)).Index()
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	for _, required := range []string{
		"Array.isArray(S.jiuwen.agent_progress)",
		"status: row.status === \"ready\" ? \"pending\"",
		"if (S.jiuwenEventSession !== session)",
		"`/api/v1/jiuwen/runs/${encodeURIComponent(runID)}/events?after=` +",
		"if (runID !== String(S.jiuwenRunId || \"\")) return;",
		"S.jiuwenAgents = {};",
		"if (event.type === \"agent_started\")",
		"S.jiuwenBeginSeq = Number(S.jiuwenSeq || 0);",
		"type === \"agent_step\" && payload.agent",
		"progress.find(row => row && row.status === \"running\")",
		"if (progress.length && belongsToCurrent &&\n      !staleBegin && statusSeq >= beginSeq)",
		"const localSeq = Number(previous.seq || 0);",
		"payloadSeq < localSeq",
		`url.searchParams.set("session", sessionId)`,
		"function attachSession(sessionId, mission, locationHint)",
		"markLocalSession(sessionId, locationHint);",
		"await refreshJiuwenStatus(false, true);",
		`sessionStorage.setItem("df.session", sessionId)`,
		`sessionStorage.getItem("df.session")`,
		`new URLSearchParams(location.search).has("session")`,
		"url.searchParams.delete(\"session\");",
		"history.replaceState(null, \"\", url.pathname + url.search + url.hash);",
	} {
		if !strings.Contains(page, required) {
			t.Errorf("reconnect must restore authoritative Agent progress; missing %q", required)
		}
	}
	attach := strings.Index(page, "function attachSession(")
	relativeReset := strings.Index(page[attach:], "clearJiuwenProjectState();")
	relativeStatus := strings.Index(page[attach:], "refreshJiuwenStatus(false);")
	if attach < 0 || relativeReset < 0 || relativeStatus < 0 ||
		relativeReset > relativeStatus {
		t.Error("switching sessions must discard the previous workflow snapshot before fetching the new one")
	}
}

func TestJiuwenInspectorRejectsAnotherProjectsCompletion(t *testing.T) {
	data, err := webstatic.System(systemOptions(nil)).Index()
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	for _, required := range []string{
		"const belongsToCurrent = !expected || !current ||",
		"function clearJiuwenProjectState()",
		"clearJiuwenProjectState();",
		"resetJiuwenForNewSession();",
		"function jiuwenOwnsRun(payload)",
		"if (!jiuwenOwnsRun(payload)) return;",
		"if (!belongsToCurrent && current)",
		"function jiuwenOwnsExpectedRoot(payload)",
		"if (!jiuwenOwnsExpectedRoot(payload)) return;",
		"const sessionGeneration = S.jiuwenSessionGeneration;",
		"if (sessionGeneration !== S.jiuwenSessionGeneration) return;",
		`$("jiuwenWorkflow").textContent = "等待本次项目接入";`,
		`const inFlight = S.jiuwen && S.jiuwen.status === "running";`,
		"let status = row.status || (inFlight ? \"pending\" : \"idle\");",
		"status === \"skipped\" ? \"–\"",
	} {
		if !strings.Contains(page, required) {
			t.Errorf("new intake must not show another project's Agent snapshot; missing %q",
				required)
		}
	}
}

func TestJiuwenHistoryRestoreUsesReadOnlyStatusSnapshot(t *testing.T) {
	data, err := webstatic.System(systemOptions(nil)).Index()
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	for _, required := range []string{
		"async function refreshJiuwenStatus(probe, statusOnly = false)",
		"const shouldProbe = !statusOnly && (probe || !fetched);",
		"shouldProbe ? \"/jiuwen/probe\" :",
		"`/jiuwen/runs/${encodeURIComponent(requestedRun)}/status`",
		"await refreshJiuwenStatus(false, true);",
	} {
		if !strings.Contains(page, required) {
			t.Errorf("history restore must read the workflow snapshot without probing; missing %q", required)
		}
	}
	history := strings.Index(page, "async function openHistory(row) {")
	end := strings.Index(page[history:], "/* ── 初始化")
	if history < 0 || end < 0 {
		t.Fatal("missing openHistory restore path")
	}
	restore := page[history : history+end]
	if strings.Contains(restore, "refreshJiuwenStatus(true)") {
		t.Error("openHistory must not replace workflow progress with an environment probe")
	}
}

func TestSessionResetPreservesPageTokenOnRefresh(t *testing.T) {
	data, err := webstatic.System(systemOptions(nil)).Index()
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	reset := strings.Index(page, "function resetChatState() {")
	end := strings.Index(page[reset:], "function paintWelcome() {")
	if reset < 0 || end < 0 {
		t.Fatal("missing session reset path")
	}
	body := page[reset : reset+end]
	if !strings.Contains(body, "url.searchParams.delete(\"session\");") ||
		strings.Contains(body, "history.replaceState(null, \"\", location.pathname)") {
		t.Error("resetting a session must remove only ?session= and preserve the page token")
	}
}

func TestJiuwenRestoreStartsWithPendingUntilSnapshotArrives(t *testing.T) {
	data, err := webstatic.System(systemOptions(nil)).Index()
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	restore := strings.Index(page, "function showJiuwenRestoring() {")
	status := strings.Index(page, "async function refreshJiuwenStatus(probe, statusOnly = false) {")
	if restore < 0 || status < 0 || restore >= status {
		t.Fatal("missing the history restore placeholder")
	}
	body := page[restore:status]
	if strings.Contains(body, `textContent = "正在恢复 Agent 状态"`) {
		t.Error("restoring a new session must not present the old all-running placeholder")
	}
	for _, required := range []string{
		"S.jiuwen = null;",
		"status: \"pending\"",
		"renderJiuwenAgents(Object.values(S.jiuwenAgents));",
	} {
		if !strings.Contains(body, required) {
			t.Errorf("restore must preserve a neutral pending state; missing %q", required)
		}
	}
	history := strings.Index(page, "async function openHistory(row) {")
	end := strings.Index(page[history:], "/* ── 初始化")
	if history < 0 || end < 0 {
		t.Fatal("missing openHistory restore path")
	}
	historyBody := page[history : history+end]
	if !strings.Contains(historyBody, "showJiuwenRestoring();") ||
		!strings.Contains(historyBody, "await refreshJiuwenStatus(false, true);") {
		t.Error("history restore must show loading until the authoritative status arrives")
	}
}

func TestJiuwenProgressOnlyMovesAlongObservedBoundaries(t *testing.T) {
	data, err := webstatic.System(systemOptions(nil)).Index()
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	start := strings.Index(page, "function showJiuwenRestoring() {")
	end := strings.Index(page, "function jiuwenStatusFromPayload(data) {")
	if start < 0 || end < 0 || start >= end {
		t.Fatal("missing the Agent progress renderer")
	}
	progress := page[start:end]
	for _, required := range []string{
		"showJiuwenRestoring() {",
		"status: \"pending\"",
		`$("jiuwenWorkflow").textContent = "等待接入项目"`,
	} {
		if !strings.Contains(progress, required) {
			t.Errorf("new projects must start pending instead of all-running; missing %q",
				required)
		}
	}
	upsertStart := strings.Index(page, "function upsertJiuwenAgent(event) {")
	upsertEnd := strings.Index(page, "function handleJiuwenEvent(item) {")
	if upsertStart < 0 || upsertEnd <= upsertStart {
		t.Fatal("missing the Agent event state reducer")
	}
	upsert := page[upsertStart:upsertEnd]
	for _, required := range []string{
		"event.type === \"agent_completed\" && !S.jiuwenAgents[event.agent]",
		"if (current.status !== \"running\") return;",
	} {
		if !strings.Contains(upsert, required) {
			t.Errorf("late or repeated Agent events must not leak across phases; missing %q",
				required)
		}
	}
}

func TestDeployConfirmationKeepsTheDetectedProjectSource(t *testing.T) {
	data, err := webstatic.System(systemOptions(nil)).Index()
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	render := strings.Index(page, "function renderAsk(data, text) {")
	if render < 0 {
		t.Fatal("missing the ask response renderer")
	}
	renderEnd := strings.Index(page[render:], "/* v0.56.43")
	if renderEnd < 0 {
		t.Fatal("missing the end of the ask response renderer")
	}
	if !strings.Contains(page[render:render+renderEnd],
		`S.askLocation = String((data && data.location) || "");`) {
		t.Error("the first ask response must retain the location shown to the user")
	}
	confirm := strings.Index(page, "function confirmCard(data, text) {")
	if confirm < 0 {
		confirm = strings.Index(page, "function confirmCard(data, text, preferredDir = \"\") {")
	}
	confirmEnd := strings.Index(page[confirm:], "/* ── 进度卡")
	if confirm < 0 || confirmEnd < 0 {
		t.Fatal("missing the deployment confirmation handler")
	}
	body := page[confirm : confirm+confirmEnd]
	for _, required := range []string{
		"confirm: true, deploy_dir: deployDir,",
		"...(S.askLocation ? { project: S.askLocation } : {}),",
		"...(S.askTargetDir ? { target_dir: S.askTargetDir } : {}),",
	} {
		if !strings.Contains(body, required) {
			t.Errorf("confirmed deployment must resend the detected source; missing %q", required)
		}
	}
	if strings.Index(body, "project: S.askLocation") <
		strings.Index(body, "confirm: true, deploy_dir: deployDir,") {
		t.Error("the project source must be bound to the same confirmed request")
	}
}

func TestSessionDeepLinkRestoresLiveAndHistoryRows(t *testing.T) {
	data, err := webstatic.System(systemOptions(nil)).Index()
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	start := strings.Index(page, "async function openSessionDeepLink(sessionId) {")
	end := strings.Index(page, "function renderSessionLists(rows) {")
	if start < 0 || end < 0 || start >= end {
		t.Fatal("missing the session query deep-link restore path")
	}
	restore := page[start:end]
	for _, required := range []string{
		"const rows = await loadHistory();",
		"rows.find(candidate => candidate.id === sessionId)",
		"if (row.running) resumeLive(row); else openHistory(row);",
		"找不到页面地址里的会话",
	} {
		if !strings.Contains(restore, required) {
			t.Errorf("session deep link must restore live/history rows; missing %q", required)
		}
	}
	if !strings.Contains(page, `(new URLSearchParams(location.search).get("session") || "").trim()`) ||
		!strings.Contains(page, "await openSessionDeepLink(deepLinkSession);") {
		t.Error("boot must resolve ?session= after the authenticated session list is available")
	}
}
