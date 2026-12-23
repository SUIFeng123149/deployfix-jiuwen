// 验收 74：**界面也能回滚**（2026-10-23 · 架构审查建议 R1）—— 改文件 → 回滚 → 恢复。
//
// 为什么需要它：`agent.PerformRollback` 早就整份迁完了，但生产调用点只有 CLI；
// 界面补上 `POST /api/v1/sessions/{id}/rollback` 之后，这条链上真正会出错的都不是"判据"，
// 而是**装配**：路由注册没注册、会话库接没接上、闸门到底有没有真的挡住、
// 恢复的到底是不是**这次会话备份的那份文件**。金标/单测冻不住这些 —— 只能在真机上验。
//
// 判据（全程**零出网、零起子进程、零碰用户目录**）：
//
//	①.1 生产装配里有钩子、路由真的注册了（不给 confirm 是 400，不是 404）
//	①.2 `/api/v1` 的破坏性动作**必须带 token**（不带 → 401）
//	①.3 不给 `{"confirm": true}` → 400，且**文件一个字节都不动**
//	①.4 闸门关着 → 409 + 点名 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`，文件仍不动（"没做"不许像"做过"）
//	①.5 闸门开着 → 200，文件**真的**回到快照里的原文，过程行里有「恢复: <路径>」与最后那句「注意：」
//	①.4d–①.4f 预览（只读）：闸门关着也能看、如实说"现在跑不了"、闸门开着说"能跑"
//	①.5e/①.5f 回滚是幂等的：预览仍如实说要恢复同一份备份，再执行一次文件不变
//	①.5g/①.5h 回滚之后带回**只读核验**结论（local 无残留 ⇒ ran=true, ok=true）
//	①.5r/①.5r2 回滚**之前**先照相（before）：这次没留目标 ⇒ 如实说"说不清"；顺序在 check 之前
//	①.5s 同一个安静端口：before 说"当时就不通"，after 说"停干净了"（两个时刻互不冒充）
//	①.5p/①.5q 基线（v0.56.135）：同样的「没有应答」，部署时通 ⇒「被回滚停掉」；
//	            部署时就不通 ⇒「不是回滚造成的」；没有基线 ⇒ 不归因
//	①.5i–①.5k 端口探测（v0.56.132）：没留端口 ⇒ ran=false + 原因；留了端口且已静下来 ⇒ ok=true
//	①.6 未知会话 → 404，且文案点名那条 id
//
// 数据目录 = `os.MkdirTemp`；HTTP 面走 `httptest`（不监听端口）；`local` 形态 ⇒ 不碰 compose。
// 通过判据：最后一行 `ACCEPT_RESULT=PASS` 且退出码 0。
package main

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/store"
	"deployfix/src/internal/web"
)

var (
	checks   int
	failures []string
)

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

// closedEnv 是"闸门全关"（与生产默认一致）。
func closedEnv(string) string { return "" }

// subprocessOnly 只开**子进程**那一道（回滚要求的就是它）。
func subprocessOnly(name string) string {
	if name == agent.EnvAllowSubprocess {
		return "1"
	}
	return ""
}

type harness struct {
	home        string
	projectRoot string
	sessionDir  string
	target      string
	db          *store.Store
}

const (
	sessionID = "s74"
	token     = "tok74"
	original  = "services: {}\n"
	patched   = "services: {}\n# Agent 改过这里\n"
)

