package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"deployfix/src/integrations/jiuwen/internal/export"
	"deployfix/src/integrations/jiuwen/internal/mcp"
	"deployfix/src/integrations/jiuwen/internal/sandboxadapter"
	"deployfix/src/internal/deployed"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
	"deployfix/src/internal/procs"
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
	ctx.RequireOwnedProbe = true
	ctx.OwnedProbe = deployedPortOwnership(deploymentHome(os.Getenv), *projectRoot)
	ctx.ExcludedPorts = controlPlanePorts(os.Getenv)
	sessionDir := strings.TrimSpace(os.Getenv("DEPLOYFIX_JIUWEN_MCP_SESSION_DIR"))
	if sessionDir != "" {
		ctx.SessionDir = sessionDir
	}
	_ = os.MkdirAll(ctx.SessionDir, 0o755)
	approvalContext := mcp.ConfirmationContext(*projectRoot)
	ctx.OwnedProbe = deployedPortOwnership(deploymentHome(os.Getenv), approvalContext)
	if raw := strings.TrimSpace(os.Getenv("DEPLOYFIX_JIUWEN_REDACT_SCRIPT_EVIDENCE")); raw == "1" || strings.EqualFold(raw, "true") {
		ctx.RedactScriptEvidence = true
	}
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
		if handlerContext != nil {
			handlerContext.Project.Root = configured
			handlerContext.RootSet = tools.NewRootSet(configured)
			ctx.OwnedProbe = deployedPortOwnership(deploymentHome(os.Getenv), configured)
		}
	}
	configureSandbox(ctx, os.Getenv)
	runtimeEnv := os.Getenv
	stdin := bufio.NewReader(os.Stdin)
	// Interactive stdin belongs to JSON-RPC, so the server never reads a
	// human answer from it. A write gate alone is not approval.
	handler := mcp.CallHandler{Registry: reg, Context: handlerContext,
		Deps: tools.Deps{Pids: backgroundProcessRecorder{
			home: deploymentHome(os.Getenv), sessionID: ctx.SessionID, sessionDir: ctx.SessionDir,
		}},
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
		SandboxEnv:         runtimeEnv,
		OnExecution: func(record tools.ExecutionRecord) {
			persistExecutionEvidence(ctx, record)
		}}
	if err := serve(reg, handler, stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "deployfix-mcp: "+err.Error())
		os.Exit(1)
	}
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

func sandboxRuntimeRoot(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	for _, key := range []string{"DEPLOYFIX_JIUWEN_RUNTIME", "DEPLOYFIX_JIUWEN_RUNTIME_ROOT"} {
		if value := strings.TrimSpace(getenv(key)); value != "" {
			return value
		}
	}
	if executable, err := os.Executable(); err == nil {
		dir := filepath.Dir(executable)
		for _, root := range []string{filepath.Join(dir, "jiuwen"), dir} {
			if info, statErr := os.Stat(filepath.Join(root, "ojw", "__init__.py")); statErr == nil && !info.IsDir() {
				return root
			}
		}
	}
	return ""
}

func discoverSandboxBaseURL(getenv func(string) string) string {
	names := strings.TrimSpace(getenv("DEPLOYFIX_JIUWEN_SANDBOX_CONTAINER"))
	if names == "" {
		names = "deployfix-aio"
	}
	cmd := exec.Command("docker", "port", names, "8080/tcp")
	cmd.Env = os.Environ()
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// docker port prints "127.0.0.1:18080" (or "[::]:18080").
		index := strings.LastIndex(line, ":")
		if index < 0 || index == len(line)-1 {
			continue
		}
		port, conv := strconv.Atoi(line[index+1:])
		if conv != nil || port <= 0 || port > 65535 {
			continue
		}
		return "http://127.0.0.1:" + strconv.Itoa(port)
	}
	return ""
}

