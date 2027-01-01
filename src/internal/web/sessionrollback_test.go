package web_test

import (
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/rollback"
	"deployfix/src/internal/store"
	"deployfix/src/internal/web"
)

// encodePayload 把保序载荷压成一行 JSON（断言顺序用；`SerializeCompact` 与 HTTP 那侧同一套写法）。
func encodePayload(t *testing.T, payload any) string {
	t.Helper()
	text, err := pyjson.SerializeCompact(payload)
	if err != nil {
		t.Fatalf("序列化载荷失败：%v", err)
	}
	return text
}

func rollbackStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("建会话库失败：%v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func storedSession(t *testing.T, db *store.Store, sessionID string, projectRoot string, method string) {
	t.Helper()
	if err := db.Create(sessionID, projectRoot, method, map[string]any{}); err != nil {
		t.Fatalf("写会话失败：%v", err)
	}
}

// statusOf 把「要什么状态码」写成一条断言（四条出口都靠它，别各写一份）。
func statusOf(t *testing.T, err error, want int) *web.HTTPError {
	t.Helper()
	var httpErr *web.HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("要 %d（带状态码的业务错误），实际 %v", want, err)
	}
	if httpErr.Status != want {
		t.Fatalf("要 %d，实际 %d（%s）", want, httpErr.Status, httpErr.Message)
	}
	return httpErr
}

func TestSessionRollbackUnknownSessionIs404(t *testing.T) {
	deps := web.SessionRollbackDeps{
		Sessions:   rollbackStore(t),
		SessionDir: func(string) string { return "" },
		Perform: func(string, string, string) ([]string, error) {
			t.Fatal("会话不存在时不许去跑回滚")
			return nil, nil
		},
	}
	_, err := web.SessionRollback(deps, "s404")
	httpErr := statusOf(t, err, 404)
	if !strings.Contains(httpErr.Message, "s404") {
		t.Errorf("404 文案要点名是哪条会话：%q", httpErr.Message)
	}
}

func TestSessionRollbackRefusesWhileTheSessionIsRunning(t *testing.T) {
	db := rollbackStore(t)
	storedSession(t, db, "s1", "/proj", "local")
	deps := web.SessionRollbackDeps{
		Sessions:   db,
		SessionDir: func(string) string { return "/sess/s1" },
		Running:    func(id string) bool { return id == "s1" },
		Perform: func(string, string, string) ([]string, error) {
			t.Fatal("会话还在跑时不许回滚（会和它正在写的文件打架）")
			return nil, nil
		},
	}
	_, err := web.SessionRollback(deps, "s1")
	httpErr := statusOf(t, err, 409)
	if !strings.Contains(httpErr.Message, "还在这台引擎里跑") {
		t.Errorf("文案要说清为什么现在不能回滚：%q", httpErr.Message)
	}
}

func TestSessionRollbackNeedsAProjectRoot(t *testing.T) {
	db := rollbackStore(t)
	storedSession(t, db, "s1", "", "local")
	deps := web.SessionRollbackDeps{
		Sessions:   db,
		SessionDir: func(string) string { return "/sess/s1" },
		Running:    func(string) bool { return false },
		Perform: func(string, string, string) ([]string, error) {
			t.Fatal("没有项目根时不许跑回滚（那等于回滚一个不存在的项目）")
			return nil, nil
		},
	}
	_, err := web.SessionRollback(deps, "s1")
	statusOf(t, err, 400)
}

