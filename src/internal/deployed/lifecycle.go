package deployed

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/procs"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/registry"
)

const SpawnProbeSeconds = 1.2

type StartFailure struct {
	Kind string
	Msg  string
}

func (f *StartFailure) Error() string { return f.Kind + ": " + f.Msg }

// ── 启停 ─────────────────────────────────────────────────────────────────────

func (e Env) Start(item *registry.Item) map[string]any {
	if payload, handled := e.backendStart(item); handled {
		return e.finishLifecycle(item, "start", payload)
	}
	if message, unsupported := unsupportedFace(item, "启动"); unsupported {
		return e.finishLifecycle(item, "start", map[string]any{"ok": false, "message": message})
	}
	lay := e.layoutOf(item)
	if lay.pure() {
		return e.finishLifecycle(item, "start", e.composeAction(item, "up -d"))
	}
	if !lay.containers {
		snapshot := ListenersSnapshot(e.Deps, 0)
		parents := e.Deps.parentsOf()
		att := PortAttribution(item, e.Deps, snapshot, parents, nil)
		if len(att.Others) > 0 {
			first := att.Others[0]
			who := fmt.Sprintf("另一个进程（pid=%v）", first["pid"])
			if truthy(first["registered"]) {
				root := strOf(first["root"])
				if root == "" {
					root = "?"
				}
				who = fmt.Sprintf("已登记的项目「%v」（%s）", first["project"], root)
			}
			port := intOfAny(first["port"])
			extra := ""
			for _, owner := range PortOwners(port, e.Deps, snapshot, parents) {
				pid := owner["pid"]
				if intOfAny(pid) == 0 {
					pid = first["pid"]
				}
				cmd := headChars(strOf(owner["cmdline"]), 120)
				if cmd != "" {
					extra = fmt.Sprintf("（pid=%v：%s）", pid, cmd)
				} else {
					extra = fmt.Sprintf("（pid=%v）", pid)
				}
				if truthy(owner["registered"]) && !truthy(first["registered"]) {
					who = fmt.Sprintf("已登记的项目「%v」（%v）", owner["project"], owner["root"])
				}
				break
			}
			return e.finishLifecycle(item, "start", map[string]any{
				"ok": false, "blocked": "port_conflict", "conflicts": att.Others,
				"message": fmt.Sprintf("⛔ 没有启动：端口 %d 被%s占着%s\n"+
					"两个项目不能同时用同一个端口，请选一个："+
					"① 先到「我的项目」停掉%s，再回来启动这个；"+
					"② 给本项目**换端口**（改启动脚本/配置，或重新部署时在确认卡上指定）；"+
					"③ 取消。妙手**不会**替你停掉别人的服务。", port, who, extra, who),
			})
		}
		allPorts := registry.KnownPorts(item)
		if len(allPorts) > 0 {
			mine := map[int]bool{}
			for _, port := range att.Mine {
				mine[port] = true
			}
			covered := true
			for _, port := range allPorts {
				if !mine[port] {
					covered = false
					break
				}
			}
			if covered {
				sorted := append([]int{}, att.Mine...)
				sort.Ints(sorted)
				return e.finishLifecycle(item, "start", map[string]any{"ok": true, "already_running": true,
					"message": fmt.Sprintf("已经在跑（%s 上是本项目登记的服务）—— 未重复启动；"+
						"要重启请点「重启」，要看输出请点「日志」", joinInts(sorted, "/"))})
			}
		}
		if len(att.Mine) == 0 {
			declared := e.declaredConflicts()
			unclear := []int{}
			for _, port := range att.Unknown {
				if len(declared[port]) > 1 {
					unclear = append(unclear, port)
				}
			}
			if len(unclear) > 0 {
				port := unclear[0]
				names := ownerNames(declared[port])
				return e.finishLifecycle(item, "start", map[string]any{
					"ok": false, "blocked": "port_conflict",
					"conflicts": []any{map[string]any{"port": port, "registered": true,
						"project": names, "root": "", "pid": 0}},
					"message": fmt.Sprintf("⛔ 没有启动：端口 %d 现在有响应，但**认不出是不是本项目**在跑；"+
						"另一个登记项目（%s）也声明了它。\n"+
						"请先点「看谁占着端口」核对占用者 —— 是对方的就先到「我的项目」停掉对方，"+
						"是本项目自己的旧实例就用「停干净」，或者给其中一个**换端口**。", port, names),
				})
			}
		}
	}
	var entries, failures []any
	note := ""
	if !lay.containers || lay.local {
		entries, failures, note = e.startMiddleware(item)
	}
	var result map[string]any
	if lay.containers {
		container := e.composeAction(item, "up -d")
		if lay.local {
			result = mergeContainerLocal(container, e.localStart(item))
		} else {
			result = container
		}
	} else {
		result = e.localStart(item)
	}
	if len(entries) > 0 || len(failures) > 0 || note != "" {
		result = mergeMiddlewareStart(result, entries, failures, note)
	}
	invalidateRuntimeCaches()
	return e.finishLifecycle(item, "start", result)
}

func mergeContainerLocal(container, local map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range local {
		out[key] = value
	}
	out["containers"] = container
	out["ok"] = truthy(container["ok"]) && truthy(local["ok"])
	out["message"] = "① 容器面（docker compose up -d）：\n" + strOf(container["message"]) +
		"\n② 本地面（登记的启动命令）：\n" + strOf(local["message"])
	return out
}

