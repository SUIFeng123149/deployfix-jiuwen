package cli

import (
	"encoding/json"
	"strings"

	"deployfix/src/internal/connections"
	"deployfix/src/internal/pytext"
)

// ── `remote deploy`（第十二批 · S 轨）──────────────────────────────────────────
//
// 参考实现 `cli/main.py::remote_deploy`（2116–2187）：连上去、跑会话、事件直播、
// 审批走**本地策略**、断线自动补发。
//
// 判据层整份在 `internal/connections`（第九批 W7/W8 落地）：
//
//	rd.deploy(entry, location, config=…, mission=…, auto_deploy=bool(mission),
//	          decide=None if yes else decide, auto_allow_tier0=yes,
//	          bootstrap=…, bundle=…, read_timeout_s=timeout, on_event=render, say=…)
//	    → `connections.Deps.DeployEntry(entry, options, wiring)`
//	      （`entry.target(with_secret=True)` 那一步在它里面做 —— 凭据库的注入面在 connections 上）
//	`connections.MakeApprovalPolicy` → `DeployOptions.Decide` / `AutoAllowTier0`
//
// **真 ssh 是允许的**（`DECISIONS` D49/D51：禁止的只有"改 WSL 的网络配置"）：
// 生产装配把 `DeployWiring` 留空 ⇒ `Deploy` 走 `remote.OpenChannel`（真 ssh）。
// 判据（金标域 `remotedeploy` 27 例 + `acceptance/36`）冻的是**协议帧与决策链**；
// 本层只负责"读 flag → 拼 options → 打直播 → 回码"。
//
// 两处**如实留档**：
//  ① `--idle-timeout` 在参考实现里是 `float`（`0.5` 合法），本层既有的 `intValue` 只解析
//     整数 ⇒ 保留**整数**口径（`0` = 不限）—— 要支持小数得给 `Deps` 加一个浮点取值口。
//  ② `--yes` **只**自动放行 T0（`AutoAllowTier0`），T3/danger 的"全放行"闭包本层**不写**
//     （那等于绕开 D10 的"T3 永不自动放行"）—— 策略本体在 `internal/connections`。

// commandRemoteDeploy `cli/main.py::remote_deploy`（2116–2187）。
func commandRemoteDeploy(deps Deps, values map[string][]string) int {
	// v0.56.154：`name` 支持逗号分隔的多个目标（`prod-a,prod-b`）⇒ 走并行那条路；
	// 单个名字时下面这段一个字都不变（argv、输出、退出码都还是老样子）。
	if names := remoteDeployNames(firstValue(values, "name")); len(names) > 1 {
		return commandRemoteDeployMany(deps, values, names)
	}
	name := firstValue(values, "name")
	location := firstValue(values, "location")
	// ⚠ `--mission` 的**参数名**是 `mission`（flag `--mission`），默认值 `"bringup"`；
	// `--idle-timeout` 的**参数名是 `timeout`**（`timeout: float = typer.Option(0.0, "--idle-timeout")`）
	// —— 用 `firstValue` 会把两者都读成零值（默认档整条行为都不一样）。
	mission := stringValue(values, "mission", "bringup")
	yes := flagValue(values, "yes")

	entry, err := deps.RemoteGet(name)
	if err != nil {
		// `except cx.RegistryError as exc: console.print(f"[red]✗ {exc}[/red]")` + Exit(1)
		writeConsole(deps, "✗ "+err.Error()+"\n")
		return ExitBusiness
	}

	options := connections.NewDeployOptions(location)
	options.Mission = mission
	autoDeploy := mission != "" // `auto_deploy=bool(mission)`
	options.AutoDeploy = &autoDeploy
	options.Bootstrap = flagValue(values, "bootstrap")
	options.Bundle = firstValue(values, "bundle")
	options.ReadTimeoutS = float64(intValue(values, "timeout", 0))
	options.OnEvent = func(event map[string]any) { renderRemoteDeployEvent(deps, event) }
	options.Say = func(message string) { writeConsole(deps, message+"\n") }
	if yes {
		// `decide=None if yes else decide, auto_allow_tier0=yes` ⇒ 只自动放行 **T0 只读**。
		options.AutoAllowTier0 = true
	} else {
		options.Decide = func(params map[string]any) bool { return remoteDeployDecide(deps, params) }
	}

	result := deps.RemoteDeploy(entry, options)

	if flagValue(values, "as_json") {
		// ⚠ **退出码不受这一档影响**：参考实现是 `if as_json: print_json(...)` 之后
		// **统一** `raise typer.Exit(code=0 if result.ok else 1)` —— 第一版这里写成了
		// `return writeJSON(...)`（提前返回 ⇒ `--json` 恒回 0），真机 `acceptance/61` ⑦.2 抓到的。
		writeJSON(deps, result.ToDict())
	} else {
		// 通道都没打开时只报原因：这时候打"会话 → 未知"是噪音（实测观感很差）。
		if result.SessionID != "" {
			writeConsole(deps, result.SummaryLine()+"\n")
		}
		if len(result.Approvals) > 0 {
			words := make([]string, 0, len(result.Approvals))
			for _, approval := range result.Approvals {
				words = append(words, conditional(truthy(approval["allow"]), "允许")+
					conditional(!truthy(approval["allow"]), "拒绝"))
			}
			writeConsole(deps, "审批 "+pyStr(int64(len(result.Approvals)))+" 次："+
				strings.Join(words, "、")+"\n")
		}
		if !result.Replayable {
			writeConsole(deps, "远端事件缓冲已失效：完整历史请走 transcript 回放\n")
		}
		if result.Error != "" {
			writeConsole(deps, "✗ "+result.Error+"\n")
		}
	}
	if result.OK() {
		return ExitOK
	}
	return ExitBusiness
}

