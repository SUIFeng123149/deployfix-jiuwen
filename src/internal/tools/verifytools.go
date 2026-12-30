package tools

import (
	"slices"
	"strconv"
	"strings"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/verify"
)

// 本文件把三个**卡在 `internal/verify` 上**的工具换成真实现（P2 第二十一块）：
// `verify_probe` / `wait_service_ready` / `service_events`。
//
// # 策略分派逐字照抄（`_verify_probe`）
//
//	compose    → Compose（**T1 写操作**：`compose up -d`）
//	dockerfile → Dockerfile（**T1 写操作**：build + run）
//	local      → Local（端口是权威；无端口看后台进程）
//	systemd    → Services（Windows 自动走 SCM）
//	k8s        → K8s；helm → Helm；其余 → Script
//
// # 安全：compose/dockerfile 的写动作走 T1 审批（与 exec 的 T1 共享 confirm-once 桶）
//
// `decide_approval(_VerifyAnalysis(), cfg, ctx.approved_t1, False)` —— **没有快照参数**
// （`has_snapshot=False`，照参考实现）。拒绝 → 明确回"验证被策略拒绝"；
// 用户不批 → `ensure=False`，**降级为只读状态检查**（compose 只查当前状态、
// dockerfile 明确告知无法降级）。
//
// **一个 T 级都没放宽**：`sudo`/`su` 照样直接 deny（走的是同一份 `sandbox.DecideApproval`）。

// VerifyEngine 是 `verify/engine.py` 在本层的接缝（**10 条策略 + 等待 + 即时端口探测**）。
//
// 为什么要一个接口而不是一个函数：`verify_probe` 按 `deploy_method` 分派 ——
// "用错策略"（例如 compose 项目走了 script 分支）在真机上表现为"验证通过了但什么都没查"，
// 是**假绿**。接口让金标能把"调了哪一条、参数是什么"逐条冻住。
type VerifyEngine interface {
	Compose(root string, targets []models.HealthTarget, cfg map[string]any,
		composeFile *string, ensure bool) (bool, []string, error)
	Dockerfile(root string, dockerfile *string, ensure bool) (bool, []string, error)
	Script(targets []models.HealthTarget) (bool, []string, error)
	ExecutedScript(targets []models.HealthTarget, scriptPath string,
		stdout string) (bool, []string, error)
	Local(targets []models.HealthTarget, hint string, bgPids []int) (bool, []string, error)
	Services(targets []models.HealthTarget) (bool, []string, error)
	K8s(targets []models.HealthTarget) (bool, []string, error)
	Helm(targets []models.HealthTarget) (bool, []string, error)
	WaitK8sPods(app string, namespace string, timeoutS float64) (bool, []string, error)
	WaitPortReady(port int, timeoutS float64) (bool, []string, error)
	K8sEvents(namespace string) (bool, []string, error)
	// PortOpen 立即回答"这个端口**现在**通不通"（探一次就返回，不轮询、不 sleep）。
	//
	// v0.56.108（P1-⑪）：`env_info(refresh=true)` 与 `env_plan` 的实时端口预检要的是
	// "此刻有没有人在监听"，而 `WaitPortReady` 是"等到通为止"——它探一次失败就
	// `Sleep(poll)` 再试，`timeoutS=0` 时更是一次都不进、恒回 false。拿它当端口快照
	// 会既慢又撒谎（每个端口固定 3 秒，且"没等到"不等于"没占用"）。
	PortOpen(port int) (bool, error)
}

// VerifyWriteMethods 是"验证里的写动作"（compose up / docker build+run）—— T1 审批。
// （常量在 `tools.go`，这里是它的语义说明。）