func mergeMiddlewareStart(result map[string]any, entries, failures []any, note string) map[string]any {
	if len(entries) == 0 && len(failures) == 0 {
		result["middleware"] = map[string]any{"starts": []any{}, "failed": []any{}, "message": note}
		result["message"] = note + "\n" + strOf(result["message"])
		return result
	}
	head := []string{fmt.Sprintf("先起中间件（本部署用到的 Docker 容器，%d 条命令）：", len(entries))}
	for _, raw := range entries {
		entry := raw.(map[string]any)
		line := fmt.Sprintf("  %s %s", flagOK(entry), strings.Join(argvStrings(entry["argv"]), " "))
		if pid := intOfAny(entry["pid"]); pid != 0 {
			line += fmt.Sprintf("  [pid=%d]", pid)
		}
		head = append(head, line)
	}
	if note != "" {
		head = append(head, "  "+note)
	}
	if len(failures) > 0 {
		reasons := []string{}
		for index, raw := range failures {
			if index >= 3 {
				break
			}
			reasons = append(reasons, strOf(raw.(map[string]any)["message"]))
		}
		head = append(head, "  ⚠ 中间件没起成功："+strings.Join(reasons, "；")+
			"\n（中间件是后端能连上数据库/缓存的前提 —— 它没起来时后端多半也起不来）")
	}
	result["middleware"] = map[string]any{
		"starts": entries, "failed": failures, "message": strings.Join(head, "\n")}
	if existing, ok := result["ok"]; ok && !truthy(existing) {
		result["message"] = strings.Join(head, "\n") + "\n" + strOf(result["message"])
		return result
	}
	result["ok"] = len(failures) == 0
	result["message"] = strings.Join(head, "\n") + "\n" + strOf(result["message"])
	return result
}

func flagOK(entry map[string]any) string {
	if truthy(entry["ok"]) {
		return "✓"
	}
	return "✗"
}

func (e Env) startMiddleware(item *registry.Item) ([]any, []any, string) {
	plan := e.planMiddleware(item, "start")
	for _, spec := range middlewaresOf(item) {
		if len(spec.containers) > 0 {
			continue // `docker run` 起的那几条没有 compose 命令行可写
		}
		e.ensureMiddlewareScript(item, []middlewareDeps{spec})
	}
	return e.runMiddlewareSteps(item, plan)
}

func (e Env) stopMiddleware(item *registry.Item) string {
	return e.reportMiddlewareSteps(item, e.planMiddleware(item, "stop"))
}

// localStart 本地形态真的把服务起起来（用户在界面点「启动」）。
func (e Env) localStart(item *registry.Item) map[string]any {
	cwd := item.Str("start_cwd")
	if cwd == "" {
		cwd = item.Str("root")
	}
	if item.Str("session_id") != "" {
		e.RefreshStartCommands(item)
	}
	cmds := registry.StartCommands(item)
	if len(cmds) == 0 {
		if entry := item.Str("entry"); entry != "" && fileExists(entry) {
			cmds = [][]string{ScriptArgv(entry)}
		}
	}
	if len(cmds) == 0 {
		return map[string]any{"ok": false, "message": fmt.Sprintf(
			"这条登记没有记录启动方式（部署时没抓到启动命令，工程目录里也没有启动脚本）——"+
				"请点「重新部署」让我按项目重新跑一遍并记下它；或告诉我启动命令，我补进登记。\n"+
				"工程目录：%s", item.Str("root"))}
	}
	if !isDir(cwd) {
		return map[string]any{"ok": false, "message": fmt.Sprintf("工程目录不在了：%s", cwd)}
	}
	spawn := e.spawner()
	var cwds map[string]string
	if e.Deps.CommandCwds != nil && item.Str("session_id") != "" {
		cwds = e.Deps.CommandCwds(item.Str("session_id"))
	}
	starts := []any{}
	failed := []any{}
	moved := []string{}
	folded := []string{}
	for _, recorded := range cmds {
		cmdCwd := CommandCwdFor(recorded, cwd, cwds)
		if cmdCwd != cwd {
			moved = append(moved, fmt.Sprintf("%s → %s", strings.Join(recorded, " "), cmdCwd))
		}
		argv, wasFolded := StripStartWrapper(recorded)
		if wasFolded {
			folded = append(folded, fmt.Sprintf("%s → %s",
				strings.Join(recorded, " "), strings.Join(argv, " ")))
		}
		ok, message, pid := spawn(argv, cmdCwd, item)
		entry := map[string]any{"argv": pyjson.AsList(argv), "pid": pid, "ok": ok, "message": message}
		if wasFolded {
			entry["folded_from"] = pyjson.AsList(recorded)
		}
		if ok {
			starts = append(starts, entry)
		} else {
			failed = append(failed, entry)
		}
	}
	lines := []string{fmt.Sprintf("按登记的 %d 条启动命令依次起服务（成功 %d 条、失败 %d 条）：",
		len(cmds), len(starts), len(failed))}
	for _, raw := range append(append([]any{}, starts...), failed...) {
		entry := raw.(map[string]any)
		flag := "✗"
		if truthy(entry["ok"]) {
			flag = "✓"
		}
		line := fmt.Sprintf("  %s %s", flag, strings.Join(argvStrings(entry["argv"]), " "))
		if pid := intOfAny(entry["pid"]); pid != 0 {
			line += fmt.Sprintf("  [pid=%d]", pid)
		}
		lines = append(lines, line)
	}
	if len(failed) > 0 {
		reasons := []string{}
		for index, raw := range failed {
			if index >= 3 {
				break
			}
			reasons = append(reasons, strOf(raw.(map[string]any)["message"]))
		}
		lines = append(lines, "失败原因："+strings.Join(reasons, "；"))
	}
	lines = append(lines, fmt.Sprintf("工作目录：%s", cwd))
	if len(moved) > 0 {
		lines = append(lines, "（按会话记录定位到的真实目录：\n  "+strings.Join(moved, "\n  ")+"）")
	}
	if len(folded) > 0 {
		lines = append(lines, "（已折掉「开新窗口」那层包装，命令输出现在收进本项目的日志：\n  "+
			strings.Join(folded, "\n  ")+"）")
	}
	for _, port := range registry.KnownPorts(item) {
		report := PortConflictReport(port, e.Deps, nil, nil)
		if len(report) == 0 {
			continue
		}
		root := strOf(report["root"])
		if root != "" && e.norm(root) != e.norm(item.Str("root")) {
			lines = append([]string{"⚠ " + strOf(report["message"])}, lines...)
			break
		}
	}
	pid := 0
	if len(starts) > 0 {
		pid = intOfAny(starts[0].(map[string]any)["pid"])
	}
	var argvOut any
	if len(cmds) == 1 {
		argvOut = pyjson.AsList(cmds[0])
	} else {
		list := make([]any, 0, len(cmds))
		for _, cmd := range cmds {
			list = append(list, pyjson.AsList(cmd))
		}
		argvOut = list
	}
	return map[string]any{"ok": len(failed) == 0, "message": strings.Join(lines, "\n"),
		"pid": pid, "argv": argvOut, "starts": starts, "failed": failed, "cwd": cwd}
}

