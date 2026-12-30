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

// 本文件是**执行类工具**：`exec_command`（唯一的写操作入口）与 `fs_patch`（项目内文件修改）。
//
// # 安全（用户明令：`prompt.md` §10 DoD「危险命令真值表与 Python 版一致」）
//
// 分级与审批走**已迁的 `internal/sandbox`**（`AnalyzeCommand` + `DecideApproval`），
// 参考实现怎么串就怎么串，**一个 T 级都没放宽**：
//
//	`sudo` / `su` 出现在 argv 里 → 策略直接 deny（提权步骤永不代跑）；
//	T3（危险）→ **永不自动放行**：无快照直接拒、有快照也要用户显式确认（`danger` 字面量）；
//	会话级"同类命令都允许"只对 T1 且非 danger 生效（`_remember_family` 的判据逐字照抄）。
//
// 还有两处**顺序**是判据（照参考实现，不许"顺手优化"）：
//
//   - `cwd` 越界检查在**审批之前** —— 否则用户先收到审批弹窗、批准后才被告知"越界"（误导性 UX）；
//   - T3 前置条件（无快照先建回滚基线）在 `decide_approval` 之前 —— 否则"首次动作即 T3"
//     会被永久拒绝（快照只能由 T1+ 写产生 → 鸡生蛋死锁）。

