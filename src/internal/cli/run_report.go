package cli

import (
	"errors"
	"path/filepath"
	"strings"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/store"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/ui"
)

// ── `report` / `replay`（第十二批 · S 轨）──────────────────────────────────────
//
// 判据层在第十一批（F 轨）刚落：`internal/ui.SessionReport`（Markdown 报告，
// `cli/main.py::report` 1012–1070 的逐字对位）与 `internal/ui.ReplayTranscript`
// （终端回放，`replay_transcript` 的对位），外加 `internal/agent` 的会话目录 /
// 轨迹路径两个助手（`SessionDirOf` / `TranscriptPath` / `TranscriptMissing` /
// `MissingTranscriptLine`）。
//
// 这一层只做三件事（判据层已经把"该说什么"定死了）：
//
//	① **读**：会话库（`store.get/commands/patches`）、`git diff --stat`、关联案例 ——
//	   全是钩子，本层一个机器原语都不许持有（`TestLayerOwnsNoPrimitive`）；
//	② **调用**判据层：`ui.SessionReport`（纯函数）/ `ui.ReplayTranscript`（收 Console）；
//	③ **打 + 回码**：逐行文案与退出码是契约。
//
// 一处**有意差异（登记在 docs_section）**：`git diff --stat` 这一步在多出来的一档
// "闸门关着"上**响亮 + 非 0**（参考实现没有这一档：它把 OSError/超时一律吞成"不打
// 这一段"）。理由：`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` 默认关着 ⇒ 那一步**一次都没试**，
// 而"没试"与"工作区干净"在报告里长得一模一样（`## 改动摘要` 那一段消失）——
// 那正是 §10.4 第 72/75 条点的形状。所以：照常把报告打全（用户要的东西一个不少），
// 但在 **stderr** 上如实说"这一步未执行（闸门未开：…）"并**退出码 1**。

// commandReport `cli/main.py::report`（1012–1070）：生成会话报告（Markdown）。
func commandReport(deps Deps, values map[string][]string) int {
	sessionID := firstValue(values, "session_id")
	record, err := deps.SessionGet(sessionID)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if record == nil {
		// `console.print(f"[red]会话不存在: {session_id}[/red]")` + `raise typer.Exit(code=1)`。
		// **样式不进契约**：非 tty 下 rich 把 `[red]` 剥掉，用户看到的就是这一行纯文本 ——
		// 本层一个 ANSI 序列都不发（与其余命令体同一口径）。
		writeConsole(deps, "会话不存在: "+sessionID+"\n")
		return ExitBusiness
	}
	commands, err := deps.SessionCommands(sessionID)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	patches, err := deps.SessionPatches(sessionID)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}

	// 改动摘要：`git -C <project_root> diff --stat`（`check=False` + 三层吞异常）。
	diffStat := ""
	gatedStep := ""
	if text, err := deps.GitDiffStat(reportString(record, "project_root")); err != nil {
		if errors.Is(err, sandbox.ErrSubprocessGateClosed) {
			// 闸门关着 = **一次都没试**：这一行必须出现（否则与"工作区干净"同形）。
			gatedStep = "git diff --stat"
			writeText(deps.Stderr, "（未执行（闸门未开："+sandbox.EnvAllowSubprocess+
				"=1）："+gatedStep+" —— 报告里不含「改动摘要」那一段）\n")
		}
		// 其余（git 没装 / 超时 / 不是 git 仓库）照参考实现**吞掉**：那一段不出现。
	} else {
		diffStat = text
	}

	// 案例关联：参考实现整段包在 `contextlib.suppress(Exception)` 里
	//（"案例关联失败不影响报告"）⇒ error 一律折成"没关联上"。
	reportCase, _ := deps.ReportCase(sessionID)

	markdown, err := ui.SessionReport(ui.SessionReportInput{
		SessionID: sessionID,
		Record:    record,
		Commands:  commands,
		Patches:   patches,
		DiffStat:  diffStat,
		Case:      reportCase,
	})
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}

	if out := firstValue(values, "out"); out != "" {
		// `out.write_text(md, encoding="utf-8")` —— **落盘的是原样 Markdown**（不折行、不剥标记）。
		if err := deps.WriteUserFile(out, markdown); err != nil {
			writeConsole(deps, err.Error()+"\n")
			return ExitBusiness
		}
		writeConsole(deps, "✓ 已导出: "+out+"\n")
	} else {
		// `console.print(md)`：rich 把 str 当 **markup** 解析（`Text.from_markup`）⇒
		// 正文里形如 `[xxx]` 的片段会被吃掉、并按终端宽度折行。`StripMarkup` 就是
		// `rich.markup._parse` 的纯文本结果（本层已有的那一份，与 help/表格同源）。
		writeConsole(deps, StripMarkup(markdown)+"\n")
	}
	if gatedStep != "" {
		return ExitBusiness
	}
	return ExitOK
}