func (e Env) spawner() Spawner {
	if e.Spawn != nil {
		return e.Spawn
	}
	return func(argv []string, cwd string, item *registry.Item) (bool, string, int) {
		return e.SpawnBackground(argv, cwd, item)
	}
}

func ScriptArgv(script string) []string {
	switch strings.ToLower(filepath.Ext(script)) {
	case ".ps1":
		return []string{"powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script}
	case ".bat", ".cmd":
		return []string{"cmd.exe", "/c", script}
	}
	return []string{script}
}

func (e Env) SpawnBackground(argv []string, cwd string, item *registry.Item) (bool, string, int) {
	logDir := filepath.Join(e.appDir(), "deploy-logs")
	if err := os.MkdirAll(logDir, 0o777); err != nil {
		return false, fmt.Sprintf("启动失败：OSError: %v", err), 0
	}
	log := filepath.Join(logDir, fmt.Sprintf("%s-%d-%s.log", slug(item.Str("name")),
		int64(e.stamp()), e.suffix()))
	if len(argv) == 0 {
		return false, "启动失败：ValueError: argv 不能为空", 0
	}
	handle, err := os.OpenFile(log, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return false, fmt.Sprintf("启动失败：OSError: %v", err), 0
	}
	child, err := e.startChild(argv, cwd, handle)
	_ = handle.Close() // 子进程已经拿到自己的 fd（与 Python 的 with 退出时同一效果）
	if err != nil {
		kind, msg := startFailureParts(err)
		return false, fmt.Sprintf("启动失败：%s: %s", kind, msg), 0
	}
	if !e.waitAlive(child, e.probeSeconds()) {
		code, _ := child.Poll()
		return false, fmt.Sprintf("命令执行了，但 %.1fs 内就退出了（退出码 %d；"+
			"常见原因：端口被占 / 路径或脚本不存在 / 缺依赖）\n工作目录：%s\n输出（%s）：\n%s",
			e.probeSeconds(), code, cwd, log, e.tailFile(log, 12)), child.PID()
	}
	e.record(child.PID(), item.Str("root"), cwd, argv, item.Str("session_id"), logDir,
		item.Int("port"), filepath.Base(argv[0]), log)
	for _, listener := range e.listeningDescendants(child.PID()) {
		e.record(listener.pid, item.Str("root"), cwd, argv, item.Str("session_id"), logDir,
			listener.port, filepath.Base(argv[0]), log)
	}
	return true, fmt.Sprintf("已启动 [pid=%d]：%s\n工作目录：%s\n输出：%s",
		child.PID(), strings.Join(argv, " "), cwd, log), child.PID()
}

// observedListener 一个"真正守着端口"的进程（pid + 它守着的那个端口）。
type observedListener struct {
	pid  int
	port int
}

func (e Env) listeningDescendants(pid int) []observedListener {
	if pid <= 0 || e.Listeners == nil {
		return nil
	}
	parentMap := e.Deps.parentsOf()
	if len(parentMap) == 0 {
		return nil
	}
	portOf := map[int]int{}
	for _, row := range e.Listeners() {
		if row.PID <= 0 || row.Port <= 0 {
			continue
		}
		if current, ok := portOf[row.PID]; !ok || row.Port < current {
			portOf[row.PID] = row.Port
		}
	}
	if len(portOf) == 0 {
		return nil
	}
	children := map[int][]int{}
	for child, parent := range parentMap {
		children[parent] = append(children[parent], child)
	}
	out := []observedListener{}
	seen := map[int]bool{}
	queue := append([]int{}, children[pid]...)
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if seen[current] {
			continue
		}
		seen[current] = true
		if port, ok := portOf[current]; ok {
			out = append(out, observedListener{pid: current, port: port})
		}
		queue = append(queue, children[current]...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].pid < out[j].pid })
	return out
}

