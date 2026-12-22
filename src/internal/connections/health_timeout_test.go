package connections_test

// health_timeout_test.go —— D8（v0.56.177）：--timeout 不许再被静默丢弃。
//
// CheckHealth(entry, timeoutSeconds) 的形参以前在函数体里**一次都没用过**：
// remote probe --timeout 5 这种用户明确写的值被丢掉，实际永远走 remote.Env 的 30 秒缺省。
// 这里不注入 Deps.Probe（那条路是金标/假件专用的），只注入 RemoteEnv.Run，
// 断言真的把 5 秒折进了探测超时 —— 全程不起真 ssh。

import (
	"testing"
	"time"

	"deployfix/src/internal/connections"
	"deployfix/src/internal/remote"
)

func TestCheckHealthFoldsTimeoutIntoProbeTimeout(t *testing.T) {
	recorded := []time.Duration{}
	deps := connections.System()
	deps.AppDir = func() string { return t.TempDir() }
	deps.RemoteEnv = remote.Env{
		Run: func(argv []string, timeout time.Duration,
			environ map[string]string) (int, string, error) {
			recorded = append(recorded, timeout)
			return 0, "OS=linux\nARCH=x86_64\nPYTHON=/usr/bin/python3\n", nil
		},
	}
	entry := connections.NewEntry()
	entry.Name = "prod"
	entry.Host = "10.0.0.9"

	result := deps.CheckHealth(entry, 5)
	if len(recorded) != 1 {
		t.Fatalf("应当恰好探一次（实际 %d 次）：timeoutSeconds 被丢弃了吗？", len(recorded))
	}
	if recorded[0] != 5*time.Second {
		t.Fatalf("ProbeTimeout 应当是 5 秒（--timeout 5 被折进去了），实际 %v", recorded[0])
	}
	if !result.OK {
		t.Fatalf("探测输出可解析时应当 OK：%+v", result)
	}

	// 注入了假的 Deps.Probe 时保持原样（金标/单测那条路）：既不该改调 RemoteEnv，也不该多探。
	calls := 0
	deps.Probe = func(remote.Target) (remote.ProbeResult, error) {
		calls++
		return remote.ProbeResult{Reachable: true, OSName: "linux"}, nil
	}
	recorded = nil
	_ = deps.CheckHealth(entry, 5)
	if calls != 1 || len(recorded) != 0 {
		t.Fatalf("注入 Probe 时应当原样调用：calls=%d remoteEnv=%d", calls, len(recorded))
	}
}