// liveDeployMethod 现读一次磁盘上的部署形态，与 `ctx.Project.DeployMethod` 对账（v0.56.103）。
//
// 返回要**实际按哪个形态去验证**。规则：
//   - `ctx.RecheckDeployMethod == nil`（金标假件 / CLI / 单测）⇒ 原样返回老值，**逐字节同旧行为**；
//   - 现读回 `""` 或 `"unknown"` ⇒ **不采纳**（"没探到"不是"形态变了"的证据，宁缺勿滥）；
//   - 现读回一个**具体形态**且与接入时不同 ⇒ 采纳它，并推一条 `state_warning`。
//
// # 为什么必须复核（真机事故 s9a53d4386f，2026-10-16）
//
// 接入时用户给的目录还是空的 ⇒ `deploy_method=unknown`。agent 自己写了 `docker-compose.yml`
// 并起了容器，可 `verify_probe` 仍按 `unknown` 走 `verify_script` ⇒ "无端口观测目标" ⇒ 恒失败；
// 而 agent 的收工说明写着"已成功部署并运行"。形态在会话里变了，工具面却一直读接入时的快照。
//
// 采纳后顺手写回 `ctx.Project.DeployMethod`（幂等：下一次读到的就是新形态，不会重复告警，
// 且同一轮里后续的 `wait_service_ready` / `service_events` 与它一致）。
func liveDeployMethod(ctx *ToolContext) string {
	method := ctx.Project.DeployMethod
	if ctx.RecheckDeployMethod == nil {
		return method
	}
	fresh := ctx.RecheckDeployMethod(ctx.Project.Root)
	if fresh == "" || fresh == "unknown" || fresh == method {
		return method
	}
	ctx.Project.DeployMethod = fresh
	if warner, ok := ctx.Events.(StateWarner); ok && warner != nil {
		warner.EmitStateWarning("项目形态与接入时不一致：接入时是「" + method +
			"」，现在磁盘上是「" + fresh + "」——已按「" + fresh +
			"」验证。若这个形态是本次会话里才出现的（例如刚写了 compose 文件），" +
			"请确认它就是你打算交付的运行方式。")
	}
	return fresh
}

// noTargetNextSteps 是 `unknown` + 空健康目标时补的「下一步怎么做」（v0.56.103，P2-⑦ 判据②）。
//
// # 为什么加（真机事故 s9a53d4386f）
//
// 旧行为：`verify_probe` 在 `unknown` 且没有端口目标时只回两行"无端口观测目标…请补充端口"，
// **没说怎么补**。模型于是自己去造了一个 nginx compose 壳（那比"承认查不了"更像"修好了"）。
// "无路可走"会把模型推向造假 —— 这里给它三条**真的能走的路**。
// degradedVerifyNote 是「这次验证是降级跑的」那句话的前半段（v0.56.141）。
const degradedVerifyNote = "⚠ 本次验证是降级跑的（环境不具备验证条件）："

const noTargetNextSteps = "下一步（三条路，任选其一，做完再重跑 verify_probe）：\n" +
	"  ① 服务其实起来了 ⇒ 用 wait_service_ready(port=<真实端口>) 建立可观测目标后重试（端口从启动日志里看）；\n" +
	"  ② 项目本该是 compose 形态 ⇒ 确认 docker-compose.yml / compose.yaml 在项目根目录，形态会被重新识别，再重试；\n" +
	"  ③ 本项目本来就不对外提供服务（库 / 脚本 / 纯前端静态站）⇒ 不要在收工说明里写\"服务已可用\"；" +
	"如实写\"无服务端口，证据是 X\"，并说明 X 是什么（例如构建产物、单测输出、静态文件清单）。"

