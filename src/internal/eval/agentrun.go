package eval

// 这一层把评测的 AgentInput 接到**生产装配** `agent.System` 上（v0.56.160）。
//
// 为什么装配落在这里，而不是让 `System` 的默认值就走真链路：
//   - `SystemOptions.RunAgent == nil` 必须仍然响亮地报 `ErrRunAgentNotWired`：
//     密闭验收程序 `acceptance/56` 钉着那句话，密闭层也不许真连网；
//   - 生产装配在 `internal/agent`（`agent.System`）。`internal/web` 里那份和 SSE /
//     自检 / 回填缠在一起、导不出来；`internal/cli` 又不许碰机器原语
//     （`TestLayerOwnsNoPrimitive`）。所以「谁来装」只能落到评测自己，
//     而且必须由调用方**显式注入** —— 默认值仍是 notWired，不假装跑过。
//
// 参考实现（`python-reference/src/deployfix/eval_runner.py:220-224`）同样是评测自己
// 现拼一个 Agent：`Agent(gateway, build_default_registry(include_kb=False), ctx, store,
// EventBus()).run()`。这里只是把同样的五件东西映射成 Go 侧的装配参数。

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
	"deployfix/src/internal/tools"
)

// AgentRunnerOptions 是 `NewAgentRunner` 的可选覆盖项，零值就是生产口径。
type AgentRunnerOptions struct {
	// GateEnv 读闸门环境变量；nil ⇒ `os.Getenv`（生产）。
	// 单测/验收传「永远空」即可只走闸门关着的那条路。
	GateEnv func(string) string
	// Chat 覆盖对话原语；nil ⇒ 用 `AgentInput.Gateway` 现拼一个（同一份配置与超时）。
	Chat agent.ChatFunc
	// Verdict 覆盖判定原语；nil ⇒ 由 `agent.System` 自己装（retries=1、60s 上限，
	// 与主对话的重试口径分开 —— 见 `agent.Deps.Verdict` 的注释）。
	Verdict agent.ChatFunc
	// Store 覆盖落库；nil ⇒ 复用 `AgentInput.Store`（它就是 `*store.Store` 时零拷贝），
	// 否则按 `<SessionDir>/sessions.db` 自己开一个。
	Store agent.Store
	// SessionID 覆盖会话号；nil ⇒ 随机 10 位十六进制（与生产会话号同形）。
	SessionID func() string
}

// NewAgentRunner 返回一个可直接塞进 `SystemOptions.RunAgent` 的跑批函数。
//
// 它只做映射，不重造判据：工具仍是 `AgentInput.Registry` 那一份，审批仍是
// `AgentInput.Approver`（`EvalApproverFn` 拒绝一切 T3），会话目录仍是评测自己的
// `<workdir>/.eval-session`。装配不碰机器 —— 真正读机器的是被调用的工具。
func NewAgentRunner(opts AgentRunnerOptions) func(AgentInput) (SessionReport, error) {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	newSessionID := opts.SessionID
	if newSessionID == nil {
		newSessionID = randomSessionID
	}
	return func(input AgentInput) (SessionReport, error) {
		if input.Registry == nil {
			return SessionReport{}, errors.New("eval: AgentInput.Registry 是空的 —— 没有工具注册表就没有可跑的会话")
		}
		if input.ToolContext == nil {
			return SessionReport{}, errors.New("eval: AgentInput.ToolContext 是空的 —— 工具层不知道自己在哪个会话里")
		}
		st := opts.Store
		if st == nil {
			var err error
			st, err = storeFor(input)
			if err != nil {
				return SessionReport{}, err
			}
		}
		chat := opts.Chat
		if chat == nil && input.Gateway != nil {
			chat = gatewayChat{gateway: input.Gateway}.Chat
		}
		deps := agent.System(agent.SystemOptions{
			GateEnv:    getenv,
			Config:     input.Config,
			SessionDir: input.SessionDir,
			Registry:   evalRegistry{registry: input.Registry, deps: tools.System(tools.SystemOptions{GateEnv: getenv, Config: input.Config})},
			Store:      st,
			Chat:       chat,
			Verdict:    opts.Verdict,
		})
		ctx := &agent.Context{
			ToolContext: input.ToolContext,
			Project:     input.Project,
			EnvDict:     input.Env,
			Config:      input.Config,
			SessionDir:  input.SessionDir,
			Mission:     "",
			RequestApproval: func(req tools.ApprovalRequest) bool {
				if input.Approver == nil {
					return false
				}
				return input.Approver(req.Tier)
			},
		}
		if input.ToolContext != nil {
			ctx.IO = input.ToolContext.IO
		}
		report, err := agent.New(deps, ctx, agent.Options{}).Run(newSessionID())
		if err != nil {
			return SessionReport{}, err
		}
		return SessionReport{
			SessionID:  report.SessionID,
			FinalState: string(report.FinalState),
			Iterations: report.Iterations,
			ToolCalls:  report.ToolCalls,
			Summary:    report.Summary,
			Tokens:     report.Usage,
		}, nil
	}
}