func TestSessionRollbackReturnsTheProcessLines(t *testing.T) {
	db := rollbackStore(t)
	storedSession(t, db, "s1", "/proj/demo", "compose")
	seen := [3]string{}
	want := []string{"恢复: /proj/demo/docker-compose.yml", "compose 服务已下线（-f None）",
		"注意：git 工作区变更请用 git status/diff 人工确认；回滚不覆盖命令历史。"}
	deps := web.SessionRollbackDeps{
		Sessions:   db,
		SessionDir: func(id string) string { return "/sess/" + id },
		Running:    func(string) bool { return false },
		Perform: func(sessionDir string, projectRoot string, deployMethod string) ([]string, error) {
			seen = [3]string{sessionDir, projectRoot, deployMethod}
			return want, nil
		},
	}
	payload, err := web.SessionRollback(deps, "s1")
	if err != nil {
		t.Fatalf("成功那条不该出错：%v", err)
	}
	if seen != [3]string{"/sess/s1", "/proj/demo", "compose"} {
		t.Errorf("入参没转对（会话目录/项目根/部署方式）：%v", seen)
	}
	table, ok := payload.(*pyjson.Object)
	if !ok {
		t.Fatalf("载荷应当是保序对象（界面按键序读）：%T", payload)
	}
	for _, key := range []string{"session_id", "ok", "project_root", "deploy_method", "lines"} {
		if _, present := table.Get(key); !present {
			t.Errorf("载荷少了 %q 这一格", key)
		}
	}
	raw, _ := table.Get("lines")
	got, _ := raw.([]any)
	if len(got) != len(want) {
		t.Fatalf("过程行必须原样回给界面：%v", got)
	}
	for index, line := range want {
		if got[index] != line {
			t.Errorf("第 %d 行被改写了：%v != %q", index, got[index], line)
		}
	}
}

func TestSessionRollbackCarriesThePostCheck(t *testing.T) {
	cases := []struct {
		name  string
		check rollback.Check
		want  string
	}{
		{"干净", rollback.Check{Ran: true, OK: true, Lines: []string{"✓ 这套 compose 已没有在跑的容器"}}, `"ok":true`},
		{"没停干净", rollback.Check{Ran: true, OK: false, Lines: []string{"⚠ 还有 2 个容器在跑"}}, `"ok":false`},
		{"没跑", rollback.Check{Reason: "systemd 单元要手动 systemctl stop"}, `"ran":false`},
	}
	for _, testCase := range cases {
		name, expected := testCase.name, testCase.want
		verdict := testCase.check
		t.Run(name, func(t *testing.T) {
			db := rollbackStore(t)
			storedSession(t, db, "s1", "/proj/demo", "compose")
			deps := web.SessionRollbackDeps{
				Sessions:   db,
				SessionDir: func(string) string { return "/sess/s1" },
				Running:    func(string) bool { return false },
				Perform:    func(string, string, string) ([]string, error) { return []string{"恢复: x"}, nil },
				Verify: func(string, string, string) (rollback.Check, error) {
					return verdict, nil
				},
			}
			payload, err := web.SessionRollback(deps, "s1")
			if err != nil {
				t.Fatalf("核验不该让回滚失败：%v", err)
			}
			text := encodePayload(t, payload)
			if !strings.Contains(text, `"check":{`) || !strings.Contains(text, expected) {
				t.Errorf("载荷里要带上核验结论（含 %s），实际：%s", expected, text)
			}
		})
	}
}

func TestSessionRollbackDowngradesACheckError(t *testing.T) {
	db := rollbackStore(t)
	storedSession(t, db, "s1", "/proj/demo", "local")
	deps := web.SessionRollbackDeps{
		Sessions:   db,
		SessionDir: func(string) string { return "/sess/s1" },
		Running:    func(string) bool { return false },
		Perform:    func(string, string, string) ([]string, error) { return []string{"恢复: x"}, nil },
		Verify: func(string, string, string) (rollback.Check, error) {
			return rollback.Check{}, errors.New("快照目录不见了")
		},
	}
	payload, err := web.SessionRollback(deps, "s1")
	if err != nil {
		t.Fatalf("核验失败不该让整个回滚返回 500（回滚已经做完了）：%v", err)
	}
	text := encodePayload(t, payload)
	if !strings.Contains(text, "快照目录不见了") || !strings.Contains(text, `"ran":false`) {
		t.Errorf("核验的错误要落成 reason 且 ran=false，实际：%s", text)
	}
}

