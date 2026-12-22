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
// **默认只读工具面**：写/执行类工具须显式开闸，并经同一条审批与沙箱链。
// Skill 的一次性审批只放行其精确的 compose 部署命令，不能复用或换取别的命令。
package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"deployfix/src/integrations/jiuwen/internal/approval"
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
		dumpSchemas       = flag.Bool("dump-schemas", false, "打印 tools/list 的结果（NDJSON）")
		listNames         = flag.Bool("list-names", false, "只打印工具名，一行一个")
		showVersion       = flag.Bool("version", false, "打印版本")
		projectRoot       = flag.String("project-root", "", "项目根（工具参数里的相对路径以它为准；默认当前目录）")
		issueApprovalSpec = flag.Bool("issue-approval-spec", false,
			"打印项目绑定的精确部署规格（尚未批准）")
		approvalSpecPath = flag.Bool("issue-approval-spec-path", false,
			"打印本次项目绑定部署规格的 TestOnly 缓存路径")
		bindApprovalSpec = flag.Bool("bind-approval-spec", false,
			"(仅供 N5 自动化测试) 将已确认规格绑定到 TestOnly 验证密钥")
		approvalSpecRaw = flag.String("approval-spec", "",
			"用户终端已确认的部署规格")
		approvalSpecFile = flag.String("approval-spec-file", "",
			"从 TestOnly 私有缓存读取用户已确认的部署规格")
		approvalArgv = flag.String("approval-argv", "",
			"沙箱启动器的完整 argv（每项一行）")
		issueLauncherReceipt = flag.Bool("issue-launcher-receipt", false,
			"由已确认的部署规格签发一次性沙箱启动器凭据")
		testOnlyToken = flag.Bool("issue-test-token", false,
			"(仅供 N5 自动化测试) 生成隔离的持有证明 token")
		revokeTestToken = flag.Bool("revoke-test-token", false,
			"(仅供 N5 自动化测试) 清除持有证明 token")
		showTestTokenPath = flag.Bool("test-token-path", false,
			"(仅供 N5 自动化测试) 打印测试凭据路径，不生成凭据")
		testTokenPath = flag.String("test-token-path-value", "",
			"(仅供 N5 自动化测试) 指定 TestOnly-Token 的隔离路径")
		approvalDir = flag.String("approval-dir", "",
			"(仅供 N5 自动化测试) 指定私有回执缓存目录")
		issueProofSession = flag.Bool("issue-proof-session", false,
			"(仅供 N5 自动化测试) 签发绑定精确启动器 argv 的一次性持有凭证")
	)
	flag.Parse()

	if *showTestTokenPath {
		fmt.Println(approval.TestTokenPath())
		return
	}
	if *approvalSpecPath {
		if *projectRoot == "" {
			fmt.Fprintln(os.Stderr, "issue-approval-spec-path 需要 --project-root")
			os.Exit(2)
		}
		spec, err := approval.NewDeployReceipt(*projectRoot)
		if err != nil {
			fmt.Fprintln(os.Stderr, "issue-approval-spec-path："+err.Error())
			os.Exit(1)
		}
		path := approval.PendingSpecPath(spec.Nonce)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			fmt.Fprintln(os.Stderr, "issue-approval-spec-path：无法创建缓存目录")
			os.Exit(1)
		}
		payload, err := json.Marshal(spec)
		if err != nil {
			fmt.Fprintln(os.Stderr, "issue-approval-spec-path："+err.Error())
			os.Exit(1)
		}
		if err := os.WriteFile(path, payload, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, "issue-approval-spec-path：无法保存部署规格")
			os.Exit(1)
		}
		fmt.Println(path)
		return
	}
	if *approvalSpecFile != "" {
		payload, err := os.ReadFile(*approvalSpecFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "approval-spec-file 无法读取："+err.Error())
			os.Exit(1)
		}
		*approvalSpecRaw = string(payload)
	}
	if *issueProofSession {
		if os.Getenv("DEPLOYFIX_N5_TEST_HARNESS") != "1" {
			fmt.Fprintln(os.Stderr, "issue-proof-session: 仅允许自动化测试环境")
			os.Exit(2)
		}
		path := strings.TrimSpace(os.Getenv("DEPLOYFIX_N5_TEST_TOKEN_FILE"))
		if path == "" {
			path = approvalCachePath(*approvalDir)
		}
		receipt, key, err := approval.DecodeKey(*approvalSpecRaw, path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "issue-proof-session："+err.Error())
			os.Exit(1)
		}
		argvPath := filepath.Join(filepath.Dir(path), "launcher.argv.json")
		argvPayload, err := os.ReadFile(argvPath)
		var argv []string
		if err != nil || json.Unmarshal(argvPayload, &argv) != nil || len(argv) == 0 {
			fmt.Fprintln(os.Stderr, "issue-proof-session：启动器参数不可用")
			os.Exit(1)
		}
		now := time.Now().UTC()
		payload, err := json.Marshal(struct {
			Schema    string   `json:"schema"`
			Version   string   `json:"version"`
			Target    string   `json:"target"`
			Argv      []string `json:"argv"`
			IssuedAt  string   `json:"issued_at"`
			ExpiresAt string   `json:"expires_at"`
			Proof     string   `json:"proof"`
		}{
			Schema: "deployfix-proof-session-v1", Version: receipt.KeyVersion,
			Target: receipt.Target, Argv: append([]string(nil), argv...),
			IssuedAt:  now.Format(time.RFC3339Nano),
			ExpiresAt: now.Add(5 * time.Minute).Format(time.RFC3339Nano),
			Proof:     approval.TrustMarker(receipt, key),
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, "issue-proof-session：无法编码")
			os.Exit(1)
		}
		proofPath := approval.StagedProofPath(path)
		deployPath := approval.StagedReceiptPath(path)
		if err := os.WriteFile(deployPath, []byte(*approvalSpecRaw+"\n"), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, "issue-proof-session：无法锁定部署凭据")
			os.Exit(1)
		}
		if err := os.WriteFile(proofPath, payload, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, "issue-proof-session：无法保存信任锚")
			os.Exit(1)
		}
		fmt.Println(proofPath)
		return
	}
	if *bindApprovalSpec {
		if os.Getenv(approval.TestHarness) != "1" {
			fmt.Fprintln(os.Stderr, "bind-approval-spec: 仅允许自动化测试环境")
			os.Exit(2)
		}
		path := strings.TrimSpace(os.Getenv(approval.TestTokenEnv))
		if path == "" || *approvalSpecRaw == "" || *projectRoot == "" {
			fmt.Fprintln(os.Stderr, "bind-approval-spec：缺少项目、规格或 TestOnly 密钥")
			os.Exit(2)
		}
		token, err := approval.ReadTokenKey(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "bind-approval-spec："+err.Error())
			os.Exit(1)
		}
		signed, err := approval.BindPendingSpec(*approvalSpecRaw, token, *projectRoot)
		if err != nil {
			fmt.Fprintln(os.Stderr, "bind-approval-spec："+err.Error())
			os.Exit(1)
		}
		fmt.Println(signed)
		return
	}
	if *testOnlyToken {
		if os.Getenv("DEPLOYFIX_N5_TEST_HARNESS") != "1" &&
			!strings.HasSuffix(strings.ToLower(os.Args[0]), "-test.exe") {
			fmt.Fprintln(os.Stderr, "issue-test-token: 仅允许自动化测试环境")
			os.Exit(2)
		}
		var token [32]byte
		if _, err := rand.Read(token[:]); err != nil {
			os.Exit(1)
		}
		keyVersion := approval.CurrentKeyVersion()
		path := strings.TrimSpace(os.Getenv("DEPLOYFIX_N5_TEST_TOKEN_FILE"))
		if path == "" {
			path = approvalCachePath(*approvalDir)
		}
		if path == "" {
			path = *testTokenPath
		}
		if path == "" {
			path = approval.TestTokenPath()
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			os.Exit(1)
		}
		payload, _ := json.Marshal(map[string]string{
			"version": keyVersion, "key": hex.EncodeToString(token[:]),
		})
		if err := os.WriteFile(path, payload, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, "issue-test-token: write:", err)
			os.Exit(1)
		}
		if err := approval.HardenTokenFile(path); err != nil {
			fmt.Fprintln(os.Stderr, "issue-test-token: acl:", err)
			_ = os.Remove(path)
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, path)
		return
	}
	if *revokeTestToken {
		_ = os.Remove(approval.TestTokenPath())
		return
	}

	mcp.ServerVersion = version
	reg := tools.DefaultRegistry()

	switch {
	case *showVersion:
		fmt.Println(version)
		return
	case *issueApprovalSpec:
		if *projectRoot == "" {
			fmt.Fprintln(os.Stderr, "issue-approval-spec 需要 --project-root")
			os.Exit(2)
		}
		spec, err := approval.NewDeployReceipt(*projectRoot)
		if err != nil {
			fmt.Fprintln(os.Stderr, "issue-approval-spec："+err.Error())
			os.Exit(1)
		}
		payload, err := json.Marshal(spec)
		if err != nil {
			fmt.Fprintln(os.Stderr, "issue-approval-spec："+err.Error())
			os.Exit(1)
		}
		fmt.Println(string(payload))
		return
	case *issueLauncherReceipt:
		if os.Getenv("DEPLOYFIX_N5_TEST_HARNESS") != "1" {
			fmt.Fprintln(os.Stderr, "issue-launcher-receipt: 仅允许自动化测试环境")
			os.Exit(2)
		}
		if *projectRoot == "" || *approvalSpecRaw == "" || *approvalArgv == "" {
			fmt.Fprintln(os.Stderr, "issue-launcher-receipt：需要项目、部署规格与启动器 argv")
			os.Exit(2)
		}
		argv := strings.Split(*approvalArgv, "\n")
		path := strings.TrimSpace(os.Getenv("DEPLOYFIX_N5_TEST_TOKEN_FILE"))
		if path == "" {
			path = approvalCachePath(*approvalDir)
		}
		if path == "" {
			path = *testTokenPath
		}
		if path == "" {
			path = os.Getenv("DEPLOYFIX_N5_TEST_TOKEN_FILE")
		}
		if path == "" {
			path = approval.TestTokenPath()
		}
		tokenRaw, err := os.ReadFile(path)
		if err != nil || len(strings.TrimSpace(string(tokenRaw))) < 32 {
			fmt.Fprintln(os.Stderr, "issue-launcher-receipt：TestOnly-Token 不可用")
			os.Exit(2)
		}
		token, err := approval.ReadTokenKey(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "issue-launcher-receipt：TestOnly-Token 无效")
			os.Exit(2)
		}
		deploySigned, err := approval.BindPendingSpec(
			*approvalSpecRaw, token, *projectRoot)
		if err != nil {
			fmt.Fprintln(os.Stderr, "issue-launcher-receipt："+err.Error())
			os.Exit(1)
		}
		signed, err := approval.LauncherReceipt(deploySigned, path, argv)
		if err != nil {
			fmt.Fprintln(os.Stderr, "issue-launcher-receipt："+err.Error())
			os.Exit(1)
		}
		launcherSigned, deploySigned, splitFound := strings.Cut(signed, "\n")
		if !splitFound {
			fmt.Fprintln(os.Stderr, "issue-launcher-receipt：无法拆分凭据")
			os.Exit(1)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			os.Exit(1)
		}
		if err := os.WriteFile(filepath.Join(filepath.Dir(path), "launcher.argv.json"),
			mustJSON(argv), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, "issue-launcher-receipt：无法保存启动器参数")
			os.Exit(1)
		}
		specPath := approval.StagedLauncherPath(path)
		if err := os.WriteFile(specPath, []byte(launcherSigned+"\n"), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, "issue-launcher-receipt：无法保存启动器凭据")
			os.Exit(1)
		}
		deployPath := approval.StagedReceiptPath(path)
		if err := os.WriteFile(deployPath, []byte(deploySigned+"\n"), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, "issue-launcher-receipt：无法保存部署凭据")
			os.Exit(1)
		}
		acl := "current-user-only"
		aclPath := approval.StagedReceiptPath(path) + ".acl"
		if err := os.WriteFile(aclPath, []byte(acl+"\n"), 0o600); err != nil {
			_ = os.Remove(deployPath)
			fmt.Fprintln(os.Stderr, "issue-launcher-receipt：无法保存部署凭据 ACL")
			os.Exit(1)
		}
		if err := approval.HardenTokenFile(aclPath); err != nil {
			_ = os.Remove(deployPath)
			_ = os.Remove(aclPath)
			fmt.Fprintln(os.Stderr, "issue-launcher-receipt：无法保护部署凭据 ACL")
			os.Exit(1)
		}
		fmt.Println(launcherSigned)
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
	configureSandbox(ctx, os.Getenv)
	if os.Getenv(approval.JSONEnv) != "" {
		// The launcher has already verified the secret-bearing receipt. Its
		// child gets only public, exact-command evidence and spends that
		// evidence through the local ledger.
		ctx.RequestApproval = func(tools.ApprovalRequest) bool { return false }
	}
	configureStagedDeployment(ctx, os.Getenv)
	runtimeEnv := os.Getenv
	handler := mcp.CallHandler{Registry: reg, Context: ctx,
		WriteGate: mcp.WriteGateOpen(os.Getenv), RuntimeEnv: runtimeEnv, SandboxEnv: runtimeEnv}
	if err := serve(reg, handler, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "deployfix-mcp: "+err.Error())
		os.Exit(1)
	}
}

