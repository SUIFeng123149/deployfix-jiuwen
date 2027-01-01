package cli

import (
	"encoding/json"
	"strings"

	"deployfix/src/internal/connections"
	"deployfix/src/internal/pytext"
)

// commandRemoteDeploy `cli/main.py::remote_deploy`（2116–2187）。
func commandRemoteDeploy(deps Deps, values map[string][]string) int {
	if names := remoteDeployNames(firstValue(values, "name")); len(names) > 1 {
		return commandRemoteDeployMany(deps, values, names)
	}
	name := firstValue(values, "name")
	location := firstValue(values, "location")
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
		options.AutoAllowTier0 = true
	} else {
		options.Decide = func(params map[string]any) bool { return remoteDeployDecide(deps, params) }
	}

	result := deps.RemoteDeploy(entry, options)

	if flagValue(values, "as_json") {
		writeJSON(deps, result.ToDict())
	} else {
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

const remoteDeployDetailLimit = 120

const remoteDeployCommandLimit = 160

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
