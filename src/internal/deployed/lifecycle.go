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

// 本文件是**本地形态真的起/停/看日志**这一层（行为等价迁移自 `src/deployfix/deployed.py`
// 的 `start` / `stop` / `down` / `purge` / `restart` / `logs` / `open_*` / `stop_holders`）。
//
// 它承载三条用户报过的真机事故，逐条钉住：
//   - **v0.56.42**「部署出来的项目文件夹除非重启否则完全删除不掉」→ `stop`/`down`/`purge`
//     真的按项目停登记进程（`procs.StopProject`），删不掉时列出**真正的占用者**；
//   - **v0.56.43**「本地部署的项目启动/停止/日志/打开目录按钮完全失效」→ 四条都真的做；
//   - **v0.56.47**「点启动报 ✗ 但其实起来了 / 起了跟没起一样」→ `SpawnBackground` 起完
//     **等一小会儿确认它还活着**，秒死就报 ✗ 并把退出码与日志尾部带回来（Popen 成功 ≠ 起来了）。

// SpawnProbeSeconds 是起服务后的存活探测窗口（Python `_SPAWN_PROBE_S`，**必须钉住**：
// 太短会把正常服务误判成秒死，太长则每次点「启动」都要多等）。金标里把它注入成 0。
const SpawnProbeSeconds = 1.2

// StartFailure 是"起不来"的错误，`Kind` 用 Python 的 `type(exc).__name__`
// （Go 的错误类型名与 Python 不同，但这个字符串是**界面文案**的一部分）。
type StartFailure struct {
	Kind string
	Msg  string
}

func (f *StartFailure) Error() string { return f.Kind + ": " + f.Msg }

// ── 启停 ─────────────────────────────────────────────────────────────────────

// Start 启动服务：**按这条登记真正有几个面来起**（见 `form.go`）。
//
//   - 纯容器（芋道 / faas-netes 这类）：`compose up -d` —— 与 v0.56.104 逐字节相同；
//   - 纯本地：按登记的命令/脚本真的起；
//   - 混合（中间件容器 + 前后端本地进程）：**容器面与本地面都要起**。`D:\LabSystem` 就是这种
//     （`docker-compose.yml` 里只有 mysql/redis，前后端是 `start_cmds` 里两条本地命令）。
//     v0.56.104 之前这里是 `form == "compose"` 一刀切 ⇒ 再点「启动」只起了两个容器、
//     后端 java 一步都没执行，卡片还因为容器在跑显示绿点（用户报的第 1 条）。
//
// v0.56.53：起之前先判定端口归属 —— ① 本项目已经在跑 → 不重复起；② 端口被别的项目/别的进程
// 占着 → **不启动**，把三条出路说清（起了也是半死，而且最容易滑向"去动别人的进程"）。
func (e Env) Start(item *registry.Item) map[string]any {
	// M3 · D1：k8s / helm / systemd 的启停**只给命令**（k8s/helm）或只跑用户级单元（systemd）——
	// 分流在 unsupportedFace 之前（见 backend.go 的「为什么不改 ManageFaces」）。
	if payload, handled := e.backendStart(item); handled {
		return payload
	}
	// M0 · P3：dockerfile 等其余几档在界面上没有可管理面 —— 明说不支持，
	// **一次 runner 都不调**（判据 manage_internal_test.go 用假 runner 数调用次数）。
	if message, unsupported := unsupportedFace(item, "启动"); unsupported {
		return map[string]any{"ok": false, "message": message}
	}
	lay := e.layoutOf(item)
	if lay.pure() {
		return e.composeAction(item, "up -d")
	}
	// 端口归属判定**只对纯本地面做**：混合形态下 `KnownPorts` 里那些 3307/6379 是**本项目
	// 自己的容器**在听，认成"别人占着"会把本来正确的启动拦下来 —— 那比不判定更糟。
	if !lay.containers {
		snapshot := ListenersSnapshot(e.Deps, 0)
		// v0.56.99（Windows 真机验收抓到）：父表必须**在这里解析一次** —— `System()` 不接
		// `Deps.Parents`（生产上恒为 nil），而 `PortAttribution` 的 `ownTree` 拿它认"本项目进程的子孙"；
		// 传 nil 会让"真正守着端口的是子进程"这条路径在生产上一句都不跑（判据自己喂父表 ⇒ 全绿）。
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
			return map[string]any{
				"ok": false, "blocked": "port_conflict", "conflicts": att.Others,
				"message": fmt.Sprintf("⛔ 没有启动：端口 %d 被%s占着%s\n"+
					"两个项目不能同时用同一个端口，请选一个："+
					"① 先到「我的项目」停掉%s，再回来启动这个；"+
					"② 给本项目**换端口**（改启动脚本/配置，或重新部署时在确认卡上指定）；"+
					"③ 取消。妙手**不会**替你停掉别人的服务。", port, who, extra, who),
			}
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
				return map[string]any{"ok": true, "already_running": true,
					"message": fmt.Sprintf("已经在跑（%s 上是本项目登记的服务）—— 未重复启动；"+
						"要重启请点「重启」，要看输出请点「日志」", joinInts(sorted, "/"))}
			}
		}
		// 「端口有人应、认不出是谁，而另一个登记项目也声明了它」→ 也不能硬起（起了必然抢不到端口，
		// 还容易误伤对方）。真机形态：服务是手工起的 / `procs.json` 是空的 → 归属认不出来。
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
				return map[string]any{
					"ok": false, "blocked": "port_conflict",
					"conflicts": []any{map[string]any{"port": port, "registered": true,
						"project": names, "root": "", "pid": 0}},
					"message": fmt.Sprintf("⛔ 没有启动：端口 %d 现在有响应，但**认不出是不是本项目**在跑；"+
						"另一个登记项目（%s）也声明了它。\n"+
						"请先点「看谁占着端口」核对占用者 —— 是对方的就先到「我的项目」停掉对方，"+
						"是本项目自己的旧实例就用「停干净」，或者给其中一个**换端口**。", port, names),
				}
			}
		}
	}
	// v0.56.82：**中间件先起，登记启动命令后起**（见 `middleware.go`）——用户报的
	// 「停止和启动的时侯并不会带上这些中间件」。顺序是判据的一部分
	// （`TestMiddlewareStartOrderIsBeforeBackend`）：中间件是后端能连上数据库/缓存的前提，
	// 排在后面等于白起。没有中间件面 ⇒ 两个函数都返回空，这一步与 v0.56.81 **逐字节相同**。
	//
	// v0.56.105：**纯容器形态不跑中间件那一步** —— 那条 compose 工程本来就是它的启动面
	// （中间件就在同一个 compose 文件里，`compose up -d` 已经把它们起了）；
	// 再单独起一遍只会在项目名对不上时起出第二套容器。只有"有本地面"或"没有容器面"时才需要。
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
	return result
}

