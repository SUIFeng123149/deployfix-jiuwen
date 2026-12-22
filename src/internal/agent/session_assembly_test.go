package agent_test

// F1 装配守卫（会话生命周期那一层）—— 与 `assembly_test.go` 同一套规矩：
// 一个注入点没接上就是**假判据**（那一步悄悄不做，而调用方以为做了）。
//
// 清单必须与 `agent.SessionInjectionPointCount()`（7）逐项对账。

import (
	"errors"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/gc"
	"deployfix/src/internal/pyjson"
)

// TestSessionSystemHasEveryInjectionPoint 生产装配逐项非 nil。
func TestSessionSystemHasEveryInjectionPoint(t *testing.T) {
	system := agent.SessionSystem(agent.SessionOptions{GateEnv: func(string) string { return "" }})
	checks := []struct {
		name  string
		value any
	}{
		{"UUID", system.UUID},
		{"MkdirAll", system.MkdirAll},
		{"OpenStore", system.OpenStore},
		{"WriteBGPIDs", system.WriteBGPIDs},
		{"PruneSessions", system.PruneSessions},
		{"Stat", system.Stat},
		{"GateEnv", system.GateEnv},
	}
	if len(checks) != agent.SessionInjectionPointCount() {
		t.Fatalf("会话注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), agent.SessionInjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("会话生产装配漏了注入点：%s", check.name)
		}
	}
}

// TestSessionRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
func TestSessionRequireNamesEveryMissingPoint(t *testing.T) {
	base := agent.SessionSystem(agent.SessionOptions{GateEnv: func(string) string { return "" }})
	drops := []struct {
		name string
		drop func(d *agent.SessionDeps)
	}{
		{"UUID", func(d *agent.SessionDeps) { d.UUID = nil }},
		{"MkdirAll", func(d *agent.SessionDeps) { d.MkdirAll = nil }},
		{"OpenStore", func(d *agent.SessionDeps) { d.OpenStore = nil }},
		{"WriteBGPIDs", func(d *agent.SessionDeps) { d.WriteBGPIDs = nil }},
		{"PruneSessions", func(d *agent.SessionDeps) { d.PruneSessions = nil }},
		{"Stat", func(d *agent.SessionDeps) { d.Stat = nil }},
		{"GateEnv", func(d *agent.SessionDeps) { d.GateEnv = nil }},
	}
	if len(drops) != agent.SessionInjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 SessionInjectionPointCount（%d）不一致",
			len(drops), agent.SessionInjectionPointCount())
	}
	for _, item := range drops {
		func() {
			broken := base
			item.drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("drop %s 之后 Require() 没有 panic（= 假判据的入口）", item.name)
					return
				}
				message := ""
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message, _ = recovered.(string)
				}
				if !strings.Contains(message, item.name) {
					t.Errorf("drop %s 的 panic 没有点名它：%s", item.name, message)
				}
			}()
			broken.Require()
		}()
	}
}

// TestSessionSmoke 装配自检（与真机验收 `acceptance/58` ① 同一份清单）。
func TestSessionSmoke(t *testing.T) {
	if err := agent.SessionSmoke(); err != nil {
		t.Fatalf("SessionSmoke 失败：%v", err)
	}
}

// ── 假件 ─────────────────────────────────────────────────────────────────────

type fakeSessionStore struct {
	record *pyjson.Object
	closed bool
}

func (f *fakeSessionStore) Get(string) (*pyjson.Object, error) {
	if f.record == nil {
		return nil, nil
	}
	return f.record, nil
}

func (f *fakeSessionStore) Commands(string) ([]*pyjson.Object, error) { return nil, nil }

func (f *fakeSessionStore) Patches(string) ([]*pyjson.Object, error) { return nil, nil }

func (f *fakeSessionStore) Close() error {
	f.closed = true
	return nil
}

type fakeSessionLister struct{ listed int }

func (f *fakeSessionLister) List(int) ([]*pyjson.Object, error) {
	f.listed++
	return nil, nil
}

func (f *fakeSessionLister) Delete(string) error { return nil }

// sessionFakes 把 7 个注入点的**调用**都记下来（判据是"顺序与实参"）。
type sessionFakes struct {
	uuidHex   string
	created   []string
	wrotePIDs []any
	pruned    []any
}

func (f *sessionFakes) deps(store *fakeSessionStore, gate map[string]string) agent.SessionDeps {
	return agent.SessionDeps{
		UUID: func() string { return f.uuidHex },
		MkdirAll: func(path string) error {
			f.created = append(f.created, path)
			return nil
		},
		OpenStore: func(string) (agent.SessionStore, error) { return store, nil },
		WriteBGPIDs: func(sessionDir string, pids []int) {
			f.wrotePIDs = append(f.wrotePIDs, []any{sessionDir, intsToAny(pids)})
		},
		PruneSessions: func(_ gc.SessionLister, sessionsDir string, keep, maxAgeDays int,
			_ time.Time) []string {
			f.pruned = append(f.pruned, []any{sessionsDir, keep, maxAgeDays})
			return nil
		},
		Stat: func(string) (bool, bool) { return false, false },
		GateEnv: func(name string) string {
			return gate[name]
		},
	}
}

func intsToAny(items []int) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

