package remote_test

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/remote"
)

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
	if !strings.Contains(joined, "-o BatchMode=yes -o ConnectTimeout=45 -o ServerAliveInterval=15") {
		t.Fatalf("替换打乱了选项顺序：%s", joined)
	}
}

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
