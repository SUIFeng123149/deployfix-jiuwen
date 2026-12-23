package web

// 会话回滚的**判据层**（2026-10-23 R1 · 架构审查建议 R1）。
//
// 背景（用户看得见的那条裂缝）：`agent.PerformRollback` 早就整份迁完了，但它的**生产调用点
// 只有一个** —— `internal/cli/run_rollback.go:88`（`deployfix rollback <id>`）。界面里
// 一句回滚都没有，用户只能看到"已完成的写入不回滚"那行小字；想反悔得回到终端、还得知道会话 id。
//
// 这一层只做**三件"能不能"的判断**，不重造回滚本身：
//
//	① 会话在不在（库里查不到 → 404）；
//	② 它是不是**还在跑**（活会话表里有且没 Done → 409）——
//	   跑到一半回滚会和 Agent 正在写的文件打架，结果两边都不对；
//	③ 有没有**项目根**（没有 → 400）—— 快照备份的相对路径与 compose 的 -f 都靠它，
//	   空着跑下去等于"回滚了一个不存在的项目"。
//
// 然后交给 `internal/rollback.Perform`（CLI 与界面**共用**的那一份装配；闸门、快照错误、
// 7 条注入点全在那里，见那个包的注释）。
//
// 状态码口径（与这一层其它写接口一致，由 `internal/httpapi` 按 FastAPI 的 `{"detail": …}` 写出）：
//
//	404 「会话不存在：<id>」
//	409 「会话还在跑…」/ 闸门关着（`agent.GatesClosedError` 的原话：**未执行**，不是"试过失败"）
//	400 「没有项目根…」
//
// 「破坏性动作必须显式点名」那条纪律（`docs/dev/web-api.md` §1）落在**路由**里：
// 请求体不给 `{"confirm": true}` 连这一层都进不来（见 `httpapi.sessionRollback`）。

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/rollback"
	"deployfix/src/internal/store"
)

// SessionRollbackDeps 是回滚判据层的注入面（**8 条：前 4 条必填，后 4 条可选**）。
//
// 为什么把「跑一次回滚」也做成注入点：这条判据要在**不起子进程、不碰真文件**的前提下
// 单测到（四条出口每条一个用例），而真跑的那一条由 `internal/rollback` 自己的真文件
// 测试与 `acceptance/74` 盯着。
type SessionRollbackDeps struct {
	// Sessions 会话库（`store.Get` 给出 `project_root` / `deploy_method`）。
	Sessions *store.Store
	// SessionDir 会话目录（`<APP_DIR>/sessions/<id>`）—— 快照与 `bg_pids.json` 的落点。
	SessionDir func(sessionID string) string
	// Running 这条会话**此刻还在跑**吗（活会话表里有、且没 Done）。
	Running func(sessionID string) bool
	// Perform 真跑一次回滚，返回过程行（生产 = `rollback.Perform`）。
	Perform func(sessionDir string, projectRoot string, deployMethod string) ([]string, error)
	// Plan 只算「会发生什么」，不执行（生产 = `rollback.Plan`）。
	//
	// 与 `Perform` 分开挂的理由：预览要能在**闸门关着**时看（那正是最需要先看一眼的时候），
	// 而 `Perform` 进门第一句就是查闸门。
	Plan func(sessionDir string, projectRoot string, deployMethod string) (rollback.Preview, error)
	// Verify 回滚之后**只读**核验一次（生产 = `rollback.Verify`）。
	//
	// 为什么挂在这里而不是另开一个接口：用户点的是「回滚」，"服务到底停没停"是这次动作的
	// **结论**，不是一个独立操作 —— 拆成两次点击只会让多数人不点第二次。
	// nil = 这一份装配不核验（载荷里就没有 `check` 这一格，界面也不显示）。
	Verify func(sessionDir string, projectRoot string, deployMethod string) (rollback.Check, error)
	// Health 回滚之后问一句「这些端口还有人在听吗」（生产 = `rollback.ProbeStopped`）。
	//
	// 与 `Verify` 分工：`Verify` 数的是**容器与后台进程记录**（只有 compose / local 有对象可数），
	// 这一条问的是**端口**（跨形态都能问）。期望是**反的**：回滚就该把它们停掉 ⇒ 连不上才对。
	// nil = 这一份装配不问（载荷里就没有 `probe` 这一格，界面也不显示）。
	Health func(targets []rollback.Target) rollback.StoppedProbe
	// Serving 在**回滚之前**问一句「这套部署现在还能用吗」（生产 = `rollback.ProbeServingTargets`，v0.56.140）。
	//
	// 为什么要在动手之前问：`Health` 只能回答「该停的停了没」（期望是反的），而用户还关心
	// 另一句 —— 我回滚掉的是一套当时还能用的部署，还是一套本来就坏的？前者是收工，
	// 后者说明真正的故障在部署那边。回滚之后再问就没有意义了（服务已经被停掉）。
	// nil = 这一份装配不做回滚前探测（载荷里就没有 `before` 这一格，界面也不显示）。
	Serving func(targets []rollback.Target) rollback.ServingProbe
}

