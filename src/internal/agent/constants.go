package agent

import (
	"sort"

	"deployfix/src/internal/config"
	"deployfix/src/internal/pyjson"
)

var ControlToolNames = []string{"submit_plan", "mark_done", "mark_stuck", "ask_user"}

// NUDGE 是"模型只输出文本、不调工具"时的提示（`NUDGE`，逐字照抄）。
const NUDGE = "（系统）请继续：只通过工具行动——调用工具获取证据，或调用 submit_plan/mark_done/mark_stuck 控制流程；需求不明确（例如端口范围、要不要连库）就用 ask_user 问用户。"

func ControlToolSchemas() []any {
	return []any{
		pyjson.NewObjectFrom(
			pyjson.F("type", "function"),
			pyjson.F("function", pyjson.NewObjectFrom(
				pyjson.F("name", "submit_plan"),
				pyjson.F("description", "确认根因后提交修复计划；用户批准后将按计划执行"),
				pyjson.F("parameters", pyjson.NewObjectFrom(
					pyjson.F("type", "object"),
					pyjson.F("properties", pyjson.NewObjectFrom(
						pyjson.F("steps", pyjson.NewObjectFrom(
							pyjson.F("type", "array"),
							pyjson.F("description", "按执行顺序排列的修复步骤（一句话一步，"+
								"每步写清\"做什么 + 怎么确认生效\"）"),
							pyjson.F("items", pyjson.NewObjectFrom(
								pyjson.F("type", "string"),
								pyjson.F("description", "单个步骤"))),
						)),
						pyjson.F("verification", pyjson.NewObjectFrom(
							pyjson.F("type", "string"),
							pyjson.F("description", "怎么确认计划生效（预期看到的输出/状态码/端口）；"+
								"可省略，但写了就会进审批卡"))),
					)),
					pyjson.F("required", []any{"steps"}),
					pyjson.F("additionalProperties", false),
				)),
			)),
		),
		pyjson.NewObjectFrom(
			pyjson.F("type", "function"),
			pyjson.F("function", pyjson.NewObjectFrom(
				pyjson.F("name", "mark_done"),
				pyjson.F("description", "修复已验证成功时汇报总结（仅限 verify_probe 通过后）。"+
					"客户端实际访问地址必须已探测成功；服务配置下发这个地址时，url 必须填它，"+
					"不能只验 localhost。"),
				pyjson.F("parameters", pyjson.NewObjectFrom(
					pyjson.F("type", "object"),
					pyjson.F("properties", pyjson.NewObjectFrom(
						pyjson.F("summary", pyjson.NewObjectFrom(
							pyjson.F("type", "string"),
							pyjson.F("description", "给用户看的收工说明：改了什么、验证到哪一步、"+
								"服务从哪个地址/端口能访问到；**不要**在这里写\"另需手工做 X\"这类"+
								"没做完的事——没做完就不该收工。若服务配置了 server.ip / PUBLIC_URL / "+
								"回调地址，这里写客户端实际使用的地址，不能只写 127.0.0.1"))),
						pyjson.F("url", pyjson.NewObjectFrom(
							pyjson.F("type", "string"),
							pyjson.F("description", "收工验证要探的地址，写成 "+
								"http://host:port/path。客户端型服务必须填客户端实际使用的地址；"+
								"该主机会被原样探测，不能只靠 127.0.0.1 端口通就通过"))),
						pyjson.F("port", pyjson.NewObjectFrom(
							pyjson.F("type", "integer"),
							pyjson.F("description", "收工验证要探的宿主端口（可选，1-65535；"+
								"服务刚起来、接入快照里还没有它时用它）"))),
						pyjson.F("path", pyjson.NewObjectFrom(
							pyjson.F("type", "string"),
							pyjson.F("description", "收工验证要探的 HTTP 路径（可选，如 "+
								"/actuator/health；只在该端口是 HTTP 服务时有意义）"))),
						pyjson.F("service", pyjson.NewObjectFrom(
							pyjson.F("type", "string"),
							pyjson.F("description", "收工验证对应的 compose 服务名（可选）"))),
					)),
					pyjson.F("required", []any{"summary"}),
					pyjson.F("additionalProperties", false),
				)),
			)),
		),
		pyjson.NewObjectFrom(
			pyjson.F("type", "function"),
			pyjson.F("function", pyjson.NewObjectFrom(
				pyjson.F("name", "mark_stuck"),
				pyjson.F("description", "证据不足/无法推进时请求人工介入"),
				pyjson.F("parameters", pyjson.NewObjectFrom(
					pyjson.F("type", "object"),
					pyjson.F("properties", pyjson.NewObjectFrom(
						pyjson.F("reason", pyjson.NewObjectFrom(
							pyjson.F("type", "string"),
							pyjson.F("description", "卡在哪一步、已经排除了什么、"+
								"你判断需要人做什么"))),
						pyjson.F("evidence_gaps", pyjson.NewObjectFrom(
							pyjson.F("type", "array"),
							pyjson.F("description", "缺哪几项证据（会原样带给用户，"+
								"每条写清需要谁提供什么）"),
							pyjson.F("items", pyjson.NewObjectFrom(
								pyjson.F("type", "string"),
								pyjson.F("description", "单条缺失证据"))),
						)),
					)),
					pyjson.F("required", []any{"reason"}),
					pyjson.F("additionalProperties", false),
				)),
			)),
		),
		pyjson.NewObjectFrom(
			pyjson.F("type", "function"),
			pyjson.F("function", pyjson.NewObjectFrom(
				pyjson.F("name", "ask_user"),
				pyjson.F("description", "需要用户拍板时直接问他（会等用户回答，答案回到你手上）"),
				pyjson.F("parameters", pyjson.NewObjectFrom(
					pyjson.F("type", "object"),
					pyjson.F("properties", pyjson.NewObjectFrom(
						pyjson.F("question", pyjson.NewObjectFrom(
							pyjson.F("type", "string"),
							pyjson.F("description", "要问用户的那一句话：说清你为什么问、希望他怎么答"+
								"（例：这个项目对外只能用 6300-6400 的端口，你想用哪个？）"))),
						pyjson.F("options", pyjson.NewObjectFrom(
							pyjson.F("type", "array"),
							pyjson.F("description", "可选：给几个候选答案，用户点一下就行（也可以自己写）"),
							pyjson.F("items", pyjson.NewObjectFrom(
								pyjson.F("type", "string"),
								pyjson.F("description", "单个候选答案"))),
						)),
					)),
					pyjson.F("required", []any{"question"}),
					pyjson.F("additionalProperties", false),
				)),
			)),
		),
	}
}

func Constants() *pyjson.Object {
	defaults, _ := config.Defaults()["agent"].(map[string]any)
	keys := make([]string, 0, len(defaults))
	for key := range defaults {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	agentDefaults := pyjson.NewObjectFrom()
	for _, key := range keys {
		agentDefaults.Set(key, defaults[key])
	}
	states := make([]any, 0, len(statesInOrder))
	for _, state := range statesInOrder {
		states = append(states, string(state))
	}
	control := make([]any, 0, len(ControlToolNames))
	for _, name := range ControlToolNames {
		control = append(control, name)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("states", states),
		pyjson.F("terminal_states", stateList(TerminalStates)),
		pyjson.F("default_state", string(StateDiagnose)),
		pyjson.F("control_tool_names", control),
		pyjson.F("control_tool_schemas", ControlToolSchemas()),
		pyjson.F("nudge", NUDGE),
		pyjson.F("agent_defaults", agentDefaults),
	)
}