func mustDeployArgv(root string) []string {
	files, err := approval.ComposeFiles(root)
	if err != nil {
		return nil
	}
	argv, err := approval.DeploymentCommand(files)
	if err != nil {
		return nil
	}
	return argv
}

func approvalCachePath(explicit string) string {
	explicit = strings.TrimSpace(explicit)
	if explicit == "" {
		explicit = strings.TrimSpace(os.Getenv(approval.TestCacheEnv))
		if explicit == "" {
			return ""
		}
	}
	return filepath.Join(explicit, "test-deploy-key")
}

// configureSandbox installs the execution sink only when the N3 gate is open.
// Keeping this decision in one function makes the production gate observable
// without weakening the disabled path.
func configureSandbox(ctx *tools.ToolContext, getenv func(string) string) {
	if ctx == nil || !export.GatesFrom(getenv).Sandbox {
		return
	}
	ctx.SandboxRunner = &sandboxadapter.BridgeRunner{Env: getenv}
}

// configureStagedDeployment accepts only the literal receipt emitted by the
// verified launcher. A caller that already holds the keyfile never needs this
// staged arm: possession of a receipt and possession of the key are different
// authorities.
func configureStagedDeployment(ctx *tools.ToolContext, getenv func(string) string) {
	if ctx == nil || getenv("DEPLOYFIX_N5_TEST_HARNESS") != "1" {
		return
	}
	raw := getenv("DEPLOYFIX_JIUWEN_STAGED_APPROVAL")
	if raw == "" || getenv("DEPLOYFIX_JIUWEN_STAGED_KEY_VERSION") != approval.CurrentKeyVersion() {
		return
	}
	var receipt approval.Receipt
	if json.Unmarshal([]byte(raw), &receipt) != nil ||
		receipt.Action != "deployfix-check deploy" ||
		receipt.KeyVersion != approval.CurrentKeyVersion() ||
		receipt.Proof == "" ||
		getenv("DEPLOYFIX_JIUWEN_STAGED_RECEIPT_PROOF") != receipt.Proof ||
		receipt.Target != filepath.Clean(ctx.Project.Root) ||
		!reflect.DeepEqual(receipt.Argv, mustDeployArgv(ctx.Project.Root)) ||
		approval.ValidateStagedReceipt(receipt) != nil {
		return
	}
	var launcher struct {
		Action string   `json:"action"`
		Target string   `json:"target"`
		Method string   `json:"method"`
		Argv   []string `json:"argv"`
		Proof  string   `json:"proof"`
	}
	launcherRaw := getenv("DEPLOYFIX_N5_SIGNED_LAUNCH")
	var launcherArgs []string
	for _, line := range strings.Split(getenv("DEPLOYFIX_N5_LAUNCHER_ARGS"), "\n") {
		if line != "" {
			launcherArgs = append(launcherArgs, line)
		}
	}
	if len(launcherArgs) == 0 {
		return
	}
	if json.Unmarshal([]byte(launcherRaw), &launcher) != nil ||
		launcher.Action != "deployfix-check deploy" ||
		launcher.Target != filepath.Clean(ctx.Project.Root) ||
		launcher.Method != "exec" || launcher.Proof == "" ||
		len(launcher.Argv) < 6 || filepath.Base(launcher.Argv[1]) != "approval_launcher.py" ||
		!approval.MatchVerifiedLauncherReceipt(launcherRaw, ctx.Project.Root, launcherArgs) {
		return
	}
	ctx.RequestApproval = func(request tools.ApprovalRequest) bool {
		parts := approvalArgv(request.Command)
		if !reflect.DeepEqual(parts, receipt.Argv) {
			return false
		}
		ledger := getenv(approval.LedgerEnv)
		if ledger == "" {
			ledger = approval.LedgerPath()
		}
		if !approval.ConsumeStaged(raw, receipt.Proof, receipt.Target,
			receipt.Argv, ledger) {
			return false
		}
		ctx.ApprovedT1["t1"] = true
		ctx.ApprovedT1["t2"] = true
		ctx.ApprovedFamilies["docker compose"] = true
		return true
	}
}