func (e Env) probeSeconds() float64 {
	if e.ProbeSeconds != nil {
		return *e.ProbeSeconds
	}
	return SpawnProbeSeconds
}

func startFailureParts(err error) (string, string) {
	var failure *StartFailure
	if errors.As(err, &failure) {
		return failure.Kind, failure.Msg
	}
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, exec.ErrNotFound) ||
		errors.Is(err, os.ErrNotExist) {
		return "FileNotFoundError", err.Error()
	}
	return "OSError", err.Error()
}

func (e Env) waitAlive(child Child, seconds float64) bool {
	pid := child.PID()
	if pid <= 0 {
		return true
	}
	deadline := e.monotonic() + max(0, seconds)
	for {
		if _, exited := child.Poll(); exited {
			return false
		}
		if !e.pidAlive(pid) {
			return false
		}
		if e.monotonic() >= deadline {
			return true
		}
		e.sleep(0.15)
	}
}

// ── 停止与清理 ───────────────────────────────────────────────────────────────

// lifecycleOutcome maps an operation payload to the durable last_result value.
func lifecycleOutcome(action string, payload map[string]any) string {
	if payload == nil {
		return "unknown"
	}
	if truthy(payload["requires_confirmation"]) {
		return "unknown"
	}
	if truthy(payload["ok"]) {
		if strings.HasPrefix(action, "start") || strings.HasPrefix(action, "restart") {
			return "running"
		}
		return "stopped"
	}
	return "failed"
}

// persistLifecycleOutcome writes the real start/stop/down/restart result back
// to deployed.json. Write failures are surfaced in the returned payload and
// never converted into a fake success.
func (e Env) persistLifecycleOutcome(item *registry.Item, action string, payload map[string]any) map[string]any {
	if !e.PersistLifecycle || item == nil || payload == nil {
		return payload
	}
	rows, err := registry.Deployed.Load(e.Home)
	if err != nil {
		payload["status_write_error"] = err.Error()
		return payload
	}
	state := lifecycleOutcome(action, payload)
	message := strings.TrimSpace(strOf(payload["message"]))
	if message == "" {
		message = "部署操作结果：" + action
	}
	found := false
	for _, row := range rows {
		if row.Str("id") == item.Str("id") || (item.Str("root") != "" &&
			hostpath.Equal(row.Str("root"), item.Str("root"))) {
			found = true
			row.Set("last_result", state)
			row.Set("last_message", message)
		}
	}
	if !found {
		return payload
	}
	if err := e.saveDeployed(rows); err != nil {
		payload["status_write_error"] = err.Error()
		return payload
	}
	payload["persisted_result"] = state
	return payload
}

func (e Env) finishLifecycle(item *registry.Item, action string, payload map[string]any) map[string]any {
	return e.persistLifecycleOutcome(item, action, payload)
}

func (e Env) Stop(item *registry.Item) map[string]any {
	// M3 · D1：k8s / helm 的「停止」= 只给命令（默认不代跑）；systemd 用户级单元真跑 stop。
	if payload, handled := e.backendStop(item); handled {
		return e.finishLifecycle(item, "stop", payload)
	}
	if message, unsupported := unsupportedFace(item, "停止"); unsupported {
		return e.finishLifecycle(item, "stop", map[string]any{"ok": false, "message": message})
	}
	lay := e.layoutOf(item)
	if lay.pure() {
		return e.finishLifecycle(item, "stop", e.composeAction(item, "stop"))
	}
	if !lay.containers {
		result := e.stopProject(item.Str("root"))
		invalidateRuntimeCaches()
		message := ProcsMessage("已停止", result)
		if result.Count == 0 {
			if found := e.holders(item.Str("root")); len(found) > 0 {
				message += fmt.Sprintf("；另外扫到 %d 个进程占用该目录（不是本次登记的，需你确认后再结束）",
					len(found))
			}
		}
		if middlewareMessage := e.stopMiddleware(item); middlewareMessage != "" {
			message += "\n" + middlewareMessage
		}
		return e.finishLifecycle(item, "stop", map[string]any{"ok": result.OK, "message": message, "procs": stopResultJSON(result)})
	}
	result := e.stopProject(item.Str("root"))
	invalidateRuntimeCaches()
	message := ProcsMessage("已停止", result)
	if result.Count == 0 {
		if found := e.holders(item.Str("root")); len(found) > 0 {
			message += fmt.Sprintf("；另外扫到 %d 个进程占用该目录（不是本次登记的，需你确认后再结束）",
				len(found))
		}
	}
	compose := e.composeAction(item, "stop")
	message += "\n" + strOf(compose["message"])
	if middlewareMessage := e.stopMiddleware(item); middlewareMessage != "" {
		message += "\n" + middlewareMessage
	}
	return e.finishLifecycle(item, "stop", map[string]any{"ok": result.OK && truthy(compose["ok"]), "message": message,
		"procs": stopResultJSON(result), "containers": compose})
}

