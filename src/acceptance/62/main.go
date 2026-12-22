// 命令：62 —— 第十二批 T 轨（**web 会话装配**：`NewLiveSession` / `RunSession` / 本地审批器）
// 的真机验收。
//
// 这一轨补的是"用户敲 `deployfix diagnose/up/ask/resume` 之后那条路"里**最后一层装配**：
//
//	internal/web/localsession.go   本地（CLI / 远程宿主）会话：LocalPolicy + TerminalPolicy
//	                               + LocalSessionOptions + SpawnLocalSession / NewLocalSession
//	internal/web/live.go           RunToCompletion / Report / SessionDir / SetLocalPolicy
//	internal/web/run.go            审批与预算的出口按会话定（本地策略 vs Web 审批桥）
//	internal/web/web.go            `System.RunnerOptions`（把 Build 那份子装配留一份给本地会话）
//
// 金标能冻住"判据"（`internal/ui` 的审批问答逐字都在），但**冻不住装配**：
// 本地会话的四个必填格到底接没接上、装配期有没有真碰机器、**审批到底走的是本地策略还是
// Web 审批桥**、`--yes` 会不会自动放行 T3、`Report()` 到底拿不拿得到 `agent.Report` ——
// 那部分只能在真机上验。
//
// 必须在**仓库根**跑（下面用到的路径都是相对的：`internal/web/…`）。两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/round_batch12/T/build_62.sh
//	powershell -NoProfile -ExecutionPolicy Bypass -File D:\.new_project\_scratch\round_batch12\T\accept_62.ps1
//
// 通过判据：最后一行 `ACCEPT_RESULT=PASS` 且退出码 0。
//
// # 纪律（§10.4 第 55 条 + D52）
//
//   - **零真出网、零真子进程**：② 那一组跑一次**完整会话**，但 LLM 换成假件
//     （`agent.SystemOptions.Chat` / `Verdict`），闸门全关；
//   - **真写盘只发生在 `os.MkdirTemp` 出来的临时目录里**（临时 home + 临时项目）——
//     **绝不碰用户的真数据目录**（D52 ⑤：`DEPLOYFIX_HOME` 之类的真目录一个字节都不写）；
//   - ③ 那一组是**真 LLM**，但**两道闸门都要显式置位**（`DEPLOYFIX_ACCEPT_ALLOW_LLM=1`
//     **且** `DEPLOYFIX_LLM_ALLOW_NETWORK=1`），默认关着 → `WARN` + PASS；
//   - 密钥永不落盘、永不打印：只报"有没有 key"这种非敏感事实（与 `acceptance/llm` 同一口径）。
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"time"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/ui"
	"deployfix/src/internal/web"
)

var failures []string
var checks int
var warns int

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

func warn(name string, detail string) {
	warns++
	fmt.Printf("WARN  %s —— %s\n", name, detail)
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	fmt.Printf("平台：%s/%s  仓库根：%s\n", runtime.GOOS, runtime.GOARCH, root)
	fmt.Println("被测：internal/web 的本地（CLI）会话装配 —— LocalPolicy / TerminalPolicy / " +
		"NewLocalSession / RunToCompletion / Report")

	checkAssembly()
	checkPolicyAndSideEffects()
	checkRealLLM()
	checkHygiene(root)

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d（WARN %d 条）\n", checks, warns)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	os.Exit(1)
}

// ── ① 生产装配 ──────────────────────────────────────────────────────────────

