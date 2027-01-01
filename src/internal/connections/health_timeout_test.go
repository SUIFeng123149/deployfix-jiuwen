package connections_test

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