// SessionRollbackCheck 是「重新核验」（v0.56.134，只读）。
//
// 为什么要单独给一个入口：回滚卡片上的 probe 是**回滚那一刻**的快照。用户照着提示
// 把残留的容器停掉、或把占端口的程序关掉之后，需要再问一次 —— 否则他只能再回滚一遍
// （那是破坏性动作）才能看到新结论。这里只做探测，不碰文件、不起子进程（探测本身是回环连接）。
func SessionRollbackCheck(deps SessionRollbackDeps, sessionID string) (any, error) {
	record, projectRoot, deployMethod, err := rollbackTarget(deps, sessionID)
	if err != nil {
		return nil, err
	}
	fields := []pyjson.Field{
		pyjson.F("session_id", sessionID),
		pyjson.F("ok", true),
		pyjson.F("project_root", projectRoot),
		pyjson.F("deploy_method", deployMethod),
	}
	if deps.Health != nil {
		fields = append(fields, pyjson.F("probe", probeObject(deps.Health(recordProbeTargets(record)))))
	}
	return pyjson.NewObjectFrom(fields...), nil
}

// SessionRollback 按会话回滚，返回**保序**载荷
// （`{session_id, ok, project_root, deploy_method, lines, before?, check?, probe?}`）。
//
// `lines` 是 `agent.PerformRollback` 的**过程行原样**（「恢复: x」/「compose 服务已下线…」/
// 最后那句「注意：…」）—— 界面把它当报告逐行贴出来，不在这里改写（改写就等于第二套口径）。
func SessionRollback(deps SessionRollbackDeps, sessionID string) (any, error) {
	record, projectRoot, deployMethod, err := rollbackTarget(deps, sessionID)
	if err != nil {
		return nil, err
	}
	// 先照一张相：**回滚之前**这套部署到底通不通（v0.56.140）。
	//
	// 放在 `Perform` 之前是这件事的全部要点 —— 回滚会把服务停掉，之后再问只能问出
	// 「它停了」这个必然结论。闸门关着时这几次探测是白花的（最坏 12 × 400ms），换来的是
	// 执行路径上只有一次探测，不会多出「探测挡在回滚前面」的分支。
	before := rollback.ServingProbe{}
	if deps.Serving != nil {
		before = deps.Serving(recordProbeTargets(record))
	}
	lines, err := deps.Perform(deps.SessionDir(sessionID), projectRoot, deployMethod)
	if err != nil {
		// 闸门关着 = **这一步没做**（不是"试过失败"）：原话照转，状态码单列 409。
		var closed agent.GatesClosedError
		if errors.As(err, &closed) {
			return nil, &HTTPError{Status: http.StatusConflict, Message: closed.Error()}
		}
		return nil, err
	}
	restored := make([]any, 0, len(lines))
	for _, line := range lines {
		restored = append(restored, line)
	}
	fields := []pyjson.Field{
		pyjson.F("session_id", sessionID),
		pyjson.F("ok", true),
		pyjson.F("project_root", projectRoot),
		pyjson.F("deploy_method", deployMethod),
		pyjson.F("lines", restored),
	}
	if deps.Serving != nil {
		// 回滚**之前**那张相：只说"当时问到什么"，不改 `ok`、不上抛（探测失败不是回滚失败）。
		fields = append(fields, pyjson.F("before", servingObject(before)))
	}
	if deps.Verify != nil {
		// 核验**失败不影响"回滚成功"这个结论**（回滚已经做完了），所以它的 error 只降级成
		// 一行说明，绝不上抛把 200 变 500；同理核验说"没停干净"也不改 ok，而是单独一格。
		check, checkErr := deps.Verify(deps.SessionDir(sessionID), projectRoot, deployMethod)
		if checkErr != nil {
			check = rollback.Check{Reason: "核验没跑起来：" + checkErr.Error()}
		}
		fields = append(fields, pyjson.F("check", checkObject(check)))
	}
	if deps.Health != nil {
		// 与 `check` 同一条口径：这里只说"问到了什么"，不改 `ok`、不上抛 ——
		// 回滚已经做完了，探测结论是补充信息，不是判据。
		fields = append(fields, pyjson.F("probe", probeObject(deps.Health(recordProbeTargets(record)))))
	}
	return pyjson.NewObjectFrom(fields...), nil
}