// renderRemoteDeployEvent 复刻 `def render(event)`：
//
//	kind = event.get("type") or ("approval_request" if event.get("approval") else "?")
//	payload = event.get("payload") or {}
//	detail = payload.get("message") or payload.get("tool") or payload.get("text") or ""
//	prefix = f"#{seq} " if seq else ""
//	console.print(f"{prefix}{kind} {str(detail)[:120]}")
//
// ⚠ 这个回调跑在**编排线的事件泵里**，而 `internal/connections` 已经把它包在
// `defer recover()` 里（渲染失败不该中断部署）—— 本层不必再兜一层。
func renderRemoteDeployEvent(deps Deps, event map[string]any) {
	kind := pyStrOr(event["type"], "")
	if kind == "" {
		kind = "?"
		if truthy(event["approval"]) {
			kind = "approval_request"
		}
	}
	payload, _ := event["payload"].(map[string]any)
	detail := ""
	for _, key := range []string{"message", "tool", "text"} {
		if value := pyStrOr(payload[key], ""); value != "" {
			detail = value
			break
		}
	}
	prefix := ""
	if truthy(event["seq"]) {
		prefix = "#" + pyStr(event["seq"]) + " "
	}
	writeConsole(deps, prefix+kind+" "+pytext.TruncateRunes(detail, remoteDeployDetailLimit)+"\n")
}

// remoteDeployDecide 复刻命令体里的 `def decide(params)`：
//
//	非交互（EOF/CI）→ **拒绝**；交互 → 问用户（T3/danger 需输入 `danger` 才放行）。
//
// Go 侧的读行原语是 `Deps.SetupPrompt`（`internal/setupwizard` 的 `systemPrompt`：
// 写提示 + 读一行，**EOF 一律回空串**）—— 空串既不等于 `danger` 也不在放行集合里
// ⇒ 与参考实现"非交互 → 拒绝"**同一个落点**（fail-safe，不是"少个功能"）。
func remoteDeployDecide(deps Deps, params map[string]any) bool {
	tier := params["tier"]
	command := pytext.TruncateRunes(pyStrOr(params["command"], ""), remoteDeployCommandLimit)
	writeConsole(deps, "审批请求（tier "+pyStr(tier)+"）："+command+"\n")
	if truthy(params["danger"]) || numberEqualsInt(tier, 3) {
		answer := deps.SetupPrompt("确认执行？输入 danger 才放行", deps.Stdout)
		return strings.ToLower(strings.TrimSpace(answer)) == "danger"
	}
	answer := strings.ToLower(strings.TrimSpace(deps.SetupPrompt("放行？(y/N)", deps.Stdout)))
	return answer == "y" || answer == "yes" || answer == "是"
}

// remoteDeployDetailLimit 是 `str(detail)[:120]`（**按码点**截断）。
const remoteDeployDetailLimit = 120

// remoteDeployCommandLimit 是 `command[:160]`（**按码点**截断）。
const remoteDeployCommandLimit = 160

// numberEqualsInt 复刻 Python 的 `tier == 3`（**数值比较**：字符串 `"3"` 不算命中，
// 与参考实现一致；`json.Number` 那一档必须有 —— 真解码器把它解成 json.Number）。
func numberEqualsInt(value any, want int) bool {
	switch typed := value.(type) {
	case int:
		return typed == want
	case int64:
		return int(typed) == want
	case float64:
		return typed == float64(want)
	case json.Number:
		parsed, err := typed.Int64()
		return err == nil && int(parsed) == want
	}
	return false
}