// reportString 取会话记录里的一个字段（缺键/非字符串 → 空串）。
//
// ⚠ 报告正文的取值**不在这里**：`ui.SessionReport` 自己按参考实现的口径**硬取**
// （缺键 → error）。这里只服务"命令体自己要用"的那一处（`git -C <root>`）。
func reportString(record *pyjson.Object, key string) string {
	value, ok := record.Get(key)
	if !ok {
		return ""
	}
	text, _ := value.(string)
	return text
}

// commandReplay `cli/main.py::replay`（1365–1377）：终端回放。
//
// 参考实现的进门那一句是 `if not (session_dir / "transcript.jsonl").exists():`
// ⇒ 存在性预检与回放本体读的是**同一个** `agent.TranscriptPath`（F 轨把它收成一处，
// 就是为了不让两处指向不同文件）。
func commandReplay(deps Deps, values map[string][]string) int {
	sessionID := firstValue(values, "session_id")
	sessionDir := deps.SessionDir(sessionID)
	if !deps.TranscriptIsFile(sessionDir) {
		writeConsole(deps, agent.MissingTranscriptLine(sessionID)+"\n")
		return ExitBusiness
	}
	if _, err := deps.ReplayRun(sessionDir, flagValue(values, "fast")); err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	return ExitOK
}

// ── 宿主 Console（`ui.Printer` 的 CLI 实现）──────────────────────────────────
//
// `internal/ui` 是"终端用户看到的那些字"的家，但它**不重造 Rich**（依赖方向是
// cli → ui）⇒ 宿主那一半由本层给：`ui.MakeConsole(deps, richConsole{…})`。
//
// 「按 markup 写一行」这一条**不走 rich 的样式**，走本层既有的 `writeConsole`
//（`strip_markup` + `divide_line(fold)` + 宽度截断 —— 与其它命令体同一份口径；
// 非 tty 下 rich 本来就是"剥掉样式只剩文本"）。

type richConsole struct{ deps Deps }

// NewHostConsole 是**宿主 Console** 的构造入口（`ui.Printer` 的 CLI 实现）。
//
// 谁需要它：`ui.MakeConsole(deps, NewHostConsole(cliDeps))` —— 回放（`ReplayRun`）现在用，
// 将来的 `diagnose` / `ask` / `resume`（T 轨的 `web.TerminalPolicy` / `ui.RenderReport`）
// 也要用同一个宿主，**不许**各自再拼一份（第二份宿主 = 第二套"用户看到的字"）。
func NewHostConsole(deps Deps) ui.Printer { return richConsole{deps: deps} }

// Print 对应宿主 Console 的 `print(markup)`。
//
// rich 在**非 tty** 下把样式剥掉，用户看到的就是纯文本 ⇒ 这里走本层既有的
// `StripMarkup`（`rich.markup._parse` 的纯文本结果）再交给 `writeConsole`
// （后者做 `divide_line(fold)` + 宽度截断，与其它命令体同一份折行口径）。
func (c richConsole) Print(markup string) error {
	writeConsole(c.deps, StripMarkup(markup)+"\n")
	return nil
}

// PrintNoMarkup 是 `SafeConsole` 的**降级重试**落点：纯文本，一个标记都不解析。
func (c richConsole) PrintNoMarkup(text string) error {
	writeText(c.deps.Stdout, text+"\n")
	return nil
}

// PrintPanel 画一个面板（`ui.Panel` 三个字段 → 本层 rich 等价物）。
func (c richConsole) PrintPanel(panel ui.Panel) error {
	writeLines(c.deps.Stdout, RenderPanel(RichPanel{
		Title:   panel.Title,
		Body:    splitLogical(panel.Body),
		Padding: [2]int{1, 1},
	}, c.deps.width()))
	return nil
}

// PrintJSON 对应 `print_json(data=…)`（**不折行** —— soft_wrap，与 `writeConsole` 不同档）。
func (c richConsole) PrintJSON(data string) error {
	writeText(c.deps.Stdout, data+"\n")
	return nil
}

// Input 对应 `console.input(prompt)`：转发本层既有的"写提示 + 读一行"原语
// （`internal/setupwizard` 的 `systemPrompt`，`Deps.SetupPrompt` 就是它）。
//
// ⚠ **已登记的一处限制**（docs_section）：`SetupPrompt` 的契约是"EOF / 非交互 → 空串"，
// 而 `ui.InteractiveApprover` 要的是"EOF → 拒绝"。本轮接上的 `report` / `replay`
// **一条都不碰它**（碰它的是 `diagnose` / `ask` / `resume`，那四条还等 T 轨的
// `web.NewLocalSession`）；接那四条之前必须先给本层一个**带 EOF 语义**的读行原语，
// 否则交互审批会变成"空输入 → 重问"的死循环（而不是参考实现的"EOF → 拒绝"）。
func (c richConsole) Input(prompt string) (string, error) {
	if c.deps.SetupPrompt == nil {
		return "", ui.ErrEOF
	}
	return c.deps.SetupPrompt(prompt, c.deps.Stdout), nil
}

// ── 生产装配（判据层：`internal/store` / `internal/ui` / `internal/sandbox` / `internal/kb`）──