// gatewayChat 把 `*llm.Gateway` 接到 `agent.ChatFunc`（参数名对齐 `ChatOptions`）。
type gatewayChat struct{ gateway *llm.Gateway }

func (c gatewayChat) Chat(messages []any, schemas []any, stream bool, onDelta func(string)) (llm.Result, error) {
	return c.gateway.Chat(messages, llm.ChatOptions{Tools: schemas, Stream: stream, OnDelta: onDelta})
}

// evalRegistry 把评测的工具注册表接到 `agent.Registry`。
//
// 和 `internal/web` 的 `sessionRegistry` 是同一招：`Execute` 要多带一份 `tools.Deps`
// （文件系统、子进程、闸门都在那里面），而 `agent.Registry` 的签名里没有它。
// 这里自己装一份生产 tools 装配，闸门由同一个 `getenv` 决定。
type evalRegistry struct {
	registry *tools.ToolRegistry
	deps     tools.Deps
}

func (r evalRegistry) Schemas() []any { return r.registry.Schemas() }

func (r evalRegistry) Execute(name string, args *pyjson.Object, ctx *agent.Context) tools.ToolResult {
	return r.registry.Execute(r.deps, name, args, ctx.ToolContext)
}

// storeFor 拿一个能满足 `agent.Store` 的落库面。
//
// `AgentInput.Store` 的静态类型只有审计用的三个方法（`eval.SessionStore`），
// 而 `agent.Store` 要七个。它底下就是 `*store.Store` 时直接复用（同一条连接、
// 同一个 db 文件，参考实现也是一个 store 走到底）；不是的话按会话目录自己开一个。
func storeFor(input AgentInput) (agent.Store, error) {
	if opened, ok := input.Store.(*store.Store); ok {
		return storeAdapter{inner: opened}, nil
	}
	if input.SessionDir == "" {
		return nil, errors.New("eval: AgentInput.Store 不是 *store.Store，且 SessionDir 是空的 —— 不知道该往哪个库写")
	}
	opened, err := store.Open(filepath.Join(input.SessionDir, SessionDBName))
	if err != nil {
		return nil, fmt.Errorf("eval: 打开会话库失败：%w", err)
	}
	return storeAdapter{inner: opened}, nil
}

// storeAdapter 把 `*store.Store` 接到 `agent.Store`。
//
// 两边只差两件事：`agent.Store` 的方法**不返回错误**（落库失败折在装配层，
// 见 `agent.Deps.Store` 的注释），以及 `Create` 的 payload 是 `*pyjson.Object`
// 而不是 `any`。这里如实丢掉错误，不吞成别的东西。
type storeAdapter struct{ inner *store.Store }

func (s storeAdapter) Create(sessionID, projectRoot, deployMethod string, payload *pyjson.Object) {
	_ = s.inner.Create(sessionID, projectRoot, deployMethod, payload)
}

func (s storeAdapter) SetState(sessionID string, state string, iteration *int) {
	_ = s.inner.SetState(sessionID, state, iteration)
}

func (s storeAdapter) SetSummary(sessionID string, summary string) {
	_ = s.inner.SetSummary(sessionID, summary)
}

func (s storeAdapter) SetTokens(sessionID string, usage *pyjson.Object) {
	_ = s.inner.SetTokens(sessionID, usage)
}

func (s storeAdapter) SetProjectFacts(sessionID string, facts *pyjson.Object) {
	_ = s.inner.SetProjectFacts(sessionID, facts)
}

func (s storeAdapter) Commands(sessionID string) []*pyjson.Object {
	rows, err := s.inner.Commands(sessionID)
	if err != nil {
		return nil
	}
	return rows
}

func (s storeAdapter) Patches(sessionID string) []*pyjson.Object {
	rows, err := s.inner.Patches(sessionID)
	if err != nil {
		return nil
	}
	return rows
}

// randomSessionID 生成与生产同形的会话号（十个十六进制字符，前缀 s）。
func randomSessionID() string {
	buf := make([]byte, 5)
	if _, err := rand.Read(buf); err != nil {
		return "s0000000000"
	}
	return "s" + hex.EncodeToString(buf)
}