// configureSandbox installs the execution sink only when the N3 gate is open.
func configureSandbox(ctx *tools.ToolContext, getenv func(string) string) {
	if ctx == nil {
		return
	}
	open := export.GatesFrom(getenv).Sandbox
	ctx.SandboxGateOpen = open
	if !open {
		ctx.SandboxRunner = nil
		return
	}
	if getenv != nil && strings.TrimSpace(getenv("DEPLOYFIX_JIUWEN_SANDBOX_BASE_URL")) == "" {
		if discovered := discoverSandboxBaseURL(getenv); discovered != "" {
			_ = os.Setenv("DEPLOYFIX_JIUWEN_SANDBOX_BASE_URL", discovered)
		}
	}
	if getenv != nil && strings.TrimSpace(getenv("PYTHONPATH")) == "" {
		if root := sandboxRuntimeRoot(getenv); root != "" {
			_ = os.Setenv("PYTHONPATH", root)
		}
	}
	python := strings.TrimSpace(getenv("DEPLOYFIX_JIUWEN_SANDBOX_PYTHON"))
	if python == "" {
		python = sandboxPythonFromRuntime(getenv)
	}
	ctx.SandboxRunner = &sandboxadapter.BridgeRunner{Env: getenv, Python: python}
	ctx.SandboxRunner = &sandboxadapter.BridgeRunner{
		Env: getenv, Python: python,
		Overrides: map[string]string{"DEPLOYFIX_JIUWEN_SANDBOX_TIMEOUT": sandboxCommandTimeout(getenv)},
	}
	ctx.SandboxHTTPProbe = func(port int, path string) (bool, string) {
		if ctx.SandboxRunner == nil || port <= 0 || port > 65535 {
			return false, "沙箱执行器不可用"
		}
		if path == "" {
			path = "/"
		}
		script := "import sys,socket,urllib.request;u='http://127.0.0.1:" +
			strconv.Itoa(port) + path + "';" +
			"\ntry:\n r=urllib.request.urlopen(u,timeout=3);print('SANDBOX_HTTP_STATUS='+str(r.status));sys.exit(0)" +
			"\nexcept Exception as e:\n print('SANDBOX_HTTP_ERROR='+str(e))" +
			"\ntry:\n s=socket.create_connection(('127.0.0.1'," + strconv.Itoa(port) + "),3);s.settimeout(1.0);" +
			"s.sendall(b'GET / HTTP/1.0\\r\\nHost: 127.0.0.1\\r\\n\\r\\n');" +
			"data=s.recv(64);s.close();" +
			"print('SANDBOX_TCP_REACHABLE=1');print('SANDBOX_TCP_BANNER='+repr(data[:32]));sys.exit(2)" +
			"\nexcept Exception as e2:\n print('SANDBOX_TCP_ERROR='+str(e2));sys.exit(1)"
		res, err := ctx.SandboxRunner.RunSandbox(tools.SandboxCommand{
			Argv: []string{"python3", "-c", script}, Tier: 2,
			ProjectRoot: ctx.Project.Root, TimeoutSeconds: 15,
		}, nil)
		if err != nil || !res.Sandboxed {
			detail := "沙箱内探测失败"
			if err != nil {
				detail += "：" + err.Error()
			}
			return false, detail
		}
		text := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
		if res.ExitCode == 0 && strings.Contains(text, "SANDBOX_HTTP_STATUS=2") {
			return true, "沙箱内 HTTP 可达（" + text + "）"
		}
		if res.ExitCode == 2 && strings.Contains(text, "SANDBOX_TCP_REACHABLE=1") {
			banner := ""
			for _, line := range strings.Split(text, "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "SANDBOX_TCP_BANNER=") {
					banner = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "SANDBOX_TCP_BANNER="))
				}
			}
			return true, "沙箱内 TCP 可达（非 HTTP 协议，服务有应答 " + banner + "）"
		}
		return false, "沙箱内 HTTP 不可达（exit=" + strconv.Itoa(res.ExitCode) + "）：" + text
	}
}

