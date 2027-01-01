package remote_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/remote"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/verify"
)

func TestOpenCommandKeepsTheOldShapeByDefault(t *testing.T) {
	target := remote.Target{Host: "127.0.0.1", User: "deployfix", Port: 2222,
		Root: "~/.deployfix/agent", Python: "python3"}
	got := remote.OpenCommand(target, remote.ChannelOptions{})
	if !strings.HasPrefix(got, "DEPLOYFIX_AGENT_PY=python3 ") {
		t.Fatalf("默认命令开头变了：%q", got)
	}
	if strings.Contains(got, "ALLOW_") {
		t.Fatalf("默认选项不该带任何闸门 —— 只读动作不该开远端写盘：%q", got)
	}
	if !strings.Contains(got, "agent --stdio") || !strings.Contains(got, `"$HOME/.deployfix/agent"`) {
		t.Fatalf("默认命令少了入口或远端根：%q", got)
	}
}

func TestOpenCommandPrefixesTheAgentGates(t *testing.T) {
	target := remote.Target{Host: "127.0.0.1", User: "deployfix", Port: 2222,
		Root: "/srv/df", Python: "python3"}
	got := remote.OpenCommand(target, remote.ChannelOptions{OpenAgentGates: true})
	prefix := "DEPLOYFIX_AGENT_ALLOW_WRITE=1 DEPLOYFIX_LLM_ALLOW_NETWORK=1 DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1 " +
		"DEPLOYFIX_VERIFY_ALLOW_NETWORK=1 DEPLOYFIX_TOOLS_ALLOW_NETWORK=1 "
	if !strings.HasPrefix(got, prefix) {
		t.Fatalf("闸门没带在命令最前面：%q", got)
	}
	rest := strings.TrimPrefix(got, prefix)
	if rest != remote.OpenCommand(target, remote.ChannelOptions{}) {
		t.Fatalf("闸门前缀之后的部分应当与默认命令逐字节相同：%q", rest)
	}
}

func TestAgentGateNamesMatchTheProduct(t *testing.T) {
	command := remote.OpenCommand(remote.Target{Root: "/srv/df"}, remote.ChannelOptions{OpenAgentGates: true})
	for _, name := range []string{agent.EnvAllowWrite, agent.EnvAllowNetwork, llm.EnvAllowNetwork,
		intake.EnvAllowSubprocess, verify.EnvAllowNetwork, tools.EnvAllowNetwork} {
		if !strings.Contains(command, name+"=1") {
			t.Fatalf("命令里没有 %s —— 远端会话还是会回「闸门未开」：%q", name, command)
		}
	}

	if strings.Count(command, "ALLOW_") != 5 {
		t.Fatalf("只该开五道闸门，实际：%q", command)
	}
}
