package web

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