// sandboxCommandTimeout bounds one host-side sandbox bridge call. The value
// is an execution bound, not the agent's total command timeout: sandbox
// services are reachable locally and a refused bridge must surface quickly.
func sandboxCommandTimeout(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	seconds := int64(60)
	if raw := strings.TrimSpace(getenv("DEPLOYFIX_JIUWEN_SANDBOX_TIMEOUT")); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			seconds = parsed
		}
	}
	if seconds > 90 {
		seconds = 90
	}
	return strconv.FormatInt(seconds, 10)
}

func sandboxPythonFromRuntime(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if explicit := strings.TrimSpace(getenv("DEPLOYFIX_JIUWEN_SANDBOX_PYTHON")); explicit != "" {
		return explicit
	}
	var roots []string
	for _, key := range []string{"DEPLOYFIX_JIUWEN_RUNTIME", "DEPLOYFIX_JIUWEN_RUNTIME_ROOT"} {
		if value := strings.TrimSpace(getenv(key)); value != "" {
			roots = append(roots, value)
		}
	}
	if executable, err := os.Executable(); err == nil {
		dir := filepath.Dir(executable)
		roots = append(roots, filepath.Join(dir, "jiuwen"), dir)
	}
	candidates := []string{
		filepath.Join("python", "python.exe"),
		filepath.Join("python", "bin", "python3"),
		filepath.Join("python", "python"),
	}
	for _, root := range roots {
		for _, relative := range candidates {
			name := filepath.Join(root, relative)
			if info, err := os.Stat(name); err == nil && !info.IsDir() {
				return name
			}
		}
	}
	return ""
}

func serve(reg *tools.ToolRegistry, handler mcp.CallHandler, in io.Reader, out io.Writer) error {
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
			resp := *protoErr
			if !req.HasID {
				resp.ID = nil
			}
			if err := emit(resp); err != nil {
				return err
			}
		} else if req.HasID {
			if resp, ok := mcp.HandleWithCallMaybe(handler, req); !ok {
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

// envFingerprintModels maps the envfingerprint package's ordered pyjson
// objects into the public models.EnvFingerprint consumed by tools.
func envFingerprintModels(facts *envfingerprint.Fingerprint) models.EnvFingerprint {
	out := models.NewEnvFingerprint()
	if facts == nil {
		return out
	}
	out.System = facts.System
	out.Machine = facts.Machine
	out.Platform = facts.Platform
	out.Kernel = facts.Kernel
	out.DockerVersion = facts.DockerVersion
	out.ComposeVersion = facts.ComposeVersion
	out.KubectlVersion = facts.KubectlVersion
	out.HelmVersion = facts.HelmVersion
	out.Runtimes = objectStringPtrMap(facts.Runtimes)
	out.RuntimeExec = objectStringMap(facts.RuntimeExec)
	out.Tools = objectStringPtrMap(facts.Tools)
	out.EnvKind = facts.EnvKind
	out.DiskFreeGB = facts.DiskFreeGB
	out.ProxyEnv = facts.ProxyEnv
	out.PortsInUse = append([]int{}, facts.PortsInUse...)
	out.FreeMemMB = facts.FreeMemMB
	out.CPUCount = facts.CPUCount
	return out
}

func objectStringPtrMap(source *pyjson.Object) map[string]*string {
	if source == nil {
		return map[string]*string{}
	}
	out := map[string]*string{}
	for _, field := range source.Fields() {
		text := ""
		if field.Value != nil {
			text = fmt.Sprint(field.Value)
		}
		value := text
		out[field.Key] = &value
	}
	return out
}

func objectStringMap(source *pyjson.Object) map[string]string {
	if source == nil {
		return map[string]string{}
	}
	out := map[string]string{}
	for _, field := range source.Fields() {
		if field.Value == nil {
			continue
		}
		out[field.Key] = fmt.Sprint(field.Value)
	}
	return out
}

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
	profile := models.ProjectProfile{Root: root}
	intakeDeps := intake.System(intake.SystemOptions{GateEnv: os.Getenv})
	if built, err := intakeDeps.BuildProfile(root, nil, nil); err == nil && built != nil {
		profile = *built
	}
	envDeps := envfingerprint.System(envfingerprint.SystemOptions{
		GateEnv: os.Getenv,
		Environ: os.Getenv,
	})
	facts := envfingerprint.CollectEnv(envDeps)
	ctx := tools.NewToolContext(profile, envFingerprintModels(facts), sessionDir)
	ctx.RecheckDeployMethod = func(target string) string {
		if recorded := recordedDeployMethod(target); recorded != "" {
			return recorded
		}
		method, _, _ := intakeDeps.DetectDeployMethodDeep(target)
		return method
	}
	return ctx
}

// controlPlanePorts returns local control-plane endpoints that must never be
// accepted as evidence that a project's own service is healthy.
func controlPlanePorts(getenv func(string) string) []int {
	if getenv == nil {
		getenv = os.Getenv
	}
	var out []int
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if !strings.Contains(raw, "://") {
			raw = "http://" + raw
		}
		if parsed, err := url.Parse(raw); err == nil && parsed.Port() != "" {
			if value, conv := strconv.Atoi(parsed.Port()); conv == nil && value > 0 {
				for _, existing := range out {
					if existing == value {
						return
					}
				}
				out = append(out, value)
			}
		}
	}
	add(getenv("DEPLOYFIX_JIUWEN_SANDBOX_BASE_URL"))
	if len(out) == 0 {
		out = append(out, 8080)
	}
	return out
}