func (e Env) Down(item *registry.Item) map[string]any {
	if form := BackendKind(item.Str("form")); form != "" {
		if payload, handled := e.backendStop(item); handled {
			return e.finishLifecycle(item, "down", payload)
		}
		return e.finishLifecycle(item, "down", map[string]any{"ok": false, "message": "这一档（form=" + form +
			"）不支持在界面里「停干净」；请用 CLI 手工清场（妙手不会替你删资源）。"})
	}
	result := e.stopProject(item.Str("root"))
	invalidateRuntimeCaches()
	if !e.layoutOf(item).containers {
		message := ProcsMessage("已停止", result)
		if middlewareMessage := e.stopMiddleware(item); middlewareMessage != "" {
			message += "\n" + middlewareMessage
		}
		return e.finishLifecycle(item, "down", map[string]any{"ok": result.OK, "message": message,
			"procs": stopResultJSON(result)})
	}
	compose := e.composeAction(item, "down")
	compose["procs"] = stopResultJSON(result)
	compose["message"] = strOf(compose["message"]) + "\n" + ProcsMessage("后台进程", result)
	return e.finishLifecycle(item, "down", compose)
}

func (e Env) Purge(item *registry.Item, deleteFiles bool) map[string]any {
	if form := BackendKind(item.Str("form")); form != "" {
		if form == BackendK8s || form == BackendHelm {
			hint := "请先按「停止」给出的命令下线集群资源（确认之后由你执行），" +
				"再回来清理本地工程"
			if form == BackendHelm {
				hint = "请先按「停止」给出的 helm uninstall 下线 release（确认之后由你执行），" +
					"再回来清理本地工程"
			}
			return map[string]any{"ok": false, "deleted": false, "root": item.Str("root"),
				"holders": []any{}, "stopped": e.Down(item),
				"message": "这一档（form=" + form + "）不支持在界面里「清理」：" + hint +
					"。妙手不会替你删本地文件（集群上的资源还在）。"}
		}
	}
	stopped := e.Down(item)
	out := map[string]any{"ok": false, "stopped": stopped, "deleted": false,
		"root": item.Str("root"), "holders": []any{}, "message": ""}
	if !deleteFiles {
		if !truthy(stopped["ok"]) && truthy(stopped["requires_confirmation"]) {
			out["ok"] = false
			out["message"] = "未删除文件（按你的选择）；" + strOf(stopped["message"])
			return out
		}
		out["ok"] = true
		out["message"] = "已停止服务（未删除文件，按你的选择）"
		return out
	}
	ok, why := e.removeTree(item.Str("root"))
	if ok {
		e.removeDeployed(item.Str("id"))
		out["ok"] = true
		out["deleted"] = true
		out["message"] = fmt.Sprintf("已停止服务并删除目录：%s", item.Str("root"))
		return out
	}
	holders := e.holders(item.Str("root"))
	out["holders"] = holders
	out["message"] = fmt.Sprintf("服务已停，但目录仍删不掉：%s\n", why) +
		LockHint(item.Str("root"), holders)
	return out
}

func (e Env) Restart(item *registry.Item) map[string]any {
	if BackendKind(item.Str("form")) != "" {
		stopped := e.Stop(item)
		started := e.Start(item)
		return e.finishLifecycle(item, "restart", map[string]any{"ok": truthy(started["ok"]) && truthy(stopped["ok"]),
			"stopped": stopped, "started": started,
			"message": strings.TrimSpace(strOf(stopped["message"]) + "\n" + strOf(started["message"]))})
	}
	if e.layoutOf(item).pure() {
		return e.finishLifecycle(item, "restart", e.composeAction(item, "restart"))
	}
	stopped := e.Stop(item)
	started := e.Start(item)
	return e.finishLifecycle(item, "restart", map[string]any{"ok": truthy(started["ok"]), "stopped": stopped, "started": started,
		"message": strings.TrimSpace(strOf(stopped["message"]) + "\n" + strOf(started["message"]))})
}

// composeAction 跑一条 compose 子命令（本地形态明确拒绝并指路）。
func (e Env) composeAction(item *registry.Item, action string) map[string]any {
	// 不在界面管理的那几档：先于「本地形态」那一句拦下来（不然会说成「请用启动脚本」，
	// 而 k8s/helm/systemd 根本没有启动脚本）。
	if message, unsupported := unsupportedFace(item, "执行该操作"); unsupported {
		return map[string]any{"ok": false, "message": message}
	}
	if item.Str("form") != "compose" {
		return map[string]any{"ok": false, "message": "本地形态请用启动脚本（界面里有路径）"}
	}
	entry := item.Str("entry")
	argv := e.composeArgv(entry)
	argv = append(argv, strings.Fields(action)...)
	code, out := e.runCompose(argv, item.Str("root"), e.composeEnvOf(entry, composeEntryHasFile(entry)),
		600*time.Second)
	return map[string]any{"ok": code == 0, "message": tailChars(out, 400), "argv": pyjson.AsList(argv)}
}

