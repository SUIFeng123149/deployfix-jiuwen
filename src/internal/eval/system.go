package eval

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/events"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/models"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/store"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/winhost"
)

// SystemOptions 是生产装配里"由启动处决定"的部分。
type SystemOptions struct {
	GateEnv   func(string) string
	Config    map[string]any
	RunAgent  func(input AgentInput) (SessionReport, error)
	IncludeKB bool
}

var ErrRunAgentNotWired = errors.New(
	"eval: Agent 全链路**未装配**（`SystemOptions.RunAgent` 没注入）—— 这一步**没做**，" +
		"不是「跑过了没问题」；接线点见 internal/eval/docs 小节")

func System(opts SystemOptions) Deps {
	getenv := GateEnvOrOS(opts.GateEnv)
	config := opts.Config
	if config == nil {
		config = map[string]any{}
	}
	files := OSFS{Getenv: getenv}
	winDeps := winhost.System()
	intakeDeps := intake.System(intake.SystemOptions{GateEnv: getenv})
	composeDeps := compose.System(compose.SystemOptions{GateEnv: getenv})
	envDeps := envfingerprint.System(envfingerprint.SystemOptions{GateEnv: getenv})
	llmDeps := llm.System(llm.SystemOptions{GateEnv: getenv})
	snapshotDeps := sandbox.SnapshotSystem(sandbox.SystemOptions{GateEnv: getenv})

	runAgent := opts.RunAgent
	if runAgent == nil {
		runAgent = notWiredRunAgent
	}

	includeKB := opts.IncludeKB || WithKBRequested(getenv)

	deps := Deps{
		IncludeKB: includeKB,
		FS:        files,
		Run: func(argv []string, cwd string, timeoutSeconds int) (RunResult, error) {
			if GateClosedSubprocess(getenv) {
				return RunResult{}, ErrSubprocessGateClosed
			}
			externalCalls.Add(1)
			result, err := proc.RunText(argv, proc.Options{
				Timeout: secondsOrZero(timeoutSeconds),
				Dir:     cwd,
			})
			if err != nil {
				return RunResult{}, err
			}
			return RunResult{ReturnCode: result.ReturnCode, Stdout: result.Stdout,
				Stderr: result.Stderr}, nil
		},
		RunWindows: func(argv []string, timeoutSeconds int) (int, error) {
			if GateClosedSubprocess(getenv) {
				return 0, ErrSubprocessGateClosed
			}
			externalCalls.Add(1)
			code, _ := winhost.RunWindows(winDeps, argv, secondsOrZero(timeoutSeconds))
			return code, nil
		},
		ListenPort: func(port int) (PortBinding, error) {
			if GateClosedPortOccupy(getenv) {
				return nil, ErrPortGateClosed
			}
			portOccupyCalls.Add(1)
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4zero, Port: port})
			if err != nil {
				return nil, err
			}
			return tcpPortBinding{listener: listener}, nil
		},
		Now:           OSNow,
		Sleep:         OSSleep,
		NativeWindows: func() bool { return winhost.NativeWindows(winDeps) },
		KillPID: func(pid int, force bool) error {
			if !winhost.KillPID(winDeps, pid, force, false) {
				return fmt.Errorf("eval: kill_pid(%d) 没成功", pid)
			}
			return nil
		},
		SignalPID: func(pid int, signal int) error {
			process, err := os.FindProcess(pid)
			if err != nil {
				return err
			}
			return process.Signal(syscall.Signal(signal))
		},
		ListenersWithPID: func() ([]ListenerRow, error) {
			if GateClosedSubprocess(getenv) {
				return nil, ErrSubprocessGateClosed
			}
			externalCalls.Add(1)
			rows := winhost.ListenersWithPID(winDeps, 10*time.Second)
			out := make([]ListenerRow, 0, len(rows))
			for _, row := range rows {
				out = append(out, ListenerRow{Port: row.Port, PID: row.PID})
			}
			return out, nil
		},
		PrepareProject: func(location string) (*models.ProjectProfile, error) {
			return intakeDeps.PrepareProject(location, nil)
		},
		CollectEnv: func() *pyjson.Object {
			facts := envfingerprint.CollectEnv(envDeps)
			if facts == nil {
				return pyjson.NewObject()
			}
			return facts.ToDict()
		},
		NewStore: func(dbPath string) (SessionStore, error) {
			opened, err := store.Open(dbPath)
			if err != nil {
				return nil, err
			}
			return opened, nil
		},
		NewSnapshot: func(sessionDir string, projectRoot string) (tools.Snapshot, error) {
			manager, err := sandbox.NewSnapshotManager(snapshotDeps, sessionDir, projectRoot)
			if err != nil {
				return nil, err
			}
			return snapshotAdapter{inner: manager}, nil
		},
		NewRunIO: func(sessionDir string) *tools.RunIO {
			return tools.NewRunIO(sessionDir, 0)
		},
		NewEvents: func() tools.EventSink {
			return logLineSink{bus: events.NewBus()}
		},
		NewToolContext: func(input ToolContextInput) *tools.ToolContext {
			project := models.NewProjectProfile("")
			if input.Project != nil {
				project = *input.Project
			}
			ctx := tools.NewToolContext(project, envFingerprintOf(input.Env), input.SessionDir)
			ctx.Config = input.Config
			ctx.Events = input.Events
			ctx.Snapshot = input.Snapshot
			ctx.IO = input.IO
			ctx.Store = auditStore{inner: input.Store}
			if input.Approver != nil {
				approver := input.Approver
				ctx.RequestApproval = func(request tools.ApprovalRequest) bool {
					return approver(request.Tier)
				}
			}
			return ctx
		},
		NewGateway: func(timeoutSeconds float64) *llm.Gateway {
			providers, err := llmDeps.ProvidersFromConfig(config)
			if err != nil {
				providers = nil
			}
			return llm.NewGateway(llmDeps, providers, timeoutSeconds, llm.DefaultRetriesPerProvider)
		},
		BuildRegistry: func(includeKB bool) *tools.ToolRegistry {
			if includeKB {
				return tools.DefaultRegistry()
			}
			return tools.DefaultRegistryWithoutKB()
		}, RunAgent: runAgent,
		ResolveCompose: func() []string { return composeDeps.ResolveCompose(config) },
		GateEnv:        getenv,
	}
	deps.Require()
	return deps
}

