package remote

import (
	"os"
	"strings"
	"testing"
)

// TestHomeExprTurnsTheTildeIntoHome —— `~` 进了引号就不会展开，所以命令里必须换成 `$HOME`。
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

// TestRemoteWordKeepsPlainPathsByteIdentical —— 金标里那些 `/tmp/...` 的 argv 一个字节都不许动，
// 只有带 `~` 或带空格的路径才会被包成双引号。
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

// TestChannelFallsBackToBothEntryNames —— Go 包装的叫 DeployFix、Python 包装的叫 engine，
// 写死其中一个就会有一半目标永远打不开通道（v0.56.150 用真 sshd 抓到的）。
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