// VerifyProbe 运行健康检查验证当前部署状态（`_verify_probe`）。
//
// v0.56.108（P1-⑧）：参数从"完全零参"改成可选的 `port` / `url` / `service`。
// 改前的形状是审计里最硬的一条 —— 模型**无法指定验证目标**，只能吃接入时采集的
// `ctx.Project.HealthTargets`；一旦那份快照是空的（空目录接入、形态 `unknown`），
// 工具就恒回"无端口观测目标"，模型只能空转或造假（真机 `s9a53d4386f`）。
// 三个参数都只**补充**观测目标，不改变原有的分派与审批口径。
func VerifyProbe(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult {
	note := applyExplicitTargets(args, ctx)
	method := liveDeployMethod(ctx)
	ensure := true
	// v0.56.110（架构审查 P1-⑥）：用户为"启动/构建后验证"点过批准 ⇒ 这一次真的
	// 消耗了一次人工审批。它是本工具唯一会弹卡的分支。
	approvalUsed := false
	if slices.Contains(VerifyWriteMethods, method) {
		analysis := &sandbox.CommandAnalysis{
			Argv:   []string{"verify_probe", method},
			Tier:   1,
			Danger: false,
			Reason: "T1 验证需启动/构建服务（compose up / docker build+run）",
		}
		decision := sandbox.DecideApproval(analysis, approvalConfig(ctx), ctx.ApprovedT1Keys(),
			false, nil)
		switch decision.Action {
		case "deny":
			return ToolResult{OK: false, Output: "验证被策略拒绝: " + decision.Reason}
		case "user":
			request := ApprovalRequest{
				Kind: "verify", Tier: 1,
				Description: "验证需要启动/构建服务（" + method + "）——不批准则仅做只读状态检查",
				Command:     "verify_probe(" + method + ")",
			}
			if ctx.RequestApproval != nil && ctx.RequestApproval(request) {
				ctx.ApprovedT1["t1"] = true // confirm-once 后续自动
				approvalUsed = true
			} else {
				ensure = false // 只读降级
			}
		default:
			ctx.ApprovedT1["t1"] = true
		}
	}

	var ok bool
	var lines []string
	var err error
	if executedScriptFallback(method, ctx) {
		method = "script"
	}
	switch method {
	case "compose":
		ok, lines, err = deps.Verify.Compose(ctx.Project.Root, ctx.Project.HealthTargets,
			ctx.Config, ctx.Project.ComposeFile, ensure)
	case "dockerfile":
		ok, lines, err = deps.Verify.Dockerfile(ctx.Project.Root, ctx.Project.Dockerfile, ensure)
	case "local":
		ok, lines, err = deps.Verify.Local(ctx.Project.HealthTargets, ctx.Project.LocalHint,
			ctx.BgPids)
	case "systemd":
		// `verify_services` 在 Windows 上自动走 SCM（`sc query`），POSIX 上仍是 systemd
		// （含"宿主没跑 systemd 就降级端口探测"）
		ok, lines, err = deps.Verify.Services(ctx.Project.HealthTargets)
	case "k8s":
		ok, lines, err = deps.Verify.K8s(ctx.Project.HealthTargets)
	case "helm":
		ok, lines, err = deps.Verify.Helm(ctx.Project.HealthTargets)
	default:
		if method == "script" && ctx.ScriptEvidence != nil {
			if ctx.ScriptEvidence.NotFound {
				ok, lines = false, []string{
					"script 部署方式：已审查的项目脚本未成功完成",
					"脚本路径：" + ctx.ScriptEvidence.Path,
				}
				if output := strings.TrimSpace(ctx.ScriptEvidence.Stdout); output != "" {
					lines = append(lines, "脚本输出："+output)
				}
			} else {
				ok, lines, err = deps.Verify.ExecutedScript(
					ctx.Project.HealthTargets,
					ctx.ScriptEvidence.Path,
					ctx.ScriptEvidence.Stdout,
				)
			}
		} else {
			ok, lines, err = deps.Verify.Script(ctx.Project.HealthTargets)
		}
	}
	if err != nil {
		// 闸门关着 / 原语起不来 —— **如实**说"未验证"，不把"没跑"说成"验证失败"
		// （那会让用户以为机器上真的探过了，§10.4 第 55 条）。
		return ToolResult{OK: false, Output: "验证未执行：" + err.Error(),
			ApprovalUsed: approvalUsed}
	}
	// v0.56.141（`CURRENT.md` 产品能力审查 P2）：降级（缺 kubectl / helm、集群连不上）
	// 照旧**放行**（环境限制不算部署失败，D15），但必须让模型与用户都看出「这次其实没验证」——
	// 否则下游只看 `ok` 那一格，一次零集群证据的部署会被收成「已成功部署」。
	if ok {
		if note, degraded := verify.Degraded(strings.Join(lines, "\n")); degraded {
			lines = append(lines, "", degradedVerifyNote+note,
				"——结论只能算「已交付、未验证」；不要在收工说明里写「已验证通过」。")
		}
	}
	if !ok && len(ctx.Project.HealthTargets) == 0 {
		// v0.56.103（P2-⑦ 判据②）：「无路可走」必须**给出路**。
		//
		// 判据面只有一处：**空健康目标 + 验证失败**。有目标就说明已经探过东西了，
		// 那时再贴一段"下一步怎么建目标"是噪音（真机上会淹掉真正的失败行）。
		// 文案加在 `verify_probe` 的 output 尾部而不是 `internal/verify` 里：
		// 后者的两行文案被 `verify` 金标（`vs_no_targets` / `vs_no_targets_field`）与
		// `script_regression_test.go` 的 `len(lines) != 2` 双重冻死，且那是"验证器"的口径，
		// "下一步该调哪个工具"是**工具面**的知识，本来就该在这一层。
		lines = append(lines, noTargetNextSteps)
	}
	if note != "" {
		// 只读回显"这次额外加了哪个观测目标" —— 排在最后，别抢失败证据的位置。
		lines = append(lines, "", note)
	}
	return ToolResult{OK: ok, Output: strings.Join(lines, "\n"), ApprovalUsed: approvalUsed}
}

// applyExplicitTargets 把 `verify_probe` 的显式目标（port / url / service）并进
// `ctx.Project.HealthTargets`，返回一行回执（没给参数时返回空串）。
//
// 设计取舍：
//   - **只加不删**：显式参数是补充，不覆盖接入期采集的目标（那可能正是要看的东西）。
//   - `url` 同时给出端口与路径（`http://127.0.0.1:8085/message` → port=8085、
//     http_path=`/message`），与 `verify.VerifyCompose` 的 HTTP 探测口径一致：
//     `target.HTTPPath != nil` 的目标无条件探测。
//   - 端口非法（<1 / >65535）**直接忽略**，不报错 —— 错的是参数，不该让整次验证失败；
//     但回执里说清楚"没生效"，免得模型以为自己指定成功了。
func applyExplicitTargets(args *pyjson.Object, ctx *ToolContext) string {
	if ctx == nil || args == nil {
		return ""
	}
	var added []string
	port := argInt(args, "port", 0)
	path := strings.TrimSpace(argString(args, "path"))
	if path != "" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	if raw := strings.TrimSpace(argString(args, "url")); raw != "" {
		if portFromURL, pathFromURL, ok := splitProbeURL(raw); ok {
			if port == 0 {
				port = portFromURL
			}
			if path == "" {
				path = pathFromURL
			}
			added = append(added, "url="+raw)
		} else {
			return "（url 参数没生效：要写成 http://host:port/path 的形式；本次仍按已有观测目标验证）"
		}
	}
	if port != 0 && (port < 1 || port > 65535) {
		return "（port 参数没生效：" + strconv.Itoa(port) + " 不是合法端口（1-65535）；本次仍按已有观测目标验证）"
	}
	service := strings.TrimSpace(argString(args, "service"))
	if port > 0 {
		// 新登记或已存在都走同一支：新登记时先建目标，再把细节填上（fillTargetDetails 幂等）。
		rememberObservablePort(ctx, port)
		fillTargetDetails(ctx, port, path, service)
		added = append(added, "port="+strconv.Itoa(port))
	}
	if service != "" {
		added = append(added, "service="+service)
	}
	if len(added) == 0 {
		return ""
	}
	return "（已按本次参数补充观测目标：" + strings.Join(added, " ") + "）"
}

// fillTargetDetails 给已存在的同端口目标补 HTTP 路径 / compose 服务名（幂等）。
func fillTargetDetails(ctx *ToolContext, port int, path string, service string) {
	for i := range ctx.Project.HealthTargets {
		target := &ctx.Project.HealthTargets[i]
		if target.Port == nil || *target.Port != port {
			continue
		}
		if path != "" && target.HTTPPath == nil {
			value := path
			target.HTTPPath = &value
		}
		if service != "" && target.ComposeService == nil {
			value := service
			target.ComposeService = &value
		}
	}
}

// splitProbeURL 把 `http://127.0.0.1:8085/message` 拆成端口与路径。
//
// 只认回环/本机形态的"端口 + 路径"两件事 —— 验证器探的是宿主端口（`PortReachable`
// 与 `HTTPStatus` 都写死 127.0.0.1），所以这里也**只取路径**，主机名一律不参与判断
// （主机名不是验证器能用的东西，收下它只会让人以为"探过这台机器"）。
func splitProbeURL(raw string) (int, string, bool) {
	text := raw
	if index := strings.Index(text, "://"); index >= 0 {
		text = text[index+3:]
	}
	path := ""
	if index := strings.IndexAny(text, "/?#"); index >= 0 {
		path = text[index:]
		text = text[:index]
	}
	// 去掉 userinfo
	if index := strings.LastIndex(text, "@"); index >= 0 {
		text = text[index+1:]
	}
	portText := ""
	if index := strings.LastIndex(text, ":"); index >= 0 {
		portText = text[index+1:]
	}
	if portText == "" {
		return 0, "", false
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return 0, "", false
	}
	if path == "" {
		path = "/"
	}
	// 去掉 ?query / #fragment（验证器只探路径，带查询串会 404）
	if index := strings.IndexAny(path, "?#"); index >= 0 {
		path = path[:index]
	}
	return port, path, true
}

// WaitServiceReady 阻塞等待服务就绪（一条命令替代逐轮轮询；超时返回状态摘要）。
//
// k8s 部署传 app/namespace；其他部署形态（compose/local/script/dockerfile）传 port。
func WaitServiceReady(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult {
	method := liveDeployMethod(ctx)
	// `min(max(int(args.get("timeout_s") or 180), 5), 900)` —— **0 是假值 → 180**
	timeoutS := argInt(args, "timeout_s", 180)
	if timeoutS == 0 {
		timeoutS = 180
	}
	if timeoutS < 5 {
		timeoutS = 5
	}
	if timeoutS > 900 {
		timeoutS = 900
	}
	if method == "k8s" {
		app := argStringOr(args, "app", "")
		namespace := argStringOr(args, "namespace", "default")
		if app == "" {
			return ToolResult{OK: false, Output: "wait_service_ready(k8s) 需要 app 参数"}
		}
		ok, lines, err := deps.Verify.WaitK8sPods(app, namespace, float64(timeoutS))
		if err != nil {
			return ToolResult{OK: false, Output: "等待未执行：" + err.Error()}
		}
		return ToolResult{OK: ok, Output: strings.Join(lines, "\n")}
	}
	port := argInt(args, "port", 0)
	if port == 0 {
		return ToolResult{OK: false,
			Output: "wait_service_ready 需要 port（服务型）或 app（k8s）"}
	}
	ok, lines, err := deps.Verify.WaitPortReady(port, float64(timeoutS))
	if err != nil {
		return ToolResult{OK: false, Output: "等待未执行：" + err.Error()}
	}
	if ok {
		rememberObservablePort(ctx, port)
	}
	return ToolResult{OK: ok, Output: strings.Join(lines, "\n")}
}

// rememberObservablePort 把宿主端口登记成一条健康目标；返回是否**新登记**。
//
// # 为什么必须登记（真机事故 s492ac7e53a，2026-10-18）
//
// `noTargetNextSteps` 第 ① 条明写「服务其实起来了 ⇒ 用 wait_service_ready(port=<真实端口>)
// 建立可观测目标后重试」。可真机里模型照着做了两次（`wait_service_ready(port=80)` 都回
// OPEN ✓），随后的 `verify_probe` 仍然逐字报「⚠ 无端口观测目标」—— 因为
// `WaitServiceReady` **只调 `WaitPortReady`，一个字节都不写回**，`ctx.Project.HealthTargets`
// 还是接入时那份空表。于是"工具让模型照做的那一步，做完之后状态没有任何变化"：
// 唯一的出路是空转，模型只能反复重试或在收工说明里编。
//
// `wait_service_ready` 那一支只认**真的探通**（`ok`）才登记；`verify_probe` 的显式 `port`
// 是模型主动声明的观测目标，不必先探通（否则「指定目标再验证」这一步永远迈不出去）。
//
// `Origin` 取 `"ports"`（宿主端口，必探）：这是 `verify` 侧 `compose` 分支唯一会探测的
// origin 值（`VerifyCompose` 只看 `UseHealthcheck || HTTPPath != nil || Origin == "ports"`），
// 而 `script` / `local` / `services` 分支根本不看 origin ⇒ 一个值同时兼容四条分派。
//
// 返回值是 v0.56.108（P1-⑧）加的：调用方要区分「新加了一条目标」与「这条早就在了」。
func rememberObservablePort(ctx *ToolContext, port int) bool {
	if ctx == nil || port <= 0 || port > 65535 {
		return false
	}
	for _, target := range ctx.Project.HealthTargets {
		if target.Port != nil && *target.Port == port {
			return false // 已有同端口目标：幂等，不重复登记（真机会话会反复 wait_service_ready）
		}
	}
	value := port
	ctx.Project.HealthTargets = append(ctx.Project.HealthTargets, models.HealthTarget{
		Port:   &value,
		Origin: "ports",
	})
	return true
}

// ServiceEvents 事件语义化诊断（只读）：k8s/helm → `kubectl events` 归类为可行动建议；
// 其他形态提示用 `logs_fetch`。
func ServiceEvents(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult {
	method := liveDeployMethod(ctx)
	if method != "k8s" && method != "helm" {
		return ToolResult{OK: false, Output: "service_events 当前支持 k8s/helm 形态；" +
			"其他形态请用 logs_fetch 查看服务日志"}
	}
	namespace := argStringOr(args, "namespace", "default")
	ok, lines, err := deps.Verify.K8sEvents(namespace)
	if err != nil {
		return ToolResult{OK: false, Output: "事件查询未执行：" + err.Error()}
	}
	return ToolResult{OK: ok, Output: strings.Join(lines, "\n")}
}

// argStringOr 复刻 `str(args.get(k) or 默认)`。
func argStringOr(args *pyjson.Object, key string, fallback string) string {
	value, present := args.Get(key)
	if !present || isFalsy(value) {
		return fallback
	}
	if text, ok := value.(string); ok {
		return text
	}
	return pyStr(value)
}

var _ = strconv.Itoa