func notWiredRunAgent(AgentInput) (SessionReport, error) {
	return SessionReport{}, ErrRunAgentNotWired
}

func secondsOrZero(seconds int) time.Duration {
	if seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

// tcpPortBinding 是 `net.ListenTCP` 的 `close()`。
type tcpPortBinding struct {
	listener *net.TCPListener
}

func (b tcpPortBinding) Close() error { return b.listener.Close() }

type logLineSink struct{ bus *events.Bus }

func (s logLineSink) EmitLogLine(line string) {
	if s.bus == nil {
		return
	}
	s.bus.Emit(events.NewEvent("log_line", pyjson.NewObjectFrom(pyjson.F("line", line))))
}

func (s logLineSink) EmitStateWarning(message string) {
	if s.bus == nil {
		return
	}
	s.bus.Emit(events.NewEvent("state_warning", pyjson.NewObjectFrom(pyjson.F("message", message))))
}

// auditStore 把 `SessionStore` 接到 `tools.AuditStore`（接口面不回 error，`store` 那一层回）。
type auditStore struct{ inner SessionStore }

func (a auditStore) AddCommand(sessionID string, argv []string, tier int,
	approval string, exitCode *int) {
	if a.inner == nil {
		return
	}
	items := make([]any, 0, len(argv))
	for _, item := range argv {
		items = append(items, item)
	}
	_ = a.inner.AddCommand(sessionID, items, tier, approval, exitCode)
}

func (a auditStore) AddPatch(sessionID string, path string, approved bool, diff string) {
	if a.inner == nil {
		return
	}
	_ = a.inner.AddPatch(sessionID, path, approved, diff)
}

type commandAuditor interface {
	StartCommand(sessionID string, argv any, tier int, approval string) (int64, error)
	FinishCommand(id int64, exitCode *int, endReason string) error
	DiscardCommand(id int64) error
}

func (a auditStore) StartCommand(sessionID string, argv []string, tier int,
	approval string) (int64, error) {
	inner, ok := a.inner.(commandAuditor)
	if !ok {
		return 0, errors.New("eval: 这层 Store 不落命令开始行")
	}
	items := make([]any, 0, len(argv))
	for _, item := range argv {
		items = append(items, item)
	}
	return inner.StartCommand(sessionID, items, tier, approval)
}

func (a auditStore) FinishCommand(id int64, exitCode *int, endReason string) error {
	inner, ok := a.inner.(commandAuditor)
	if !ok {
		return nil
	}
	return inner.FinishCommand(id, exitCode, endReason)
}

func (a auditStore) DiscardCommand(id int64) error {
	inner, ok := a.inner.(commandAuditor)
	if !ok {
		return nil
	}
	return inner.DiscardCommand(id)
}

// snapshotAdapter 把 `*sandbox.SnapshotManager` 接到 `tools.Snapshot`。
type snapshotAdapter struct{ inner *sandbox.SnapshotManager }

func (s snapshotAdapter) Entries() []any {
	if s.inner == nil {
		return nil
	}
	entries, err := s.inner.Entries()
	if err != nil {
		return nil
	}
	out := make([]any, 0, len(entries))
	for _, entry := range entries {
		out = append(out, entry.ToDict())
	}
	return out
}

func (s snapshotAdapter) RecordExecPre(argv []string) any {
	if s.inner == nil {
		return nil
	}
	return s.inner.RecordExecPre(argv)
}

func (s snapshotAdapter) BackupFile(path string) (any, error) {
	if s.inner == nil {
		return nil, fmt.Errorf("eval: 快照管理器没接上")
	}
	return s.inner.BackupFile(path)
}

func RepoRoot() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("eval: 无法定位源码路径")
	}
	dir := filepath.Dir(file)
	for probe := dir; ; probe = filepath.Dir(probe) {
		if _, err := os.Stat(filepath.Join(probe, ScenarioDirTail)); err == nil {
			return probe
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
	}
	return filepath.Clean(filepath.Join(dir, "..", ".."))
}

// 编译期断言：生产装配的两个实现必须真的满足接缝（缺一个方法这里就红）。
var (
	_ SessionStore       = (*store.Store)(nil)
	_ tools.AuditStore   = auditStore{}
	_ tools.CommandAudit = auditStore{}
	_ tools.Snapshot     = snapshotAdapter{}
	_ tools.EventSink    = logLineSink{}
	_ Occupier           = (*dockerOccupier)(nil)
	_ Occupier           = (*socketOccupier)(nil)
	_ PortBinding        = tcpPortBinding{}
	_ FS                 = OSFS{}
)