// checkObject 把核验结论折成保序对象（空切片给 `[]`，形状稳定）。
func checkObject(check rollback.Check) *pyjson.Object {
	lines := make([]any, 0, len(check.Lines))
	for _, line := range check.Lines {
		lines = append(lines, line)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("ran", check.Ran),
		pyjson.F("ok", check.OK),
		pyjson.F("lines", lines),
		pyjson.F("reason", check.Reason),
	)
}

// servingObject 把「回滚前那张相」折成保序对象（空切片给 `[]`，形状稳定）。
//
// `serving` 与 `listening` 必须分开给：前者才代表「这套服务当时在应答」，后者只代表
// 「当时有人在听」—— 界面上这两种情况的下一步不同，不能压成一个布尔。
func servingObject(probe rollback.ServingProbe) *pyjson.Object {
	lines := make([]any, 0, len(probe.Lines))
	for _, line := range probe.Lines {
		lines = append(lines, line)
	}
	ports := make([]any, 0, len(probe.Ports))
	for _, port := range probe.Ports {
		ports = append(ports, port)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("ran", probe.Ran),
		pyjson.F("ok", probe.OK),
		pyjson.F("serving", probe.Serving),
		pyjson.F("listening", probe.Listening),
		pyjson.F("lines", lines),
		pyjson.F("reason", probe.Reason),
		pyjson.F("ports", ports),
	)
}

// rollbackTarget 是两条接口共用的那三道"能不能"（会话在不在 / 跑没跑 / 有没有项目根）。
//
// 顺带把**会话行本身**交出去：回滚后的端口探测要读 `facts.health_ports`
// （准备阶段写下的，见 `recordStarted`），而重查一遍库既慢又可能与这里看到的不是同一行。
func rollbackTarget(deps SessionRollbackDeps, sessionID string) (*pyjson.Object, string, string, error) {
	if deps.Sessions == nil {
		// 装配层只在会话库开着时才挂这条钩子（没挂 → 端点不注册 → 404），走到这里就是装错了。
		return nil, "", "", &HTTPError{Status: http.StatusInternalServerError,
			Message: "回滚需要会话库，但这一份装配没有接上（引擎装配不全）"}
	}
	record, err := deps.Sessions.Get(sessionID)
	if err != nil {
		return nil, "", "", err
	}
	if record == nil {
		return nil, "", "", &HTTPError{Status: http.StatusNotFound, Message: "会话不存在：" + sessionID}
	}
	if deps.Running != nil && deps.Running(sessionID) {
		return nil, "", "", &HTTPError{Status: http.StatusConflict,
			Message: "会话 " + sessionID + " 还在这台引擎里跑 —— 先停下或等它结束再回滚" +
				"（跑到一半回滚会和它正在写的文件打架，两边都会不对）"}
	}
	projectRoot := recordText(record, "project_root")
	if projectRoot == "" {
		return nil, "", "", &HTTPError{Status: http.StatusBadRequest,
			Message: "这次会话还没有项目根（可能还没走到「识别项目」那一步）—— 没有可回滚的改动"}
	}
	return record, projectRoot, recordText(record, "deploy_method"), nil
}