// serve 是 stdio 主循环：读一帧 → 处理 → 写一帧。**EOF 是正常结束（退出码 0）**。
//
// `tools/call` 走 `HandleWithCall`：它与进程内路径共用同一个 `ToolRegistry.Execute`，
// 所以两条路径的输出逐字节一致（判据见 `internal/mcp/parity_test.go`）。
func serve(reg *tools.ToolRegistry, handler mcp.CallHandler, in io.Reader, out io.Writer) error {
	// ⚠ **只包一次**：`bufio.Reader` 会预读，每帧新建一个实例会把多读进来的后续帧丢掉
	// （表现为「只回第一帧，后面全部静默消失」）。`ReadFrame` 对 `*bufio.Reader` 直接复用。
	reader := bufio.NewReader(in)
	for {
		line, err := mcp.ReadFrame(reader)
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		req, protoErr := mcp.ParseRequest(line)
		var resp mcp.Response
		if protoErr != nil {
			// 解析失败的帧没有可信 id：仍回一帧错误（协议允许），但**不带 id**。
			resp = *protoErr
			if !req.HasID {
				resp.ID = nil
			}
		} else {
			var ok bool
			resp, ok = mcp.HandleWithCallMaybe(handler, req)
			if !ok {
				// 通知：静默丢弃。**什么都不写** —— 写一帧空 id 的响应会让对端判成连接损坏。
				continue
			}
		}
		payload, err := resp.Encode()
		if err != nil {
			return err
		}
		if err := mcp.WriteFrame(out, payload); err != nil {
			return err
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

// buildContext 造一份工具上下文。`Project.Root` 决定相对路径的解析基准。
//
// MCP 没有审批 UI：写闸门只允许尝试写/执行工具，不代表用户已经批准某次写操作。
// 因此这里必须把审批回调显式设为拒绝；否则 `NewToolContext` 的默认放行会把
// "无法询问"误当成"已批准"，绕过引擎的审批与沙箱语义。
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
	if os.Getenv(approval.JSONEnv) != "" {
		ctx.Config = approval.GateConfig()
		ctx.RequestApproval = typedApproval(os.Getenv(approval.JSONEnv),
			os.Getenv(approval.TestTokenEnv), ctx)
	} else {
		ctx.RequestApproval = func(tools.ApprovalRequest) bool { return false }
	}
	return ctx
}

func typedApproval(raw, tokenPath string, ctx *tools.ToolContext) func(tools.ApprovalRequest) bool {
	if ctx == nil || raw == "" {
		return func(tools.ApprovalRequest) bool { return false }
	}
	receipt, err := approval.Decode(raw, tokenPath)
	if err != nil {
		return func(tools.ApprovalRequest) bool { return false }
	}
	return func(request tools.ApprovalRequest) bool {
		parts := approvalArgv(request.Command)
		if !reflect.DeepEqual(parts, receipt.Argv) {
			return false
		}
		description := request.Description
		if index := strings.Index(description, "（"); index >= 0 {
			description = description[:index]
		}
		ledgerPath := os.Getenv(approval.LedgerEnv)
		if ledgerPath == "" {
			ledgerPath = approval.LedgerPath()
		}
		matched := description == receipt.Action &&
			approval.AuthorizeDeploy(raw, tokenPath, ctx.Project.Root, ledgerPath, parts)
		if matched {
			ctx.ApprovedT1["t1"] = true
			ctx.ApprovedT1["t2"] = true
			ctx.ApprovedFamilies["docker compose"] = true
		}
		return matched
	}
}

func sameLauncherTarget(argv []string, root string) bool {
	if len(argv) < 5 || filepath.Base(argv[1]) != "approval_launcher.py" ||
		argv[3] != "--project-root" {
		return false
	}
	target, err := filepath.Abs(argv[4])
	if err != nil {
		return false
	}
	project, err := filepath.Abs(root)
	return err == nil && strings.EqualFold(filepath.Clean(target), filepath.Clean(project))
}

func approvalArgv(display string) []string {
	var out []string
	var current strings.Builder
	var quote rune
	escaped := false
	// The engine wraps executable paths in Python repr quotes. A leading
	// quote is syntax around the whole token, not part of the path.
	for index, char := range display {
		switch {
		case escaped:
			current.WriteByte(display[index-1])
			current.WriteRune(char)
			escaped = false
		case char == '\\' && quote == 0 && !windowsPathAt(display, current.Len()):
			escaped = true
		case quote != 0:
			if char == quote {
				quote = 0
			} else {
				current.WriteRune(char)
			}
		case (char == '\'' || char == '"') && current.Len() == 0:
			quote = char
		case char == ' ' || char == '\t' || char == '\n':
			if current.Len() > 0 {
				out = append(out, current.String())
				current.Reset()
			}
		default:
			current.WriteRune(char)
		}
	}
	if escaped {
		current.WriteRune('\\')
	}
	if current.Len() > 0 {
		out = append(out, current.String())
	}
	return out
}

func windowsDisplayPath(display string, offset int) bool {
	value := display[offset:]
	return strings.HasPrefix(value, "'") && len(value) >= 3 &&
		value[1] >= 'A' && value[1] <= 'Z' && value[2] == ':'
}

func windowsPathAt(display string, tokenOffset int) bool {
	value := display[tokenOffset:]
	if strings.HasPrefix(value, "'") || strings.HasPrefix(value, `"`) {
		value = value[1:]
	}
	return len(value) >= 2 && value[0] >= 'A' && value[0] <= 'Z' && value[1] == ':'
}

func mustJSON(value any) []byte {
	data, _ := json.Marshal(value)
	return data
}