func checkAssembly() {
	fmt.Println("\n── ① 生产装配 ──")

	// ①.1 包自报数 == 清单条数 == 4（"加了必填格忘了改那个数"当场红）。
	points := web.LocalSessionInjectionPoints()
	check(fmt.Sprintf("①.1 本地会话注入点：清单 %d 条 == 包自报 %d 个 == 4（写死的锚）",
		len(points), web.LocalSessionInjectionPointCount),
		len(points) == web.LocalSessionInjectionPointCount &&
			web.LocalSessionInjectionPointCount == 4,
		"实际清单 "+itoa(len(points))+"、自报 "+itoa(web.LocalSessionInjectionPointCount))

	// ①.2 逐项非 nil（**直接判字段**，不许 any 中转 —— 装箱后 `== nil` 恒假）。
	//     这里的"非 nil"用的是**本层自己的 Missing 判据**（就是 `Require()` 用的那一条）。
	full := assemblyOptions("")
	missing := []string{}
	for _, point := range points {
		if point.Missing(full) {
			missing = append(missing, point.Name)
		}
	}
	check("①.2 完整装配下逐项判据都为「已接上」", len(missing) == 0,
		"缺："+strings.Join(missing, "、"))

	// ①.3 逐项 drop → `Require()` 必须 panic 且**点名那一个**。
	unnamed := []string{}
	for _, point := range points {
		opts := assemblyOptions("")
		point.Drop(&opts)
		name, recovered := requirePanic(opts)
		if recovered == "" || !strings.Contains(recovered, point.Name) {
			unnamed = append(unnamed, point.Name+"→"+name)
		}
	}
	check("①.3 逐项 drop ⇒ panic 且点名（反证入口本身是真的）", len(unnamed) == 0,
		strings.Join(unnamed, "、"))

	// ①.4 结构即规格：清单里的名字必须**逐字**是 `LocalSessionOptions`（或其嵌套 `Policy`）的字段名。
	typ := reflect.TypeOf(web.LocalSessionOptions{})
	bad := []string{}
	for _, point := range points {
		parts := strings.Split(point.Name, ".")
		if len(parts) == 1 {
			if _, ok := typ.FieldByName(parts[0]); !ok {
				bad = append(bad, point.Name)
			}
			continue
		}
		if len(parts) != 2 {
			bad = append(bad, point.Name)
			continue
		}
		outer, ok := typ.FieldByName(parts[0])
		if !ok {
			bad = append(bad, point.Name)
			continue
		}
		if _, ok := outer.Type.FieldByName(parts[1]); !ok {
			bad = append(bad, point.Name)
		}
	}
	check("①.4 注入点名字逐字等于结构体字段名（名字级漂移当场红）", len(bad) == 0,
		strings.Join(bad, "、"))

	// ①.5 装配自检（与单测同一份清单）。
	check("①.5 web.LocalSessionSmoke()", web.LocalSessionSmoke() == nil, "见上")

	// ①.6 **本轨不新增任何一道闸门 / 一个 web 注入点**：
	//     `internal/web` 的 `InjectionPointCount`（`SystemOptions` 那一档）仍是 19，
	//     `internal/ui` 的注入面仍是 5（本轨只**调用**它，不往里加东西）。
	check(fmt.Sprintf("①.6 internal/web 的 SystemOptions 注入点仍是 %d（本轨不新增）",
		web.InjectionPointCount), web.InjectionPointCount == 19,
		"实际 "+itoa(web.InjectionPointCount))
	check(fmt.Sprintf("①.7 internal/ui 注入点仍是 %d（本轨只适配、不改判据层）",
		ui.InjectionPointCount), ui.InjectionPointCount == 5,
		"实际 "+itoa(ui.InjectionPointCount))

	// ①.8 `Build` 真的把那份 Runner 装配留在了 `System` 上（本地会话靠它复用同一份装配）。
	home := tempDir("df62-assembly-")
	system := buildSystem(home, nil)
	check("①.8 System.RunnerOptions 被留了一份（Home/Config/AgentDepsFor 都在）",
		system.RunnerOptions.Home == home && system.RunnerOptions.Config != nil &&
			system.RunnerOptions.AgentDepsFor != nil && system.RunnerOptions.CollectEnv != nil &&
			system.RunnerOptions.WriteFile != nil,
		"RunnerOptions 半空 = 本地会话拿不到同一份装配")
	check("①.9 Web 装配的 BackfillEnabled 为真（参考实现里只有 web/app.py::_run 做回填）",
		system.RunnerOptions.BackfillEnabled, "实际 false")
	check("①.10 本地会话的 Backfill 默认是 false（CLI 的 _run_diagnose 不做回填）",
		!web.LocalSessionOptions{}.Backfill, "零值应当是 false")
}

// ── ② 闸门 / 零副作用 / 本地策略 ─────────────────────────────────────────────

