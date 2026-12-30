// Command deployfix-mcp 把妙手的工具注册表导出成 MCP Server（stdio）。
//
// # 它为什么不是 internal/httpapi 的一部分
//
// 妙手自己的 HTTP 面有 59 条路由、每条都钉在文档守卫上；MCP 的消费者是 openJiuwen 侧的 Agent，
// 不是界面。独立二进制 = 独立 mux = 不碰那条守卫。
//
// # 用法
//
//	deployfix-mcp                   # stdio 服务（MCP 默认传输）
//	deployfix-mcp --dump-schemas    # 把 tools/list 的结果打到 stdout（判据脚本用）
//	deployfix-mcp --list-names      # 只打工具名，一行一个
//	deployfix-mcp --version
//
// # 安全
//
// **只读工具面**：本进程只导 schema 与转发 tools/call，审批/沙箱/审计仍由引擎那一侧负责；
// 它不会自己执行任何命令，也不会自己去连网。
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"deployfix/src/integrations/jiuwen/internal/export"
	"deployfix/src/integrations/jiuwen/internal/mcp"
	"deployfix/src/integrations/jiuwen/internal/sandboxadapter"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// version 由 -ldflags "-X main.version=..." 覆盖。
var version = "0.1.0-dev"

func main() {
	var (
		dumpSchemas   = flag.Bool("dump-schemas", false, "打印 tools/list 的结果（NDJSON）")
		listNames     = flag.Bool("list-names", false, "只打印工具名，一行一个")
		showVersion   = flag.Bool("version", false, "打印版本")
		projectRoot   = flag.String("project-root", "", "项目根（工具参数里的相对路径以它为准；默认当前目录）")
		probeOnlyPort = flag.Int("probe-only-port", 0,
			"为本次独立验证只保留一个显式端口观测目标")
		probeOnlyURL = flag.String("probe-only-url", "",
			"为本次独立验证只保留一个显式 HTTP 观测目标")
	)
	flag.Parse()

	mcp.ServerVersion = version
	reg := tools.DefaultRegistry()

	switch {
	case *showVersion:
		fmt.Println(version)
		return
	case *listNames:
		for _, name := range mcp.ToolNames(reg) {
			fmt.Println(name)
		}
		return
	case *dumpSchemas:
		if err := dump(reg, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "dump-schemas 失败："+err.Error())
			os.Exit(1)
		}
		return
	}

	ctx := buildContext(*projectRoot)
	if *probeOnlyPort > 0 && *probeOnlyPort <= 65535 && ctx != nil {
		port := *probeOnlyPort
		path := "/"
		ctx.Project.HealthTargets = []models.HealthTarget{{
			Port: &port, HTTPPath: &path, Origin: "ports",
		}}
	}
	if *probeOnlyURL != "" && ctx != nil {
		port, path, ok := mcp.ParseProbeURL(*probeOnlyURL)
		if ok {
			// Both compatibility flags may be present. The URL wins because
			// it proves an HTTP response rather than only a TCP connection.
			ctx.Project.HealthTargets = []models.HealthTarget{{
				Port: &port, HTTPPath: &path, Origin: "ports",
			}}
		}
	}
	ctx.SessionID = os.Getenv("DEPLOYFIX_JIUWEN_MCP_SESSION")
	approvalContext := mcp.ConfirmationContext(*projectRoot)
	handlerContext := ctx
	normalizedApprovalContext := mcp.AutomaticT1PatchContext(os.Getenv)
	if ctx != nil && mcp.AutomaticT1PatchApproval(os.Getenv) {
		ctx.Config["approval"] = map[string]any{"tier1": "auto"}
	}
	if configured := os.Getenv(mcp.ConfirmationContextEnv); configured != "" {
		if normalizedApprovalContext != "" {
			approvalContext = normalizedApprovalContext
		} else {
			approvalContext = configured
		}
		// Tool paths and approval context must name the same project. The
		// workflow sets this env when the stdio child's project-root argument
		// alone differs in lexical form (for example, an absolute Windows path
		// versus the caller's canonical path).
		if handlerContext != nil {
			handlerContext.Project.Root = configured
			handlerContext.RootSet = tools.NewRootSet(configured)
		}
	}
	configureSandbox(ctx, os.Getenv)
	runtimeEnv := os.Getenv
	stdin := bufio.NewReader(os.Stdin)
	// Interactive stdin belongs to JSON-RPC, so the server never reads a
	// human answer from it. A write gate alone is not approval.
	handler := mcp.CallHandler{Registry: reg, Context: handlerContext,
		WriteGate: mcp.WriteGateOpen(os.Getenv),
		Confirm: func() func(tools.ApprovalRequest) bool {
			if mcp.AgentCanRunMultiStep(os.Getenv) {
				return mcp.GeneralConfirm(os.Getenv)
			}
			return mcp.ConfirmReviewedAction(os.Getenv, approvalContext)
		}(),
		ProjectRoot:        approvalContext,
		ScriptReceiptRoot:  os.Getenv("DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_ROOT"),
		ScriptReceiptNonce: os.Getenv("DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_NONCE"),
		Introspection:      true,
		RuntimeEnv:         runtimeEnv,
		SandboxEnv:         runtimeEnv}
	if err := serve(reg, handler, stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "deployfix-mcp: "+err.Error())
		os.Exit(1)
	}
}

