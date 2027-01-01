package cli_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/cli"
)

func TestEngineServeCommandBody(t *testing.T) {
	type call struct {
		host string
		port int
	}
	run := func(t *testing.T, argv []string) (call, int, string) {
		t.Helper()
		recorded := call{}
		called := false
		deps := countingDeps(&[]string{})
		deps.EngineServe = func(host string, port int) error {
			called = true
			recorded = call{host: host, port: port}
			return nil
		}
		stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
		deps.Stdout, deps.Stderr = stdout, stderr
		code := cli.Run(deps, argv)
		if !called {
			t.Fatalf("`%s` 没有调用 EngineServe（命令体没接上）", strings.Join(argv, " "))
		}
		return recorded, code, stdout.String()
	}

	got, code, _ := run(t, []string{"engine", "serve"})
	if got.host != "127.0.0.1" || got.port != 8988 {
		t.Errorf("默认值应当是 127.0.0.1:8988，实际 %s:%d", got.host, got.port)
	}
	if code != cli.ExitOK {
		t.Errorf("成功时退出码应当是 0，实际 %d", code)
	}

	for _, row := range []struct {
		argv []string
		want call
	}{
		{[]string{"engine", "serve", "0.0.0.0", "9100"}, call{"0.0.0.0", 9100}},
		{[]string{"engine", "serve", "127.0.0.2"}, call{"127.0.0.2", 8988}},
		{[]string{"engine", "serve", "127.0.0.1", "1"}, call{"127.0.0.1", 1}},
		{[]string{"engine", "serve", "", "8988"}, call{"", 8988}},
	} {
		got, code, _ = run(t, row.argv)
		if got != row.want {
			t.Errorf("`%s` 转发成 %s:%d，期望 %s:%d",
				strings.Join(row.argv, " "), got.host, got.port, row.want.host, row.want.port)
		}
		if code != cli.ExitOK {
			t.Errorf("`%s` 成功时退出码应当是 0，实际 %d", strings.Join(row.argv, " "), code)
		}
	}

	deps := countingDeps(&[]string{})
	deps.EngineServe = func(string, int) error {
		return errors.New("（未执行：闸门未开：DEPLOYFIX_ENGINE_ALLOW_NETWORK=1）")
	}
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	deps.Stdout, deps.Stderr = stdout, stderr
	code = cli.Run(deps, []string{"engine", "serve"})
	if code != cli.ExitBusiness {
		t.Errorf("失败时退出码应当是 %d（业务失败），实际 %d", cli.ExitBusiness, code)
	}
	text := stdout.String() + stderr.String()
	if !strings.Contains(text, "DEPLOYFIX_ENGINE_ALLOW_NETWORK") {
		t.Errorf("失败的输出没有原样带上底层原因（用户看不到是哪道闸门关着）：%q", text)
	}
	if strings.Contains(text, "✓") {
		t.Errorf("失败的输出里出现了成功标记（静默降级）：%q", text)
	}
}

func TestEngineServeIsNotRegisteredAsNotMigrated(t *testing.T) {
	if module, what, found := cli.ResolveNotMigrated("engine serve"); found {
		t.Errorf("`engine serve` 还登记着未迁移（%q / %q）—— 接线被回退了？", module, what)
	}
	implemented := false
	for _, path := range cli.ImplementedCommands() {
		if path == "engine serve" {
			implemented = true
		}
	}
	if !implemented {
		t.Error("`engine serve` 不在已实现清单里")
	}
}
