package tools

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/shellenv"
)

// ExecCommand 执行命令（推荐 argv 数组，不走 shell）。
func ExecCommand(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult {
	raw := any(nil)
	if value, ok := args.Get("argv"); ok && !isFalsy(value) {
		raw = value
	} else if value, ok := args.Get("command"); ok && !isFalsy(value) {
		raw = value
	}
	if raw == nil {
		return ToolResult{OK: false, Output: "需要 argv（数组）或 command（字符串）"}
	}
	textCommand, isText := raw.(string)
	argv := []string{}
	originArgv := []string{}
	if isText {
		if operator := shellenv.FindShellOperator(textCommand); operator != "" {
			return ToolResult{OK: false, Output: shellenv.OperatorProblem(operator)}
		}
		split, err := shellenv.SplitCommandLine(textCommand, deps.Platform())
		if err != nil {
			split = nil
		}
		argv = split
		originArgv = append([]string{}, split...)
	} else if items, isList := raw.([]any); isList {
		for _, item := range items {
			argv = append(argv, pyStr(item))
		}
		originArgv = append([]string{}, argv...)
	}
	if len(argv) == 0 {
		return ToolResult{OK: false, Output: "argv 为空"}
	}

	plan, err := shellenv.PlanCommand(argv, deps.Platform(), deps.FS.IsFile)
	if err != nil {
		return ToolResult{OK: false, Output: err.Error()}
	}
	if plan.Problem != "" {
		return ToolResult{OK: false, Output: plan.Problem}
	}
	if mangled := shellenv.FirstMangledPath(plan.Argv); mangled != "" {
		return ToolResult{OK: false, Output: "命令里的路径 " + pytext.Repr(mangled) +
			" 看着是**被 shell 转义吃掉了反斜杠**（Windows 路径必须整体作为一个 argv 元素，" +
			"别让引号/反斜杠被二次解释）。请改用 argv 数组重发，例如：\n" +
			`  ["cmd","/c","C:\\Program Files\\Java\\jdk-21\\bin\\java.exe","-version"]` + "\n" +
			"或直接给可执行文件与参数分开的两项（路径带空格时**不要**在元素内部再包引号）。"}
	}
	argv = plan.Argv
	if ctx.Cancelled() {
		return ToolResult{OK: false, Output: "会话已取消，命令未执行（可 resume 或新建会话）"}
	}
	justification := argString(args, "justification")

	root := hostpath.Resolve(ctx.Project.Root)
	cwd := root
	if rawCwd := argString(args, "cwd"); rawCwd != "" {
		// 相对 cwd 一律按项目根解析（真实项目常见 backend/、server/ 子目录）
		cwd = hostpath.Resolve(hostpath.Concat(root, deps.ExpandUser(rawCwd)))
	}

	// Array form is already one token per argument. Re-splitting its Display()
	// would collapse PowerShell switches such as -NoProfile into filenames.
	command := any(argv)
	if _, isText := raw.(string); isText {
		display := plan.Argv[0]
		for _, arg := range plan.Argv[1:] {
			if strings.ContainsAny(arg, " \t\r\n") {
				display = display + " " + pytext.Quote(arg)
			} else {
				display = display + " " + arg
			}
		}
		command = display
	}
	analysis, analyzeErr := sandbox.AnalyzeCommandRoots(
		sandbox.AnalyzerDeps{Platform: deps.Platform}, command, ctx.Roots())
	if analyzeErr != nil {
		return ToolResult{OK: false, Output: "命令解析失败: " + analyzeErr.Error()}
	}
	analysis = sandbox.RebindResolvedArgv(analysis, argv)

	if !ctx.ContainsRoot(cwd) {
		return ToolResult{OK: false, Output: "cwd 越界（严格限定项目根内）: " + cwd +
			"——操作项目外路径请改用绝对路径参数（会自动提升审批级别）"}
	}
	if !deps.FS.IsDir(cwd) {
		return ToolResult{OK: false, Output: "cwd 目录不存在: " + cwd}
	}

	if _, placeholder := placeholderJustification(justification); placeholder {
		return ToolResult{OK: false, Output: justificationRefusal(justification, analysis.Display())}
	}

	approvalCfg := approvalConfig(ctx)
	if analysis.Tier >= 3 && ctx.Snapshot != nil && !hasEntries(ctx.Snapshot) {
		ctx.Snapshot.RecordExecPre(argv)
	}
	hasSnapshot := ctx.Snapshot != nil && hasEntries(ctx.Snapshot)
	decision := sandbox.DecideApproval(analysis, approvalCfg, ctx.ApprovedT1Keys(), hasSnapshot,
		ctx.ApprovedFamilyKeys())

	if decision.Action == "deny" {
		auditCommand(ctx, argv, analysis.Tier, "denied", nil)
		return ToolResult{OK: false, Output: "命令被策略拒绝: " + decision.Reason}
	}

	if decision.Action == "user" {
		request := ApprovalRequest{
			Kind: "command", Tier: analysis.Tier, Danger: analysis.Danger,
			Description:   justification + "（" + analysis.Reason + "）",
			Command:       analysis.Display(),
			OriginCommand: strings.Join(originArgv, " "),
			OriginArgv:    append([]string{}, originArgv...),
			ResolvedArgv:  append([]string{}, argv...),
		}
		if !ctx.RequestApproval(request) {
			auditCommand(ctx, argv, analysis.Tier, "user_no", nil)
			recordExecution(ctx, ExecutionRecord{
				Tool: "exec_command", OK: false, Sandboxed: false,
				ExecutionPlane: "approval-refused",
				Detail:         "用户拒绝执行: " + analysis.Display(),
				Argv:           append([]string(nil), argv...),
				Root:           ctx.Project.Root, Cwd: cwd,
			})
			return ToolResult{OK: false, Output: "用户拒绝执行: " + analysis.Display()}
		}
		if analysis.Tier == 1 {
			ctx.ApprovedT1["t1"] = true
			rememberFamily(ctx, analysis)
		}
		if analysis.Tier == 2 {
			ctx.ApprovedT1["t2"] = true
		}
	}

	// T3 is never auto-executed by product MCP. Record approval/snapshot
	// evidence and refuse before either host or sandbox execution.
	if analysis.Tier >= 3 && !ctx.sandboxExecutionOptional {
		if ctx.Snapshot != nil {
			ctx.Snapshot.RecordExecPre(argv)
		}
		auditCommand(ctx, argv, analysis.Tier, approvalLabelForDecision(decision), nil)
		return ToolResult{OK: false, ApprovalUsed: decision.Action == "user",
			Output: "T3 危险命令永不自动执行：必须由用户显式确认且提供受控执行边界: " +
				analysis.Display()}
	}

	if analysis.Tier >= 2 && ctx.Snapshot != nil {
		ctx.Snapshot.RecordExecPre(argv)
	}
	timeout := argInt(args, "timeout_s", 0)
	if timeout == 0 {
		timeout = configInt(ctx.Config, "agent", "command_timeout_s", 1500)
	}
	timeout = min(max(timeout, 1), 7200) // 1s ~ 2h
	mustSandbox := ctx.SandboxGateOpen && analysis.Tier < 3 && !isDockerCommand(analysis.Argv)
	if mustSandbox {
		if ctx.SandboxRunner == nil {
			auditCommand(ctx, argv, analysis.Tier, "denied", nil)
			return ToolResult{OK: false, ApprovalUsed: decision.Action == "user",
				Output: "命令未执行：沙箱闸门已开启但沙箱执行器不可用（拒绝回落宿主）: " +
					analysis.Display()}
		}
		sandboxArgv := argv
		if len(originArgv) > 0 {
			sandboxArgv = append([]string{}, originArgv...)
		}
		return execSandboxed(deps, ctx, sandboxArgv, cwd, analysis, decision, timeout,
			argString(args, "justification"), argBool(args, "background", false), argInt(args, "port", 0))
	}
	executionPlane := "host"
	if ctx.SandboxGateOpen && isDockerCommand(analysis.Argv) {
		executionPlane = "host-docker"
	}
	if analysis.Tier == 2 && argBool(args, "background", false) {
		// Gate closed, but a background deployment command still must not be
		// silently laundered through the host.
	}
	// Keep the receipt on this exact call. A successful script in another MCP
	// process or an earlier session must not be mistaken for this run.
	isDeployScript := ctx != nil && !ctx.RedactScriptEvidence &&
		ctx.Project.DeployMethod == "script" &&
		len(originArgv) == 2 && isProjectDeployScript(originArgv[1], ctx.Project.Root)
	recordScriptEvidence := func(result *RunResult) {
		if !isDeployScript {
			return
		}
		evidence := &ScriptEvidence{
			Path:       hostpath.Resolve(hostpath.Concat(ctx.Project.Root, originArgv[1])),
			RecordedAt: deps.Now(),
		}
		if result == nil {
			evidence.NotFound = true
		} else {
			evidence.Stdout = Tail(strings.TrimSpace(result.Output), 2000)
			evidence.ExitCode = result.Code
			// PowerShell non-terminating errors can keep exit code 0.
			if result.Code != 0 || shellenv.LooksLikePSError(result.Output) {
				evidence.NotFound = true
			}
		}
		if deps.UUID != nil {
			raw := deps.UUID()
			for len(raw) < 16 {
				raw += raw
			}
			evidence.Sequence, _ = strconv.ParseUint(raw[:16], 16, 64)
		}
		ctx.ScriptEvidence = evidence
	}

	env := map[string]string{}
	for key, value := range deps.Env() {
		env[key] = value
	}
	env["CI"] = "deployfix"
	env["DEBIAN_FRONTEND"] = "noninteractive"
	env["no_proxy"] = "localhost,127.0.0.1,0.0.0.0"
	env["NO_PROXY"] = "localhost,127.0.0.1,0.0.0.0"
	for key, value := range deps.Toolchain(ctx.Config) {
		env[key] = value
	}
	approvalLabel := approvalLabelForDecision(decision)
	approvalUsed := decision.Action == "user"

	// 后台启动（服务类长期进程）：立即返回 pid，输出写入会话日志，不阻塞诊断循环。
	if argBool(args, "background", false) {
		return backgroundStart(deps, ctx, args, argv, cwd, env, analysis, approvalLabel,
			approvalUsed, executionPlane)
	}

	audit := beginCommandAudit(ctx, argv, analysis.Tier, approvalLabel)
	live := startLiveRunLog(deps, ctx, argv, cwd)
	runner := deps.Runner
	if executionPlane == "host-docker" && ctx.DockerCommandRunner != nil {
		runner = ctx.DockerCommandRunner
	}
	result, runErr := runner(argv, cwd, env, timeout, func(line string) {
		if ctx.Events != nil {
			ctx.Events.EmitLogLine(line)
		}
		if live != nil {
			live.add(line)
		}
	})
	if live != nil {
		live.close()
	}
	if runErr != nil {
		if gate, closed := asGateClosed(runErr); closed {
			audit.discard()
			return ToolResult{OK: false, ApprovalUsed: approvalUsed,
				Output: "命令未执行（闸门未开：" + gate.Env + "=1）: " +
					analysis.Display()}
		}
		if isTimeout(runErr) {
			audit.finish("auto", exitCodeUnknown(), EndReasonTimeout)
			recordScriptEvidence(nil)
			return ToolResult{OK: false, ApprovalUsed: approvalUsed, Data: endReasonData(EndReasonTimeout),
				Output: "命令超时（" + strconv.Itoa(timeout) + "s）: " +
					analysis.Display()}
		}
		if cut, idle := asIdleCut(runErr); idle {
			audit.finish("auto", exitCodeUnknown(), EndReasonIdle)
			body := "命令连续 " + strconv.Itoa(cut.Seconds) + "s 没有任何输出，已终止（疑似自旋 / 挂死）: " +
				analysis.Display()
			body += "\n如果它确实是在干长活、只是不爱吭声：① 加 `background=true` 让它去后台跑（推荐）；" +
				"② 调大或关掉 agent.command_idle_timeout_s（0 = 关掉这个看门狗）；" +
				"③ 让它有输出（比如构建加 -v / --info）。"
			if partial := strings.TrimSpace(cut.Output); partial != "" {
				body += "\n终止前收到的输出：\n" + Tail(partial, outputLimit(ctx))
			}
			recordScriptEvidence(nil)
			return ToolResult{OK: false, ApprovalUsed: approvalUsed, Data: endReasonData(EndReasonIdle), Output: body}
		}
		if cut, cancelled := asCancelCut(runErr); cancelled {
			audit.finish("auto", exitCodeUnknown(), EndReasonCancelled)
			body := "命令被用户中止（停止按钮）: " + analysis.Display()
			body += "\n会话已经停下，这条命令连同它的子进程树一起被收掉了；要接着做请新建会话或 resume。"
			if partial := strings.TrimSpace(cut.Output); partial != "" {
				body += "\n中止前收到的输出：\n" + Tail(partial, outputLimit(ctx))
			}
			recordScriptEvidence(nil)
			return ToolResult{OK: false, ApprovalUsed: approvalUsed, Data: endReasonData(EndReasonCancelled), Output: body}
		}
		audit.finish("auto", exitCodeUnknown(), EndReasonStartFailed)
		recordScriptEvidence(nil)
		hint := ""
		if isExecutableNotFound(runErr) {
			hint = "\n排查提示：可执行文件 " + pytext.Repr(firstOf(argv)) +
				" 在本机不存在（Windows 没有常见的 POSIX 工具）。改用：① 内置 search 工具（项目内文本搜索）；" +
				"② 命令窗口里用 findstr / find（Windows）；③ 需要在容器里执行的命令用 " +
				"`docker exec <容器名> <命令>`（容器内是 Linux）；④ 解压 jar/zip（如从产物里取模板）：" +
				"`tar -xf <文件> <内部路径>`（Windows 自带 bsdtar，可直接解 zip）、" +
				"`python -m zipfile -e <文件> <目录>`、" +
				"或 `docker run --rm -v <宿主目录>:/out alpine unzip -o /in/<文件> -d /out`。" +
				"不要重复提交同一条不存在的命令。"
		}
		return ToolResult{OK: false, ApprovalUsed: approvalUsed, Data: endReasonData(EndReasonStartFailed),
			Output: "命令无法启动: " + runErr.Error() + hint}
	}

	exitCode := result.Code
	audit.finish(approvalLabel, &exitCode, "")
	logIndex := writeRunLog(deps, ctx, argv, result.Code, result.Output)
	body := Tail("[exit="+strconv.Itoa(result.Code)+"]\n"+result.Output, outputLimit(ctx))
	suspect := result.Code == 0 && shellenv.LooksLikePSError(result.Output)
	recordScriptEvidence(result)
	if suspect {
		body = Tail(body+"\n\n[!] 退出码是 0，但输出里有 PowerShell 报错字样"+
			"（非终止错误不会改退出码）——**不要**据此判定成功；"+
			"请检查上面报错，必要时在脚本里让它失败即 `exit 1`。", outputLimit(ctx))
	}
	if result.DrainCut {
		body = Tail(body+"\n\n[!] 输出可能没收到尾：有别的进程还攥着这条命令的输出管道"+
			"（`start`、`npm start &` 这类把程序甩到后台的写法常见）。命令**本身已经退出**，"+
			"退出码与上面已收到的输出都算数；只是别再等它的后续输出。", outputLimit(ctx))
	}
	data := pyjson.NewObjectFrom(
		pyjson.F("tier", analysis.Tier),
		pyjson.F("suspect_success", suspect),
		pyjson.F("log_index", logIndex),
	)
	data.Set("execution_plane", executionPlane)
	if executionPlane == "host-docker" {
		data.Set("sandboxed", false)
	}
	if result.Code != 0 {
		data.Set("exit_code", result.Code)
	}
	if executionPlane == "host-docker" && argInt(args, "port", 0) > 0 {
		if ctx.DockerServicePorts == nil {
			ctx.DockerServicePorts = map[int]bool{}
		}
		ctx.DockerServicePorts[argInt(args, "port", 0)] = true
	}
	ctx.ExecutionRecords = append(ctx.ExecutionRecords, ExecutionRecord{
		Tool: "exec_command", OK: result.Code == 0, Sandboxed: false,
		ExecutionPlane: executionPlane, ExitCode: &result.Code,
		Port: argInt(args, "port", 0),
		Argv: append([]string(nil), argv...), Root: ctx.Project.Root, Cwd: cwd})
	return ToolResult{OK: result.Code == 0, Output: body, ApprovalUsed: approvalUsed, Data: data}
}

// recordExecution appends one host-owned execution observation to the session
// evidence. A refusal is evidence too: it tells the operator the command was
// stopped by the approval gate rather than by the sandbox.
func recordExecution(ctx *ToolContext, record ExecutionRecord) {
	if ctx == nil {
		return
	}
	ctx.ExecutionRecords = append(ctx.ExecutionRecords, record)
}

func execSandboxed(deps Deps, ctx *ToolContext, argv []string, cwd string,
	analysis *sandbox.CommandAnalysis, decision sandbox.Decision, timeout int,
	justification string, background bool, declaredPort int) ToolResult {
	approvalUsed := decision.Action == "user"
	approvalLabel := approvalLabelForDecision(decision)
	audit := beginCommandAudit(ctx, argv, analysis.Tier, approvalLabel)
	bridgeTier := analysis.Tier
	if bridgeTier < 2 {
		bridgeTier = 2
	}
	sandboxed, err := ctx.SandboxRunner.RunSandbox(SandboxCommand{
		Argv: append([]string{}, argv...), Tier: bridgeTier,
		Dir: cwd, ProjectRoot: ctx.Project.Root, TimeoutSeconds: timeout,
		Background: background,
	}, func(line string) {
		if ctx.Events != nil {
			ctx.Events.EmitLogLine(line)
		}
	})
	if err != nil || !sandboxed.Sandboxed {
		audit.discard()
		detail := "沙箱未确认执行"
		if err != nil {
			detail = err.Error()
		}
		record := ExecutionRecord{Tool: "exec_command", OK: false,
			Sandboxed: false, ExecutionPlane: "sandbox-refused",
			Detail: detail, Argv: append([]string(nil), argv...),
			Root: ctx.Project.Root, Cwd: cwd}
		ctx.ExecutionRecords = append(ctx.ExecutionRecords, record)
		return ToolResult{OK: false, ApprovalUsed: approvalUsed,
			Output: "T" + strconv.Itoa(analysis.Tier) +
				" 命令未执行：沙箱执行失败（不回落宿主）: " +
				detail + ": " + analysis.Display()}
	}
	code := sandboxed.ExitCode
	if !ctx.RedactScriptEvidence && ctx.Project.DeployMethod == "script" &&
		len(argv) == 2 && isProjectDeployScript(argv[1], ctx.Project.Root) {
		// Sandbox execution returns its own result envelope; the independent
		// verifier still needs the same non-zero per-call sequence as the host
		// path so the receipt is durable and cannot be replayed from an older run.
		var sequence uint64
		if deps.UUID != nil {
			raw := deps.UUID()
			for len(raw) < 16 {
				raw += raw
			}
			sequence, _ = strconv.ParseUint(raw[:16], 16, 64)
		}
		ctx.ScriptEvidence = &ScriptEvidence{Path: hostpath.Resolve(hostpath.Concat(ctx.Project.Root, argv[1])),
			Stdout:   Tail(strings.TrimSpace(sandboxed.Stdout+"\n"+sandboxed.Stderr), 2000),
			ExitCode: code, NotFound: code != 0, RecordedAt: deps.Now(),
			Sequence: sequence}
	}
	audit.finish(approvalLabel, &code, "")
	logIndex := writeRunLog(deps, ctx, argv, code,
		strings.TrimSpace(sandboxed.Stdout+"\n"+sandboxed.Stderr))
	data := pyjson.NewObjectFrom(
		pyjson.F("tier", analysis.Tier),
		pyjson.F("log_index", logIndex),
		pyjson.F("sandboxed", true),
		pyjson.F("execution_plane", "sandbox"),
	)
	if code != 0 {
		data.Set("exit_code", code)
	}
	record := ExecutionRecord{
		Tool: "exec_command", OK: code == 0, Sandboxed: true,
		ExecutionPlane: "sandbox", ExitCode: &code,
		Argv: append([]string(nil), argv...), Root: ctx.Project.Root, Cwd: cwd}
	if background && sandboxed.PID > 0 {
		record.PID = sandboxed.PID
		record.Port = declaredPort
		if declaredPort > 0 {
			if ctx.SandboxServicePorts == nil {
				ctx.SandboxServicePorts = map[int]bool{}
			}
			ctx.SandboxServicePorts[declaredPort] = true
		}
		data.Set("pid", sandboxed.PID)
		data.Set("background", true)
		if declaredPort > 0 {
			data.Set("port", declaredPort)
		}
	}
	ctx.ExecutionRecords = append(ctx.ExecutionRecords, record)
	_ = justification
	prefix := "[exit=" + strconv.Itoa(code) + "] [sandboxed=true execution_plane=sandbox]"
	if background && sandboxed.PID > 0 {
		prefix += " [sandbox_pid=" + strconv.Itoa(sandboxed.PID) + " background=true]"
	}
	return ToolResult{OK: code == 0, ApprovalUsed: approvalUsed, Data: data,
		Output: prefix + "\n" +
			Tail(strings.TrimSpace(sandboxed.Stdout+"\n"+sandboxed.Stderr),
				outputLimit(ctx))}
}

func approvalLabelForDecision(decision sandbox.Decision) string {
	if decision.Action != sandbox.Auto {
		return "user_yes"
	}
	return "auto"
}

func executedScriptFallback(method string, ctx *ToolContext) bool {
	return method != "script" && ctx != nil &&
		ctx.Project.DeployMethod == "script" && ctx.RecheckDeployMethod == nil &&
		ctx.ScriptEvidence == nil && method == "unknown"
}

func isDockerCommand(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	base := filepath.Base(strings.ReplaceAll(strings.TrimSpace(argv[0]), "\\", "/"))
	switch strings.ToLower(base) {
	case "docker", "docker.exe", "docker-compose", "docker-compose.exe":
		return true
	default:
		return false
	}
}

func isProjectDeployScript(raw string, root string) bool {
	raw = strings.Trim(strings.TrimSpace(raw), `"'`)
	if raw == "" || strings.ContainsAny(raw, `*?[]`) ||
		!strings.EqualFold(filepath.Base(raw), "deploy.sh") {
		return false
	}
	path := raw
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	return filepath.Clean(filepath.Dir(path)) == filepath.Clean(root)
}

func backgroundStart(deps Deps, ctx *ToolContext, args *pyjson.Object, argv []string,
	cwd string, env map[string]string, analysis *sandbox.CommandAnalysis,
	approvalLabel string, approvalUsed bool, executionPlane string) ToolResult {
	auditCommand(ctx, argv, analysis.Tier, approvalLabel, nil)
	logDir := hostpath.Concat(ctx.SessionDir, "logs")
	_ = deps.FS.MkdirAll(logDir)
	head := "cmd"
	if len(argv) > 0 {
		head = hostpath.Name(argv[0])
		if head == "" {
			head = "cmd"
		}
	}
	tmpLog := hostpath.Concat(logDir, "bg-"+head+"-"+deps.UUID()+".tmp")
	launch := deps.BgLauncher
	if executionPlane == "host-docker" && ctx.DockerBackgroundLauncher != nil {
		launch = ctx.DockerBackgroundLauncher
	}
	pid, runErr := launch(argv, cwd, env, tmpLog)
	if runErr != nil {
		if gate, closed := asGateClosed(runErr); closed {
			return ToolResult{OK: false, ApprovalUsed: approvalUsed,
				Output: "命令未执行（闸门未开：" + gate.Env + "=1）: " +
					analysis.Display()}
		}
		return ToolResult{OK: false, ApprovalUsed: approvalUsed,
			Output: "后台启动失败: " + runErr.Error()}
	}
	logFile := hostpath.Concat(logDir, "bg-"+head+"-"+strconv.Itoa(pid)+"-"+
		strconv.FormatInt(deps.Now(), 10)+".log")
	if renameErr := deps.FS.Rename(tmpLog, logFile); renameErr != nil {
		logFile = tmpLog // 子进程 fd 指向旧 inode，改名失败也不断流
	}
	ctx.BgPids = append(ctx.BgPids, pid)
	if deps.Pids != nil {
		label := ""
		if len(argv) > 0 {
			label = hostpath.Name(argv[0])
		}
		deps.Pids.Record(pid, ctx.Project.Root, cwd, argv, ctx.SessionID, ctx.SessionDir,
			argInt(args, "port", 0), logFile, label)
	}
	if executionPlane == "host-docker" && argInt(args, "port", 0) > 0 {
		if ctx.DockerServicePorts == nil {
			ctx.DockerServicePorts = map[int]bool{}
		}
		ctx.DockerServicePorts[argInt(args, "port", 0)] = true
	}
	ctx.ExecutionRecords = append(ctx.ExecutionRecords, ExecutionRecord{
		Tool: "exec_command", OK: true, Sandboxed: false, ExecutionPlane: executionPlane,
		PID: pid, Port: argInt(args, "port", 0),
		Argv: append([]string(nil), argv...), Root: ctx.Project.Root, Cwd: cwd})
	notice := "已在后台启动 [pid=" + strconv.Itoa(pid) + "]：" + analysis.Display() +
		"\n输出写入 " + logFile + "；请稍候用端口探测/日志确认就绪。"
	return ToolResult{OK: true, Output: notice, ApprovalUsed: approvalUsed,
		Data: pyjson.NewObjectFrom(
			pyjson.F("tier", analysis.Tier),
			pyjson.F("pid", pid),
			pyjson.F("execution_plane", executionPlane),
			pyjson.F("sandboxed", false),
			pyjson.F("log_index", writeRunLog(deps, ctx, argv, 0, notice)),
		)}
}

// FsPatch 修改/创建/删除项目内文件（`old` 须全局唯一，否则拒；自动备份 + 审计）。
// isCmdScript 认 Windows 批处理（`.cmd` / `.bat`，大小写不敏感）。
func isCmdScript(path string) bool {
	lower := strings.ToLower(path)
	return strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat")
}

// isASCIIOnly 说这份内容是不是纯 ASCII（批处理在 cp936 控制台下只认这个）。
func isASCIIOnly(text string) bool {
	for index := 0; index < len(text); index++ {
		if text[index] >= 0x80 {
			return false
		}
	}
	return true
}

func FsPatch(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult {
	rawPath := argString(args, "path")
	path, ok := ResolveProjectPath(deps, ctx, rawPath)
	if !ok {
		return ToolResult{OK: false, Output: "路径越界: " + rawPath}
	}
	remove := argBool(args, "delete", false)
	old := argString(args, "old")
	newText := argString(args, "new")
	current := ""
	exists := deps.FS.Exists(path)
	if exists {
		text, err := deps.FS.ReadText(path)
		if err != nil {
			exists = false
		}
		current = text
	}
	var currentPtr *string
	if exists {
		currentPtr = &current
	}

	diff := ""
	actionLabel := ""
	finalContent := ""
	action := "modify"
	if remove {
		if currentPtr == nil {
			return ToolResult{OK: false, Output: "文件不存在，无法删除: " + rawPath}
		}
		diff = "- 删除文件 " + rawPath
		actionLabel = "删除"
		action = "delete"
	} else {
		if currentPtr != nil && old != "" && strings.Count(current, old) > 1 {
			return ToolResult{OK: false, Output: "old 在文件中出现 " + strconv.Itoa(strings.Count(current, old)) +
				" 次，须唯一匹配（防止误替换）: " + rawPath +
				"——请提供更长/更精确的上下文片段，或用 search 确认目标位置"}
		}
		if currentPtr != nil && !strings.Contains(current, old) {
			return ToolResult{OK: false, Output: "old 内容在文件中未找到（防止误替换）: " + rawPath}
		}
		if currentPtr == nil && old != "" {
			return ToolResult{OK: false, Output: "文件不存在但 old 非空: " + rawPath}
		}
		if currentPtr != nil {
			finalContent = strings.Replace(current, old, newText, 1)
		} else {
			finalContent = newText
			action = "create"
		}
		rel := hostpath.RelativeTo(path, ctx.Project.Root)
		before := []string{}
		if currentPtr != nil {
			before = pytext.SplitLinesKeepEnds(current)
		}
		diff = UnifiedDiff(before, pytext.SplitLinesKeepEnds(finalContent),
			"a/"+rel, "b/"+rel)
		actionLabel = "修改"
	}

	patchAnalysis := &sandbox.CommandAnalysis{
		Argv:   []string{"fs_patch", rawPath},
		Tier:   1,
		Danger: false,
		Reason: "T1 项目内文件修改",
	}
	approvalUsed := false
	decision := sandbox.DecideApproval(patchAnalysis, approvalConfig(ctx),
		ctx.ApprovedT1Keys(), false, nil)
	if decision.Action == "user" {
		request := ApprovalRequest{Kind: "patch", Tier: 1, Diff: diff,
			Description: actionLabel + " " + rawPath + "（" + strconv.Itoa(len([]rune(diff))) +
				" 字符 diff）"}
		if !ctx.RequestApproval(request) {
			return ToolResult{OK: false, Output: "用户拒绝 " + actionLabel + ": " + rawPath}
		}
		approvalUsed = true
	}
	if decision.Action == "deny" {
		return ToolResult{OK: false, Output: "patch 被拒绝: " + decision.Reason}
	}
	ctx.ApprovedT1["t1"] = true

	if ctx.Snapshot != nil {
		_, _ = ctx.Snapshot.BackupFile(path)
	}
	var applyErr error
	if remove {
		applyErr = deps.FS.Unlink(path)
	} else {
		if applyErr = deps.FS.MkdirAll(hostpath.Parent(path)); applyErr == nil {
			applyErr = deps.FS.WriteText(path, finalContent) // 替换片段内容，不是整文件！
		}
	}
	if applyErr != nil {
		return ToolResult{OK: false, ApprovalUsed: approvalUsed,
			Output: "审批后文件写入失败（未确认落盘）: " + rawPath + "\n" + applyErr.Error()}
	}
	if ctx.Store != nil && ctx.SessionID != "" {
		ctx.Store.AddPatch(ctx.SessionID, rawPath, true, diff)
	}
	written := 0
	if !remove {
		written = len([]byte(finalContent))
	}
	notice := ""
	if !remove && isCmdScript(path) && !isASCIIOnly(finalContent) {
		notice = "\n\n[!] 这个批处理里有非 ASCII 字符：Windows 的 cmd 在中文（cp936）控制台下会把它读坏 —— " +
			"2026-10-24 实测 `.deployfix\\run.cmd` 写了中文注释，脚本直接没跑起来。\n" +
			"建议：`.cmd`/`.bat` 只写 ASCII，中文说明放到旁边的 `.md`/`.txt`。"
	}
	return ToolResult{OK: true, Output: "已" + actionLabel + ": " + rawPath + "\n" + diff + notice,
		ApprovalUsed: approvalUsed,
		Data: pyjson.NewObjectFrom(
			pyjson.F("tier", 1),
			pyjson.F("path", rawPath),
			pyjson.F("action", action),
			pyjson.F("bytes", written),
			pyjson.F("applied", true),
		)}
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func approvalConfig(ctx *ToolContext) map[string]any {
	if ctx == nil || ctx.Config == nil {
		return map[string]any{}
	}
	return asTable(ctx.Config["approval"])
}

func asTable(value any) map[string]any {
	switch typed := value.(type) {
	case map[string]any:
		return typed
	case *pyjson.Object:
		if typed == nil {
			return map[string]any{}
		}
		out := map[string]any{}
		for _, field := range typed.Fields() {
			out[field.Key] = field.Value
		}
		return out
	}
	return map[string]any{}
}

func configInt(config map[string]any, section string, key string, fallback int) int {
	if config == nil {
		return fallback
	}
	table := asTable(config[section])
	item, ok := table[key]
	if !ok {
		return fallback
	}
	return asInt(item, fallback)
}

func outputLimit(ctx *ToolContext) int {
	if ctx != nil && ctx.ToolOutputChars > 0 {
		return ctx.ToolOutputChars
	}
	return MaxOutput
}

func hasEntries(snapshot Snapshot) bool {
	entries := snapshot.Entries()
	return len(entries) > 0
}

func rememberFamily(ctx *ToolContext, analysis *sandbox.CommandAnalysis) {
	if analysis.Family == "" || analysis.Tier > 1 || analysis.Danger {
		return
	}
	if ctx.ApprovedFamilies != nil {
		ctx.ApprovedFamilies[analysis.Family] = true
	}
}

// auditCommand 命令审计落库（审计失败不影响执行）。
func auditCommand(ctx *ToolContext, argv []string, tier int, approval string, exitCode *int) {
	if ctx == nil || ctx.Store == nil || ctx.SessionID == "" {
		return
	}
	ctx.Store.AddCommand(ctx.SessionID, argv, tier, approval, exitCode)
}

func exitCodeUnknown() *int {
	code := ExitCodeUnknown
	return &code
}

func endReasonData(reason string) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("exit_code", ExitCodeUnknown),
		pyjson.F("end_reason", reason),
	)
}

type commandAudit struct {
	ctx     *ToolContext
	store   CommandAudit
	id      int64
	argv    []string
	tier    int
	started bool
}

func beginCommandAudit(ctx *ToolContext, argv []string, tier int, approval string) *commandAudit {
	audit := &commandAudit{ctx: ctx, argv: argv, tier: tier}
	if ctx == nil || ctx.Store == nil || ctx.SessionID == "" {
		return audit
	}
	store, ok := ctx.Store.(CommandAudit)
	if !ok {
		return audit
	}
	id, err := store.StartCommand(ctx.SessionID, argv, tier, approval)
	if err != nil {
		return audit
	}
	audit.store = store
	audit.id = id
	audit.started = true
	return audit
}

func (a *commandAudit) finish(approval string, exitCode *int, endReason string) {
	if a == nil {
		return
	}
	if a.started {
		_ = a.store.FinishCommand(a.id, exitCode, endReason)
		return
	}
	auditCommand(a.ctx, a.argv, a.tier, approval, exitCode)
}

// discard 撤掉预落的那一行（命令根本没起来）。
func (a *commandAudit) discard() {
	if a == nil || !a.started {
		return
	}
	_ = a.store.DiscardCommand(a.id)
}

func writeRunLog(deps Deps, ctx *ToolContext, argv []string, code int, text string) int {
	if ctx == nil || ctx.IO == nil {
		return 0
	}
	out, _, err := ctx.IO.Write(deps, "run", argv, code, "", text)
	if err != nil {
		return 0
	}
	return IndexOf(out)
}

func isTimeout(err error) bool { return errors.Is(err, ErrRunTimeout) }

// asIdleCut 认空闲看门狗砍掉的那一次（`IdleCutError` 自带部分输出，见 tools.go）。
//
// 用 `errors.As` 而不是 `errors.Is`：`errors.Is` 只能回答「是不是它」，拿不到那段输出。
func asIdleCut(err error) (IdleCutError, bool) {
	var cut IdleCutError
	if errors.As(err, &cut) {
		return cut, true
	}
	return IdleCutError{}, false
}

// asCancelCut 认「被停止按钮砍掉」那一次（`CancelCutError` 自带部分输出，理由同 asIdleCut）。
func asCancelCut(err error) (CancelCutError, bool) {
	var cut CancelCutError
	if errors.As(err, &cut) {
		return cut, true
	}
	return CancelCutError{}, false
}

func isExecutableNotFound(err error) bool {
	var target ExecutableNotFoundError
	return errors.As(err, &target)
}

func isFalsy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case string:
		return typed == ""
	case bool:
		return !typed
	case []any:
		return len(typed) == 0
	case int:
		return typed == 0
	case float64:
		return typed == 0
	}
	return false
}

func asGateClosed(err error) (GateClosedError, bool) {
	var gate GateClosedError
	if errors.As(err, &gate) {
		return gate, true
	}
	return GateClosedError{}, false
}