// configureSandbox installs the execution sink only when the N3 gate is open.
func configureSandbox(ctx *tools.ToolContext, getenv func(string) string) {
	if ctx == nil || !export.GatesFrom(getenv).Sandbox {
		return
	}
	ctx.SandboxRunner = &sandboxadapter.BridgeRunner{Env: getenv}
}

// serve 是 stdio 主循环：读一帧 → 处理 → 写一帧。**EOF 是正常结束（退出码 0）**。
//
// `tools/call` 走 `HandleWithCall`：它与进程内路径共用同一个 `ToolRegistry.Execute`，
// 所以两条路径的输出逐字节一致（判据见 `internal/mcp/parity_test.go`）。
func serve(reg *tools.ToolRegistry, handler mcp.CallHandler, in io.Reader, out io.Writer) error {
	// ⚠ **只包一次**：`bufio.Reader` 会预读，每帧新建一个实例会把多读进来的后续帧丢掉
	// （表现为「只回第一帧，后面全部静默消失」）。`ReadFrame` 对 `*bufio.Reader` 直接复用。
	reader, ok := in.(*bufio.Reader)
	if !ok {
		reader = bufio.NewReader(in)
	}
	var (
		outMu    sync.Mutex
		firstErr error
	)
	emit := func(resp mcp.Response) error {
		payload, err := resp.Encode()
		if err != nil {
			return err
		}
		outMu.Lock()
		defer outMu.Unlock()
		return mcp.WriteFrame(out, payload)
	}
	for {
		line, err := mcp.ReadFrame(reader)
		if err != nil {
			if err == io.EOF {
				if firstErr != nil {
					return firstErr
				}
				return nil
			}
			if firstErr != nil {
				return firstErr
			}
			return err
		}
		req, protoErr := mcp.ParseRequest(line)
		if protoErr != nil {
			// 解析失败的帧没有可信 id：仍回一帧错误（协议允许），但**不带 id**。
			resp := *protoErr
			if !req.HasID {
				resp.ID = nil
			}
			if err := emit(resp); err != nil {
				return err
			}
		} else if req.HasID {
			if resp, ok := mcp.HandleWithCallMaybe(handler, req); !ok {
				// 通知：静默丢弃。**什么都不写** —— 写一帧空 id 的响应会让对端判成连接损坏。
			} else if err := emit(resp); err != nil {
				return err
			}
		}
	}
}