// TestStartSessionGateClosedTouchesNothing 写闸门关着时**一次都不碰机器**，
// 回的是"这一步没做"（点名环境变量），不是参考实现里那条"目录已建"的假结论。
func TestStartSessionGateClosedTouchesNothing(t *testing.T) {
	system := agent.SessionSystem(agent.SessionOptions{GateEnv: func(string) string { return "" }})
	agent.ResetSentinels()
	_, err := agent.StartSession(system, t.TempDir(), "")
	if err == nil {
		t.Fatal("闸门关着时 StartSession 应当回错，而不是把目录建出来")
	}
	var typed agent.GatesClosedError
	if !errors.As(err, &typed) {
		t.Fatalf("错误形状不是 GatesClosedError：%T", err)
	}
	if !strings.Contains(err.Error(), agent.EnvAllowWrite) {
		t.Errorf("闸门关着的措辞必须点名环境变量：%v", err)
	}
	if _, _, writes := agent.ProbeWriteSentinels(); writes != 0 {
		t.Errorf("闸门关着时写哨兵必须恒 0，实测 %d", writes)
	}
}

// TestStartSessionBuildsLayoutAndLoadsResume id → 目录 → mkdir → 库路径，续诊要真读一次库。
func TestStartSessionBuildsLayoutAndLoadsResume(t *testing.T) {
	home := "/srv/home"
	record := pyjson.NewObjectFrom(
		pyjson.F("id", "s-old"), pyjson.F("state", "ESCALATE"), pyjson.F("project_root", "/srv/demo"))
	store := &fakeSessionStore{record: record}
	fakes := &sessionFakes{uuidHex: "0123456789abcdef0123456789abcdef"}
	system := agent.SessionSystem(agent.SessionOptions{GateEnv: func(string) string { return "" }})
	deps := fakes.deps(store, map[string]string{agent.EnvAllowWrite: "1"})
	_ = system // 真 UUID 源在 TestSessionSystemHasEveryInjectionPoint 里已逐项对账

	boot, err := agent.StartSession(deps, home, "s-old")
	if err != nil {
		t.Fatalf("StartSession 失败：%v", err)
	}
	if boot.ID != "s0123456789" {
		t.Errorf("会话 id 形状不对：%q", boot.ID)
	}
	if boot.Dir != agent.SessionDirOf(home, boot.ID) {
		t.Errorf("会话目录不对：%q（期望 %q）", boot.Dir, agent.SessionDirOf(home, boot.ID))
	}
	if boot.DBPath != agent.SessionDBOf(home) {
		t.Errorf("会话库路径不对：%q", boot.DBPath)
	}
	if !boot.Resumed || boot.ResumeOf == nil {
		t.Error("续诊那一档没有把上一会话记录带回来")
	}
	if !store.closed {
		t.Error("读完之后没有关库（连接泄漏）")
	}
	if len(fakes.created) != 1 || fakes.created[0] != boot.Dir {
		t.Errorf("mkdir 的实参不对：%v", fakes.created)
	}
}

// TestFinalizeSessionAlwaysWritesPIDs 教训 228："每条路径都要发生"的那一步不许被分支吃掉。
func TestFinalizeSessionAlwaysWritesPIDs(t *testing.T) {
	fakes := &sessionFakes{}
	deps := fakes.deps(&fakeSessionStore{}, map[string]string{})
	boot := agent.SessionBoot{Home: "/srv/home", ID: "s1", Dir: "/srv/home/sessions/s1"}
	removed := agent.FinalizeSession(deps, boot, []int{7, 8}, nil, time.Unix(0, 0))
	if removed != nil {
		t.Errorf("没有 lister 时不该回收：%v", removed)
	}
	if len(fakes.wrotePIDs) != 1 {
		t.Fatalf("后台进程清单必须无条件落盘（哪怕库打不开）：%v", fakes.wrotePIDs)
	}
	pair, ok := fakes.wrotePIDs[0].([]any)
	if !ok || pair[0] != boot.Dir {
		t.Fatalf("write_bg_pids 的实参不对：%v", fakes.wrotePIDs[0])
	}
	lister := &fakeSessionLister{}
	agent.FinalizeSession(deps, boot, nil, lister, time.Unix(0, 0))
	if len(fakes.pruned) != 1 {
		t.Fatalf("有 lister 时必须回收一次：%v", fakes.pruned)
	}
	args, ok := fakes.pruned[0].([]any)
	if !ok || args[0] != agent.SessionsDirOf(boot.Home) {
		t.Fatalf("prune_sessions 的目录不对：%v", fakes.pruned[0])
	}
	if args[1] != agent.PruneKeep || args[2] != agent.PruneMaxAgeDays {
		t.Fatalf("prune_sessions 的口径不对（keep/max_age_days）：%v", args)
	}
}

// TestTranscriptPathIsTheSingleJoin 轨迹路径**只有一处拼接**（`replay` 的预检与回放本体
// 读的是同一个文件）；`TranscriptMissing` 把"是目录"也算缺（`Path.exists()` 在参考实现里
// 对文件与目录都回 True，但 `replay` 要读的是**文件**）。
func TestTranscriptPathIsTheSingleJoin(t *testing.T) {
	dir := agent.SessionDirOf("/srv/home", "s1")
	path := agent.TranscriptPath(dir)
	if path != dir+"/transcript.jsonl" && path != dir+`\transcript.jsonl` {
		t.Fatalf("轨迹路径不是 session_dir / transcript.jsonl：%q", path)
	}
	deps := agent.SessionDeps{Stat: func(string) (bool, bool) { return true, false }}
	if agent.TranscriptMissing(deps, dir) {
		t.Error("文件在时 TranscriptMissing 不该为真")
	}
	deps.Stat = func(string) (bool, bool) { return true, true }
	if !agent.TranscriptMissing(deps, dir) {
		t.Error("同名目录不算轨迹（参考实现要读的是文件）")
	}
	deps.Stat = func(string) (bool, bool) { return false, false }
	if !agent.TranscriptMissing(deps, dir) {
		t.Error("文件不在时 TranscriptMissing 必须为真")
	}
}