// systemReport 装配 `report` / `replay`（两条命令一组钩子）。
//
// 三条口径与别处**同源**：
//   - 会话库 = `filepath.Join(Home, "sessions.db")`（与 `Sessions` 那条钩子同一处）；
//   - 会话目录 = `agent.SessionDirOf(Home, id)`（本层不自己拼路径）；
//   - KB 库 = `hostJoin(kb.RootOf(...), "kb.db")`（与 `kb case` 那条钩子同一处解析）。
func systemReport(deps *Deps, ctx systemFacts) {
	withStore := func(fn func(*store.Store) error) error {
		db, err := store.Open(filepath.Join(ctx.Home, "sessions.db"))
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		return fn(db)
	}
	deps.SessionGet = func(sessionID string) (*pyjson.Object, error) {
		var out *pyjson.Object
		err := withStore(func(db *store.Store) error {
			record, callErr := db.Get(sessionID)
			out = record
			return callErr
		})
		return out, err
	}
	deps.SessionCommands = func(sessionID string) ([]*pyjson.Object, error) {
		var out []*pyjson.Object
		err := withStore(func(db *store.Store) error {
			// v0.56.172：报告这条读面带 `end_reason`（六键行），好把「为什么没拿到退出码」
			// 按原因说清楚；`store.Commands` 那五键是跨语言契约，不动它。
			rows, callErr := db.CommandsWithReasons(sessionID)
			out = rows
			return callErr
		})
		return out, err
	}
	deps.SessionPatches = func(sessionID string) ([]*pyjson.Object, error) {
		var out []*pyjson.Object
		err := withStore(func(db *store.Store) error {
			rows, callErr := db.Patches(sessionID)
			out = rows
			return callErr
		})
		return out, err
	}
	deps.SessionDir = func(sessionID string) string { return agent.SessionDirOf(ctx.Home, sessionID) }

	// 快照面：`TranscriptIsFile` 的存在性判定与 `git diff --stat` 的子进程**共用同一份**
	// `sandbox.SnapshotSystem`（同一道 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` 闸门，
	// 不新增第二道同义闸门）。
	snapshotDeps := sandbox.SnapshotSystem(sandbox.SystemOptions{GateEnv: ctx.Environ})
	deps.TranscriptIsFile = func(sessionDir string) bool {
		return snapshotDeps.FS.IsFile(agent.TranscriptPath(sessionDir))
	}
	deps.GitDiffStat = func(root string) (string, error) {
		result, err := snapshotDeps.Run([]string{"git", "-C", root, "diff", "--stat"},
			reportDiffTimeoutSeconds)
		if err != nil {
			return "", err
		}
		if result == nil || result.Code != 0 {
			// 参考实现 `if diff.returncode == 0 and diff_text:` —— 非 0 与空输出都"不打那一段"。
			return "", nil
		}
		return strings.TrimSpace(result.Stdout), nil
	}
	deps.ReplayRun = func(sessionDir string, fast bool) (int, error) {
		// 回放本体要一个 `ui.Deps`（`ReadFile` + `Sleep`）+ 一个宿主 Console。
		uiDeps := ui.System(ui.SystemOptions{Stdout: ctx.Stdout})
		return ui.ReplayTranscript(uiDeps, ui.MakeConsole(uiDeps, NewHostConsole(*deps)),
			sessionDir, fast)
	}
	kbDeps := kb.System(kb.SystemOptions{GateEnv: ctx.Environ})
	deps.ReportCase = func(sessionID string) (*ui.ReportCase, error) {
		// `KBStore(base/"kb.db").list_cases(100)` → 第一条 `session_id` 命中的。
		handle, err := kb.NewKBStore(kbDeps, hostJoin(kb.RootOf(kbDeps, ctx.loadConfig()), "kb.db"))
		if err != nil {
			return nil, err
		}
		defer handle.Close()
		cases, err := handle.ListCases(reportCaseLimit, nil)
		if err != nil {
			return nil, err
		}
		for _, item := range cases {
			if item == nil || item.SessionID != sessionID {
				continue
			}
			return &ui.ReportCase{ID: item.ID, Status: item.Status,
				RootCause: item.RootCause}, nil
		}
		return nil, nil
	}

	// `--out` 的落盘：整棵树里**唯一**一处"把文本写到任意路径"的原语是
	// `internal/tools` 的 `systemFS.WriteText`（`os.WriteFile`，**不挂闸门** ——
	// 与 `internal/diag.WriteBundle` 同一档：用户显式要的导出不是危险原语）。
	// 登记在 docs_section：建议后续给 `internal/ui`（或一个新的 `internal/fsx`）
	// 一个自己的写面，别让 `report --out` 借 `internal/tools` 的 FS。
	toolsDeps := tools.System(tools.SystemOptions{GateEnv: ctx.Environ})
	deps.WriteUserFile = func(path string, text string) error {
		return toolsDeps.FS.WriteText(path, text)
	}
}

// reportDiffTimeoutSeconds 是 `git diff --stat` 的超时（`timeout=30`）。
const reportDiffTimeoutSeconds = 30

// reportCaseLimit 是案例关联的取数上限（`list_cases(100)`）。
const reportCaseLimit = 100