func newHarness() (*harness, error) {
	home, err := os.MkdirTemp("", "accept74-")
	if err != nil {
		return nil, err
	}
	h := &harness{home: home}
	h.projectRoot = filepath.Join(home, "proj")
	h.sessionDir = filepath.Join(home, "sessions", sessionID)
	h.target = filepath.Join(h.projectRoot, "docker-compose.yml")
	if err := os.MkdirAll(h.projectRoot, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(h.target, []byte(original), 0o644); err != nil {
		return nil, err
	}
	// 快照走**生产装配**（与回滚读同一份 `snapshots.jsonl`），再"改坏"文件 ——
	// 这就是一次真实部署改文件后的现场。
	manager, err := sandbox.NewSnapshotManager(
		sandbox.SnapshotSystem(sandbox.SystemOptions{GateEnv: closedEnv}), h.sessionDir, h.projectRoot)
	if err != nil {
		return nil, err
	}
	if _, err := manager.BackupFile(h.target); err != nil {
		return nil, err
	}
	if err := os.WriteFile(h.target, []byte(patched), 0o644); err != nil {
		return nil, err
	}
	db, err := store.Open(filepath.Join(home, "sessions.db"))
	if err != nil {
		return nil, err
	}
	if err := db.Create(sessionID, h.projectRoot, "local", map[string]any{}); err != nil {
		_ = db.Close()
		return nil, err
	}
	h.db = db
	return h, nil
}

func (h *harness) cleanup() {
	if h.db != nil {
		_ = h.db.Close()
	}
	_ = os.RemoveAll(h.home)
}

// system 现造一份生产装配（`gate` 决定闸门开不开；两份共用同一个临时数据目录）。
func (h *harness) system(gate func(string) string) http.Handler {
	system := web.Build(web.SystemOptions{
		Version:    "0.0.0-accept74",
		Home:       h.home,
		ConfigFile: filepath.Join(h.home, "config.toml"),
		Token:      func() string { return token },
		GateEnv:    gate,
		Environ:    func() map[string]string { return map[string]string{} },
		Sessions:   h.db,
		BaseDir:    h.home,
	})
	return system.Handler()
}

// call 打一条请求（httptest：不监听端口）；`withToken=false` 用来验鉴权。
func call(handler http.Handler, path string, body string, withToken bool) (int, string) {
	request := httptest.NewRequest("POST", path, strings.NewReader(body))
	if withToken {
		request.Header.Set("X-DeployFix-Token", token)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder.Code, recorder.Body.String()
}

// callGet 打一条只读请求（预览是 GET：它不改文件、不起进程，所以不需要 confirm）。
func callGet(handler http.Handler, path string, withToken bool) (int, string) {
	request := httptest.NewRequest("GET", path, nil)
	if withToken {
		request.Header.Set("X-DeployFix-Token", token)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder.Code, recorder.Body.String()
}

// listenThenRelease 占一个临时端口再立刻放开：既拿到"肯定在合法范围"的端口号，
// 又保证此刻没人听（探测要验的正是"连不上"）。
func listenThenRelease() int {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	return port
}

func readTarget(t *harness) string {
	raw, err := os.ReadFile(t.target)
	if err != nil {
		return "<读不到：" + err.Error() + ">"
	}
	return string(raw)
}

func main() {
	fmt.Println("验收 74：界面的会话回滚（改文件 → 回滚 → 恢复）")
	fmt.Printf("平台：%s/%s\n\n", runtime.GOOS, runtime.GOARCH)

	h, err := newHarness()
	if err != nil {
		fmt.Println("FAIL  造临时环境:", err)
		fmt.Println("ACCEPT_RESULT=FAIL（1 项）")
		os.Exit(1)
	}
	defer h.cleanup()
	fmt.Println("数据目录：" + h.home)
	fmt.Println("会话：" + sessionID + " · 项目根：" + h.projectRoot)
	fmt.Println("被改过的文件：" + h.target)
	fmt.Println()

	path := "/api/v1/sessions/" + sessionID + "/rollback"
	openGate := h.system(subprocessOnly)
	closedGate := h.system(closedEnv)

	// ①.1 路由真的注册了（钩子没接 / 没注册的话这里是 404，而不是 400）。
	code, body := call(openGate, path, "{}", true)
	check("①.1 路由已注册且拒绝未确认的请求", code == 400,
		fmt.Sprintf("要 400（没给 confirm），实际 %d：%s", code, body))

	// ①.2 破坏性动作必须带 token（它在 `/api/v1`，不是无鉴权的 `/api/*`）。
	code, body = call(openGate, path, `{"confirm": true}`, false)
	check("①.2 不带 token 必须 401", code == 401,
		fmt.Sprintf("要 401，实际 %d：%s", code, body))

	// ①.3 没确认 → 文件一个字节都不动。
	check("①.3 未确认时不许碰文件", readTarget(h) == patched, "文件被动过了："+readTarget(h))
	if code == 400 && strings.Contains(body, "snapshots.jsonl") {
		fmt.Println("      （提示：400 的文案里出现了快照文件 —— 检查是不是把「没确认」和「读坏了」混了）")
	}

	// ①.4 闸门关着 → 409 + 点名环境变量，**文件仍不动**。
	code, body = call(closedGate, path, `{"confirm": true}`, true)
	gateNamed := strings.Contains(body, agent.EnvAllowSubprocess)
	check("①.4 闸门关着时如实拒绝（409 + 点名环境变量）", code == 409 && gateNamed,
		fmt.Sprintf("要 409 且点名 %s，实际 %d：%s", agent.EnvAllowSubprocess, code, body))
	check("①.4b 闸门关着时一个字节都不许写", readTarget(h) == patched,
		"闸门关着却动了文件："+readTarget(h))
	check("①.4c 闸门关着时不回任何过程行（“没做”不许长得像“做过”）",
		!strings.Contains(body, "恢复: ") && !strings.Contains(body, "compose 服务已下线"),
		"拒绝的载荷里出现了过程行："+body)

	// ①.4d–①.4f 预览（2026-10-23 补）：**先摊开再问** —— 用户按下去之前就该看见会动哪些文件。
	previewPath := "/api/v1/sessions/" + sessionID + "/rollback/preview"
	code, body = callGet(closedGate, previewPath, true)
	check("①.4d 预览只读：闸门关着也能看，且一个字节都不动",
		code == 200 && strings.Contains(body, h.target) && strings.Contains(body, `"action":"restore"`) && readTarget(h) == patched,
		fmt.Sprintf("要 200 + 列出 %s + 文件不动，实际 %d：%s（文件=%q）", h.target, code, body, readTarget(h)))
	check("①.4e 预览如实说「现在跑不了」（gate.open=false + 点名闸门）",
		strings.Contains(body, `"open":false`) && strings.Contains(body, agent.EnvAllowSubprocess),
		"预览没说清闸门状态："+body)
	code, body = callGet(openGate, previewPath, true)
	check("①.4f 闸门开着时预览说能跑", code == 200 && strings.Contains(body, `"open":true`),
		fmt.Sprintf("要 200 + open=true，实际 %d：%s", code, body))

	// ①.5 闸门开着 → 真恢复 + 过程行。
	code, body = call(openGate, path, `{"confirm": true}`, true)
	check("①.5 回滚成功（200）", code == 200, fmt.Sprintf("实际 %d：%s", code, body))
	check("①.5b 文件真的回到快照里的原文", readTarget(h) == original,
		fmt.Sprintf("期望 %q，实际 %q", original, readTarget(h)))
	check("①.5c 过程行点名恢复了哪个文件", strings.Contains(body, "恢复: "+h.target),
		"载荷里没有「恢复: <路径>」："+body)
	check("①.5d 过程行带上最后那句「注意：」", strings.Contains(body, "注意："),
		"载荷里没有「注意：」："+body)

	// ①.5r 回滚**之前**那张相（v0.56.140）：回滚会把服务停掉，事后再问只能问出必然结论 ——
	// 所以"当时能不能用"必须动手前就记下来。这一次会话还没有健康目标 ⇒ 如实说"说不清"。
	check("①.5r 动手之前先照相（before 这一格）",
		strings.Contains(body, `"before":{"ran":false`) && strings.Contains(body, "回滚前通不通说不清"),
		"载荷里没有 before 或没写原因："+body)
	check("①.5r2 顺序是 before → check（先照相再报告结果）",
		strings.Index(body, `"before":`) >= 0 && strings.Index(body, `"before":`) < strings.Index(body, `"check":`),
		"before 没有排在 check 之前："+body)
	// ①.5g/①.5h 回滚后的**只读核验**（v0.56.129）：回滚只说「做了什么」，用户要的是「结果如何」。
	// local 且没有 bg_pids.json ⇒ 这一档该给「跑过 + 干净」，而且**不许**变成健康检查。
	check("①.5g 回滚之后带回核验结论（不是又一次静默）",
		strings.Contains(body, `"check":{`) && strings.Contains(body, `"ran":true`),
		"载荷里没有 check 或 ran 不是 true："+body)
	check("①.5h 本地形态没有残留进程记录 ⇒ 核验说干净",
		strings.Contains(body, `"ok":true`) && strings.Contains(body, "后台进程"),
		"核验结论不对（该说没有后台进程记录）："+body)

	// ①.5e 回滚是**幂等**的：预览回答的是「现在再回滚一次会做什么」，不是「哪里和快照不一样」——
	// 所以备份还在，它就如实说还要恢复；而再执行一次文件不会变坏。
	code, body = callGet(openGate, previewPath, true)
	check("①.5e 回滚之后预览仍如实说「还要恢复这份备份」（幂等，不是「没东西可做」）",
		code == 200 && strings.Contains(body, `"action":"restore"`),
		fmt.Sprintf("要 200 + action=restore，实际 %d：%s", code, body))
	code, body = call(openGate, path, `{"confirm": true}`, true)
	check("①.5f 再回滚一次不会把文件改坏（幂等）", code == 200 && readTarget(h) == original,
		fmt.Sprintf("要 200 且文件仍是原文，实际 %d：%q", code, readTarget(h)))

	// ①.5i–①.5k 端口探测（v0.56.132）：上面那次回滚时这次会话还没有健康端口记录 ⇒ 如实说"没问成"。
	check("①.5i 载荷里带端口探测这一格（ran=false）", strings.Contains(body, `"probe":{"ran":false`),
		"载荷里没有 probe 或 ran 不为 false："+body)
	check("①.5j 没留端口时如实写原因", strings.Contains(body, "没有留下可探测的健康目标"),
		"载荷里没有那句原因："+body)

	// ①.5k 补上健康端口（先占一个再放开 ⇒ 此刻确实没人听），再回滚一次：
	// 期望是**反的** —— 回滚就该把它停掉，连不上才对。
	freePort := listenThenRelease()
	if err := h.db.SetProjectFacts(sessionID, map[string]any{"health_ports": []any{freePort}}); err != nil {
		fmt.Println("FAIL  写健康端口:", err)
		failures = append(failures, "①.5k 写健康端口")
	} else {
		code, body = call(openGate, path, `{"confirm": true}`, true)
		check("①.5k 端口静下来时探测回 ok=true",
			code == 200 && strings.Contains(body, `"probe":{"ran":true,"ok":true`) && strings.Contains(body, "没有应答"),
			fmt.Sprintf("要 200 + probe ran/ok + 「没有应答」，实际 %d：%s", code, body))
		// ①.5s 同一个端口、两个时刻、结论相反 —— 这才是"照相"的意义：
		// 回滚前它就不通（当时这套部署没在服务），回滚后仍然没人应答（停干净了）。
		check("①.5s 回滚前那张相说「当时就不通」（与回滚后的「停干净」互不冒充）",
			strings.Contains(body, `"before":{"ran":true,"ok":false`) && strings.Contains(body, "回滚之前它就不通"),
			fmt.Sprintf("要 before ran=true/ok=false + 「回滚之前它就不通」，实际 %d：%s", code, body))
	}

	// ①.5l–①.5n 重新核验（v0.56.134）：GET …/rollback/check 只读、只回 probe。
	// 存在的理由：卡片上的结论是**回滚那一刻**的快照，用户按提示收尾之后要能再问一次。
	checkPath := "/api/v1/sessions/" + sessionID + "/rollback/check"
	code, body = callGet(openGate, checkPath, true)
	check("①.5l 重新核验回 200 且带 probe",
		code == 200 && strings.Contains(body, `"probe":{`),
		fmt.Sprintf("要 200 + probe，实际 %d：%s", code, body))
	check("①.5m 重新核验不带回滚过程行（只回答「现在怎样」）",
		!strings.Contains(body, `"lines"`) || !strings.Contains(body, "注意：git 工作区变更"),
		"核验载荷里混进了回滚过程行："+body)
	if err := h.db.SetProjectFacts(sessionID, map[string]any{
		"health_ports":   []any{},
		"health_targets": []any{},
	}); err != nil {
		fmt.Println("FAIL  清健康目标:", err)
		failures = append(failures, "①.5n 清健康目标")
	} else {
		code, body = callGet(openGate, checkPath, true)
		check("①.5n 没有目标时如实说没问成",
			code == 200 && strings.Contains(body, `"probe":{"ran":false`) &&
				strings.Contains(body, "没有留下可探测的健康目标"),
			fmt.Sprintf("要 200 + ran=false + 原因，实际 %d：%s", code, body))
	}
	// ①.5p–①.5q：**基线**（v0.56.135）—— 同样的「没有应答」，归因不同。
	// 起一个真 listener 拿端口再关掉（安静端口），配上不同的 health_baseline。
	quiet := listenThenRelease()
	for _, item := range []struct {
		name     string
		baseline string
		want     string
	}{
		{"部署结束时是通的 ⇒ 说「被回滚停掉」", "up", "部署结束时它是通的"},
		{"部署结束时就不通 ⇒ 说「不是回滚造成的」", "down", "不是回滚造成的"},
	} {
		if err := h.db.SetProjectFacts(sessionID, map[string]any{
			"health_targets":  []any{map[string]any{"port": quiet, "origin": "ports"}},
			"health_baseline": map[string]any{strconv.Itoa(quiet): item.baseline},
		}); err != nil {
			fmt.Println("FAIL  写基线:", err)
			failures = append(failures, "①.5p 写基线")
			continue
		}
		code, body = callGet(openGate, checkPath, true)
		check("①.5p "+item.name, code == 200 && strings.Contains(body, item.want),
			fmt.Sprintf("要 200 且含 %q，实际 %d：%s", item.want, code, body))
	}
	// 清基线要有**显式**的空表：`SetProjectFacts` 是合并语义（键还在就覆盖、没有的键保留），
	// 只写 health_targets 会把上一轮的基线留着 —— 那正是它该有的行为，所以这里显式清空。
	if err := h.db.SetProjectFacts(sessionID, map[string]any{
		"health_targets":  []any{map[string]any{"port": quiet, "origin": "ports"}},
		"health_baseline": map[string]any{},
	}); err != nil {
		fmt.Println("FAIL  清基线:", err)
	}
	code, body = callGet(openGate, checkPath, true)
	check("①.5q 没有基线就不猜（不出现「部署结束时」）",
		code == 200 && !strings.Contains(body, "部署结束时"),
		fmt.Sprintf("没有基线时不该归因，实际 %d：%s", code, body))
	code, _ = callGet(openGate, checkPath, false)
	check("①.5o 核验也要 token", code == 401, fmt.Sprintf("不带 token 要 401，实际 %d", code))

	// ①.6 未知会话 → 404（文案点名 id）。
	code, body = call(openGate, "/api/v1/sessions/s000/rollback", `{"confirm": true}`, true)
	check("①.6 未知会话 404 且点名 id", code == 404 && strings.Contains(body, "s000"),
		fmt.Sprintf("要 404 且带 s000，实际 %d：%s", code, body))

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	for _, name := range failures {
		fmt.Println("  -", name)
	}
	os.Exit(1)
}
