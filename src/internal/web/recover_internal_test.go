package web

// v0.56.109（架构审查 P0-②）：**会话内部的 panic 不许崩掉整个引擎**。
//
// 为什么这条必须有：`RunSession` 返回的那个闭包跑在 `LiveSession.Start` 起的 goroutine 里
// （`live.go:827`），那个 goroutine 没有 recover，`agent.Run` 里也一个都没有（架构审查
// 逐文件核过）。于是 agent / tools / store 任何一处 panic 都是**整个进程退出** ——
// 用户看到的是「引擎没了、正在跑的其它会话全断」，而真实原因（某个工具的空指针）一条
// 都没留下。
//
// 判据落在三件事上：
//   - 不 panic 到调用方（`runSessionSafely` 必须兜住）；
//   - 交回的是一份**有内容**的 ERROR 结果（不是空对象、不是 nil）；
//   - 事件队列里留一句解释（否则前端时间线上什么都不显示，用户只看到会话突然结束）。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/deps"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/selfcheck"
)

// panicOptions 造一份"准备阶段会炸"的 Runner 选项。
//
// 触发点选 `CollectEnv`：它是**注入点**（`func() *envfingerprint.Fingerprint`），
// 造一个"进去就 panic"的假件最省事，而且它就在准备阶段中间 —— 前面
// `store.Open` / `PrepareProject` / `recordStarted` 都已经真跑过了，
// 于是这条判据顺带证明"半路炸掉也不会把已经写下的东西弄乱"。
func panicOptions(t *testing.T) SessionRunnerOptions {
	t.Helper()
	opts := SessionRunnerOptions{
		Home:   t.TempDir(),
		Config: map[string]any{},
		CollectEnv: func() *envfingerprint.Fingerprint {
			panic("准备阶段炸了")
		},
	}
	opts.Intake = intake.System(intake.SystemOptions{GateEnv: func(string) string { return "" }})
	return opts
}

// TestRunSessionSafelySurvivesAPanic 是 recover 的行为判据。
//
// 直接调 `runSessionSafely`（不经过 `Start` 的 goroutine）：goroutine 里的 panic 会直接
// 杀掉测试进程，那样判据既看不出"兜住了"也看不出"兜在哪一层"。
func TestRunSessionSafelySurvivesAPanic(t *testing.T) {
	root := t.TempDir()
	session := NewLiveSession("spanic0001", root, "", nil, nil,
		map[string]any{"approval": map[string]any{"timeout_s": 1}})

	ctx, result := runSessionSafely(panicOptions(t), session, t.TempDir())
	if ctx != nil {
		t.Errorf("panic 之后不该交出工具上下文（收尾那段 finally 会去写半截 sidecar）")
	}
	if result == nil {
		t.Fatal("panic 之后必须交回一份结果（nil 会让前端只看到一句『Runner 没有返回结果』）")
	}
	state, _ := result.Get("state")
	if state != "ERROR" {
		t.Errorf("panic 必须折成 ERROR，实际 %v", state)
	}
	summary, _ := result.Get("summary")
	text, _ := summary.(string)
	if !strings.Contains(text, "内部错误终止") {
		t.Errorf("摘要要说明是内部错误终止，实际 %q", text)
	}
	if !strings.Contains(text, "准备阶段炸了") {
		t.Errorf("摘要要带上 panic 的原文（否则线上无从定位），实际 %q", text)
	}
	// 事件队列：必须留一句解释，而且要点名"已隔离"。
	// ⚠ 走 `Queue().Snapshot()` 而不是总线订阅：`Push` 的落点是事件队列
	// （`queue.Push`），总线是**入口**不是出口。
	found := false
	for _, item := range session.Queue().Snapshot() {
		if kind, _ := item.Get("type"); kind != "state_warning" {
			continue
		}
		payload, _ := item.Get("payload")
		object, ok := payload.(*pyjson.Object)
		if !ok {
			continue
		}
		message, _ := object.Get("message")
		line, _ := message.(string)
		if strings.Contains(line, "准备阶段炸了") && strings.Contains(line, "已隔离") {
			found = true
		}
	}
	if !found {
		t.Errorf("事件队列里应当有一条说明（已隔离 + panic 原文），实际 %d 条事件",
			len(session.Queue().Snapshot()))
	}
}

// TestRunSessionSafelyReturnsNormallyWhenNothingPanics 反证：没 panic 时不许改行为。
//
// 没有这一条，把 `runSessionSafely` 写成"永远回 ERROR + 内部错误终止"也能让上面那条绿。
//
// 走的是**无法读取的目录**：`BuildProfile` 的探测会回一条普通的 error，
// 于是 `runSessionInner` 正常走 `errorResult(err)` —— 这正是"出错但不 panic"的那条路，
// 它必须**不**被折成"内部错误终止"。
func TestRunSessionSafelyReturnsNormallyWhenNothingPanics(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatal(err)
	}
	compose := filepath.Join(project, "docker-compose.yml")
	if err := os.WriteFile(compose, []byte("services: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	session := NewLiveSession("snormal001", project, "", nil, nil,
		map[string]any{"approval": map[string]any{"timeout_s": 1}})
	opts := SessionRunnerOptions{
		Home:       t.TempDir(),
		Config:     map[string]any{},
		Selfcheck:  selfcheck.System(selfcheck.SystemOptions{GateEnv: func(string) string { return "" }}),
		Deps:       deps.System(deps.SystemOptions{GateEnv: func(string) string { return "" }}),
		CollectEnv: func() *envfingerprint.Fingerprint { return &envfingerprint.Fingerprint{} },
	}
	opts.Intake = intake.System(intake.SystemOptions{
		GateEnv: func(string) string { return "" },
	})

	_, result := runSessionSafely(opts, session, t.TempDir())
	if result == nil {
		t.Fatal("正常路径也必须交回一份结果")
	}
	summary, _ := result.Get("summary")
	text, _ := summary.(string)
	if strings.Contains(text, "内部错误终止") {
		t.Errorf("没 panic 时不该走 panic 那条兜底，实际 %q", text)
	}
	if !strings.Contains(text, "AgentDepsFor 未装配") {
		t.Errorf("普通错误应当原样回报，实际 %q", text)
	}
}