// deployedPortOwnership checks the durable project/process registries plus
// the actual listening socket owner. It intentionally does not trust the
// current MCP call's BgPids because deployfix-mcp may be a fresh process.
func deployedPortOwnership(home, root string) func(port int) (bool, string) {
	return func(port int) (bool, string) {
		if port <= 0 || port > 65535 {
			return false, "非法端口"
		}
		if home == "" {
			return false, "DeployFix 状态目录不可用"
		}
		deps := deployed.System(home)
		listeners := deployed.ListenRows(deps)
		parents := procs.ParentMapInt(deps.ProcDeps)
		owners := deployed.PortOwners(port, deps, listeners, parents)
		if len(owners) == 0 {
			return false, "没有监听到该端口或无法识别占用者"
		}
		for _, owner := range owners {
			if truthyOwner(owner["registered"]) && sameOwnedRoot(fmt.Sprint(owner["root"]), root) {
				return true, ""
			}
			cmdline := strings.ToLower(fmt.Sprint(owner["cmdline"]))
			if root != "" && strings.Contains(strings.ReplaceAll(cmdline, "\\", "/"),
				strings.ToLower(strings.ReplaceAll(filepath.Clean(root), "\\", "/"))) {
				return true, ""
			}
		}
		first := owners[0]
		return false, fmt.Sprintf("监听进程 pid=%v 属于 %v", first["pid"],
			firstName(first))
	}
}

func truthyOwner(value any) bool {
	switch v := value.(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(v, "true") || v == "1"
	default:
		return false
	}
}

func firstName(owner map[string]any) string {
	if owner["registered"] == true {
		if name := strings.TrimSpace(fmt.Sprint(owner["project"])); name != "" && name != "<nil>" {
			return "项目「" + name + "」"
		}
	}
	return "其它服务"
}

func sameOwnedRoot(candidate, root string) bool {
	if strings.TrimSpace(candidate) == "" || strings.TrimSpace(root) == "" {
		return false
	}
	left := filepath.Clean(candidate)
	right := filepath.Clean(root)
	if os.PathSeparator == '\\' {
		return strings.EqualFold(left, right)
	}
	return left == right
}

// deploymentHome is the durable DeployFix state directory used by the
// desktop app and the standalone CLI.
func deploymentHome(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if value := strings.TrimSpace(getenv("DEPLOYFIX_HOME")); value != "" {
		return value
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".deployfix")
}

