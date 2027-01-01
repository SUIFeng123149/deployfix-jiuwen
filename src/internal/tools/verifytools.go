package tools

import (
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/verify"
)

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
	PortOpen(port int) (bool, error)
}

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

const degradedVerifyNote = "⚠ 本次验证是降级跑的（环境不具备验证条件）："

const noTargetNextSteps = "下一步（三条路，任选其一，做完再重跑 verify_probe）：\n" +
	"  ① 服务其实起来了 ⇒ 用 wait_service_ready(port=<真实端口>) 建立可观测目标后重试（端口从启动日志里看）；\n" +
	"  ② 项目本该是 compose 形态 ⇒ 确认 docker-compose.yml / compose.yaml 在项目根目录，形态会被重新识别，再重试；\n" +
	"  ③ 本项目本来就不对外提供服务（库 / 脚本 / 纯前端静态站）⇒ 不要在收工说明里写\"服务已可用\"；" +
	"如实写\"无服务端口，证据是 X\"，并说明 X 是什么（例如构建产物、单测输出、静态文件清单）。"

func probeAttribution(ctx *ToolContext, targets []models.HealthTarget) (bool, string) {
	if ctx == nil {
		return false, "缺少验证上下文"
	}
	method := liveDeployMethod(ctx)
	if method == "script" && ctx.ScriptEvidence != nil &&
		!ctx.ScriptEvidence.NotFound && !targetsHavePort(targets) {
		// The reviewed deploy.sh exited zero and VerifyExecutedScript confirmed
		// that this project has no service port. Do not invent a service.
		return true, ""
	}
	if method == "compose" {
		if !targetsHavePort(targets) || hasUnexcludedPort(ctx, targets) {
			return true, ""
		}
		return portsOwnedByProject(ctx, targets)
	}
	if !targetsHavePort(targets) {
		if method == "local" && len(ctx.BgPids) > 0 {
			return true, ""
		}
		if method == "k8s" || method == "helm" || method == "systemd" || method == "dockerfile" {
			return true, ""
		}
		return false, "没有健康观测目标"
	}
	if method == "k8s" || method == "helm" || method == "systemd" || method == "dockerfile" {
		return true, ""
	}
	return portsOwnedByProject(ctx, targets)
}

func scriptReceiptNoPort(ctx *ToolContext, method string, targets []models.HealthTarget) bool {
	if ctx == nil || ctx.ScriptEvidence == nil || ctx.ScriptEvidence.NotFound ||
		method != "script" || targetsHavePort(targets) || onlyExcludedTargets(ctx, targets) {
		return false
	}
	return true
}

func targetsHavePort(targets []models.HealthTarget) bool {
	for _, target := range targets {
		if target.Port != nil && *target.Port > 0 {
			return true
		}
	}
	return false
}

func excludedPort(ctx *ToolContext, port int) bool {
	if ctx == nil || port <= 0 {
		return false
	}
	for _, item := range ctx.ExcludedPorts {
		if item == port {
			return true
		}
	}
	return false
}

func onlyExcludedTargets(ctx *ToolContext, targets []models.HealthTarget) bool {
	found := false
	for _, target := range targets {
		if target.Port == nil || *target.Port <= 0 {
			continue
		}
		found = true
		if !excludedPort(ctx, *target.Port) {
			return false
		}
	}
	return found
}

func hasUnexcludedPort(ctx *ToolContext, targets []models.HealthTarget) bool {
	for _, target := range targets {
		if target.Port != nil && *target.Port > 0 && !excludedPort(ctx, *target.Port) {
			return true
		}
	}
	return false
}

func portsOwnedByProject(ctx *ToolContext, targets []models.HealthTarget) (bool, string) {
	seen := map[int]bool{}
	for _, target := range targets {
		if target.Port == nil || *target.Port <= 0 || seen[*target.Port] {
			continue
		}
		port := *target.Port
		seen[port] = true
		excluded := excludedPort(ctx, port)
		haveBg := len(ctx.BgPids) > 0
		if ctx.OwnedProbe != nil {
			owned, reason := ctx.OwnedProbe(port)
			if owned {
				continue
			}
			if sandboxProbeAuthoritative(ctx, liveDeployMethod(ctx), port) && !excluded {
				path := "/"
				if target.HTTPPath != nil && strings.TrimSpace(*target.HTTPPath) != "" {
					path = *target.HTTPPath
				}
				if ok, detail := ctx.SandboxHTTPProbe(port, path); ok {
					continue
				} else if strings.TrimSpace(detail) != "" {
					reason = reason + "；沙箱内探测：" + detail
				}
			}
			if strings.TrimSpace(reason) == "" {
				reason = "监听进程不属于本项目"
			}
			return false, "端口 " + strconv.Itoa(port) + " 未通过项目归属核验：" + reason
		}
		if haveBg && !excluded {
			continue
		}
		if ctx.RequireOwnedProbe || excluded {
			if excluded && haveBg {
				continue
			}
			return false, "端口 " + strconv.Itoa(port) +
				" 没有本项目的持久 PID/容器所有权证据（可能被其它服务或 AIO 控制面占用）"
		}
	}
	return true, ""
}

