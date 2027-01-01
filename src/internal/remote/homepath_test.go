package remote

import (
	"os"
	"strings"
	"testing"
)

func TestHomeExprTurnsTheTildeIntoHome(t *testing.T) {
	cases := map[string]string{
		"~/.deployfix/agent": "$HOME/.deployfix/agent",
		"~":                  "$HOME",
		"/opt/deployfix":     "/opt/deployfix",
		"":                   "",
	}
	for input, want := range cases {
		if got := HomeExpr(input); got != want {
			t.Fatalf("%q：得到 %q，期望 %q", input, got, want)
		}
	}
}

func TestRemoteWordKeepsPlainPathsByteIdentical(t *testing.T) {
	cases := map[string]string{
		"/tmp/x":               "/tmp/x",
		"/home/u/.deployfix/a": "/home/u/.deployfix/a",
		"~/.deployfix/agent":   `"$HOME/.deployfix/agent"`,
		"/tmp/a b":             `"/tmp/a b"`,
		"/tmp/a$b":             `"/tmp/a\$b"`,
	}
	for input, want := range cases {
		if got := remoteWord(input); got != want {
			t.Fatalf("%q：得到 %q，期望 %q", input, got, want)
		}
	}
}

func TestChannelFallsBackToBothEntryNames(t *testing.T) {
	script := shellFallbackScript
	if !strings.Contains(script, "DeployFix") || !strings.Contains(script, "engine") {
		t.Fatalf("兜底脚本没有把两个入口名都试一遍：%q", script)
	}
	if strings.Index(script, "DeployFix") > strings.Index(script, "engine") {
		t.Fatal("应当先试 DeployFix（Go 形态是现在唯一的发行形态）")
	}

	source, err := os.ReadFile("channel.go")
	if err != nil {
		t.Fatalf("读不到 channel.go：%v", err)
	}
	text := string(source)
	if !strings.Contains(text, "shellFallbackScript") || !strings.Contains(text, "remoteWord(target.Root)") {
		t.Fatal("channel.go 没有接上兜底脚本或没有把远端根换成可展开的写法（代码写了、没人走）")
	}
	if strings.Contains(text, `target.Root+"/engine"`) {
		t.Fatal("channel.go 又把入口名写死成 /engine 了")
	}
}