// ── 日志 ─────────────────────────────────────────────────────────────────────

func (e Env) Logs(item *registry.Item, tail int) map[string]any {
	// M3 · D1：k8s / helm 走 kubectl logs，systemd 走 journalctl --user -u（见 backend.go）。
	if payload, handled := e.backendLogs(item, tail); handled {
		return payload
	}
	if message, unsupported := unsupportedFace(item, "看日志"); unsupported {
		return map[string]any{"ok": false, "message": message}
	}
	if item.Str("form") == "compose" {
		entry := item.Str("entry")
		argv := e.composeArgv(entry)
		argv = append(argv, "logs", "--tail", strconv.Itoa(tail))
		code, out := e.runCompose(argv, item.Str("root"), e.composeEnvOf(entry, composeEntryHasFile(entry)),
			120*time.Second)
		return map[string]any{"ok": code == 0, "message": tailChars(out, 8000)}
	}
	return e.localLogs(item, tail)
}

func (e Env) localLogs(item *registry.Item, tail int) map[string]any {
	sections := []string{}
	files := []string{}
	for _, process := range e.forRoot(item.Str("root"), false) {
		path := bgLogPath(process)
		if path == "" {
			continue
		}
		body := e.tailFile(path, max(20, tail/2))
		if body == "" {
			continue
		}
		label := process.Str("label")
		if label == "" {
			if argv := process.StrList("argv"); len(argv) > 0 {
				label = argv[0]
			} else {
				label = "服务"
			}
		}
		sections = append(sections, fmt.Sprintf("── 后台服务 %s（pid=%d）\n%s", label, process.Int("pid"), body))
		files = append(files, path)
	}
	if sessionID := item.Str("session_id"); sessionID != "" {
		if logs := e.sessionLogDir(sessionID); logs != "" {
			entries := []string{}
			for _, pattern := range []string{"*-run.err", "*-run.out"} {
				matches, _ := filepath.Glob(filepath.Join(logs, pattern))
				sort.Strings(matches)
				entries = append(entries, matches...)
			}
			nonEmpty := []string{}
			for _, path := range entries {
				if info, err := os.Stat(path); err == nil && info.Size() > 0 {
					nonEmpty = append(nonEmpty, path)
				}
			}
			if len(nonEmpty) > 6 {
				nonEmpty = nonEmpty[len(nonEmpty)-6:]
			}
			for _, path := range nonEmpty {
				body := e.tailFile(path, max(20, tail/3))
				if body == "" {
					continue
				}
				sections = append(sections, fmt.Sprintf("── 部署会话命令输出 %s\n%s", filepath.Base(path), body))
				files = append(files, path)
			}
		}
	}
	if len(sections) == 0 {
		return map[string]any{"ok": false, "files": []any{}, "message": fmt.Sprintf(
			"没有留下日志：%s 不是妙手启动的（或它的会话记录已被清理）。\n"+
				"本地形态的日志来自「后台服务输出」与「部署会话的命令输出」——"+
				"两处都没有，说明这次部署没经过妙手。可以点「重新部署」让它接管，"+
				"或在对话里让它按启动脚本重新跑一遍。", item.Str("root"))}
	}
	head := fmt.Sprintf("本地形态日志（%d 段；来源：后台服务输出 + 部署会话命令输出）\n工程目录：%s\n",
		len(sections), item.Str("root"))
	out := make([]any, 0, len(files))
	for _, path := range files {
		out = append(out, path)
	}
	return map[string]any{"ok": true, "files": out, "message": head + strings.Join(sections, "\n\n")}
}

func (e Env) sessionLogDir(sessionID string) string {
	path := filepath.Join(e.appDir(), "sessions", sessionID, "logs")
	if isDir(path) {
		return path
	}
	return ""
}

func bgLogPath(process *registry.Item) string {
	if recorded := process.Str("log_path"); recorded != "" && fileExists(recorded) {
		return recorded
	}
	sessionDir := process.Str("session_dir")
	if sessionDir == "" {
		return ""
	}
	logs := filepath.Join(sessionDir, "logs")
	if !isDir(logs) {
		return ""
	}
	hits, _ := filepath.Glob(filepath.Join(logs, fmt.Sprintf("bg-*-%d-*.log", process.Int("pid"))))
	if len(hits) == 0 {
		return ""
	}
	return sortByModTimeDesc(hits)[0]
}

func (e Env) tailFile(path string, lines int) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	rows := []string{}
	for _, line := range pytext.SplitLines(decodeUTF8Replace(raw)) {
		if strings.TrimSpace(line) != "" {
			rows = append(rows, line)
		}
	}
	limit := max(1, lines)
	if len(rows) > limit {
		rows = rows[len(rows)-limit:]
	}
	return strings.Join(rows, "\n")
}

// ── 打开目录 ─────────────────────────────────────────────────────────────────

func (e Env) OpenFolder(item *registry.Item) map[string]any {
	if target := item.Str("target"); target != "" {
		return map[string]any{"ok": false, "message": fmt.Sprintf(
			"「%s」上的目录本机打不开：远程目标的工程目录在对方机器上（%s）", target, item.Str("root"))}
	}
	return e.OpenPath(item.Str("root"))
}

