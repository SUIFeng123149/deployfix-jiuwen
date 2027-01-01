package web

import (
	"fmt"
	"io"
	"os"
	"strings"

	"deployfix/src/internal/events"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/ui"
)

type LocalApprover func(request tools.ApprovalRequest) (bool, error)

type LocalBudget func(info *pyjson.Object) (string, error)

type LocalPolicy struct {
	Approver LocalApprover
	Budget   LocalBudget
	Notice   func(text string)
}

func (p LocalPolicy) Require() LocalPolicy {
	missing := make([]string, 0, 2)
	if p.Approver == nil {
		missing = append(missing, "Approver")
	}
	if p.Budget == nil {
		missing = append(missing, "Budget")
	}
	if len(missing) > 0 {
		panic("web: LocalPolicy 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 Approver = 每条命令无人应答；缺 Budget = 预算检查点无人应答。" +
			"生产装配 = `web.TerminalPolicy(...)`；**绝不许**用一个恒真的闭包顶上）")
	}
	return p
}

func (p LocalPolicy) Approve(request tools.ApprovalRequest) bool {
	if p.Approver == nil {
		p.notice("web: 本地审批策略缺失（LocalPolicy.Approver 为 nil）—— 按**拒绝**处理：" +
			describeRequest(request))
		return false
	}
	allowed, err := p.Approver(request)
	if err != nil {
		p.notice("web: 本地审批这一步没做成（" + err.Error() + "）—— 按**拒绝**处理：" +
			describeRequest(request))
		return false
	}
	return allowed
}

func (p LocalPolicy) BudgetChoice(info *pyjson.Object) string {
	if p.Budget == nil {
		return "continue"
	}
	choice, err := p.Budget(info)
	if err != nil {
		p.notice("web: 本地预算询问这一步没做成（" + err.Error() + "）—— 按 continue 处理")
		return "continue"
	}
	switch choice {
	case "continue", "close", "stop":
		return choice
	}
	return "continue"
}

func (p LocalPolicy) notice(text string) {
	if p.Notice != nil {
		p.Notice(text)
		return
	}
	_, _ = io.WriteString(os.Stderr, text+"\n")
}

// describeRequest 是留痕里那句"是哪一条审批"（命令优先，其次说明）。
func describeRequest(request tools.ApprovalRequest) string {
	detail := request.Command
	if detail == "" {
		detail = request.Description
	}
	if detail == "" {
		detail = request.Kind
	}
	return detail
}

// ── 生产装配：把 `internal/ui` 的终端策略接上 ────────────────────────────────────

// TerminalPolicyOptions 是 `TerminalPolicy` 的输入。
type TerminalPolicyOptions struct {
	Console *ui.SafeConsole
	Ask     ui.AskFunc
	Auto    bool
	Deps    *ui.Deps
}

func TerminalPolicy(opts TerminalPolicyOptions) LocalPolicy {
	if opts.Console == nil {
		panic("web: TerminalPolicy 需要 Console（`ui.MakeConsole(...)`）—— " +
			"没有它，审批面板与危险操作留痕都没地方写，用户会以为\"没人问过\"")
	}
	uiDeps := ui.System(ui.SystemOptions{})
	if opts.Deps != nil {
		uiDeps = *opts.Deps
	}
	console := opts.Console
	if opts.Auto {
		return LocalPolicy{
			Approver: LocalApprover(ui.YesApprover(console)),
			Budget: func(info *pyjson.Object) (string, error) {
				return ui.YesBudget(console, info)
			},
		}.Require()
	}
	approver := ui.InteractiveApprover(uiDeps, console, opts.Ask)
	return LocalPolicy{
		Approver: LocalApprover(approver),
		Budget: func(info *pyjson.Object) (string, error) {
			return ui.InteractiveBudget(console, info)
		},
	}.Require()
}

// ── 事件出口 ──────────────────────────────────────────────────────────────────

func RenderersConsumer(renderers map[string]func(events.Event) error,
	onError func(error)) func(kind string, payload *pyjson.Object) {
	report := onError
	if report == nil {
		report = func(err error) {
			_, _ = io.WriteString(os.Stderr, "web: 事件渲染失败："+err.Error()+"\n")
		}
	}
	return func(kind string, payload *pyjson.Object) {
		render, present := renderers[kind]
		if !present {
			return
		}
		if err := render(events.NewEvent(kind, payload)); err != nil {
			report(err)
		}
	}
}

// ── 本地会话的装配输入 ────────────────────────────────────────────────────────