func TestSessionRollbackWithoutVerifyHasNoCheckField(t *testing.T) {
	db := rollbackStore(t)
	storedSession(t, db, "s1", "/proj/demo", "local")
	deps := web.SessionRollbackDeps{
		Sessions:   db,
		SessionDir: func(string) string { return "/sess/s1" },
		Running:    func(string) bool { return false },
		Perform:    func(string, string, string) ([]string, error) { return []string{"恢复: x"}, nil },
	}
	payload, err := web.SessionRollback(deps, "s1")
	if err != nil {
		t.Fatalf("没挂核验也要能回滚：%v", err)
	}
	if text := encodePayload(t, payload); strings.Contains(text, `"check"`) {
		t.Errorf("没挂 Verify 就不该出现 check 这一格：%s", text)
	}
}

func TestSessionRollbackTurnsAClosedGateInto409(t *testing.T) {
	db := rollbackStore(t)
	storedSession(t, db, "s1", "/proj/demo", "local")
	deps := web.SessionRollbackDeps{
		Sessions:   db,
		SessionDir: func(id string) string { return "/sess/" + id },
		Running:    func(string) bool { return false },
		Perform: func(string, string, string) ([]string, error) {
			return nil, agent.GatesClosedError{What: "会话回滚",
				Envs: []string{agent.EnvAllowSubprocess}}
		},
	}
	_, err := web.SessionRollback(deps, "s1")
	httpErr := statusOf(t, err, 409)
	if !strings.Contains(httpErr.Message, "未执行（闸门未开：") ||
		!strings.Contains(httpErr.Message, agent.EnvAllowSubprocess) {
		t.Errorf("必须原样带出闸门文案并点名环境变量：%q", httpErr.Message)
	}
}

func TestSessionRollbackWithoutASessionStoreIsLoud(t *testing.T) {
	deps := web.SessionRollbackDeps{
		Sessions:   nil,
		SessionDir: func(string) string { return "" },
		Perform:    func(string, string, string) ([]string, error) { return nil, nil },
	}
	_, err := web.SessionRollback(deps, "s1")
	if err == nil {
		t.Fatal("没有会话库时必须响亮（装配缺口不许静默当成「没有改动」）")
	}
	statusOf(t, err, 500)
}

func TestSessionRollbackPlanCarriesTheOrderedPlan(t *testing.T) {
	db := rollbackStore(t)
	storedSession(t, db, "s-plan", "/proj", "compose")
	deps := web.SessionRollbackDeps{
		Sessions:   db,
		SessionDir: func(string) string { return "/sessions/s-plan" },
		Plan: func(sessionDir string, projectRoot string, deployMethod string) (rollback.Preview, error) {
			if sessionDir != "/sessions/s-plan" || projectRoot != "/proj" || deployMethod != "compose" {
				t.Errorf("预览拿到的现场不对：%q %q %q", sessionDir, projectRoot, deployMethod)
			}
			return rollback.Preview{
				Files: []rollback.FilePreview{
					{Path: "/proj/docker-compose.yml", Action: "restore"},
					{Path: "/proj/.env", Action: "delete"},
				},
				Service: rollback.ServicePreview{
					Kind:    "compose",
					Summary: "会执行 docker compose down",
					Command: []string{"docker", "compose", "-f", "docker-compose.yml", "down"},
				},
				Notes:    []string{"git 工作区里的改动不会自动回滚。"},
				GateOpen: false,
				GateEnv:  agent.EnvAllowSubprocess,
			}, nil
		},
	}
	payload, err := web.SessionRollbackPlan(deps, "s-plan")
	if err != nil {
		t.Fatalf("预览不该出错：%v", err)
	}
	text := encodePayload(t, payload)
	for _, want := range []string{
		`"session_id":"s-plan"`,
		`"ok":true`,
		`"project_root":"/proj"`,
		`"deploy_method":"compose"`,
		`"gate":{"open":false,"env":"DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"}`,
		`{"path":"/proj/docker-compose.yml","action":"restore"}`,
		`{"path":"/proj/.env","action":"delete"}`,
		`"kind":"compose"`,
		`"command":["docker","compose","-f","docker-compose.yml","down"]`,
		`"notes":["git 工作区里的改动不会自动回滚。"]`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("载荷里缺 %s\n实际：%s", want, text)
		}
	}
}