func (e Env) OpenPath(path string) map[string]any {
	if strings.TrimSpace(path) == "" {
		return map[string]any{"ok": false, "message": "没给路径"}
	}
	if LooksLikeURL(path) {
		return map[string]any{"ok": false, "message": fmt.Sprintf(
			"这是仓库/网址，不是本机目录：%s —— 工程目录是「部署到哪个目录」那一项"+
				"（点「重新部署」会把它登记对）。", path)}
	}
	target := expandUser(path)
	if !isDir(target) {
		return map[string]any{"ok": false, "message": fmt.Sprintf("目录不存在：%s（可能已被删除或移动）", target)}
	}
	ok, message := e.opener()(target)
	return map[string]any{"ok": ok, "message": message, "path": target}
}

func openWithFileManager(path string) (bool, string) {
	argv := fileManagerArgv(path)
	if _, err := proc.Start(argv, proc.Options{}, io.Discard); err != nil {
		return false, fmt.Sprintf("打不开文件管理器：%s: %v（手动打开：%s）",
			errorTypeName(err), err, path)
	}
	return true, fmt.Sprintf("已用系统文件管理器打开：%s", path)
}

func fileManagerArgv(path string) []string {
	switch runtime.GOOS {
	case "windows":
		return []string{"cmd.exe", "/c", "start", "", path}
	case "darwin":
		return []string{"open", path}
	default:
		return []string{"xdg-open", path}
	}
}

func (e Env) StopHolders(item *registry.Item, targets []any) map[string]any {
	killed := []any{}
	skipped := []any{}
	for _, raw := range targets {
		pid := intOfAny(fieldOf(raw, "pid"))
		want := strOf(fieldOf(raw, "cmdline"))
		if pid <= 0 {
			continue
		}
		now := e.procCommand(pid)
		if !e.procAlive(pid) {
			skipped = append(skipped, map[string]any{"pid": pid, "why": "进程已退出"})
			continue
		}
		if want != "" && now != "" && strings.TrimSpace(want) != strings.TrimSpace(now) {
			skipped = append(skipped, map[string]any{"pid": pid,
				"why": "命令行与刚才看到的不一致（pid 可能被复用）", "now": now})
			continue
		}
		if e.procKill(pid, true, true) {
			why := "终止失败"
			if !e.procAlive(pid) {
				why = ""
			}
			killed = append(killed, map[string]any{"pid": pid, "why": why})
			continue
		}
		why := "终止失败"
		if !e.procAlive(pid) {
			why = ""
		}
		skipped = append(skipped, map[string]any{"pid": pid, "why": why})
	}
	result := e.stopProject(item.Str("root"))
	message := fmt.Sprintf("已结束 %d 个进程", len(killed))
	if len(skipped) > 0 {
		parts := []string{}
		for index, raw := range skipped {
			if index >= 4 {
				break
			}
			entry := raw.(map[string]any)
			parts = append(parts, fmt.Sprintf("pid=%v：%s", entry["pid"], strOf(entry["why"])))
		}
		message += fmt.Sprintf("；跳过 %d 个（%s）", len(skipped), strings.Join(parts, "、"))
	}
	message += "；" + ProcsMessage("登记进程", result)
	return map[string]any{"ok": len(skipped) == 0, "killed": killed, "skipped": skipped,
		"procs": stopResultJSON(result), "message": message}
}

// ProcsMessage 把 `procs.StopProject` 的结果渲染成人话（数字与原因都来自真实结果）。
func ProcsMessage(prefix string, result procs.StopResult) string {
	parts := []string{fmt.Sprintf("%s后台进程：%d 个已停止", prefix, len(result.Stopped))}
	if len(result.Exited) > 0 {
		parts = append(parts, fmt.Sprintf("%d 个本就已退出", len(result.Exited)))
	}
	if len(result.Reused) > 0 {
		parts = append(parts, fmt.Sprintf("%d 个 pid 已被系统复用（保守跳过，没误杀）", len(result.Reused)))
	}
	if len(result.Failed) > 0 {
		who := []string{}
		for index, raw := range result.Failed {
			if index >= 4 {
				break
			}
			label := strOf(fieldOf(raw, "label"))
			if label == "" {
				label = "?"
			}
			text := fmt.Sprintf("%s(pid=%v)", label, fieldOf(raw, "pid"))
			if why := strOf(fieldOf(raw, "why")); why != "" {
				text += "：" + why
			}
			who = append(who, text)
		}
		parts = append(parts, fmt.Sprintf("%d 个停不掉（%s）", len(result.Failed), strings.Join(who, "、")))
	}
	if result.Count == 0 {
		parts = append(parts, "本项目没有登记的后台进程")
	}
	return strings.Join(parts, "；")
}

func SessionOpenCommands(sessionID string, env Env) [][]string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || env.CommandsFn == nil {
		return [][]string{}
	}
	commands, err := env.CommandsFn(sid)
	if err != nil {
		return [][]string{}
	}
	out := [][]string{}
	for _, item := range commands {
		if value, ok := item["exit_code"]; ok && value != nil {
			continue // 有退出码 = 早已结束，不是常驻服务
		}
		raw := item["argv"]
		if text, ok := raw.(string); ok { // 会话库里 argv 是 JSON 文本
			parsed, err := pyjson.Decode([]byte(text))
			if err != nil {
				continue
			}
			raw = parsed
		}
		argv, ok := toStringList(raw)
		if !ok || len(argv) == 0 {
			continue
		}
		if !containsCommand(out, argv) {
			out = append(out, argv)
		}
	}
	return registry.DedupeStartCommands(out)
}