// ExecCommand 执行命令（推荐 argv 数组，不走 shell）。
func ExecCommand(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult {
	// 参考实现是 `args.get("argv") or args.get("command")` —— **空数组/空串都算"没给"**
	// （`[] or None` 走后者）。这一条是契约：`argv: []` 得到的是"需要 argv…"而不是"argv 为空"。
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
		// 命令串形式：本工具**不经过 shell**，所以含 `|&;<>()$` 这类元字符的命令串
		// 会被拒绝（因为"当字面参数执行"会静默失败），但把**可替代的写法**一起给出来。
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
		// 参考实现是 `[str(a) for a in raw]` —— **元素原样转字符串**（不加引号！）。
		for _, item := range items {
			argv = append(argv, pyStr(item))
		}
		originArgv = append([]string{}, argv...)
	}
	if len(argv) == 0 {
		return ToolResult{OK: false, Output: "argv 为空"}
	}

	// v0.56.47：命令形态归一化（Windows 真机踩坑：`cmd /c <整串>` 会被当字面参数执行）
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

	// ── cwd 严格限定在**会话的根集合**内（安全第一）：且必须在审批**之前**校验 ——
	// 否则用户会先收到审批弹窗、批准后才被告知"cwd 越界"（误导性 UX）。
	//
	// v0.56.60（第 2 条：前后端分离两仓）：根从**一个**变成**一个集合**（`ctx.Roots()`；
	// 单根时逐字等于老行为）。计算本身是纯词法的、不返回错误 ⇒ 放在 `AnalyzeCommand` 之前
	// **不改变错误优先级**（"命令解析失败"仍然先于"cwd 越界"报出来）。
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

	// v0.56.162（`CURRENT.md` 下一轮候选 ⑨）：`justification` 写成占位符 = 没写。
	//
	// 位置是判据：放在所有命令合法性检查（argv / 元字符 / 取消 / cwd）之后、审批之前 ——
	//   · 前面那些错该先说（"命令不合法"比"理由没写"更急）；
	//   · 这一道**不分 T 级**：事故里那条 `node -e "while(true){...}"` 是 T2，
	//     `approval.tier2=auto` 直接放行 —— 写「占位：不适用」就等于让人闭着眼睛点同意。
	if _, placeholder := placeholderJustification(justification); placeholder {
		return ToolResult{OK: false, Output: justificationRefusal(justification, analysis.Display())}
	}

	approvalCfg := approvalConfig(ctx)
	// T3 前置条件：无快照先建立回滚基线（git HEAD/状态摘要）——否则"首次动作即 T3"
	// （清理构建目录/重置坏提交）会被永久拒绝：快照只能由 T1+ 写产生 → 鸡生蛋死锁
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
			return ToolResult{OK: false, Output: "用户拒绝执行: " + analysis.Display()}
		}
		if analysis.Tier == 1 {
			ctx.ApprovedT1["t1"] = true
			rememberFamily(ctx, analysis) // v0.53.0：同类命令本会话不再逐个问
		}
		if analysis.Tier == 2 {
			// v0.56.104：`approval.tier2 = confirm-once` 的"同会话批过一次就自动"。
			// 以前 T2 在 `sandbox.DecideApproval` 里被写死成"永远问"，这一格也就没意义；
			// 现在那张下拉框真的生效了，就得有人把"批过了"记下来。
			ctx.ApprovedT1["t2"] = true
		}
	}

	// T3 needs an execution boundary that can contain its destructive effects.
	// Record the ordinary approval/snapshot evidence first, then refuse before
	// either host primitive. A nil sink is a disabled sandbox, not permission
	// to fall back to the host process.
	if analysis.Tier >= 3 && !ctx.sandboxExecutionOptional && ctx.SandboxRunner == nil {
		if ctx.Snapshot != nil {
			ctx.Snapshot.RecordExecPre(argv)
		}
		auditCommand(ctx, argv, analysis.Tier, approvalLabelForDecision(decision), nil)
		return ToolResult{OK: false, ApprovalUsed: decision.Action == "user",
			Output: "T3 危险命令未执行：没有可用的沙箱执行边界（宿主执行闸门关闭）: " +
				analysis.Display()}
	}

	if analysis.Tier >= 2 && ctx.Snapshot != nil {
		ctx.Snapshot.RecordExecPre(argv)
	}
	// Keep the receipt on this exact call. A successful script in another MCP
	// process or an earlier session must not be mistaken for this run.
	isDeployScript := ctx != nil && ctx.Project.DeployMethod == "script" &&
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

	timeout := argInt(args, "timeout_s", 0)
	if timeout == 0 {
		timeout = configInt(ctx.Config, "agent", "command_timeout_s", 1500)
	}
	timeout = min(max(timeout, 1), 7200) // 1s ~ 2h
	if analysis.Tier >= 3 && ctx.SandboxRunner != nil {
		approvalUsed := decision.Action == "user"
		audit := beginCommandAudit(ctx, argv, analysis.Tier,
			approvalLabelForDecision(decision))
		sandboxed, err := ctx.SandboxRunner.RunSandbox(SandboxCommand{
			Argv: append([]string{}, argv...), Tier: analysis.Tier,
			Dir: cwd, TimeoutSeconds: timeout,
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
			return ToolResult{OK: false, ApprovalUsed: approvalUsed,
				Output: "T3 危险命令未执行：沙箱执行失败（不回落宿主）: " +
					detail + ": " + analysis.Display()}
		}
		code := sandboxed.ExitCode
		audit.finish(approvalLabelForDecision(decision), &code, "")
		logIndex := writeRunLog(deps, ctx, argv, code,
			strings.TrimSpace(sandboxed.Stdout+"\n"+sandboxed.Stderr))
		data := pyjson.NewObjectFrom(
			pyjson.F("tier", analysis.Tier),
			pyjson.F("log_index", logIndex),
		)
		if code != 0 {
			data.Set("exit_code", code)
		}
		return ToolResult{OK: code == 0, ApprovalUsed: approvalUsed, Data: data,
			Output: "[exit=" + strconv.Itoa(code) + "]\n" +
				Tail(strings.TrimSpace(sandboxed.Stdout+"\n"+sandboxed.Stderr),
					outputLimit(ctx))}
	}

	// 关键：本机服务探测（curl localhost）绝不能走代理环境变量——注入 NO_PROXY
	env := map[string]string{}
	for key, value := range deps.Env() {
		env[key] = value
	}
	env["CI"] = "deployfix"
	env["DEBIAN_FRONTEND"] = "noninteractive"
	env["no_proxy"] = "localhost,127.0.0.1,0.0.0.0"
	env["NO_PROXY"] = "localhost,127.0.0.1,0.0.0.0"
	// v0.12.0：注入工具链 PATH（用户级安装 + shim 目录），让 `mvn` 等命令在任何环境下可用
	for key, value := range deps.Toolchain(ctx.Config) {
		env[key] = value
	}
	approvalLabel := approvalLabelForDecision(decision)
	// v0.56.110（架构审查 P1-⑥）：`ApprovalUsed` 从"声明了没人写"变成真值。
	// 走到这里还能继续 ⇒ `decision.Action == "user"` 那一次**已经被用户批准**
	// （拒绝在上面就 return 了；策略拒绝更是更早的一条 return）。它记的是
	// "这次工具调用消耗了一次人工审批"，不是"跑成功了"。
	approvalUsed := decision.Action == "user"

	// 后台启动（服务类长期进程）：立即返回 pid，输出写入会话日志，不阻塞诊断循环。
	if argBool(args, "background", false) {
		return backgroundStart(deps, ctx, args, argv, cwd, env, analysis, approvalLabel,
			approvalUsed)
	}

	// v0.56.58（P2 的 RC3）：**边跑边落盘** —— 命令还在跑的时候点「详情」就能看到输出，
	// 而不是 404 或那句「这类工具不落盘完整输出」。收尾仍然走下面的 `writeRunLog`
	// （按既有口径重写 .out / .err）⇒ 收尾后的字节与以前逐字节相同，前端与验收不受影响。
	//
	// v0.56.164（`CURRENT.md` 下一轮候选 ⑪）：**开跑那一刻**先在 `commands` 里落一行
	// （`exit_code` 为 NULL ⇒ "还在跑"）。以前审计只在**结束时**落库 ⇒ 一条卡住/零输出的
	// 命令在库里根本不存在，用户翻会话看不出它正在跑什么。
	audit := beginCommandAudit(ctx, argv, analysis.Tier, approvalLabel)
	live := startLiveRunLog(deps, ctx, argv, cwd)
	result, runErr := deps.Runner(argv, cwd, env, timeout, func(line string) {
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
			// **不返回**参考实现里"执行了但失败"那个形状（§10.4 第 55 条）：
			// 闸门关着时机器上**真的一个进程都没起**，措辞必须如实。
			// 刚预落的那行审计也要撤掉：留一条 NULL 会被读成"还在跑"
			// （`deployed/lifecycle.go` 就是拿 `exit_code IS NULL` 判"会话结束时仍在跑"）。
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
		// v0.56.161：连续零输出（疑似自旋 / 挂死）—— 与「超时」说法不同，给出路也不同。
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
		// v0.56.163：用户按了停止 —— 会话已经停下，这条命令连树一起被收掉了。
		//
		// 说法必须与「超时」「空闲」分开：那两种是"参数 / 用法该改"，这一种是"人叫停了"，
		// 让模型去调 timeout_s 或加 background 只会把它引到错的方向。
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
		// 真机实测：Windows 上没有 `grep`，原样回一句英文对模型毫无信息量。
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
	// 假绿检测：PowerShell 的**非终止错误**不会让退出码非 0 —— "退出码 0"不能单独当成功证据。
	suspect := result.Code == 0 && shellenv.LooksLikePSError(result.Output)
	recordScriptEvidence(result)
	if suspect {
		body = Tail(body+"\n\n[!] 退出码是 0，但输出里有 PowerShell 报错字样"+
			"（非终止错误不会改退出码）——**不要**据此判定成功；"+
			"请检查上面报错，必要时在脚本里让它失败即 `exit 1`。", outputLimit(ctx))
	}
	// 收尾没等到 EOF（有后台进程攥着管道）：这不是失败，但**必须说出来** —— 否则用户会
	// 把「尾巴没收到」读成「命令没跑成功」，正是 2026-10-24 那次把 `cmd /c start …` 报成
	// 「命令无法启动」的同族错误（go-lessons #319）。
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
	// v0.56.174：**非零**退出码随结果带出去，前端与远端事件才有码可说。
	// 0 不带：`ok` 已经说了「成功」，给每条成功命令都加一个恒为 0 的键只会撑大旧事件负载
	// （agent / tools 金标里 exec 成功用例最多，逐字节仍是原样）。
	if result.Code != 0 {
		data.Set("exit_code", result.Code)
	}
	return ToolResult{OK: result.Code == 0, Output: body, ApprovalUsed: approvalUsed, Data: data}
}

func approvalLabelForDecision(decision sandbox.Decision) string {
	if decision.Action != sandbox.Auto {
		return "user_yes"
	}
	return "auto"
}

// VerifyProbe uses the script-only strategy when the call belongs to a script
// project and there is no positive success receipt. Once an exact deploy.sh
// succeeds, ExecCommand stores receipt evidence and the same probe continues
// through ExecutedScript. This keeps an empty or failed script from becoming
// an empty command verification.
func executedScriptFallback(method string, ctx *ToolContext) bool {
	return method != "script" && ctx != nil &&
		ctx.Project.DeployMethod == "script" && ctx.RecheckDeployMethod == nil &&
		ctx.ScriptEvidence == nil && method == "unknown"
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

// backgroundStart 复刻 `exec_command(background=true)` 那一支。
func backgroundStart(deps Deps, ctx *ToolContext, args *pyjson.Object, argv []string,
	cwd string, env map[string]string, analysis *sandbox.CommandAnalysis,
	approvalLabel string, approvalUsed bool) ToolResult {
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
	// 先以 uuid 临时名创建（pid 在 Popen 后才知道），成功后改名为
	// bg-<name>-<pid>-<ts>.log（v0.8.17：同秒同命令原同名覆盖；pid 进文件名后 gc 可从日志反推）
	tmpLog := hostpath.Concat(logDir, "bg-"+head+"-"+deps.UUID()+".tmp")
	pid, runErr := deps.BgLauncher(argv, cwd, env, tmpLog)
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
	// 把"哪个项目名下跑着哪个进程"登记到 ~/.deployfix/procs.json（登记失败绝不影响部署）。
	if deps.Pids != nil {
		label := ""
		if len(argv) > 0 {
			label = hostpath.Name(argv[0])
		}
		deps.Pids.Record(pid, ctx.Project.Root, cwd, argv, ctx.SessionID, ctx.SessionDir,
			argInt(args, "port", 0), logFile, label)
	}
	notice := "已在后台启动 [pid=" + strconv.Itoa(pid) + "]：" + analysis.Display() +
		"\n输出写入 " + logFile + "；请稍候用端口探测/日志确认就绪。"
	return ToolResult{OK: true, Output: notice, ApprovalUsed: approvalUsed,
		Data: pyjson.NewObjectFrom(
			pyjson.F("tier", analysis.Tier),
			pyjson.F("pid", pid),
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
	// action 是**给模型和前端看的结构化回执**（v0.56.108，P2-⑬）：
	// `actionLabel` 是中文动词（进 Output，金标逐字节冻结），`action` 是稳定标识
	// （create/modify/delete，进 Data）。两者不共用，因为改中文动词会动金标。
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

	// patch/delete 视为项目内写操作 → 走 T1 策略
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
		// v0.56.110（架构审查 P1-⑥）：这一次改动真的消耗了一次人工审批。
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
	// 2026-10-24 六仓库实测（Java/Spring 那次）：agent 自己写的 `.deployfix\run.cmd` 里带了中文注释，
	// 批处理在 cp936 控制台下把注释也按字节解码 ⇒ 脚本直接跑坏，改成纯 ASCII 才起来。
	// 这里不改写用户/模型的内容（那是它的自由），只在**写完时**把代价说出来。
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
			// v0.56.108（P2-⑬）：结构化回执。改前只有 `tier:1` ⇒ 模型拿不到
			// "到底改了哪个文件 / 改成了多少字节 / 是新建还是修改还是删除"，
			// 只能从 Output 的中文散文里回推。这三个字段是稳定的机器可读面。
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

// asTable 把"表"折成 `map[string]any`：`map[string]any`（生产：config.py 的 dict）与
// `*pyjson.Object`（金标重放：cases.json 解出来的保序对象）两种容器都认。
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

// rememberFamily 记住"这类命令本会话都允许"（**仅 T1 且非危险**；T2/T3 永不记忆）。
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

// exitCodeUnknown 把「结束了但没拿到退出码」折成 ExitCodeUnknown（-1）写进账本。
//
// 不能写 NULL：那在 `deployed/lifecycle.go` 里的意思是"会话结束时还在跑"，
// 已经死掉的命令会被当成常驻服务（详见 ExitCodeUnknown 的注释）。
func exitCodeUnknown() *int {
	code := ExitCodeUnknown
	return &code
}

// endReasonData 给「结束了但没拿到退出码」那四条路带一份**结构化**结局。
//
// 为什么放进 `ToolResult.Data`：`tool_call` 事件只从结果里抄事实（前端不许猜死因，
// v0.56.173 的边界）。键只有两个 —— `exit_code`（恒 `ExitCodeUnknown`，与账本
// `commands.exit_code` 同义）与 `end_reason`（取值见 `EndReason*`，中文留给渲染层）。
func endReasonData(reason string) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("exit_code", ExitCodeUnknown),
		pyjson.F("end_reason", reason),
	)
}

// commandAudit 是「命令还没跑完就在库里看得见」那只手（v0.56.164，候选 ⑪）。
//
// 两种形态都从这里出：
//   - 库实现了 `CommandAudit` ⇒ 开跑前落一行（NULL = 还在跑），结束回填真退出码；
//   - 没实现（金标假件 / 老实现）⇒ `started == false`，收尾走老路 `auditCommand`，
//     一个字节都不变。
type commandAudit struct {
	ctx     *ToolContext
	store   CommandAudit
	id      int64
	argv    []string
	tier    int
	started bool
}

// beginCommandAudit 在 `deps.Runner(...)` **之前**落那一行。
//
// 三条"闭嘴"的口径：没有 ctx / 没有 store / 没有 sessionID（跟 `auditCommand` 同一条判据）、
// store 没实现 `CommandAudit`、或者落库本身失败 —— **审计永远不许挡住命令**。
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

// finish 收尾：走预落那一行就回填退出码，否则按老口径在结束时补一条。
//
// `approval` 只在老路上用得上 —— 预落那一行在 start 时就把 approval 写进去了。
// finish 给命令收尾。`endReason` 只在「结束了但没拿到退出码」时非空（取值见 `EndReason*`）；
// 老路（装配没实现 `CommandAudit`）没有地方存它 —— `AddCommand` 只有退出码，所以那一路忽略。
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

// writeRunLog 把这次工具调用的**完整输出**落盘，返回它的编号（前端「详情」按编号取回全文）。
//
// 落盘失败绝不影响命令本身（返回 0 = 没有可取的输出）。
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

// isFalsy 复刻 Python 的"假值"判据（`args.get("argv") or args.get("command")` 里的 `or`）。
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