func TestSessionRollbackPlanUnknownSessionIs404(t *testing.T) {
	deps := web.SessionRollbackDeps{
		Sessions:   rollbackStore(t),
		SessionDir: func(string) string { return "/sessions/x" },
		Plan: func(string, string, string) (rollback.Preview, error) {
			t.Fatal("会话不存在时不该去算计划")
			return rollback.Preview{}, nil
		},
	}
	_, err := web.SessionRollbackPlan(deps, "s-missing")
	httpErr := statusOf(t, err, 404)
	if !strings.Contains(httpErr.Message, "s-missing") {
		t.Errorf("404 要点名会话 id：%q", httpErr.Message)
	}
}

func TestSessionRollbackPlanSurfacesTheSnapshotError(t *testing.T) {
	db := rollbackStore(t)
	storedSession(t, db, "s-broken", "/proj", "local")
	deps := web.SessionRollbackDeps{
		Sessions:   db,
		SessionDir: func(string) string { return "/sessions/s-broken" },
		Plan: func(string, string, string) (rollback.Preview, error) {
			return rollback.Preview{}, errors.New("snapshots.jsonl 里有读不出来的行")
		},
	}
	_, err := web.SessionRollbackPlan(deps, "s-broken")
	if err == nil || !strings.Contains(err.Error(), "snapshots.jsonl") {
		t.Fatalf("必须把快照错误如实带出来，实际 %v", err)
	}
}

func TestSessionRollbackCarriesThePortProbe(t *testing.T) {
	db := rollbackStore(t)
	storedSession(t, db, "s-probe", "/proj", "compose")
	if err := db.SetProjectFacts("s-probe", map[string]any{"health_ports": []any{8080, 8443}}); err != nil {
		t.Fatalf("写健康端口失败：%v", err)
	}
	var seen []int
	deps := web.SessionRollbackDeps{
		Sessions:   db,
		SessionDir: func(string) string { return "/sessions/s-probe" },
		Perform: func(string, string, string) ([]string, error) {
			return []string{"恢复: /proj/docker-compose.yml"}, nil
		},
		Verify: func(string, string, string) (rollback.Check, error) {
			return rollback.Check{Ran: true, OK: true, Lines: []string{"✓ 这套 compose 已没有在跑的容器"}}, nil
		},
		Health: func(targets []rollback.Target) rollback.StoppedProbe {
			ports := make([]int, 0, len(targets))
			for _, target := range targets {
				ports = append(ports, target.Port)
			}
			seen = ports
			return rollback.StoppedProbe{
				Ran:   true,
				OK:    false,
				Lines: []string{"⚠ 端口 8080 还能连上 —— 可能是这套服务没停干净，也可能是别的程序占了这个端口"},
				Ports: ports,
			}
		},
	}
	payload, err := web.SessionRollback(deps, "s-probe")
	if err != nil {
		t.Fatalf("回滚不该出错：%v", err)
	}
	if len(seen) != 2 || seen[0] != 8080 || seen[1] != 8443 {
		t.Fatalf("探测要拿到会话行里那两个端口且保持顺序，实际 %v", seen)
	}
	text := encodePayload(t, payload)
	for _, want := range []string{
		`"probe":{"ran":true,"ok":false`,
		`"ports":[8080,8443]`,
		`⚠ 端口 8080 还能连上`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("载荷里缺 %s\n实际：%s", want, text)
		}
	}
	checkAt := strings.Index(text, `"check":`)
	probeAt := strings.Index(text, `"probe":`)
	if checkAt < 0 || probeAt < 0 || probeAt < checkAt {
		t.Errorf("probe 要排在 check 之后（保序），实际 check@%d probe@%d：%s", checkAt, probeAt, text)
	}
}