func checkPolicyAndSideEffects() {
	fmt.Println("\n── ② 闸门 · 零副作用 · 本地策略（真跑一次会话，假 LLM）──")

	// ②.1 装配期**一个真原语都不碰**（落痕哨兵恒 0）。
	agent.ResetSentinels()
	selfcheck.ResetSentinels()
	envfingerprint.ResetExternalCalls()
	home := tempDir("df62-session-")
	project := tempProject()
	opts := assemblyOptions(home)
	opts.Location = project
	opts.SessionID = "s62aaaaaaa1"
	if err := os.MkdirAll(web.LocalSessionDirOf(home, opts.SessionID), 0o755); err != nil {
		check("②.1 装配期零副作用", false, "建临时会话目录失败："+err.Error())
	} else {
		session, err := web.NewLocalSession(opts)
		ok := err == nil && session != nil
		ok = ok && agent.ExternalCalls() == 0 && agent.NetworkCalls() == 0 && agent.WriteCalls() == 0
		ok = ok && selfcheck.ExternalCalls() == 0 && selfcheck.NetworkCalls() == 0 &&
			selfcheck.WriteCalls() == 0
		ok = ok && envfingerprint.ExternalCalls() == 0
		check("②.1 装配期零副作用（真出网/真子进程/真写盘哨兵全 0）", ok,
			fmt.Sprintf("err=%v agent=%d/%d/%d selfcheck=%d/%d/%d env=%d", err,
				agent.ExternalCalls(), agent.NetworkCalls(), agent.WriteCalls(),
				selfcheck.ExternalCalls(), selfcheck.NetworkCalls(), selfcheck.WriteCalls(),
				envfingerprint.ExternalCalls()))
	}

	// ②.2 **真跑一次本地会话**（闸门全关 + 假 LLM）：
	//     审批必须走**本地策略**（Web 审批桥那张卡片一次都不许出现）、事件必须交给 OnEvent、
	//     终局必须拿到 `agent.Report`。
	runLocalSession()

	// ②.3 `--yes` 那一档对 T3 **一律拒绝**并留痕；非危险照常放行。
	printer := &recordingPrinter{}
	console := ui.MakeConsole(ui.System(ui.SystemOptions{Stdout: os.Stdout}), printer)
	auto := web.TerminalPolicy(web.TerminalPolicyOptions{Console: console, Auto: true})
	dangerRefused := !auto.Approve(tools.ApprovalRequest{Kind: "command", Tier: 3,
		Danger: true, Command: "rm -rf /var/lib/docker"})
	safeAllowed := auto.Approve(tools.ApprovalRequest{Kind: "command", Tier: 1,
		Command: "cat README.md"})
	check("②.3 --yes 对 T3 一律拒绝（D10 的二道闸）", dangerRefused,
		"`--yes` 竟然放行了危险操作")
	check("②.4 --yes 拒绝 T3 时**明示**（那句原话在终端上）",
		strings.Contains(printer.lines(), "--yes 不自动放行危险操作（T3）"),
		"输出："+printer.lines())
	check("②.5 --yes 对非危险审批照常放行（否则 --yes 就没用了）", safeAllowed, "被拒了")

	// ②.6 交互档：问答通道关着（EOF / 管道）⇒ **按拒绝处理**（不挂死、不裸崩）。
	eofPrinter := &recordingPrinter{eof: true}
	eofPolicy := web.TerminalPolicy(web.TerminalPolicyOptions{
		Console: ui.MakeConsole(ui.System(ui.SystemOptions{Stdout: os.Stdout}), eofPrinter),
		Ask: func(prompt string, choices []string, def string) (string, error) {
			return eofPrinter.Input(prompt)
		},
	})
	eofRefused := !eofPolicy.Approve(tools.ApprovalRequest{Kind: "command", Tier: 2,
		Command: "systemctl stop nginx"})
	check("②.6 交互档 EOF ⇒ 按拒绝处理（且打那句原话）",
		eofRefused && strings.Contains(eofPrinter.lines(), "输入流已关闭，按拒绝处理"),
		"输出："+eofPrinter.lines())

	// ②.7 零值策略 fail-closed + 留痕（"缺审批器"绝不许等于"全放行"）。
	notices := []string{}
	zero := web.LocalPolicy{Notice: func(text string) { notices = append(notices, text) }}
	zeroRefused := !zero.Approve(tools.ApprovalRequest{Kind: "command", Tier: 1, Command: "ls"})
	check("②.7 零值 LocalPolicy 拒绝一切且留痕（fail-closed）",
		zeroRefused && len(notices) > 0 && strings.Contains(notices[0], "按**拒绝**处理"),
		fmt.Sprintf("refused=%v notices=%v", zeroRefused, notices))

	// ②.8 审批器回 error = **拒绝**（"没做成"不许折成"放行"）。
	broken := web.LocalPolicy{
		Approver: func(tools.ApprovalRequest) (bool, error) { return true, os.ErrPermission },
		Budget:   func(*pyjson.Object) (string, error) { return "continue", nil },
		Notice:   func(string) {},
	}
	check("②.8 审批器出错 ⇒ 拒绝（绝不静默放行）",
		!broken.Approve(tools.ApprovalRequest{Kind: "command", Tier: 1, Command: "ls"}),
		"出错了还放行")

	// ②.9 预算那一半**有意不同**：出错 / 非法取值 ⇒ continue（软闸门，参考实现默认值是它）。
	loose := web.LocalPolicy{
		Approver: func(tools.ApprovalRequest) (bool, error) { return false, nil },
		Budget:   func(*pyjson.Object) (string, error) { return "nonsense", nil },
		Notice:   func(string) {},
	}
	check("②.9 预算非法取值 ⇒ continue（与审批那一档有意不同）",
		loose.BudgetChoice(pyjson.NewObject()) == "continue",
		"实际 "+loose.BudgetChoice(pyjson.NewObject()))

	// ②.10 会话目录**只有一份语义**：三处现算必须逐字节相等。
	id := "s62bbbbbbb2"
	session := web.NewLiveSession(id, project, "", pyjson.NewObject(), nil,
		map[string]any{"approval": map[string]any{"timeout_s": 1.0, "heartbeat_s": 0.1}})
	session.Home = home
	dirs := []string{session.SessionDir(), agent.SessionDirOf(home, id),
		web.NewWorkers(home).SessionDir(id), web.LocalSessionDirOf(home, id)}
	same := true
	for _, item := range dirs {
		if item != dirs[0] {
			same = false
		}
	}
	check("②.10 会话目录三处同形（LiveSession / agent / Workers / LocalSessionDirOf）", same,
		strings.Join(dirs, " | "))
}