// mergeContainerLocal 把「容器面」与「本地面」的启动结果并成一份（混合形态专用）。
//
// 两个面的 `ok` 取**与**：容器起了、后端没起，不能报成功 —— 用户点「打开」看到的是
// 前端的壳，而它背后的 API 一个都不在（现场 `[vite] http proxy error: /captchaImage`）。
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

// mergeMiddlewareStart 把中间件那一段的结果并进 `Start` 的返回值（**加法，不改既有键**）。
//
// 「中间件先起、后端后起」这条顺序就是靠这里体现的：中间件那段文案排在
// `localStart` 那段之前，而 `localStart` 是**等中间件就绪之后**才被调的。
func mergeMiddlewareStart(result map[string]any, entries, failures []any, note string) map[string]any {
	// v0.56.83：**一步都没做**但**有话要说**（问不到 Docker / 项目里有中间件声明却一个容器都
	// 找不到）—— 这时不能套"先起中间件（0 条命令）"那个抬头（那读起来像"我们做了、没事"），
	// 只把如实说明摆出来；`ok` 也**不动**（我们没做失败，只是没做成，而且说清楚了）。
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

// flagOK 一条起服务结果的前缀标记（✓/✗）—— 与 `localStart` 里那套写法同形。
func flagOK(entry map[string]any) string {
	if truthy(entry["ok"]) {
		return "✓"
	}
	return "✗"
}

// startMiddleware 起本次部署用到的中间件（**没有中间件 ⇒ 三个空值，一步都不多做**）。
//
// v0.56.83：主路径改成 `planMiddleware`（**运行时现问 Docker**，见 `middleware.go` 那段
// "为什么要有这一层"）—— 于是**旧记录**（建于采集机制之前、永远不会有 sidecar）也带得上。
// 执行走 `e.runner()`（前台、看退出码）而不是后台 spawner：`docker compose up -d` /
// `docker start` 本来就是短命命令，"1.2s 后还活着吗"那条判据必然把它误判成失败。
//
// 返回值：`(成功的那些, 失败的那些, 等待/如实说明)`。
func (e Env) startMiddleware(item *registry.Item) ([]any, []any, string) {
	plan := e.planMiddleware(item, "start")
	// 项目内那份脚本是**记录**（用户点「日志」、或照着手跑都看它）——顺手让它跟上本轮事实。
	// 执行不走脚本：直接跑 compose / docker 命令，少一层 `cmd.exe`、少一个平台依赖。
	for _, spec := range middlewaresOf(item) {
		if len(spec.containers) > 0 {
			continue // `docker run` 起的那几条没有 compose 命令行可写
		}
		e.ensureMiddlewareScript(item, []middlewareDeps{spec})
	}
	return e.runMiddlewareSteps(item, plan)
}

// stopMiddleware 收掉本次部署用到的中间件容器（**没有中间件 ⇒ 空串，一步都不多做**）。
//
// v0.56.83：`compose stop`（有 compose 项目标签时）/ `docker stop`（`docker run` 起的松容器）
// 两种都做，**绝不用 `down`**（`down` 删容器/网络，加 `-v` 还删卷 ⇒ 用户导入过的数据不可逆）。
func (e Env) stopMiddleware(item *registry.Item) string {
	return e.reportMiddlewareSteps(item, e.planMiddleware(item, "stop"))
}

// localStart 本地形态真的把服务起起来（用户在界面点「启动」）。
func (e Env) localStart(item *registry.Item) map[string]any {
	cwd := item.Str("start_cwd")
	if cwd == "" {
		cwd = item.Str("root")
	}
	// v0.56.46：老登记（只留了"最后启动的那一条"）在**第一次点启动时**自愈 ——
	// 从会话记录里把"会话结束时还开着"的命令补齐（事实来源，不猜）。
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
	// v0.56.83：`start_cwd` 只有**一格**（`registry.DeployedFields` 冻结 22 格，不许加），
	// 而多组件项目每条命令的目录各不相同 —— 现场那条 `cmd /c pnpm dev` 记在 `D:\yudao`，
	// 真跑过的却是 `D:\yudao\yudao-ui\yudao-ui-admin-vue3`，于是重放报
	// `ERR_PNPM_NO_IMPORTER_MANIFEST_FOUND … in "D:\yudao"`（`deploy-logs/yudao-1790947725-*.log`）。
	// 会话记录里有这条命令真跑过的 cwd ⇒ 用它（**空缝/没有记录 ⇒ 原样，老行为不变**）。
	var cwds map[string]string
	if e.Deps.CommandCwds != nil && item.Str("session_id") != "" {
		cwds = e.Deps.CommandCwds(item.Str("session_id"))
	}
	starts := []any{}
	failed := []any{}
	moved := []string{}
	folded := []string{}
	for _, recorded := range cmds {
		// ⚠ 顺序是判据：**先用登记里那条原始 argv 查 cwd**（会话记录按原始 argv 建键，
		// `CommandCwdKey` 是逐字拼接），**再**折窗口包装。反过来查不到 ⇒ 退回 `start_cwd`
		// （现场那个是后端目录）⇒ 前端那条命令会在后端目录里跑。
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
		// 说的是"为什么这次能看到输出了"：没折之前那些命令的输出在那扇新窗口里，
		// 妙手一个字节都收不到（现场日志是 0 字节）。
		lines = append(lines, "（已折掉「开新窗口」那层包装，命令输出现在收进本项目的日志：\n  "+
			strings.Join(folded, "\n  ")+"）")
	}
	// v0.56.47：起之前先说清"端口是不是被**别的已登记项目**占着" —— 现场就是这么把
	// 另一个项目的服务杀掉的（用户没被告知）。这里只提示，不替用户决定。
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

// ScriptArgv 启动脚本 → argv（沿用 `shellenv` 的语义：Windows 脚本用 powershell/cmd）。
func ScriptArgv(script string) []string {
	switch strings.ToLower(filepath.Ext(script)) {
	case ".ps1":
		return []string{"powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script}
	case ".bat", ".cmd":
		return []string{"cmd.exe", "/c", script}
	}
	return []string{script}
}

// SpawnBackground 在后台起一个本地服务进程，输出写进数据目录（同时登记进 procs）。
//
// v0.56.47（用户报的「点启动报 ✗ / 起了跟没起一样」）：起完**等一小会儿确认它还活着** ——
// 真机踩到的形态是命令"起"了却**秒死**（端口被占 / 路径不存在 / 脚本报错），而 Popen 成功
// 就报"已启动"，界面显示成功、实际什么都没起来。秒死时**不登记**（否则「停止」会去杀一个
// 早没了的 pid），并把日志尾部当失败原因带回去。
func (e Env) SpawnBackground(argv []string, cwd string, item *registry.Item) (bool, string, int) {
	logDir := filepath.Join(e.appDir(), "deploy-logs")
	if err := os.MkdirAll(logDir, 0o777); err != nil {
		return false, fmt.Sprintf("启动失败：OSError: %v", err), 0
	}
	// 同秒多条命令会撞名（v0.56.47 修）—— 加随机后缀兜底。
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
		item.Int("port"), filepath.Base(argv[0]), log) // 登记失败不影响启动
	// ⑨「记的 pid 是 cmd 层不是 node.exe」（v0.56.99，真机 se10b382021 / LabSystem）：
	// `npm run dev` 这类命令真正在跑的是**壳的子进程**（登记的是 cmd.exe PID 29512，真正监听
	// 8083 的是 node.exe PID 32624）—— 只登记壳，则「看谁占着端口」和「这个项目还在跑吗」
	// 问的都是壳。这里把**真正在监听的那一层**也登记进来（同一个 root ⇒ 停止时一起收、
	// 端口归属也能对上），并且**把观测到的真实端口**记进那一行（第⑧条要的正是这份证据）。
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

// listeningDescendants 找 `pid` 的子孙里**正在监听端口**的那些（清单第⑨条）。
//
// 与 `PortAttribution` 的 `ownTree` 同一个道理：`npm run dev` / `cmd /c start.bat` 这类命令下，
// 登记的那个 pid 只是**壳**，真正在跑的是它的子进程。两条缝（监听表 / 父子表）任一没接，
// 或者根本查不到监听者，就返回 nil —— **一步都不多做**，老行为逐字节不变。
//
// ⚠ v0.56.99 的真机修正：父表**不能**直接看 `e.Parents`（`System()` 不接它、生产上恒为 nil，
// 那样这条修法一句都不跑 —— Windows 真机实测 `procs.json` 里只有壳进程那一行）。改走
// `e.Deps.parentsOf()`：显式注入优先，否则读本机一次（这条路刚 spawn 完，成本是相称的）。
func (e Env) listeningDescendants(pid int) []observedListener {
	if pid <= 0 || e.Listeners == nil {
		return nil
	}
	parentMap := e.Deps.parentsOf()
	if len(parentMap) == 0 {
		return nil
	}
	portOf := map[int]int{} // pid → 最小的那个监听端口（同一 pid 多端口时结果必须确定，不能随 map 迭代漂移）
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

// waitAlive 等一小会儿看刚起的进程还在不在（查不到就**当作活着**）。
//
// 判据两道：① `Child.Poll()`（顺带回收 POSIX 僵尸）；② 平台原语 `PIDAlive`。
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

// Stop 停止服务：**按这条登记真正有几个面来停**（见 `form.go`）。
// 纯容器 `compose stop`；纯本地真的停掉登记的后台进程（v0.56.42）；混合形态**两面都停**。
func (e Env) Stop(item *registry.Item) map[string]any {
	// M3 · D1：k8s / helm 的「停止」= 只给命令（默认不代跑）；systemd 用户级单元真跑 stop。
	if payload, handled := e.backendStop(item); handled {
		return payload
	}
	// M0 · P3：同上 —— 不支持在界面停的形态不跑任何命令（也不去 stopProject 误停本地进程）。
	if message, unsupported := unsupportedFace(item, "停止"); unsupported {
		return map[string]any{"ok": false, "message": message}
	}
	lay := e.layoutOf(item)
	if lay.pure() {
		return e.composeAction(item, "stop")
	}
	if !lay.containers {
		result := e.stopProject(item.Str("root"))
		invalidateRuntimeCaches()
		message := ProcsMessage("已停止", result)
		if result.Count == 0 {
			// 老登记（procs 之前部署的）没有进程记录 → 现场扫一遍占用者，把话说清
			if found := e.holders(item.Str("root")); len(found) > 0 {
				message += fmt.Sprintf("；另外扫到 %d 个进程占用该目录（不是本次登记的，需你确认后再结束）",
					len(found))
			}
		}
		// v0.56.82：**中间件容器也要收**（用户报的「停止…并不会带上这些中间件」）。
		// ⚠ 用 `compose stop`，**绝不许用 `down`**（`down` 删容器/网络，加 `-v` 还删卷 ⇒
		// 现场那套 mysql 里是用户导入过的数据，误用就是不可逆的数据丢失）。
		// 这一步只加在**本地形态**：`form=compose` 的项目整条 compose 工程本来就是它的
		// 启动面（`composeAction(item,"stop")` 已经把它自己的中间件一起停了）。
		if middlewareMessage := e.stopMiddleware(item); middlewareMessage != "" {
			message += "\n" + middlewareMessage
		}
		return map[string]any{"ok": result.OK, "message": message, "procs": stopResultJSON(result)}
	}
	// v0.56.105：**混合形态**（中间件容器 + 前后端本地进程）—— 三个面都要停：
	// 本地面（登记的后台进程）、容器面（`compose stop`，**不是 down**）、中间件面。
	// v0.56.104 之前这里直接 `return e.composeAction(item,"stop")` ⇒ 前后端本地进程
	// 一个都没停，用户再点「启动」时旧实例还占着端口（`D:\LabSystem` 现场就是这样）。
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
	return map[string]any{"ok": result.OK && truthy(compose["ok"]), "message": message,
		"procs": stopResultJSON(result), "containers": compose}
}

// Down 停干净：容器形态 `compose down`（连容器/网络一起移除）**并**停掉本项目后台进程。
//
// 与 `Stop` 的区别：`stop` 只把容器停下来（容器、数据卷都还在），`down` 是清场 ——
// 删目录前要用它，否则容器还挂着 bind mount，Windows 上目录照样删不动。
func (e Env) Down(item *registry.Item) map[string]any {
	// M3 · D1：k8s / helm **不做**「停干净」——那要 `kubectl delete -f` / `helm uninstall`，
	// 是破坏性操作（T3 + 显式确认 + 回滚前快照），本卡只给命令、默认不代跑。
	// 所以这里**原样返回「停止」那条结论**（default_run=false），绝不再往下走
	// `stopProject` + `compose down` —— 那两条对这两档毫无意义，还会让"已清场"读起来像真的。
	//
	// systemd 例外：用户级单元 stop 是免提权的正常动作，Down 与 Stop 同义（都真停），
	// 但**不许**顺手 disable / 删单元文件（那要用户点头）。
	if form := BackendKind(item.Str("form")); form != "" {
		if payload, handled := e.backendStop(item); handled {
			return payload
		}
		return map[string]any{"ok": false, "message": "这一档（form=" + form +
			"）不支持在界面里「停干净」；请用 CLI 手工清场（妙手不会替你删资源）。"}
	}
	result := e.stopProject(item.Str("root"))
	invalidateRuntimeCaches()
	if !e.layoutOf(item).containers {
		message := ProcsMessage("已停止", result)
		// v0.56.105：本地形态「停干净」也要收中间件容器。`Purge` 走的就是这条路 ——
		// 中间件容器还挂着 bind mount 时 Windows 上工程目录根本删不动（删目录会静默失败）。
		if middlewareMessage := e.stopMiddleware(item); middlewareMessage != "" {
			message += "\n" + middlewareMessage
		}
		return map[string]any{"ok": result.OK, "message": message,
			"procs": stopResultJSON(result)}
	}
	compose := e.composeAction(item, "down")
	compose["procs"] = stopResultJSON(result)
	compose["message"] = strOf(compose["message"]) + "\n" + ProcsMessage("后台进程", result)
	return compose
}

// Purge **停干净 → 删工程目录 → 摘登记**（v0.56.42）。
//
// 语义刻意分三层（`remove` 只摘登记、`stop`/`down` 只停、`purge` 才动文件）：
// 删目录是破坏性操作，必须由调用方显式点名，不能顺手做掉。
func (e Env) Purge(item *registry.Item, deleteFiles bool) map[string]any {
	// M3 · D1：k8s / helm 的「清理」只到「给命令」为止，**不许删本地目录、不许摘登记** ——
	// 集群上的资源还在跑（我们默认没代跑 delete/uninstall），这时候把本地工程与登记删掉，
	// 用户就彻底失去了"这些东西是哪个项目、用哪份清单装的"这条线索。
	// 所以整条到来就如实拒绝，并把「先下线、再清理」的顺序说清。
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
		// M3 · D1：k8s / helm 的 Down 是「只给命令、没代跑」——这时**不许**说「已停止服务」
		// （三态纪律：什么都没发生就不能读起来像发生了）。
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

// Restart 重启：纯容器 `compose restart`；其余形态 = 停（按面全停）+ 起（按面全起）。
//
// v0.56.53：起的那一步走 `Start`（而不是直接 `localStart`）—— 于是"端口被别的项目占着"
// 同样会被拦下并把原因说清，不会闷头起出一份半死的服务。
// v0.56.105：混合形态也走 `Stop` + `Start`（`compose restart` 只重启容器，前后端不会重起）。
func (e Env) Restart(item *registry.Item) map[string]any {
	// M3 · D1：k8s / helm 的「重启」同样是**只给命令**（rollout restart / upgrade），默认不代跑；
	// systemd 用户级单元 = stop + start（两边都真跑，任一段失败就如实报失败）。
	if BackendKind(item.Str("form")) != "" {
		stopped := e.Stop(item)
		started := e.Start(item)
		return map[string]any{"ok": truthy(started["ok"]) && truthy(stopped["ok"]),
			"stopped": stopped, "started": started,
			"message": strings.TrimSpace(strOf(stopped["message"]) + "\n" + strOf(started["message"]))}
	}
	if e.layoutOf(item).pure() {
		return e.composeAction(item, "restart")
	}
	stopped := e.Stop(item)
	started := e.Start(item)
	return map[string]any{"ok": truthy(started["ok"]), "stopped": stopped, "started": started,
		"message": strings.TrimSpace(strOf(stopped["message"]) + "\n" + strOf(started["message"]))}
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
	// M2 · A5/A6：多文件工程的 `COMPOSE_FILE` 只对本项目子进程生效（单文件 ⇒ env 为空 ⇒
	// 走老原语，行为逐字节不变）。
	code, out := e.runCompose(argv, item.Str("root"), e.composeEnvOf(entry, composeEntryHasFile(entry)),
		600*time.Second)
	return map[string]any{"ok": code == 0, "message": tailChars(out, 400), "argv": pyjson.AsList(argv)}
}

// ── 日志 ─────────────────────────────────────────────────────────────────────

// Logs 日志：容器形态走 `compose logs`；**本地形态汇总真实留下的日志文件**（v0.56.43）。
//
// ① 该项目的后台服务输出 —— `procs.json` 的记录带 `log_path`（v0.56.43 起记下真实路径），
// 或按 `sessions/<id>/logs/bg-<名字>-<pid>-<ts>.log` 兜底；
// ② 部署会话的命令输出 —— 登记行的 `session_id` → `sessions/<id>/logs/*-run.err|out`。
func (e Env) Logs(item *registry.Item, tail int) map[string]any {
	// M3 · D1：k8s / helm 走 kubectl logs，systemd 走 journalctl --user -u（见 backend.go）。
	if payload, handled := e.backendLogs(item, tail); handled {
		return payload
	}
	// M0 · P3：dockerfile 等其余几档不支持在界面看，不跑 compose logs（也不去翻本地日志当答案）。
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

// bgLogPath 后台服务的输出文件：**优先用登记里的真实路径**，glob 只当兜底。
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

// OpenFolder 用**系统文件管理器**打开工程目录（v0.56.43；远程目标如实拒绝）。
func (e Env) OpenFolder(item *registry.Item) map[string]any {
	if target := item.Str("target"); target != "" {
		return map[string]any{"ok": false, "message": fmt.Sprintf(
			"「%s」上的目录本机打不开：远程目标的工程目录在对方机器上（%s）", target, item.Str("root"))}
	}
	return e.OpenPath(item.Str("root"))
}

// OpenPath 打开任意**本机**目录（工程目录 / 日志目录都用它）。只认存在的目录，不猜。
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
		// 与双击资源管理器同一条路径（`start` 是 cmd 内建命令，第一个空参数是窗口标题）
		return []string{"cmd.exe", "/c", "start", "", path}
	case "darwin":
		return []string{"open", path}
	default:
		return []string{"xdg-open", path}
	}
}

// ── 结束"用户确认过的"占用进程（v0.56.47）────────────────────────────────────

// StopHolders 结束**用户确认过**的占用进程（不是我们登记的 → 必须逐个核对命令行，防 pid 复用）。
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
	result := e.stopProject(item.Str("root")) // 顺手把登记过的也停掉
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

// ── 会话里的"还开着的命令"（v0.56.46 的事实来源）──────────────────────────────

// SessionOpenCommands 某个部署会话里**还开着**的命令。
//
// 「还开着」的判据经了两轮才说清：
//   - v0.56.167：超时 / 空闲切断 / 用户中止 / 起不来四条路径把 `exit_code` 记成 -1
//     （`tools.ExitCodeUnknown`），不再留 NULL —— 从前它们会被这里当成常驻服务，
//     点一次「启动」就把已经死掉的命令再拉一遍；
//   - v0.56.171：`commands.end_reason` 把「结束了但没拿到退出码」和「还在跑」（两个 NULL）
//     分开，读面 `store.OpenCommands` 在 SQL 里就只要 `exit_code IS NULL AND end_reason IS NULL`。
//     下面那个 `exit_code != nil` 守卫留着只当兜底：假件与老调用方只给得出退出码这一列。
//
// 读不到（没有库/没有这张表/会话不存在）→ 空列表，**绝不抛**。返回值按命令本体去重。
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

// sessionCommandsFor 这条登记行**该从会话记录里吸收哪些**"还开着"的命令。
//
// v0.56.97（在册候选②）：一个会话现在可能对应**多行**登记 —— 主项目 + 接入的组件
// （`web/backfill.go` 的组件分派一次写两行），而它们**共享同一个 `session_id`**。
// 若原样返回整会话的命令，点组件行的「启动」会把主项目的命令一起起起来（反之亦然）：
// 用户看到的现场就是"起了两份、第二个 dev server 端口冲突、前端反而没起来"。
//
// 归属判据只有一条**事实来源**：这条命令真跑过的 `cwd`（`Deps.CommandCwds`，v0.56.83）。
// 规则 = **最深匹配** —— 命令归给"root 最深且包含该 cwd"的那一行（与回填分派同一套口径）。
// 保守之处（**不猜**，都是原样返回 ⇒ 老行为逐字节不变）：
//   - 会话只有一行登记（绝大多数老项目）⇒ 原样返回；
//   - 拿不到 cwd 表（会话记录没了 / 手搓 Env / 金标）⇒ 原样返回；
//   - 某条命令没有 cwd 记录、或它的 cwd 不在任何一行 root 下 ⇒ **留着**
//     （没有事实说它属于别处；宁可多留一条，也不凭空丢掉一条启动命令）。
func (e Env) sessionCommandsFor(item *registry.Item) [][]string {
	all := SessionOpenCommands(item.Str("session_id"), e)
	if len(all) == 0 || e.Deps.CommandCwds == nil {
		return all
	}
	sid := strings.TrimSpace(item.Str("session_id"))
	selfID := item.Str("id")
	rows, _ := registry.Deployed.Load(e.Home)
	roots := map[string]string{} // 行 id → Resolve(root)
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
		return all // 一个会话一行（老项目）⇒ 老行为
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

// RefreshStartCommands 把会话库里**还开着**的命令补进这条登记（老登记"只记了一半"的一次性自愈）。
//
// 只在真的有新东西时写盘（幂等）；返回合并后的全部启动命令。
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
		// 会话记录的顺序 = **真实的启动顺序**（后端先、前端后），所以以它为主；
		// 登记里有而会话记录没有的（例如人工补的）接在后面，不丢。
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

// slug 与 Python `_slug` 一字不差的等价实现（日志文件名的前缀就是它）。
func slug(name string) string {
	text := strings.Trim(slugRe.ReplaceAllString(strings.TrimSpace(name), "-"), "-.")
	if text == "" {
		return "app"
	}
	return text
}

// nowStamp 等价 Python `_now()`：`%Y-%m-%dT%H:%M:%SZ`（**不是** RFC3339 的 `+00:00`）。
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