func TestSessionRollbackWithoutHealthHookHasNoProbeField(t *testing.T) {
	db := rollbackStore(t)
	storedSession(t, db, "s-noprobe", "/proj", "local")
	deps := web.SessionRollbackDeps{
		Sessions:   db,
		SessionDir: func(string) string { return "/sessions/s-noprobe" },
		Perform:    func(string, string, string) ([]string, error) { return nil, nil },
	}
	payload, err := web.SessionRollback(deps, "s-noprobe")
	if err != nil {
		t.Fatalf("回滚不该出错：%v", err)
	}
	if text := encodePayload(t, payload); strings.Contains(text, `"probe"`) {
		t.Errorf("没挂探测钩子时不许出现 probe 那一格（会假装问过）：%s", text)
	}
}

func TestSessionRollbackCheckRecomputesWithoutRollingBack(t *testing.T) {
	db := rollbackStore(t)
	storedSession(t, db, "s-recheck", "/proj", "local")
	if err := db.SetProjectFacts("s-recheck", map[string]any{
		"health_targets": []any{map[string]any{"port": 8080, "path": "/healthz", "origin": "ports"}},
	}); err != nil {
		t.Fatalf("写 facts 失败：%v", err)
	}
	rolledBack := false
	var seen []rollback.Target
	deps := web.SessionRollbackDeps{
		Sessions:   db,
		SessionDir: func(string) string { return "/sessions/s-recheck" },
		Perform: func(string, string, string) ([]string, error) {
			rolledBack = true
			return nil, nil
		},
		Health: func(targets []rollback.Target) rollback.StoppedProbe {
			seen = targets
			return rollback.StoppedProbe{Ran: true, OK: true, Lines: []string{"✓ 端口 8080 没有应答"}}
		},
	}
	payload, err := web.SessionRollbackCheck(deps, "s-recheck")
	if err != nil {
		t.Fatalf("核验不该出错：%v", err)
	}
	if rolledBack {
		t.Fatal("重新核验不许再回滚一次 —— 那是破坏性动作")
	}
	if len(seen) != 1 || seen[0].Port != 8080 || seen[0].Path != "/healthz" {
		t.Fatalf("目标要带着路径传给探测器，实际 %+v", seen)
	}
	text := encodePayload(t, payload)
	for _, want := range []string{`"session_id":"s-recheck"`, `"probe":{"ran":true`, `"ok":true`} {
		if !strings.Contains(text, want) {
			t.Errorf("载荷里缺 %s：%s", want, text)
		}
	}
	// 只回 probe：`probe` 必须紧跟 deploy_method（回滚那条载荷在这里本来是 lines）。
	if !strings.Contains(text, `"deploy_method":"local","probe":`) {
		t.Errorf("重新核验只该回 probe，不该再带一遍回滚过程行：%s", text)
	}
}

func TestSessionRollbackCheckCarriesTheBaseline(t *testing.T) {
	db := rollbackStore(t)
	storedSession(t, db, "s-baseline", "/proj", "local")
	if err := db.SetProjectFacts("s-baseline", map[string]any{
		"health_targets":  []any{map[string]any{"port": 8080, "path": "/healthz", "origin": "ports"}},
		"health_baseline": map[string]any{"8080": "up"},
	}); err != nil {
		t.Fatalf("写 facts 失败：%v", err)
	}
	var seen []rollback.Target
	deps := web.SessionRollbackDeps{
		Sessions:   db,
		SessionDir: func(string) string { return "/sessions/s-baseline" },
		Health: func(targets []rollback.Target) rollback.StoppedProbe {
			seen = targets
			return rollback.StoppedProbe{Ran: true, OK: true, Lines: []string{"✓ 端口 8080 没有应答"}}
		},
	}
	if _, err := web.SessionRollbackCheck(deps, "s-baseline"); err != nil {
		t.Fatalf("核验不该出错：%v", err)
	}
	if len(seen) != 1 || seen[0].Baseline != rollback.BaselineUp {
		t.Fatalf("基线要贴在目标上（部署结束时通着），实际 %+v", seen)
	}
}