// recordProbePorts 读准备阶段落下的健康端口（`facts.health_ports`）。
//
// 旧会话没有这一格 ⇒ nil（`ProbeStopped` 会如实回 "没留下可探测的目标"），
// 绝不退回"从项目里现推一遍"—— 那会拿**现在**的文件回答**当时**的部署，
// 回滚恰恰可能已经把这些文件改回去了。
func recordProbePorts(record *pyjson.Object) []int {
	if record == nil {
		return nil
	}
	value, present := record.Get("facts")
	if !present {
		return nil
	}
	facts, ok := value.(*pyjson.Object)
	if !ok || facts == nil {
		return nil
	}
	value, present = facts.Get("health_ports")
	if !present {
		return nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]int, 0, len(items))
	for _, item := range items {
		if port, ok := pyIntValue(item); ok {
			out = append(out, port)
		}
	}
	return out
}

// recordProbeTargets 读准备阶段落下的健康目标（facts.health_targets，v0.56.134）。
//
// 兼容：v0.56.132 的会话只有 facts.health_ports（没有路径）—— 那种就折成「只有端口」的目标，
// 仍然能探，只是端口能连上时只能说「有人在听」，不会误称「这套服务还在跑」。
// 两条都不存在 ⇒ nil（如实说「没留下可探测的目标」），**不**从当前项目文件现推一遍。
func recordProbeTargets(record *pyjson.Object) []rollback.Target {
	if record == nil {
		return nil
	}
	value, present := record.Get("facts")
	if !present {
		return nil
	}
	facts, ok := value.(*pyjson.Object)
	if !ok || facts == nil {
		return nil
	}
	if value, present = facts.Get("health_targets"); present {
		if items, ok := value.([]any); ok {
			out := make([]rollback.Target, 0, len(items))
			for _, item := range items {
				entry, ok := item.(*pyjson.Object)
				if !ok || entry == nil {
					continue
				}
				portValue, present := entry.Get("port")
				if !present {
					continue
				}
				port, ok := pyIntValue(portValue)
				if !ok {
					continue
				}
				out = append(out, rollback.Target{
					Port:   port,
					Path:   recordText(entry, "path"),
					Origin: recordText(entry, "origin"),
				})
			}
			if len(out) > 0 {
				return withBaseline(out, facts)
			}
		}
	}
	ports := recordProbePorts(record)
	out := make([]rollback.Target, 0, len(ports))
	for _, port := range ports {
		out = append(out, rollback.Target{Port: port})
	}
	return withBaseline(out, facts)
}

// withBaseline 把 `facts.health_baseline`（会话结束时各端口通不通，v0.56.135）贴到目标上。
//
// 缺这张表 ⇒ 什么都不贴（基线未知），探测那边就退回 v0.56.134 的措辞 ——
// 老会话没有这份证据，不能替它编一份。
func withBaseline(targets []rollback.Target, facts *pyjson.Object) []rollback.Target {
	if facts == nil {
		return targets
	}
	value, present := facts.Get("health_baseline")
	if !present {
		return targets
	}
	baseline, ok := value.(*pyjson.Object)
	if !ok || baseline == nil {
		return targets
	}
	for index := range targets {
		value, present := baseline.Get(itoa(targets[index].Port))
		if !present {
			continue
		}
		text, ok := value.(string)
		if !ok {
			continue
		}
		if text == rollback.BaselineUp || text == rollback.BaselineDown {
			targets[index].Baseline = text
		}
	}
	return targets
}

// pyIntValue 把 payload 里读出来的数字折成 int（JSON 解出来可能是 float64 / json.Number）。
func pyIntValue(value any) (int, bool) {
	switch item := value.(type) {
	case int:
		return item, true
	case int64:
		return int(item), true
	case float64:
		return int(item), item == float64(int(item))
	case json.Number:
		parsed, err := item.Int64()
		if err != nil {
			return 0, false
		}
		return int(parsed), true
	}
	return 0, false
}