// LocalSessionOptions 起一条"本地（CLI / 远程宿主）会话"的全部输入。
type LocalSessionOptions struct {
	System SystemOptions

	SessionID string
	// Location 项目位置（本地目录或 git URL）。
	Location string
	// Mission ""=排障 | "bringup"=部署托底（系统提示词切换 + 自检闸门）。
	Mission    string
	DeployMode string
	// DeployOptions 用户确认的部署要求（保序；`deploy_dir` / `port`）；nil = 没有。
	DeployOptions *pyjson.Object
	ResumeOf      *pyjson.Object

	Policy LocalPolicy

	OnEvent func(kind string, payload *pyjson.Object)

	Backfill bool
}

const LocalSessionInjectionPointCount = 4

type LocalSessionInjectionPoint struct {
	Name    string
	Missing func(LocalSessionOptions) bool
	Drop    func(*LocalSessionOptions)
}

var localSessionInjectionPoints = []LocalSessionInjectionPoint{
	{Name: "SessionID",
		Missing: func(o LocalSessionOptions) bool { return o.SessionID == "" },
		Drop:    func(o *LocalSessionOptions) { o.SessionID = "" }},
	{Name: "Policy.Approver",
		Missing: func(o LocalSessionOptions) bool { return o.Policy.Approver == nil },
		Drop:    func(o *LocalSessionOptions) { o.Policy.Approver = nil }},
	{Name: "Policy.Budget",
		Missing: func(o LocalSessionOptions) bool { return o.Policy.Budget == nil },
		Drop:    func(o *LocalSessionOptions) { o.Policy.Budget = nil }},
	{Name: "OnEvent",
		Missing: func(o LocalSessionOptions) bool { return o.OnEvent == nil },
		Drop:    func(o *LocalSessionOptions) { o.OnEvent = nil }},
}

func LocalSessionInjectionPoints() []LocalSessionInjectionPoint {
	out := make([]LocalSessionInjectionPoint, len(localSessionInjectionPoints))
	copy(out, localSessionInjectionPoints)
	return out
}

func (o LocalSessionOptions) Require() LocalSessionOptions {
	missing := make([]string, 0, LocalSessionInjectionPointCount)
	for _, point := range localSessionInjectionPoints {
		if point.Missing(o) {
			missing = append(missing, point.Name)
		}
	}
	if len(missing) > 0 {
		panic("web: LocalSessionOptions 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 SessionID ⇒ 会话目录不知道在哪、轨迹与审计全落错地方；" +
			"缺 Policy.Approver ⇒ 每条命令无人应答；缺 Policy.Budget ⇒ 预算检查点无人应答；" +
			"缺 OnEvent ⇒ 用户看不到任何进展 —— 全是假结论）")
	}
	return o
}

// ── 装配：造一条本地会话 ──────────────────────────────────────────────────────

func (s *System) SpawnLocalSession(opts LocalSessionOptions) (*LiveSession, error) {
	opts = opts.Require()
	if s == nil {
		panic("web: SpawnLocalSession 的 System 是 nil（先 `web.Build(...)`）")
	}
	config := s.RunnerOptions.CurrentConfig()
	deployMode, err := sessionDeployMode(opts.DeployMode, config)
	if err != nil {
		return nil, err
	}
	session := NewLiveSession(opts.SessionID, opts.Location, opts.Mission,
		opts.DeployOptions, opts.ResumeOf, config)
	session.Home = opts.System.Home
	session.DeployMode = deployMode
	session.SetLocalPolicy(opts.Policy)

	runnerOptions := s.RunnerOptions
	runnerOptions.BackfillEnabled = opts.Backfill
	session.SetRunner(RunSession(runnerOptions))

	// 事件出口：总线订阅者。`SubscribeBus()` 仍照 Web 形态接上（`tool_index` 的自增在那里，
	// 队列没人读也不花什么），用户可见的那一份由 `opts.OnEvent` 消费。
	session.SubscribeBus()
	session.Bus.Subscribe(func(event events.Event) {
		opts.OnEvent(event.Type, event.Payload)
	})
	return session, nil
}

func NewLocalSession(opts LocalSessionOptions) (*LiveSession, error) {
	opts = opts.Require()
	return Build(opts.System).SpawnLocalSession(opts)
}

func LocalSessionSmoke() error {
	if count := LocalSessionInjectionPointCount; count != len(localSessionInjectionPoints) {
		return fmt.Errorf("web: 本地会话注入点个数变了（清单 %d 条、包自报 %d 个）",
			len(localSessionInjectionPoints), count)
	}
	for _, point := range localSessionInjectionPoints {
		if point.Missing == nil || point.Drop == nil {
			return fmt.Errorf("web: 本地会话注入点 %s 的判据/反证入口是 nil", point.Name)
		}
	}
	return nil
}

func LocalSessionDirOf(home string, sessionID string) string {
	return hostpath.Concat(hostpath.Concat(home, "sessions"), sessionID)
}