func TestRecordHealthBaselineWritesWhatItSaw(t *testing.T) {
	db := rollbackStore(t)
	storedSession(t, db, "s-record", "/proj", "local")
	if err := db.SetProjectFacts("s-record", map[string]any{
		"health_targets": []any{map[string]any{"port": 8080, "path": "/healthz", "origin": "ports"}},
	}); err != nil {
		t.Fatalf("写 facts 失败：%v", err)
	}
	home := filepath.Dir(db.Path())
	web.RecordHealthBaselineForTest(home, "s-record", func(targets []rollback.Target) map[int]string {
		if len(targets) != 1 || targets[0].Port != 8080 {
			t.Fatalf("要拿会话里的目标去探，实际 %+v", targets)
		}
		return map[int]string{8080: rollback.BaselineDown}
	})
	facts, err := db.ProjectFacts("s-record")
	if err != nil {
		t.Fatalf("读 facts 失败：%v", err)
	}
	value, present := facts.Get("health_baseline")
	if !present {
		t.Fatal("收尾必须把基线写进 facts.health_baseline")
	}
	baseline, ok := value.(*pyjson.Object)
	if !ok || baseline == nil {
		t.Fatalf("health_baseline 应当是个对象，实际 %T", value)
	}
	state, present := baseline.Get("8080")
	if !present || state != rollback.BaselineDown {
		t.Fatalf("8080 当时的真实情况是「不通」，该记 down，实际 %v", state)
	}
}

func TestSessionRollbackCheckFallsBackToPortsForOldSessions(t *testing.T) {
	db := rollbackStore(t)
	storedSession(t, db, "s-ports", "/proj", "local")
	if err := db.SetProjectFacts("s-ports", map[string]any{
		"health_ports": []any{8080, 8443},
	}); err != nil {
		t.Fatalf("写 facts 失败：%v", err)
	}
	var seen []rollback.Target
	deps := web.SessionRollbackDeps{
		Sessions:   db,
		SessionDir: func(string) string { return "/sessions/s-ports" },
		Health: func(targets []rollback.Target) rollback.StoppedProbe {
			seen = targets
			return rollback.StoppedProbe{Ran: true, OK: true}
		},
	}
	if _, err := web.SessionRollbackCheck(deps, "s-ports"); err != nil {
		t.Fatalf("核验不该出错：%v", err)
	}
	if len(seen) != 2 || seen[0].Port != 8080 || seen[1].Port != 8443 {
		t.Fatalf("只有 health_ports 的老会话要能回落（顺序保持），实际 %+v", seen)
	}
	if seen[0].Path != "" {
		t.Errorf("老会话没有路径，不许编一个出来：%+v", seen[0])
	}
}

func TestSessionRollbackProbeIsHonestForOldSessions(t *testing.T) {
	db := rollbackStore(t)
	storedSession(t, db, "s-old", "/proj", "local")
	deps := web.SessionRollbackDeps{
		Sessions:   db,
		SessionDir: func(string) string { return "/sessions/s-old" },
		Perform:    func(string, string, string) ([]string, error) { return nil, nil },
		Health: func(targets []rollback.Target) rollback.StoppedProbe {
			return rollback.ProbeStoppedTargets(targets, func(string, string, time.Duration) (net.Conn, error) {
				t.Fatal("旧会话没有端口记录，不该去连任何一个")
				return nil, nil
			}, nil)
		},
	}
	payload, err := web.SessionRollback(deps, "s-old")
	if err != nil {
		t.Fatalf("回滚不该出错：%v", err)
	}
	text := encodePayload(t, payload)
	if !strings.Contains(text, `"probe":{"ran":false`) {
		t.Errorf("旧会话应当如实回 ran=false：%s", text)
	}
	if !strings.Contains(text, "没有留下可探测的健康目标") {
		t.Errorf("要把原因写出来：%s", text)
	}
}