func (e Env) sessionCommandsFor(item *registry.Item) [][]string {
	all := SessionOpenCommands(item.Str("session_id"), e)
	if len(all) == 0 || e.Deps.CommandCwds == nil {
		return all
	}
	sid := strings.TrimSpace(item.Str("session_id"))
	selfID := item.Str("id")
	rows, _ := registry.Deployed.Load(e.Home)
	roots := map[string]string{}
	for _, row := range rows {
		if sid == "" || strings.TrimSpace(row.Str("session_id")) != sid {
			continue
		}
		root := hostpath.Resolve(row.Str("root"))
		if root == "" || root == "." {
			continue
		}
		roots[row.Str("id")] = root
	}
	if len(roots) < 2 || roots[selfID] == "" {
		return all
	}
	cwds := e.Deps.CommandCwds(sid)
	if len(cwds) == 0 {
		return all
	}
	out := [][]string{}
	for _, argv := range all {
		cwd := hostpath.Resolve(strings.TrimSpace(cwds[CommandCwdKey(argv)]))
		if cwd == "" || cwd == "." {
			out = append(out, argv) // 没有 cwd 记录：不猜
			continue
		}
		owner, ownerLen := "", -1
		for id, root := range roots {
			if !hostpath.IsRelativeTo(cwd, root) || len(root) <= ownerLen {
				continue
			}
			owner, ownerLen = id, len(root)
		}
		if owner == "" || owner == selfID {
			out = append(out, argv)
		}
	}
	return out
}

func (e Env) RefreshStartCommands(item *registry.Item) [][]string {
	cmds := registry.StartCommands(item)
	sessionCmds := e.sessionCommandsFor(item)
	stored := item.StrLists("start_cmds")
	if len(stored) == 0 {
		if single := item.StrList("start_cmd"); len(single) > 0 {
			stored = [][]string{single}
		}
	}
	var merged [][]string
	if len(sessionCmds) > 0 {
		combined := [][]string{}
		for _, cmd := range sessionCmds {
			combined = append(combined, append([]string{}, cmd...))
		}
		for _, cmd := range cmds {
			if !containsCommand(sessionCmds, cmd) {
				combined = append(combined, append([]string{}, cmd...))
			}
		}
		merged = registry.DedupeStartCommands(combined)
	} else {
		merged = cmds
	}
	if len(merged) == 0 {
		return cmds
	}
	if sameCommands(merged, stored) && sameStringList(item.StrList("start_cmd"), merged[0]) {
		return merged // 已经是干净的，别白写盘
	}
	item.Set("start_cmds", commandsToAny(merged))
	item.Set("start_cmd", pyjson.AsList(merged[0]))
	rows, _ := registry.Deployed.Load(e.Home)
	for _, row := range rows {
		if row.Str("id") == item.Str("id") {
			row.Set("start_cmds", commandsToAny(merged))
			row.Set("start_cmd", pyjson.AsList(merged[0]))
			_ = e.saveDeployed(rows)
			break
		}
	}
	return merged
}

func (e Env) removeDeployed(id string) bool {
	rows, _ := registry.Deployed.Load(e.Home)
	keep := []*registry.Item{}
	found := false
	for _, row := range rows {
		if row.Str("id") == id {
			found = true
			continue
		}
		keep = append(keep, row)
	}
	if !found {
		return false
	}
	_ = e.saveDeployed(keep)
	return true
}

func invalidateRuntimeCaches() {
	InvalidateTrackedCache()
	InvalidateListenerCache()
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

var slugRe = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

func slug(name string) string {
	text := strings.Trim(slugRe.ReplaceAllString(strings.TrimSpace(name), "-"), "-.")
	if text == "" {
		return "app"
	}
	return text
}

func nowStamp() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05Z")
}

func randomSuffix() string {
	buffer := make([]byte, 3)
	if _, err := rand.Read(buffer); err != nil {
		return "000000"
	}
	return hex.EncodeToString(buffer)
}

func toStringList(raw any) ([]string, bool) {
	switch value := raw.(type) {
	case []string:
		out := make([]string, 0, len(value))
		for _, item := range value {
			out = append(out, item)
		}
		return out, true
	case []any:
		out := make([]string, 0, len(value))
		for _, item := range value {
			out = append(out, strOf(item))
		}
		return out, true
	}
	return nil, false
}

func containsCommand(cmds [][]string, want []string) bool {
	for _, cmd := range cmds {
		if sameStringList(cmd, want) {
			return true
		}
	}
	return false
}

func sameStringList(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func sameCommands(left, right [][]string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if !sameStringList(left[index], right[index]) {
			return false
		}
	}
	return true
}

func commandsToAny(cmds [][]string) []any {
	out := make([]any, 0, len(cmds))
	for _, cmd := range cmds {
		out = append(out, pyjson.AsList(cmd))
	}
	return out
}

func argvStrings(value any) []string {
	list, ok := toStringList(value)
	if !ok {
		return []string{}
	}
	return list
}
