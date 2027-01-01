package eval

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

type AgentRunnerOptions struct {
	GateEnv   func(string) string
	Chat      agent.ChatFunc
	Verdict   agent.ChatFunc
	Store     agent.Store
	SessionID func() string
}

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

type evalRegistry struct {
	registry *tools.ToolRegistry
	deps     tools.Deps
}

func (r evalRegistry) Schemas() []any { return r.registry.Schemas() }

func (r evalRegistry) Execute(name string, args *pyjson.Object, ctx *agent.Context) tools.ToolResult {
	return r.registry.Execute(r.deps, name, args, ctx.ToolContext)
}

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