// runLocalSession 真跑一次本地会话（假 LLM、闸门全关），把"审批走本地策略"这件事
// 从**装配**一路验到**主循环**。
func runLocalSession() {
	home := tempDir("df62-run-")
	project := tempProject()
	id := "s62ccccccc3"
	sessionDir := web.LocalSessionDirOf(home, id)
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		check("②.11 真跑一次本地会话", false, "建临时会话目录失败："+err.Error())
		return
	}

	approved := []tools.ApprovalRequest{}
	policy := web.LocalPolicy{
		Approver: func(request tools.ApprovalRequest) (bool, error) {
			approved = append(approved, request)
			return false, nil // 一律拒绝：这样下一轮一定会走到 mark_stuck 终局
		},
		Budget: func(*pyjson.Object) (string, error) { return "continue", nil },
		Notice: func(string) {},
	}
	seen := []string{}
	onEvent := func(kind string, payload *pyjson.Object) { seen = append(seen, kind) }

	opts := assemblyOptions(home)
	opts.Location = project
	opts.SessionID = id
	opts.Mission = ""
	opts.Policy = policy
	opts.OnEvent = onEvent
	chatCalls := 0
	// ⚠ 这一格**只开 agent 自己的两道产品闸门**（LLM 出网 / 写会话目录），而且**只在这一层**：
	//   · LLM 已换成假件（`Chat` / `Verdict`）⇒ **真出网一次都没有**，由 `agent.NetworkCalls()==0` 佐证
	//     （那个哨兵只在 `llmChat` 那条生产原语里 +1）；
	//   · 写盘只落在 `os.MkdirTemp` 出来的临时会话目录里（`WriteCalls()>0` 正是"真的跑过"的旁证）；
	//   · 子进程闸门**没开**（`ExternalCalls()` 恒 0）。
	// 其余装配面（Build 的子装配）仍然用**全关**的 `closedGate`。
	opts.System.AgentDepsFor = func(session *web.LiveSession, dir string) agent.Deps {
		return agent.System(agent.SystemOptions{
			GateEnv:    agentRunGate,
			Config:     session.AppConfig,
			SessionDir: dir,
			Events:     session.Bus,
			CtxEvents:  session.Bus,
			SessionDB:  filepath.Join(home, "sessions.db"),
			Chat:       fakeChatSeq(&chatCalls),
			Verdict:    fakeVerdict,
		})
	}

	agent.ResetSentinels()
	session, err := web.NewLocalSession(opts)
	if err != nil {
		check("②.11 真跑一次本地会话", false, "NewLocalSession 失败："+err.Error())
		return
	}
	result := session.RunToCompletion()
	state := ""
	if value, present := result.Get("state"); present {
		state, _ = value.(string)
	}
	realNetwork, realWrites := agent.NetworkCalls(), agent.WriteCalls()

	ok := state != "" && session.Done() && !session.Cancelled() && state != "ERROR"
	check(fmt.Sprintf("②.11 真跑一次本地会话到终态（state=%s；chat 调了 %d 次，tool_calls=%s）",
		state, chatCalls, textOf(result, "tool_calls")), ok, "result="+jsonText(result))
	check(fmt.Sprintf("②.11b 跑这一趟**一次真 LLM 请求都没有**（network 哨兵 %d），"+
		"真写盘只落在临时会话目录（write 哨兵 %d），真子进程 0（%d）",
		realNetwork, realWrites, agent.ExternalCalls()),
		realNetwork == 0 && agent.ExternalCalls() == 0 && realWrites > 0,
		fmt.Sprintf("network=%d write=%d external=%d", realNetwork, realWrites,
			agent.ExternalCalls()))

	// 核心判据：**审批走的是本地策略**。
	check(fmt.Sprintf("②.12 会话里的计划审批走**本地策略**（被调用 %d 次，Kind=%s）",
		len(approved), approvalKinds(approved)),
		len(approved) >= 1 && approved[0].Kind == "plan",
		fmt.Sprintf("approvals=%d", len(approved)))

	// 反向判据：Web 审批桥那张卡片**一次都不许出现**（它会让 CLI 卡到超时）。
	queueKinds := queueEventKinds(session)
	forbidden := []string{}
	for _, kind := range queueKinds {
		if kind == "approval_request" || kind == "budget_request" || kind == "waiting" {
			forbidden = append(forbidden, kind)
		}
	}
	check("②.13 Web 审批桥/预算桥一次都没被触发（CLI 不该等前端）", len(forbidden) == 0,
		"出现了："+strings.Join(forbidden, "、"))

	// 事件出口真的把事件交给了调用方（CLI 的渲染器就挂在这里）。
	check(fmt.Sprintf("②.14 OnEvent 收到事件（%d 条：%s）", len(seen), firstKinds(seen, 6)),
		len(seen) >= 3, "一条事件都没有 = 用户屏幕上什么都没发生")

	// 终局报告（`ui.RenderReport` 要的那一份，**不是** 5 键 result）。
	// 注意 `ToolCalls` 里**不含控制类工具**（`submit_plan` / `mark_stuck` 由 Agent 层拦截），
	// 所以判据用 `Iterations` 而不是工具条数。
	//
	// ⚠ v0.56.110（架构审查 P0-④）：`Iterations` 的单位**统一成"工具调用轮次"**
	// （与 `max_iterations` 的计费口径一致）。改前转人工路径报的是 assistant 消息条数
	// （这一趟 2 条），现在报 1 轮 —— 这一趟的脚本是 `submit_plan`（计入 1 轮）+
	// `mark_stuck`（控制类，不计轮次且直接转人工），所以 `>= 1` 才是新口径下的
	// "真的跑过、且报告里带着真数字"。断言**不许**退化成 `>= 0`：那样"报告全是零值"也能过。
	report := session.Report()
	reportOK := report != nil && report.SessionID == id &&
		string(report.FinalState) == state && report.Iterations >= 1
	check("②.15 Report() 拿到 agent.Report（ui.RenderReport 的输入；不是 Result() 那 5 键）", reportOK,
		fmt.Sprintf("report=%v", reportSummary(report)))

	// 会话库真的在**临时 home** 里被开出来过（真跑过的旁证；不是本轨的判据，缺了只 WARN）。
	if _, statErr := os.Stat(filepath.Join(home, "sessions.db")); statErr != nil {
		warn("②.16 临时 home 下没看到 sessions.db",
			statErr.Error()+"（store.Open 惰性建库？不影响本轨判据）")
	} else {
		fmt.Println("INFO  临时 home 下 sessions.db 已建（真跑过一次会话的旁证）")
	}
}

