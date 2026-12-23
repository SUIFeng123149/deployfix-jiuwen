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
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
	// Config 已加载的配置（`[llm].timeout_s` 与 `compose` 的 argv 从它读；nil → 空表）。
	Config map[string]any
	// RunAgent `Agent(gateway, registry, ctx, store, EventBus()).run()` 那一整条链。
	//
	// **为什么由调用方注入**（`go-lessons` 第 209 条 / `DECISIONS` D29）：这一层不重造
	// Agent 装配与会话上下文（那是 `internal/agent` + `internal/tools` 的活，`internal/web`
	// 里那份装配和 SSE / 自检 / 回填缠在一起，导不出来）。**没注入时**交回的是
	// `ErrRunAgentNotWired` —— 一个**响亮**的"未装配"，**不是**"跑过了、没问题"的假成功
	// （第 75 条）。接线点表见 `_scratch/round_p4_10/docs_section.md`。
	RunAgent func(input AgentInput) (SessionReport, error)
	// IncludeKB 把 `kb_search` 放回工具集（`EnvWithKB` 那一档，见 `gates.go`）。
	//
	// **缺省 false = 参考实现的既有语义**（`include_kb=False`，评测可复现、不依赖
	// embedding 模型）；置 true 才会在场景里给模型 `kb_search`，用来**把检索层纳入评测**。
	IncludeKB bool
}

// ErrRunAgentNotWired 是"Agent 全链路没装配"时交回的错误（**响亮**，不是静默降级）。
//
// 它与 `ErrWriteGateClosed` 那种"闸门关着"是**两件事**：闸门是用户可开的开关；
// 这是**装配缺口**（谁装配谁注入）。验收程序 `acceptance/56` 专门断言它点名 `RunAgent`。
var ErrRunAgentNotWired = errors.New(
	"eval: Agent 全链路**未装配**（`SystemOptions.RunAgent` 没注入）—— 这一步**没做**，" +
		"不是「跑过了没问题」；接线点见 internal/eval/docs 小节")

// System 是**生产用**的 `Deps`（22 个注入点）。
//
// 装配原则（与 `internal/setupwizard` / `internal/agent` 同口径）：
//
//   - **原语自己实现、挂闸门**（FS 写面 / Run / RunWindows / ListenPort / ListenersWithPID）；
//   - **协作者复用既有包**（intake 的 `prepare_project`、envfingerprint 的 `collect_env`、
//     `store.Open`、`sandbox` 的快照、`tools` 的注册表与上下文、`llm` 的网关、`compose` 的 argv）；
//   - **不碰机器**：`System()` 本身只建结构体（快照管理器除外 —— 它构造时真建 backup 目录，
//     那是 `internal/sandbox` 那一层的原语与闸门；单测/验收传 `GateEnv` 全空时它照样会建，
//     所以装配守卫不调 `NewSnapshot`）。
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

	// `kb_search` 进评测：显式选项或 `EnvWithKB` 任一为真才打开（缺省关，见 `SystemOptions.IncludeKB`）。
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

// logLineSink 把事件总线接到 `tools.EventSink`（`log_line`）+ `tools.StateWarner`（`state_warning`）。
//
// 与 `internal/web` 的同名未导出适配器**同形**（它导不出来）—— 那是**类型适配**，
// 不是第二份判据（payload 形状 `{"line": …}` 由 `internal/tools` 那一层决定）。
type logLineSink struct{ bus *events.Bus }

func (s logLineSink) EmitLogLine(line string) {
	if s.bus == nil {
		return
	}
	s.bus.Emit(events.NewEvent("log_line", pyjson.NewObjectFrom(pyjson.F("line", line))))
}

// EmitStateWarning 同 `internal/web` 的同名方法（v0.56.103，P2-⑦ 判据①）：
// 工具面自己发现"形态变了"，要能把话说给用户。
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

// commandAuditor 是 `*store.Store` 上「开跑就落一行」那三个方法（`argv` 收 `any`，
// 与本层 `SessionStore` 同一种形状 —— 不能直接写 `tools.CommandAudit`，那个收 `[]string`）。
//
// 假件（金标里那几张）没有这三格 ⇒ 断言失败 ⇒ `beginCommandAudit` 退回老路
// 「结束时补一条」，`calls` 序列一字不变。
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

// RepoRoot 返回仓库根：**从本文件所在目录往上找，谁下面有 `tests/eval/scenarios`
// 谁就是仓库根**。
//
// 为什么不再按 `internal/eval` → `../..` 硬推（v0.56.160 订正）：Go 模块根是
// `deployfix/src`，从 `src/internal/eval` 往上两级只到 `src/` —— 而场景目录在
// 仓库根的 `tests/eval/scenarios`（参考实现 `eval_runner.py` 的 `parents[2]`）。
// 硬推的后果是 `deployfix eval run` 永远打「未找到场景（<仓库>/src/tests/eval/scenarios）」，
// 2026-10-27 真机复现。往上找把「场景目录在哪」这件事交给磁盘，而不是靠我猜。
//
// 装了 `-trimpath` 的发行产物里 `runtime.Caller` 给的是模块相对路径，那时找不到就
// 退回老口径 —— 结果同样是「未找到场景」，如实说，不假装跑过。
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
	_ tools.CommandAudit = auditStore{} // v0.56.164：开跑即落行、结束回填
	_ tools.Snapshot     = snapshotAdapter{}
	_ tools.EventSink    = logLineSink{}
	_ Occupier           = (*dockerOccupier)(nil)
	_ Occupier           = (*socketOccupier)(nil)
	_ PortBinding        = tcpPortBinding{}
	_ FS                 = OSFS{}
)
