package remote_test

// ssh_argv_connect_test.go —— v0.56.181 的两条（D9 / D16 最后一条）。
//
// D9：`ConnectTimeout=10` 以前**写死**在 `sshBaseOpts` 里（要改就得动冻结的金标 argv）。
//     现在它是 `Env.ConnectTimeout` 这个**拨盘**：默认 0 ⇒ argv 与今天逐字节相同；
//     显式给值才替换那一对 `-o`（且**原地替换**，argv 里只有一个 `ConnectTimeout`）。
//
// D16：`pushFile` 不再把整包读进内存 —— 这条在 `internal/proc` 有真子进程判据
//     （`input_reader_test.go`）；这里只钉"推送**走的是流式那条缝**"，
//     因为"改成了流式"与"改了但没走那条路"从外部看一模一样。

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/remote"
)

// TestSSHArgvKeepsContractWhenConnectTimeoutIsZero 默认档：**逐字节等同** `SSHArgv`。
//
// 这是 D9 的"不许改坏既有契约"那一半：金标冻结的 argv 必须原样。
func TestSSHArgvKeepsContractWhenConnectTimeoutIsZero(t *testing.T) {
	target, err := remote.ParseTarget("root@example.com:2222")
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	got := strings.Join(target.SSHArgvWithConnectTimeout("true", 0), " ")
	want := strings.Join(target.SSHArgv("true"), " ")
	if got != want {
		t.Fatalf("默认档 argv 变了：\n got=%s\nwant=%s", got, want)
	}
	if !strings.Contains(got, "ConnectTimeout=10") {
		t.Fatalf("契约里的 10 不见了：%s", got)
	}
}

// TestSSHArgvConnectTimeoutReplacesInPlace 显式给值：**原地替换**、只出现一次。
//
// 为什么不 append 一对新的：argv 里两个同名 `-o` 时，读日志的人分不清哪个生效。
func TestSSHArgvConnectTimeoutReplacesInPlace(t *testing.T) {
	target, err := remote.ParseTarget("root@example.com")
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	argv := target.SSHArgvWithConnectTimeout("true", 45)
	joined := strings.Join(argv, " ")
	if strings.Count(joined, "ConnectTimeout=") != 1 {
		t.Fatalf("ConnectTimeout 必须只出现一次：%s", joined)
	}
	if !strings.Contains(joined, "ConnectTimeout=45") || strings.Contains(joined, "ConnectTimeout=10") {
		t.Fatalf("45 没替换掉 10：%s", joined)
	}
	// 其它选项的**顺序与位置**不许被这次替换打乱（sshBaseOpts 的位置就是契约）。
	if !strings.Contains(joined, "-o BatchMode=yes -o ConnectTimeout=45 -o ServerAliveInterval=15") {
		t.Fatalf("替换打乱了选项顺序：%s", joined)
	}
}

// TestPushFileStreamsThroughTheReaderSeam 推送走**流式那条缝**（D16 最后一条）。
//
// 造法：注入 `RunInputStream` 并把 `RunInput`（整段进内存那条）设成"一调就失败"。
// 期望：成功、喂进来的字节与本地文件一致、并且**没有**任何一次走 `RunInput`。
func TestPushFileStreamsThroughTheReaderSeam(t *testing.T) {
	payload := strings.Repeat("deployfix-bundle-", 4096) // ~72KB，足够跨越一次管道写
	local := filepath.Join(t.TempDir(), "bundle.zip")
	if err := os.WriteFile(local, []byte(payload), 0o600); err != nil {
		t.Fatalf("写临时包失败：%v", err)
	}
	received := ""
	env := remote.Env{
		RunInput: func([]string, time.Duration, map[string]string, string) (int, string, error) {
			t.Fatal("推送不该再走 RunInput（那是整段进内存那条）")
			return -1, "", nil
		},
		RunInputStream: func(argv []string, _ time.Duration, _ map[string]string,
			input io.Reader) (int, string, error) {
			raw, err := io.ReadAll(input)
			if err != nil {
				return -1, "", err
			}
			received = string(raw)
			if !strings.Contains(strings.Join(argv, " "), "cat > ") {
				t.Fatalf("argv 不像推送：%v", argv)
			}
			return 0, "", nil
		},
	}
	target, err := remote.ParseTarget("root@example.com")
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if err := remote.PushLocalFile(target, local, "/tmp/bundle.zip", env); err != nil {
		t.Fatalf("推送失败：%v", err)
	}
	if received != payload {
		t.Fatalf("送过去的字节与本地文件不一致（收到 %d 字节，期望 %d）", len(received), len(payload))
	}
}