// ── ③ 真 LLM（显式闸门 + WARN）──────────────────────────────────────────────

const (
	// acceptLLMGate 是本**验收程序**自己的第二道闸门（比产品那道更严）：
	// 它没置位时，即便 `DEPLOYFIX_LLM_ALLOW_NETWORK=1` 也**绝不**发请求。
	acceptLLMGate = "DEPLOYFIX_ACCEPT_ALLOW_LLM"
	// realLLMTimeoutS 是一次真调用给的上限（成本克制：一次、短 prompt、30 秒）。
	realLLMTimeoutS = 30.0
)

func checkRealLLM() {
	fmt.Println("\n── ③ 真 LLM（显式闸门；默认关着 = WARN + PASS）──")

	accept := strings.TrimSpace(os.Getenv(acceptLLMGate))
	product := strings.TrimSpace(os.Getenv(llm.EnvAllowNetwork))
	if accept == "" {
		warn("③.0 真 LLM 那一档没跑",
			acceptLLMGate+" 未置位（默认关）—— 产品的出网闸门 "+llm.EnvAllowNetwork+"="+
				quoteOrEmpty(product)+"；要跑真机证据就**单独**跑："+
				acceptLLMGate+"=1 "+llm.EnvAllowNetwork+"=1 <本程序>")
		check("③.0 两道闸门都没开时本程序 PASS 且一次请求都不发（默认档）", true,
			"本档按\"没得跑\"处理，不算失败")
		return
	}
	if product == "" {
		warn("③.1 产品闸门没开",
			acceptLLMGate+"=1 但 "+llm.EnvAllowNetwork+" 未置位 —— 只验到\"产品的闸门如实拒绝了\"")
		deps := llm.System(llm.SystemOptions{GateEnv: os.Getenv})
		gateway := llm.NewGateway(deps, nil, realLLMTimeoutS, 0)
		_, err := gateway.Chat([]any{pyjson.NewObjectFrom(pyjson.F("role", "user"),
			pyjson.F("content", "hi"))}, llm.ChatOptions{})
		check("③.1 闸门关着时真调用如实回错并点名闸门",
			err != nil && strings.Contains(err.Error(), llm.EnvAllowNetwork),
			fmt.Sprintf("err=%v", err))
		return
	}

	fmt.Printf("INFO  %s 与 %s **都已置位** —— 这一次会真出网（一次、短 prompt、%.0fs 超时）\n",
		acceptLLMGate, llm.EnvAllowNetwork, realLLMTimeoutS)
	deps := llm.System(llm.SystemOptions{GateEnv: os.Getenv})
	cfg, err := deps.LoadConfig()
	if err != nil {
		check("③.2 真读配置（只读）", false, err.Error())
		return
	}
	providers, err := deps.ProvidersFromConfig(cfg)
	if err != nil {
		check("③.2 provider 链来自真配置", false, err.Error())
		return
	}
	if len(providers) == 0 {
		warn("③.2 真配置里一条 provider 都没有", "没有可调的对象，本档按\"没得跑\"处理")
		check("③.2 真配置里没有 provider（不是本轨的缺陷）", true, "")
		return
	}
	// **非敏感信息**：名字 / 型号 / key 有没有（**绝不打印 key 本身**）。
	rows := []string{}
	for _, provider := range providers {
		rows = append(rows, fmt.Sprintf("%s(%s@%s,key=%v,prio=%d)", provider.Name,
			provider.Model, provider.BaseURL, provider.APIKey != "", provider.Priority))
	}
	fmt.Printf("INFO  真配置里的 provider：%s\n", strings.Join(rows, " "))
	fmt.Printf("INFO  **这一次只打第一条**（%s）⇒ 至多一次 HTTP 请求；短 prompt / %.0fs 超时 / 不重试\n",
		providers[0].Name, realLLMTimeoutS)
	check("③.2 provider 链来自真配置（名字/型号非空；key 只报有没有）",
		providers[0].Name != "" && providers[0].Model != "", strings.Join(rows, " "))

	// **成本克制**：只取真配置里的**第一条** provider（`priority` 最小的那条）⇒
	// 这一次 `Chat` 至多发**一次** HTTP 请求；`RetriesPerProvider=1` = 一次尝试、不重试
	// （⚠ **不许传 0**：`for attempt := 0; attempt < 0` 一次都不跑，会得到"所有 provider 均失败：（空）"
	// 这种**没有信息量**的结论 —— 参考实现的 `range(0)` 也是同一行为，所以那是调用方传错了）。
	one := 1
	gateway := llm.NewGateway(deps, providers[:1], realLLMTimeoutS, one)
	start := time.Now()
	result, err := gateway.Chat([]any{pyjson.NewObjectFrom(
		pyjson.F("role", "user"),
		pyjson.F("content", "请只回复两个字：收到"))}, llm.ChatOptions{})
	elapsed := time.Since(start)
	if err != nil {
		check("③.3 真调一次（走用户配置里的 provider）", false,
			fmt.Sprintf("耗时 %s，err=%v", elapsed.Round(time.Millisecond), err))
		return
	}
	answer := strings.TrimSpace(result.ContentOrEmpty())
	check(fmt.Sprintf("③.3 真调一次成功：provider=%s 耗时=%s 回答=%q",
		quoteOrEmpty(result.Provider), elapsed.Round(time.Millisecond), head(answer, 80)),
		answer != "", "provider 回了一段空正文")
	fmt.Printf("INFO  真实 provider 回了什么（原文，截断到 200 字）：%s\n", head(answer, 200))
	fmt.Println("INFO  **密钥永不落盘/永不打印**：上面只出现 provider 名字与" +
		"\"有没有 key\"，没有密钥本身")
}

