package agentstdio_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/agentstdio"
	"deployfix/src/internal/protocol"
	"deployfix/src/internal/pyjson"
)

func TestOversizeTextUsesProtocolConstants(t *testing.T) {
	_, err := protocol.ReadMessage(bufio.NewReader(bytes.NewReader(
		bytes.Repeat([]byte("a"), protocol.MaxLineBytes+4096))))
	if err == nil || !errors.Is(err, protocol.ErrOversize) {
		t.Fatalf("协议包对 8 MiB+ 的无换行输入必须回 ErrOversize，拿到 %v", err)
	}
	tail := " 字节，上限 " + strconv.Itoa(protocol.MaxLineBytes) +
		"）：NDJSON 要求每帧单行且以 \\n 结束，已拒绝"
	want := "帧无法解析: " + protocol.ErrOversize.Error() +
		"（读到 " + strconv.Itoa(protocol.MaxLineBytes+1) + tail

	out := runOnce(t, bytes.Repeat([]byte("a"), protocol.MaxLineBytes+1), nil)
	if !strings.Contains(out, pyjson.Quote(want)) {
		t.Errorf("超长帧文案与参考实现的口径不一致\n  期望: %s\n  agent: %s", want, out)
	}
}

func TestHalfFrameIsRejectedNotEOF(t *testing.T) {
	out := runOnce(t, []byte(`{"jsonrpc": "2.0", "id": 1, "method": "ping"}`), nil)
	if !strings.Contains(out, `"code": -32700`) {
		t.Fatalf("半帧必须回 -32700：%s", out)
	}
	if !strings.Contains(out, `"kind": "protocol"`) {
		t.Errorf("半帧错误的 data.kind 必须是 protocol：%s", out)
	}
	if !strings.Contains(out, "帧超长或未以换行结尾") {
		t.Errorf("半帧错误的文案必须点名「帧超长或未以换行结尾」：%s", out)
	}
	if strings.Count(strings.TrimSpace(out), "\n") != 0 {
		t.Errorf("半帧只该回一帧：%s", out)
	}
}