func sandboxPreviewURL(port int) string {
	if port <= 0 || port > 65535 {
		return ""
	}
	base := strings.TrimSpace(os.Getenv("DEPLOYFIX_JIUWEN_SANDBOX_BASE_URL"))
	if base == "" {
		base = "http://127.0.0.1:8080"
	}
	parsed, err := url.Parse(base)
	if err != nil || parsed.Host == "" {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return ""
	}
	published := parsed.Port()
	if published == "" {
		if parsed.Scheme == "https" {
			published = "443"
		} else {
			published = "80"
		}
	}
	return "http://" + strconv.Itoa(port) + "-app.localhost:" + published + "/"
}

func sandboxProbeAuthoritative(ctx *ToolContext, method string, port int) bool {
	if ctx == nil || ctx.SandboxHTTPProbe == nil || port <= 0 {
		return false
	}
	if ctx.DockerServicePorts != nil && ctx.DockerServicePorts[port] {
		return false
	}
	if ctx.SandboxServicePorts != nil && ctx.SandboxServicePorts[port] {
		return true
	}
	switch method {
	case "local", "script", "unknown":
		return ctx.SandboxGateOpen || ctx.RequireOwnedProbe
	default:
		return false
	}
}

func VerifyProbe(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult {
	note := applyExplicitTargets(args, ctx)
	method := liveDeployMethod(ctx)
	ensure := true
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
	sandboxProbeOK := false
	sandboxProbeLines := []string{}
	sandboxTargets := 0
	if ctx.SandboxHTTPProbe != nil && targetsHavePort(ctx.Project.HealthTargets) &&
		(method == "local" || method == "script" || method == "unknown") {
		allOK := true
		for _, target := range ctx.Project.HealthTargets {
			if target.Port == nil || *target.Port <= 0 || excludedPort(ctx, *target.Port) ||
				!sandboxProbeAuthoritative(ctx, method, *target.Port) {
				continue
			}
			sandboxTargets++
			path := "/"
			if target.HTTPPath != nil && strings.TrimSpace(*target.HTTPPath) != "" {
				path = *target.HTTPPath
			}
			ok, detail := ctx.SandboxHTTPProbe(*target.Port, path)
			if ok {
				sandboxProbeOK = true
				sandboxProbeLines = append(sandboxProbeLines,
					"沙箱内端口 "+strconv.Itoa(*target.Port)+" 健康核验通过："+detail)
			} else {
				allOK = false
				sandboxProbeLines = append(sandboxProbeLines,
					"沙箱内端口 "+strconv.Itoa(*target.Port)+" 健康核验未通过："+detail)
			}
		}
		if sandboxTargets > 0 && !(sandboxProbeOK && allOK) && ctx.RequireOwnedProbe {
			return ToolResult{OK: false, Output: strings.Join(sandboxProbeLines, "\n"),
				ApprovalUsed: approvalUsed, Data: pyjson.NewObjectFrom(
					pyjson.F("execution_plane", "sandbox"),
					pyjson.F("sandboxed", true),
					pyjson.F("verified", false))}
		}
		if sandboxProbeOK && allOK {
			verifiedPorts := make([]int, 0, len(ctx.Project.HealthTargets))
			preview := ""
			for _, target := range ctx.Project.HealthTargets {
				if target.Port == nil || *target.Port <= 0 || excludedPort(ctx, *target.Port) {
					continue
				}
				verifiedPorts = append(verifiedPorts, *target.Port)
				if preview == "" {
					preview = sandboxPreviewURL(*target.Port)
				}
			}
			return ToolResult{OK: true, Output: strings.Join(sandboxProbeLines, "\n"),
				ApprovalUsed: approvalUsed, Data: pyjson.NewObjectFrom(
					pyjson.F("execution_plane", "sandbox"),
					pyjson.F("sandboxed", true),
					pyjson.F("port", verifiedPorts[len(verifiedPorts)-1]),
					pyjson.F("preview_url", preview),
					pyjson.F("verified", true))}
		}
	}
	switch method {
	case "compose":
		ok, lines, err = deps.Verify.Compose(ctx.Project.Root, ctx.Project.HealthTargets,
			ctx.Config, ctx.Project.ComposeFile, ensure)
	case "dockerfile":
		if ctx.Project.Dockerfile == nil {
			ok, lines, err = deps.Verify.Local(ctx.Project.HealthTargets,
				"容器已启动并发布端口", ctx.BgPids)
			lines = append([]string{"dockerfile 形态但项目内无 Dockerfile（镜像在别处构建）：按已发布端口核验"}, lines...)
		} else {
			ok, lines, err = deps.Verify.Dockerfile(ctx.Project.Root, ctx.Project.Dockerfile, ensure)
		}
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
	if err == nil && ctx.RequireOwnedProbe {
		if scriptReceiptNoPort(ctx, method, ctx.Project.HealthTargets) {
			if owned, reason := probeAttribution(ctx, ctx.Project.HealthTargets); owned {
				lines = []string{"脚本部署已实际执行且退出码为 0（无服务端口）：" + strings.TrimSpace(ctx.ScriptEvidence.Stdout)}
				ok = true
			} else {
				ok = false
				lines = append(lines, "验证未确认："+reason)
			}
		} else if ok {
			if owned, reason := probeAttribution(ctx, ctx.Project.HealthTargets); !owned {
				ok = false
				lines = append(lines, "验证未确认："+reason)
			}
		}
	}
	if err != nil {
		return ToolResult{OK: false, Output: "验证未执行：" + err.Error(),
			ApprovalUsed: approvalUsed}
	}
	if ok {
		if note, degraded := verify.Degraded(strings.Join(lines, "\n")); degraded {
			lines = append(lines, "", degradedVerifyNote+note,
				"——结论只能算「已交付、未验证」；不要在收工说明里写「已验证通过」。")
		}
	}
	if !ok && len(ctx.Project.HealthTargets) == 0 {
		lines = append(lines, noTargetNextSteps)
	}
	if note != "" {
		lines = append(lines, "", note)
	}
	return ToolResult{OK: ok, Output: strings.Join(lines, "\n"),
		ApprovalUsed: approvalUsed, Data: verifyProbeVerdictData(ok, method, ctx)}
}

func verifyProbeVerdictData(ok bool, method string, ctx *ToolContext) *pyjson.Object {
	if ctx == nil || !ctx.RequireOwnedProbe {
		return nil
	}
	port := 0
	for _, target := range ctx.Project.HealthTargets {
		if target.Port != nil && *target.Port > 0 && *target.Port <= 65535 {
			port = *target.Port
		}
	}
	plane := "host"
	switch method {
	case "compose", "dockerfile":
		plane = "host-docker"
	case "local", "script", "unknown":
		plane = "host"
	default:
		return nil
	}
	if port == 0 {
		return pyjson.NewObjectFrom(
			pyjson.F("verified", ok),
			pyjson.F("execution_plane", plane),
		)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("verified", ok),
		pyjson.F("execution_plane", plane),
		pyjson.F("port", port),
	)
}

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
	if sandboxProbeAuthoritative(ctx, method, port) && !excludedPort(ctx, port) {
		path := strings.TrimSpace(argStringOr(args, "path", "/"))
		if path == "" {
			path = "/"
		}
		deadline := time.Now().Add(time.Duration(timeoutS) * time.Second)
		var detail string
		for {
			ok, current := ctx.SandboxHTTPProbe(port, path)
			detail = current
			if ok {
				rememberObservablePort(ctx, port)
				if ctx.SandboxServicePorts == nil {
					ctx.SandboxServicePorts = map[int]bool{}
				}
				ctx.SandboxServicePorts[port] = true
				return ToolResult{OK: true,
					Output: "等待沙箱内服务 http://127.0.0.1:" + strconv.Itoa(port) + path +
						" 就绪（timeout " + strconv.Itoa(timeoutS) + "s）\n" + detail,
					Data: pyjson.NewObjectFrom(
						pyjson.F("execution_plane", "sandbox"),
						pyjson.F("sandboxed", true),
						pyjson.F("port", port),
						pyjson.F("preview_url", sandboxPreviewURL(port)),
						pyjson.F("verified", true))}
			}
			remaining := time.Until(deadline)
			if remaining <= 0 {
				break
			}
			pause := 2 * time.Second
			if remaining < pause {
				pause = remaining
			}
			time.Sleep(pause)
		}
		if strings.TrimSpace(detail) != "" && ctx.RequireOwnedProbe {
			// Product MCP is sandbox-authoritative: returning a host timeout
			// here would hide the real in-container failure reason.
			return ToolResult{OK: false,
				Output: "等待沙箱内服务 http://127.0.0.1:" + strconv.Itoa(port) + path +
					" 未就绪（timeout " + strconv.Itoa(timeoutS) + "s）：" + detail,
				Data: pyjson.NewObjectFrom(
					pyjson.F("execution_plane", "sandbox"),
					pyjson.F("sandboxed", true),
					pyjson.F("port", port),
					pyjson.F("verified", false))}
		}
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

func rememberObservablePort(ctx *ToolContext, port int) bool {
	if ctx == nil || port <= 0 || port > 65535 {
		return false
	}
	for _, target := range ctx.Project.HealthTargets {
		if target.Port != nil && *target.Port == port {
			return false
		}
	}
	value := port
	ctx.Project.HealthTargets = append(ctx.Project.HealthTargets, models.HealthTarget{
		Port:   &value,
		Origin: "ports",
	})
	return true
}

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