// ── ④ 卫生 ──────────────────────────────────────────────────────────────────

func checkHygiene(root string) {
	fmt.Println("\n── ④ 卫生（新文件不许新增闸门 / 不许硬编码密钥）──")

	path := filepath.Join(root, "src", "internal", "web", "localsession.go")
	raw, err := os.ReadFile(path)
	if err != nil {
		check("④.1 读得到 internal/web/localsession.go", false, err.Error())
		return
	}
	source := string(raw)

	// **判据落在代码上，不落在注释上**：本文件的注释里**应该**点名闸门（那是在解释
	// "闸门在被调的层上"），所以用 AST 只扫**字符串字面量**与 `os.Xxx` 选择子 ——
	// 与 `internal/assemblyguard` 的 R1/R2 同一条口径（go-lessons 第 214 条：
	// 名字级判据不许被注释/同名滥用绕过，也不许被注释误伤）。
	parsed, perr := parser.ParseFile(token.NewFileSet(), path, raw, 0)
	if perr != nil {
		check("④.1 解析 internal/web/localsession.go", false, perr.Error())
		return
	}
	gateLiterals := []string{}
	osSelectors := []string{}
	keyLiterals := []string{}
	ast.Inspect(parsed, func(node ast.Node) bool {
		switch item := node.(type) {
		case *ast.BasicLit:
			if item.Kind != token.STRING {
				return true
			}
			text := item.Value
			if strings.Contains(text, "DEPLOYFIX_") {
				gateLiterals = append(gateLiterals, text)
			}
			for _, needle := range []string{"sk-", "api_key=", "API_KEY=", "Bearer "} {
				if strings.Contains(text, needle) {
					keyLiterals = append(keyLiterals, text)
				}
			}
		case *ast.SelectorExpr:
			if ident, ok := item.X.(*ast.Ident); ok && ident.Name == "os" {
				osSelectors = append(osSelectors, "os."+item.Sel.Name)
			}
		}
		return true
	})

	// ④.1 本层**0 个原语 ⇒ 0 道闸门**（第 176/193 条）：代码里不许出现闸门名字面量。
	check("④.1 internal/web/localsession.go 的**代码**里 DEPLOYFIX_ 字面量 0 处（本层没有原语）",
		len(gateLiterals) == 0, strings.Join(gateLiterals, "、"))

	// ④.2 不许把闸门读死在本层：`os.Getenv` 一次都不许出现（闸门一律走注入的 `GateEnv`）。
	found := []string{}
	for _, selector := range osSelectors {
		if selector == "os.Getenv" {
			found = append(found, selector)
		}
	}
	check("④.2 本层没有 os.Getenv（闸门读取一律走注入面）", len(found) == 0,
		strings.Join(append(found, osSelectors...), "、"))

	// ④.3 密钥样式字面量 0 处。
	check("④.3 本轨新文件里没有密钥样式字面量", len(keyLiterals) == 0,
		strings.Join(keyLiterals, "、"))
	_ = source

	// ④.4 两平台都能跑（本程序自己就是证据；这一条只是把它记进日志）。
	check(fmt.Sprintf("④.4 本验收程序在 %s/%s 上原生跑通", runtime.GOOS, runtime.GOARCH), true, "")
}