func TestSessionRollbackTakesThePreRollbackPictureBeforeActing(t *testing.T) {
	db := rollbackStore(t)
	storedSession(t, db, "s-before", "/proj", "compose")
	if err := db.SetProjectFacts("s-before", map[string]any{
		"health_targets": []any{map[string]any{"port": 8080, "path": "/healthz", "origin": "ports"}},
	}); err != nil {
		t.Fatalf("写健康目标失败：%v", err)
	}
	order := []string{}
	var seen []rollback.Target
	deps := web.SessionRollbackDeps{
		Sessions:   db,
		SessionDir: func(string) string { return "/sessions/s-before" },
		Serving: func(targets []rollback.Target) rollback.ServingProbe {
			order = append(order, "serving")
			seen = targets
			return rollback.ServingProbe{
				Ran:       true,
				OK:        true,
				Serving:   1,
				Listening: 1,
				Lines:     []string{"✓ 端口 8080 应答 HTTP 200（/healthz）—— 回滚之前这套服务是通的"},
				Ports:     []int{8080},
			}
		},
		Perform: func(string, string, string) ([]string, error) {
			order = append(order, "perform")
			return []string{"compose 服务已下线（-f docker-compose.yml）"}, nil
		},
		Verify: func(string, string, string) (rollback.Check, error) {
			return rollback.Check{Ran: true, OK: true, Lines: []string{"✓ 这套 compose 已没有在跑的容器"}}, nil
		},
	}
	payload, err := web.SessionRollback(deps, "s-before")
	if err != nil {
		t.Fatalf("回滚不该出错：%v", err)
	}
	if len(order) != 2 || order[0] != "serving" || order[1] != "perform" {
		t.Fatalf("探测必须在回滚之前（先照相再动手），实际调用顺序 %v", order)
	}
	if len(seen) != 1 || seen[0].Port != 8080 || seen[0].Path != "/healthz" {
		t.Fatalf("探测要拿到会话行里的端口与路径，实际 %+v", seen)
	}
	text := encodePayload(t, payload)
	for _, want := range []string{
		`"before":{"ran":true,"ok":true,"serving":1,"listening":1`,
		`"ports":[8080]`,
		`回滚之前这套服务是通的`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("载荷里缺 %s\n实际：%s", want, text)
		}
	}
	beforeAt := strings.Index(text, `"before":`)
	checkAt := strings.Index(text, `"check":`)
	if beforeAt < 0 || checkAt < 0 || beforeAt > checkAt {
		t.Errorf("before 要排在 check 之前（保序），实际 before@%d check@%d：%s", beforeAt, checkAt, text)
	}
}

// 会话行里没有健康目标时：如实说「问不成」，`ok` 仍是 true（回滚本身成功了）。
func TestSessionRollbackPreProbeWithoutTargetsStaysHonest(t *testing.T) {
	db := rollbackStore(t)
	storedSession(t, db, "s-before-empty", "/proj", "local")
	deps := web.SessionRollbackDeps{
		Sessions:   db,
		SessionDir: func(string) string { return "/sessions/s-before-empty" },
		Serving: func(targets []rollback.Target) rollback.ServingProbe {
			return rollback.ProbeServingTargets(targets, func(string, string, time.Duration) (net.Conn, error) {
				t.Fatal("没有目标时不该去连任何一个端口")
				return nil, nil
			}, nil)
		},
		Perform: func(string, string, string) ([]string, error) { return nil, nil },
	}
	payload, err := web.SessionRollback(deps, "s-before-empty")
	if err != nil {
		t.Fatalf("回滚不该出错：%v", err)
	}
	text := encodePayload(t, payload)
	if !strings.Contains(text, `"before":{"ran":false`) {
		t.Errorf("没有目标时要如实回 ran=false：%s", text)
	}
	if !strings.Contains(text, "回滚前通不通说不清") {
		t.Errorf("要把原因写出来：%s", text)
	}
	if !strings.Contains(text, `"ok":true`) {
		t.Errorf("探测没跑成不影响回滚结论：%s", text)
	}
}