// dump 打印 tools/list 的结果，一行一条（判据脚本与 Python 侧对齐用）。
func dump(reg *tools.ToolRegistry, out io.Writer) error {
	for _, name := range mcp.ToolNames(reg) {
		spec, _ := reg.Get(name)
		obj := pyjson.NewObjectFrom(
			pyjson.F("name", spec.Name),
			pyjson.F("description", spec.Description),
			pyjson.F("inputSchema", spec.Parameters),
		)
		text, err := pyjson.SerializeCompact(obj)
		if err != nil {
			return err
		}
		if err := mcp.WriteFrame(out, []byte(text)); err != nil {
			return err
		}
	}
	return nil
}

var _ = export.GatesFrom // 开关在本包的下一任务（tools/call 与降级接线）里消费

// buildContext 造一份工具上下文。**只读面**用它即可：`Project.Root` 决定相对路径的解析基准，
// 其余字段（审批、预算、审计）留空 —— 这一层不执行命令、不写文件、不问预算。
func buildContext(root string) *tools.ToolContext {
	if root == "" {
		root, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	sessionDir, err := os.MkdirTemp("", "deployfix-mcp-session-")
	if err != nil {
		sessionDir = root
	}
	// ⚠ 必须走**真的画像推导**：只填 `Root` 的 `ProjectProfile{}` 会让每个工具都以为
	// 「这个项目没有形态、没有技术栈、没有健康目标」。表现（2026-11-30 真机踩到）：
	// 一个明明有 `docker-compose.yml` 的项目，`verify_probe` 一直回
	// 「script 部署方式：无 compose 服务模型 … 无端口观测目标」—— 因为 DeployMethod 是空的。
	// 四个 Agent 就在这条死路上打转：改对了也判不过。
	//
	// 推导失败（YAML 坏了之类）不假装成功：如实带 warnings 走空的画像，
	// 让工具按「认不出形态」重跑识别，而不是在这里编一个。
	profile := models.ProjectProfile{Root: root}
	intakeDeps := intake.System(intake.SystemOptions{GateEnv: os.Getenv})
	if built, err := intakeDeps.BuildProfile(root, nil, nil); err == nil && built != nil {
		profile = *built
	}
	ctx := tools.NewToolContext(profile, models.EnvFingerprint{}, sessionDir)
	// 部署方式对齐：PLAN 真正部署完之后，工作流会把「实际用的部署方式」写进
	// <root>/.deployfix/deploy-method.json（见 ojw/agents/assembly.py）。
	// verify_probe 每次调用都现读这份记录，保证「怎么部署的，就怎么验证」；
	// 没有记录时回退到现读磁盘形态（与 classic Web 流程 web/run.go 同一个接缝）。
	ctx.RecheckDeployMethod = func(target string) string {
		if recorded := recordedDeployMethod(target); recorded != "" {
			return recorded
		}
		method, _, _ := intakeDeps.DetectDeployMethodDeep(target)
		return method
	}
	return ctx
}

// recordedDeployMethod 读取工作流在 PLAN 结束后锁定的有效部署方式。
//
// 只有白名单里的形态才算数；文件缺失 / 损坏 / 值不认识一律回 ""（交回磁盘现读）。
// 这是「对齐」的读端：写端在 integrations/jiuwen/python/ojw/agents/assembly.py 的
// record_effective_deploy_method()，每次新运行开始时清掉上一轮的记录。
func recordedDeployMethod(root string) string {
	if strings.TrimSpace(root) == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(root, ".deployfix", "deploy-method.json"))
	if err != nil || len(raw) == 0 || len(raw) > 8*1024 {
		return ""
	}
	var record struct {
		Method string `json:"method"`
	}
	if json.Unmarshal(raw, &record) != nil {
		return ""
	}
	switch method := strings.ToLower(strings.TrimSpace(record.Method)); method {
	case "compose", "dockerfile", "script", "local", "systemd", "k8s", "helm":
		return method
	default:
		return ""
	}
}