// ── 造件 ────────────────────────────────────────────────────────────────────

func closedGate(string) string { return "" }

// agentRunGate **只**为 agent 自己的两道产品闸门放行（LLM 出网 / 写会话目录），
// 其余一律关着。它的正当性写在 ②.11b：LLM 换成假件 ⇒ network 哨兵恒 0；
// 写盘只落在临时目录；子进程闸门没开 ⇒ external 哨兵恒 0。
func agentRunGate(name string) string {
	switch name {
	case agent.EnvAllowNetwork, agent.EnvAllowWrite:
		return "1"
	}
	return ""
}

func tempDir(prefix string) string {
	dir, err := os.MkdirTemp("", prefix)
	if err != nil {
		fmt.Println("FAIL  建临时目录:", err)
		os.Exit(1)
	}
	return dir
}

// tempProject 造一个最小可接入的项目目录（真写盘，但只在临时目录里）。
func tempProject() string {
	dir := tempDir("df62-project-")
	_ = os.WriteFile(filepath.Join(dir, "Dockerfile"),
		[]byte("FROM alpine:3.20\nCMD [\"sleep\", \"infinity\"]\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "README.md"), []byte("# demo\n"), 0o644)
	return dir
}

// assemblyOptions 造一份**结构上完整**的本地会话装配（各自装配件都是假件：
// 一次真网络 / 真子进程都不发生）。
func assemblyOptions(home string) web.LocalSessionOptions {
	if home == "" {
		home = tempDir("df62-opts-")
	}
	return web.LocalSessionOptions{
		System: web.SystemOptions{
			Version:    "0.0.0-accept62",
			Home:       home,
			ConfigFile: filepath.Join(home, "config.toml"),
			GateEnv:    closedGate,
		},
		SessionID: "s62ddddddd4",
		Location:  tempProject(),
		Policy: web.LocalPolicy{
			Approver: func(tools.ApprovalRequest) (bool, error) { return false, nil },
			Budget:   func(*pyjson.Object) (string, error) { return "continue", nil },
		},
		OnEvent: func(string, *pyjson.Object) {},
	}
}

func buildSystem(home string, agentDepsFor func(*web.LiveSession, string) agent.Deps) *web.System {
	return web.Build(web.SystemOptions{
		Version:      "0.0.0-accept62",
		Home:         home,
		ConfigFile:   filepath.Join(home, "config.toml"),
		GateEnv:      closedGate,
		AgentDepsFor: agentDepsFor,
	})
}

// fakeChatSeq 造一个"两轮就收口"的假模型：
//
//	第 1 次 chat → `submit_plan`（**触发计划审批** —— 那一格正是 `ctx.RequestApproval`）
//	第 2 次起   → `mark_stuck`（立即升级 = 终局）
//
// 于是整条链（会话装配 → Runner → Agent 主循环 → 审批出口 → 终局报告）在没有 LLM、
// 没有网络的情况下真的走一遍。
func fakeChatSeq(calls *int) agent.ChatFunc {
	return func(messages []any, schemas []any, stream bool, onDelta func(string)) (llm.Result, error) {
		*calls++
		if *calls == 1 {
			args := pyjson.NewObjectFrom(pyjson.F("steps", []any{
				"第一步：读取项目配置", "第二步：按配置部署并验证"}))
			raw, _ := pyjson.Serialize(args)
			return llm.Result{
				Content: llm.StringOrNil("我给出一个修复/部署计划"),
				ToolCalls: []llm.ToolCall{{ID: "call_0", Name: "submit_plan",
					Arguments: raw, ParsedArguments: args}},
				Provider: "fake:accept62",
			}, nil
		}
		args := pyjson.NewObjectFrom(pyjson.F("reason", "验收用假模型到此为止（不调真 LLM）"))
		raw, _ := pyjson.Serialize(args)
		return llm.Result{
			ToolCalls: []llm.ToolCall{{ID: "call_1", Name: "mark_stuck",
				Arguments: raw, ParsedArguments: args}},
			Provider: "fake:accept62",
		}, nil
	}
}

func fakeVerdict(messages []any, schemas []any, stream bool, onDelta func(string)) (llm.Result, error) {
	return llm.Result{Content: llm.StringOrNil("有进展未完成"), Provider: "fake:accept62"}, nil
}

// recordingPrinter 收 `ui.SafeConsole` 的载荷（宿主 Console 的替身）。
type recordingPrinter struct {
	markup  []string
	panels  []ui.Panel
	answers []string
	eof     bool
}

func (p *recordingPrinter) Print(markup string) error {
	p.markup = append(p.markup, markup)
	return nil
}

func (p *recordingPrinter) PrintNoMarkup(text string) error {
	p.markup = append(p.markup, text)
	return nil
}

func (p *recordingPrinter) PrintPanel(panel ui.Panel) error {
	p.panels = append(p.panels, panel)
	return nil
}

func (p *recordingPrinter) PrintJSON(string) error { return nil }

func (p *recordingPrinter) Input(prompt string) (string, error) {
	if p.eof || len(p.answers) == 0 {
		return "", ui.ErrEOF
	}
	answer := p.answers[0]
	p.answers = p.answers[1:]
	return answer, nil
}

func (p *recordingPrinter) lines() string {
	parts := append([]string{}, p.markup...)
	for _, panel := range p.panels {
		parts = append(parts, panel.Body)
	}
	return strings.Join(parts, "\n")
}

// ── 小助手 ──────────────────────────────────────────────────────────────────

func requirePanic(opts web.LocalSessionOptions) (name string, text string) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			name, text = "(没有 panic)", ""
			return
		}
		name = "panic"
		if value, ok := recovered.(string); ok {
			text = value
		} else {
			text = fmt.Sprint(recovered)
		}
	}()
	_ = opts.Require()
	return "(没有 panic)", ""
}