// probeObject 把端口探测结论折成保序对象（空切片给 `[]`，形状稳定）。
func probeObject(probe rollback.StoppedProbe) *pyjson.Object {
	lines := make([]any, 0, len(probe.Lines))
	for _, line := range probe.Lines {
		lines = append(lines, line)
	}
	ports := make([]any, 0, len(probe.Ports))
	for _, port := range probe.Ports {
		ports = append(ports, port)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("ran", probe.Ran),
		pyjson.F("ok", probe.OK),
		pyjson.F("lines", lines),
		pyjson.F("reason", probe.Reason),
		pyjson.F("ports", ports),
	)
}

// httpProbe 发一个只走回环的 GET，回状态码（v0.56.134）。
//
// 为什么自己建 client：默认 client 会读环境里的 http_proxy，而本机常常指向一个没起的
// Clash —— 于是「本机端口探不通」会被代理错误顶替，结论就假了。这里显式不要代理、
// 不跟重定向（重定向也可能指到外网），只看状态码。
func httpProbe(url string, timeout time.Duration) (int, error) {
	client := &http.Client{
		Timeout:   timeout,
		Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Get(url)
	if err != nil {
		return 0, err
	}
	defer func() { _ = response.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 512))
	return response.StatusCode, nil
}

// SessionRollbackPlan 预览一次回滚（**只读**），返回保序载荷。
//
// 为什么要有预览：回滚是破坏性动作，而"确认框"只是通用文案 —— 用户按下去之前看不到
// 「到底会恢复哪几个文件、会停哪些服务」。预览把这三点摊开：将要恢复/删除的文件、服务那一侧
// 会做什么（含 compose 的命令原文、本地后台进程 pid）、以及**现在能不能跑**（闸门开没开）。
//
// 载荷顺序：`{session_id, ok, project_root, deploy_method, gate, files, service, notes}`。
// `files[].action` 只有 `restore` / `delete`；`service.kind` 与 `agent.RollbackServiceKind` 同词表。
func SessionRollbackPlan(deps SessionRollbackDeps, sessionID string) (any, error) {
	_, projectRoot, deployMethod, err := rollbackTarget(deps, sessionID)
	if err != nil {
		return nil, err
	}
	preview, err := deps.Plan(deps.SessionDir(sessionID), projectRoot, deployMethod)
	if err != nil {
		// 快照读坏了如实报 500：**绝不**折成"没有要恢复的文件"（与执行那条路同一条口径）。
		return nil, err
	}
	files := make([]any, 0, len(preview.Files))
	for _, item := range preview.Files {
		files = append(files, pyjson.NewObjectFrom(
			pyjson.F("path", item.Path),
			pyjson.F("action", item.Action),
		))
	}
	command := make([]any, 0, len(preview.Service.Command))
	for _, part := range preview.Service.Command {
		command = append(command, part)
	}
	pids := make([]any, 0, len(preview.Service.PIDs))
	for _, pid := range preview.Service.PIDs {
		pids = append(pids, pid)
	}
	notes := make([]any, 0, len(preview.Notes))
	for _, note := range preview.Notes {
		notes = append(notes, note)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("session_id", sessionID),
		pyjson.F("ok", true),
		pyjson.F("project_root", projectRoot),
		pyjson.F("deploy_method", deployMethod),
		pyjson.F("gate", pyjson.NewObjectFrom(
			pyjson.F("open", preview.GateOpen),
			pyjson.F("env", preview.GateEnv),
		)),
		pyjson.F("files", files),
		pyjson.F("service", pyjson.NewObjectFrom(
			pyjson.F("kind", preview.Service.Kind),
			pyjson.F("summary", preview.Service.Summary),
			pyjson.F("command", command),
			pyjson.F("pids", pids),
		)),
		pyjson.F("notes", notes),
	), nil
}

// recordText 读会话记录里的一个文本字段（`store.Get` 交出来的就是字符串；
// 缺键 / 非字符串 ⇒ 空串，不 panic —— 老库里没有某列时读出来的是空值）。
func recordText(record *pyjson.Object, key string) string {
	value, present := record.Get(key)
	if !present {
		return ""
	}
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return text
}