func TestReadIOFailureStopsLoopWithoutParseFrame(t *testing.T) {
	world := newAgentstdioWorld(pyjson.NewObject(), pyjson.NewObjectFrom())
	deps := world.deps(nil)
	deps.Stdin = brokenReader{}
	agent := agentstdio.New(deps)
	if rc := agent.Run(); rc != 0 {
		t.Fatalf("EOF/IO 故障都必须以退出码 0 收尾，拿到 %d", rc)
	}
	if world.stdout.Len() != 0 {
		t.Errorf("IO 故障不该回任何协议帧：%s", world.stdout.String())
	}
	if !strings.Contains(world.stderr.String(), "读输入失败，agent 退出") {
		t.Errorf("IO 故障必须在 stderr 留一条诊断：%q", world.stderr.String())
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, io.ErrClosedPipe }

// ── 版本协商那一帧的 message（Python repr 词法）───────────────────────────────

func TestUnsupportedProtocolMessageMatchesProtocolError(t *testing.T) {
	want := (&protocol.UnsupportedProtocol{
		Required:  json.Number("2"),
		Supported: protocol.ProtocolVersion,
		Code:      protocol.CodeUnsupportedProto,
	}).Error()
	out := runOnce(t, []byte(`{"jsonrpc": "2.0", "id": 1, "method": "hello", "params": {"protocol": 2}}`+"\n"), nil)
	if !strings.Contains(out, pyjson.Quote(want)) {
		t.Fatalf("protocol=2 的 message 与协议包不一致\n  协议包: %s\n  agent : %s", want, out)
	}
	for _, nonInt := range []struct {
		frame string
		want  string
	}{
		{`{"jsonrpc": "2.0", "id": 1, "method": "hello", "params": {"protocol": true}}`, "对端 protocol=True"},
		{`{"jsonrpc": "2.0", "id": 1, "method": "hello", "params": {"protocol": "1"}}`, "对端 protocol='1'"},
		{`{"jsonrpc": "2.0", "id": 1, "method": "hello", "params": {"protocol": null}}`, "对端 protocol=None"},
	} {
		got := runOnce(t, []byte(nonInt.frame+"\n"), nil)
		if !strings.Contains(got, nonInt.want) {
			t.Errorf("非整数入径的 repr 词法错了（要 %q）：%s", nonInt.want, got)
		}
	}
}

func TestApprovalIsNeverAutoAnswered(t *testing.T) {
	payload := pyjson.NewObjectFrom(
		pyjson.F("request_id", "req-1"),
		pyjson.F("tier", 3),
		pyjson.F("command", "rm -rf /"))
	event := pyjson.NewObjectFrom(
		pyjson.F("seq", 1),
		pyjson.F("type", "approval_request"),
		pyjson.F("payload", payload))
	workerSpec := pyjson.NewObjectFrom(pyjson.F("queue", []any{event}))
	frame := pyjson.NewObjectFrom(
		pyjson.F("jsonrpc", "2.0"),
		pyjson.F("id", 1),
		pyjson.F("method", "session.start"),
		pyjson.F("params", pyjson.NewObjectFrom(pyjson.F("location", "/proj"))))
	c := pyjson.NewObjectFrom(
		pyjson.F("id", "approval_never_auto_answered"),
		pyjson.F("fn", "run"),
		pyjson.F("frames", []any{frame}),
		pyjson.F("workers", []any{workerSpec}))
	world := newAgentstdioWorld(c, pyjson.NewObjectFrom())
	agent := agentstdio.New(world.deps(agentstdioStdin(t, c)))
	agent.Run()
	out := world.stdout.String()

	if !strings.Contains(out, `"method": "approval.request"`) {
		t.Fatalf("审批必须成一条 approval.request 通知：%s", out)
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if !strings.Contains(line, `"approval.request"`) {
			continue
		}
		if strings.Contains(line, `"id"`) {
			t.Errorf("approval.request 是**通知**（无 id）：%s", line)
		}
	}
	if strings.Contains(out, "resolved") {
		t.Errorf("agent 不许伪造审批应答：%s", out)
	}
	if canon := pyjson.CanonicalString(world.calls); strings.Contains(canon, "resolve_approval") {
		t.Errorf("agent 一次都不许替客户端调 resolve_approval：%s", canon)
	}
}

// ── 会话上限 ────────────────────────────────────────────────────────────────

func TestMaxSessionsLimitReached(t *testing.T) {
	world := newAgentstdioWorld(pyjson.NewObject(), pyjson.NewObjectFrom())
	deps := world.deps(nil)
	deps.Spawn = func(func()) {}
	deps.WorkerFactory = func(sessionID, location, mission string, autoDeploy bool) (agentstdio.Worker, error) {
		return &neverDoneWorker{sid: sessionID}, nil
	}
	agent := agentstdio.New(deps)

	start := func() *protocol.Frame {
		return agent.Handle(pyjson.NewObjectFrom(
			pyjson.F("jsonrpc", "2.0"), pyjson.F("id", 1),
			pyjson.F("method", "session.start"),
			pyjson.F("params", pyjson.NewObjectFrom(pyjson.F("location", "/proj")))))
	}
	for index := 0; index < agentstdio.MaxSessions; index++ {
		if text := frameText(t, start()); !strings.Contains(text, `"session_id"`) {
			t.Fatalf("第 %d 个会话本该开成：%s", index+1, text)
		}
	}
	got := frameText(t, start())
	if !strings.Contains(got, `"code": -32602`) {
		t.Fatalf("超出上限必须回 -32602：%s", got)
	}
	if !strings.Contains(got, "运行中的会话已达上限 32，请先 session.stop") {
		t.Errorf("上限文案是契约：%s", got)
	}
}

type neverDoneWorker struct{ sid string }

func (w *neverDoneWorker) SessionID() string                 { return w.sid }
func (w *neverDoneWorker) Queue() []*pyjson.Object           { return nil }
func (w *neverDoneWorker) Done() bool                        { return false }
func (w *neverDoneWorker) Start()                            {}
func (w *neverDoneWorker) Cancel() bool                      { return true }
func (w *neverDoneWorker) ResolveApproval(string, bool) bool { return false }

// ── 键序（`CanonicalString` 会抹平键序，所以这几条必须单独钉）──────────────────

// TestFrameKeyOrder 五种帧的键序都是契约（客户端日志/诊断按序读）。
func TestFrameKeyOrder(t *testing.T) {
	agentInfo := pyjson.NewObjectFrom(
		pyjson.F("name", "agent"), pyjson.F("version", "9.9.9"), pyjson.F("pid", 1))
	caps := pyjson.NewObjectFrom(pyjson.F("protocol", 1))

	if got := frameKeys(protocol.EnvReport(agentInfo, caps)); got != "protocol,agent,capabilities" {
		t.Errorf("env_report 键序变了：%s", got)
	}
	eventFrame, err := protocol.Event("s1", 1, "state", pyjson.NewObjectFrom(pyjson.F("a", 1)))
	if err != nil {
		t.Fatalf("Event 失败：%v", err)
	}
	if got := frameKeys(eventFrame); got != "jsonrpc,method,params" {
		t.Errorf("event 键序变了：%s", got)
	}
	if got := frameKeys(protocol.ApprovalRequest("s1", "r1", pyjson.F("tier", 2))); got != "jsonrpc,method,params" {
		t.Errorf("approval.request 键序变了：%s", got)
	}
	failure := protocol.Fail(1, protocol.CodeParse, "boom", protocol.F("kind", "protocol"))
	if got := frameKeys(failure); got != "jsonrpc,id,error" {
		t.Errorf("错误帧键序变了：%s", got)
	}
	okFrame, err := protocol.Ok(1, pyjson.NewObjectFrom(pyjson.F("pong", true)))
	if err != nil {
		t.Fatalf("Ok 失败：%v", err)
	}
	if got := frameKeys(okFrame); got != "jsonrpc,id,result" {
		t.Errorf("成功帧键序变了：%s", got)
	}
	approval := protocol.ApprovalRequest("s1", "r1", pyjson.F("tier", 2), pyjson.F("kind", "command"))
	if got := frameKeys(goldenObjAt(approval, "params")); got != "tier,kind,session_id,request_id" {
		t.Errorf("approval.request 的 params 键序变了：%s", got)
	}
	if got := frameKeys(goldenObjAt(eventFrame, "params")); got != "session_id,seq,type,payload" {
		t.Errorf("event 的 params 键序变了：%s", got)
	}
}

func TestMinimalCapabilitiesKeepsEveryField(t *testing.T) {
	out := runOnce(t, []byte(`{"jsonrpc": "2.0", "id": 1, "method": "capabilities"}`+"\n"),
		func(world *agentstdioWorld) { world.capsMode = "non_object" })
	for _, key := range []string{
		`"protocol"`, `"engine"`, `"host"`, `"container"`, `"forms"`, `"services"`,
		`"toolchains"`, `"llm"`, `"kb"`, `"capabilities_missing"`, `"note"`,
	} {
		if !strings.Contains(out, key) {
			t.Errorf("降级能力表少了字段 %s：%s", key, out)
		}
	}
	if !strings.Contains(out, "能力表不是对象；本进程按最小能力表运行") {
		t.Errorf("降级 note 是契约：%s", out)
	}
	if !strings.Contains(out, `"degraded": true`) {
		t.Errorf("降级表必须自报 degraded：%s", out)
	}
}

func TestProductionSeamsAreLoudNotSilent(t *testing.T) {
	home := t.TempDir()
	deps := agentstdio.System(agentstdio.SystemOptions{
		Version:    "9.9.9",
		Home:       home,
		ConfigPath: filepath.Join(home, "config.toml"),
		Stdin:      strings.NewReader(""),
		Stdout:     io.Discard,
		Stderr:     io.Discard,
		GateEnv:    func(string) string { return "" },
	})
	worker, err := deps.WorkerFactory("s1", "/proj", "", false)
	if err != nil || worker == nil {
		t.Fatalf("W7 已接线 ⇒ 必须造得出会话执行器：worker=%v err=%v", worker, err)
	}
	if worker.SessionID() != "s1" {
		t.Errorf("worker 的 session_id 必须原样接上：%q", worker.SessionID())
	}
	if worker.Done() {
		t.Error("刚造出来、还没 Start 的执行器不该是「已结束」")
	}
	if worker.Queue() == nil {
		t.Error("执行器的事件队列必须就位（nil 会让 relay 静默丢事件）")
	}
	intent, location, err := deps.Classify("部署 /nonexistent-xyz",
		map[string]any{"llm": map[string]any{"providers": []any{map[string]any{"name": "api"}}}})
	if err != nil {
		t.Errorf("意图判定已迁（P3 第十块）⇒ 不该回错：%v", err)
	}
	if intent != "deploy" {
		t.Errorf("规则兜底应当判出 deploy，实际 %q", intent)
	}
	if location != nil {
		t.Errorf("`looks_like_project` 为假的路径必须丢掉，实际 %q", *location)
	}
	if payload, err := deps.Selfcheck("/proj", true); err == nil || payload != nil {
		t.Errorf("自检未迁移必须**只**回错：payload=%v err=%v", payload, err)
	} else if !strings.Contains(err.Error(), "web/app.py::_selfcheck_payload") {
		t.Errorf("必须点名模块：%v", err)
	}
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

// runOnce 用假件跑一次 agent，返回 stdout 原文。
func runOnce(t *testing.T, stdin []byte, configure func(*agentstdioWorld)) string {
	t.Helper()
	world := newAgentstdioWorld(pyjson.NewObject(), pyjson.NewObjectFrom())
	world.caps = pyjson.NewObjectFrom(pyjson.F("protocol", 1))
	if configure != nil {
		configure(world)
	}
	agent := agentstdio.New(world.deps(stdin))
	agent.Run()
	return world.stdout.String()
}

func frameText(t *testing.T, frame *protocol.Frame) string {
	t.Helper()
	if frame == nil {
		t.Fatal("期望一帧，拿到 nil")
	}
	text, err := protocol.DumpsCompact(frame)
	if err != nil {
		t.Fatalf("序列化帧失败：%v", err)
	}
	return text
}

func frameKeys(frame *protocol.Frame) string {
	keys := make([]string, 0, frame.Len())
	for _, field := range frame.Fields() {
		keys = append(keys, field.Key)
	}
	return strings.Join(keys, ",")
}

func goldenObjAt(frame *protocol.Frame, key string) *pyjson.Object {
	value, _ := frame.Get(key)
	obj, _ := value.(*pyjson.Object)
	return obj
}