func queueEventKinds(session *web.LiveSession) []string {
	out := []string{}
	for _, item := range session.Queue().Snapshot() {
		if value, present := item.Get("type"); present {
			if text, ok := value.(string); ok {
				out = append(out, text)
			}
		}
	}
	return out
}

func approvalKinds(requests []tools.ApprovalRequest) string {
	if len(requests) == 0 {
		return "(无)"
	}
	out := make([]string, 0, len(requests))
	for _, request := range requests {
		out = append(out, request.Kind+"/T"+itoa(request.Tier))
	}
	return strings.Join(out, "、")
}

func firstKinds(items []string, limit int) string {
	if len(items) > limit {
		items = items[:limit]
	}
	return strings.Join(items, "、")
}

func reportSummary(report *agent.Report) string {
	if report == nil {
		return "nil"
	}
	return fmt.Sprintf("session=%s state=%s tools=%d iterations=%d",
		report.SessionID, report.FinalState, len(report.ToolCalls), report.Iterations)
}

func textOf(object *pyjson.Object, key string) string {
	if object == nil {
		return "?"
	}
	value, present := object.Get(key)
	if !present {
		return "?"
	}
	return fmt.Sprint(value)
}

func jsonText(object *pyjson.Object) string {
	if object == nil {
		return "nil"
	}
	text, err := pyjson.SerializeCompact(object)
	if err != nil {
		return "序列化失败：" + err.Error()
	}
	return text
}

func head(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

func quoteOrEmpty(text string) string {
	if text == "" {
		return "(空)"
	}
	return text
}

func itoa(value int) string { return fmt.Sprint(value) }
