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

// commandReport `cli/main.py::report`（1012–1070）：生成会话报告（Markdown）。
func commandReport(deps Deps, values map[string][]string) int {
	sessionID := firstValue(values, "session_id")
	record, err := deps.SessionGet(sessionID)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if record == nil {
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
			gatedStep = "git diff --stat"
			writeText(deps.Stderr, "（未执行（闸门未开："+sandbox.EnvAllowSubprocess+
				"=1）："+gatedStep+" —— 报告里不含「改动摘要」那一段）\n")
		}
	} else {
		diffStat = text
	}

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
		if err := deps.WriteUserFile(out, markdown); err != nil {
			writeConsole(deps, err.Error()+"\n")
			return ExitBusiness
		}
		writeConsole(deps, "✓ 已导出: "+out+"\n")
	} else {
		writeConsole(deps, StripMarkup(markdown)+"\n")
	}
	if gatedStep != "" {
		return ExitBusiness
	}
	return ExitOK
}

func reportString(record *pyjson.Object, key string) string {
	value, ok := record.Get(key)
	if !ok {
		return ""
	}
	text, _ := value.(string)
	return text
}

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

type richConsole struct{ deps Deps }

func NewHostConsole(deps Deps) ui.Printer { return richConsole{deps: deps} }

func (c richConsole) Print(markup string) error {
	writeConsole(c.deps, StripMarkup(markup)+"\n")
	return nil
}

func (c richConsole) PrintNoMarkup(text string) error {
	writeText(c.deps.Stdout, text+"\n")
	return nil
}

func (c richConsole) PrintPanel(panel ui.Panel) error {
	writeLines(c.deps.Stdout, RenderPanel(RichPanel{
		Title:   panel.Title,
		Body:    splitLogical(panel.Body),
		Padding: [2]int{1, 1},
	}, c.deps.width()))
	return nil
}

func (c richConsole) PrintJSON(data string) error {
	writeText(c.deps.Stdout, data+"\n")
	return nil
}

func (c richConsole) Input(prompt string) (string, error) {
	if c.deps.SetupPrompt == nil {
		return "", ui.ErrEOF
	}
	return c.deps.SetupPrompt(prompt, c.deps.Stdout), nil
}

// ── 生产装配（判据层：`internal/store` / `internal/ui` / `internal/sandbox` / `internal/kb`）──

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

	toolsDeps := tools.System(tools.SystemOptions{GateEnv: ctx.Environ})
	deps.WriteUserFile = func(path string, text string) error {
		return toolsDeps.FS.WriteText(path, text)
	}
}

// reportDiffTimeoutSeconds 是 `git diff --stat` 的超时（`timeout=30`）。
const reportDiffTimeoutSeconds = 30

// reportCaseLimit 是案例关联的取数上限（`list_cases(100)`）。
const reportCaseLimit = 100