// backgroundProcessRecorder persists background services through procs.Record
// so the deployed page can stop them after the MCP process has exited.
type backgroundProcessRecorder struct {
	home       string
	sessionID  string
	sessionDir string
}

func (r backgroundProcessRecorder) Record(pid int, root, cwd string, argv []string,
	sessionID, sessionDir string, port int, logPath, label string) {
	if r.home == "" || pid <= 0 {
		return
	}
	if sessionID == "" {
		sessionID = r.sessionID
	}
	if sessionDir == "" {
		sessionDir = r.sessionDir
	}
	procs.Record(r.home, procs.System(), pid, root, cwd, argv,
		sessionID, sessionDir, port, label, logPath)
}

// persistExecutionEvidence records sandbox and background-process provenance
// in the durable session directory so it survives MCP calls and process exit.
func persistExecutionEvidence(ctx *tools.ToolContext, record tools.ExecutionRecord) {
	if ctx == nil {
		return
	}
	dir := strings.TrimSpace(ctx.SessionDir)
	if dir == "" {
		return
	}
	path := filepath.Join(dir, "execution_evidence.jsonl")
	entry := map[string]any{
		"tool": record.Tool, "ok": record.OK, "sandboxed": record.Sandboxed,
		"execution_plane": record.ExecutionPlane, "exit_code": record.ExitCode,
		"port": record.Port, "pid": record.PID, "url": record.URL,
		"http_status": record.HTTPStatus, "detail": record.Detail,
		"argv": record.Argv,
	}
	if payload, err := json.Marshal(entry); err == nil {
		if file, openErr := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); openErr == nil {
			_, _ = file.Write(append(payload, '\n'))
			_ = file.Close()
		}
	}
	if record.PID > 0 {
		hostOwned := record.ExecutionPlane == "host" || record.ExecutionPlane == "host-docker"
		if hostOwned {
			writeBackgroundPID(dir, record.PID)
			home := deploymentHome(os.Getenv)
			if home != "" {
				argv := record.Argv
				label := ""
				if len(argv) > 0 {
					label = filepath.Base(argv[0])
				}
				procs.Record(home, procs.System(), record.PID, record.Root,
					record.Cwd, argv, ctx.SessionID, dir, record.Port, label, "")
			}
		} else if record.ExecutionPlane == "sandbox" {
			writeSandboxBackgroundPID(dir, record.PID, record.Port)
		}
	}
}

func writeBackgroundPID(dir string, pid int) {
	if pid <= 0 {
		return
	}
	path := filepath.Join(dir, "bg_pids.json")
	rows := []int{}
	if raw, err := os.ReadFile(path); err == nil {
		var parsed struct {
			PIDs []any `json:"pids"`
		}
		if json.Unmarshal(raw, &parsed) == nil {
			for _, value := range parsed.PIDs {
				if n, ok := value.(float64); ok && int(n) > 0 {
					rows = append(rows, int(n))
				}
			}
		}
	}
	for _, existing := range rows {
		if existing == pid {
			return
		}
	}
	rows = append(rows, pid)
	if payload, err := json.Marshal(map[string]any{"pids": rows}); err == nil {
		_ = os.WriteFile(path, payload, 0o644)
	}
}

// writeSandboxBackgroundPID stores a container-local PID separately so it is
// visible for diagnostics but never handed to host process cleanup.
func writeSandboxBackgroundPID(dir string, pid, port int) {
	if pid <= 0 {
		return
	}
	path := filepath.Join(dir, "sandbox_bg_pids.json")
	type row struct {
		PID  int `json:"pid"`
		Port int `json:"port,omitempty"`
	}
	rows := []row{}
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &rows)
	}
	for _, existing := range rows {
		if existing.PID == pid && existing.Port == port {
			return
		}
	}
	rows = append(rows, row{PID: pid, Port: port})
	if payload, err := json.Marshal(map[string]any{"pids": rows}); err == nil {
		_ = os.WriteFile(path, payload, 0o644)
	}
}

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
