package agent

import (
	"sort"

	"deployfix/src/internal/config"
	"deployfix/src/internal/pyjson"
)

// ── 控制类工具（Agent 层拦截，**不在工具注册表执行**）──────────────────────────
//
// 名字与 schema 都**逐字照抄**（`core/agent.py` 的 `CONTROL_TOOL_NAMES` /
// `CONTROL_TOOL_SCHEMAS`）：schema 直接进 LLM 的函数表，描述文案是**模型可见行为**。

// ControlToolNames 是四个控制类工具的名字（顺序即契约）。
// v0.56.190（用户第 2 条）：加上 `ask_user` —— 部署过程中**真的能问用户一句话**。
//
// 为什么必须是控制类工具而不是注册表里的第 15 个内置工具：内置工具集（14 个）的名字、
// 描述、schema、注册顺序全被 `tools` 域金标冻着，加一个 = 改一整层冻结契约 + 一串
// 「默认工具集不是 14 个」的断言；而"向用户提问"根本不是一次执行，它是一次**阻塞等待**
// —— 与 submit_plan 同性质（Agent 层拦截、不进注册中心）。
var ControlToolNames = []string{"submit_plan", "mark_done", "mark_stuck", "ask_user"}

// NUDGE 是"模型只输出文本、不调工具"时的提示（`NUDGE`，逐字照抄）。
const NUDGE = "（系统）请继续：只通过工具行动——调用工具获取证据，或调用 submit_plan/mark_done/mark_stuck 控制流程；需求不明确（例如端口范围、要不要连库）就用 ask_user 问用户。"

// ControlToolSchemas 是四个控制类工具的 JSON Schema（**键序**照抄参考实现的字面量顺序）。
//
// v0.56.108（P1-⑩）：三个 schema 的**每个参数**都补了 description —— 审计里这是
// 「具体」一档最直接的扣分项：schema 描述 = 对 LLM 的契约，而改前 `steps` /
// `summary` / `reason` / `evidence_gaps` 全是裸 `{"type":"string"}`，模型只能靠
// 工具级 description 猜每个字段要写什么。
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
						// v0.56.108（P1-⑩）：审计里「submit_plan 只有纯字符串数组，没有
						// 预期结果 / 验证方式字段」—— 计划批完后系统无法核对"计划里说的验证
						// 到底做没做"。加一个可选字段，它会被原样带进审批卡与「计划已获批准」
						// 的回执里，于是"验证方式"变成用户看得见、模型绕不过的一句承诺。
						pyjson.F("verification", pyjson.NewObjectFrom(
							pyjson.F("type", "string"),
							pyjson.F("description", "怎么确认计划生效（预期看到的输出/状态码/端口）；"+
								"可省略，但写了就会进审批卡"))),
					)),
					pyjson.F("required", []any{"steps"}),
					// v0.56.108（P2-⑭）：与 14 个内置工具同一口径 —— 多余的参数不许
					// 静默吞掉。模型多写一个字段时，应当被指出而不是"看起来生效了"。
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
						// ── v0.56.110（架构审查 P0-②）：**收工验证的目标要能指定** ─────
						//
						// 改前 `mark_done` 只有一个 `summary`，而它内部那次
						// `verify_probe` 的参数是**硬编码的空对象** ⇒ 模型在收工说明里
						// 写"请验 8085 端口"和引擎实际验什么是两件事，中间没有通路
						// （v0.56.108 刚给 `verify_probe` 加了显式目标，却在**唯一**
						// 的终局验证路径上不可用）。
						//
						// 四个字段与 `verify_probe` 的同名参数一一对位，**全部可选**：
						// 不填 = 老行为（按接入期采集的观测目标验证），填了才补。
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
		// ── v0.56.190（用户第 2 条）：**部署过程中真的能问用户** ────────────────────
		//
		// 用户原话：「万一用户有专门的需求就是这个项目只能用 6300-6400 范围的端口，但是模型
		// 自己随便搞了一个 10000 的端口，会让用户体验下滑」。
		//
		// 确认卡不问端口之后，这类**只有用户知道**的约束（端口范围、要不要连库、要不要导出
		// 数据卷）就全靠这一格：模型卡在"该用哪个端口"时当场问一句，用户答完它接着干。
		// 它**阻塞**（`LiveSession.AskUser` 那张卡等用户真答完才返回），所以不存在
		// "问了没人答、模型自己编一个"的中间态。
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

// Constants 是这一层**用户可见口径**的常量表（金标 `constants` 的**唯一**出口）。
//
// 它回答"数值即契约"（`prompt.md` §3.11）：护栏阈值 / 预算阈值 / 压缩阈值改一位，
// 用户可感知的行为就变了 —— 所以逐格冻住。`agent_defaults` 走**生产的那一份**
// `config.Defaults()`（`default_config.toml` 是单一事实来源，§10.4 第 8 条）。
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
