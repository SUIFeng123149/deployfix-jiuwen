package selfcheck

import (
	"strings"
	"testing"
)

// Run 的 stream=true 在 Go 侧没有「继承终端 stdio」这回事（统一走 proc.RunText，
// 见 system.go::gatedProc 的登记差异）—— 若照抄参考实现的「见上方输出」，用户看到的是
// 一句指向空白的话。2026-10-25 实测：docker pull 三个源全失败，日志里三次都是
// 「见上方输出」，而真因（`Error response from daemon: ... context deadline exceeded`）
// 明明就在捕获到的 stderr 里。这条测试钉住「把真因带出来」。
func TestRunStreamBringsTheRealReasonBack(t *testing.T) {
	cases := []struct {
		name   string
		code   int
		stdout string
		stderr string
		want   string
	}{
		{
			name:   "失败时给 stderr 末行（daemon 报错在最后）",
			code:   1,
			stdout: "Using default tag: latest\n",
			stderr: "Warning: something\n" +
				"Error response from daemon: failed to resolve reference \"m/x:latest\": context deadline exceeded\n",
			want: "Error response from daemon: failed to resolve reference \"m/x:latest\": context deadline exceeded",
		},
		{name: "stderr 只有空白 ⇒ 退回原文案", code: 1, stderr: "  \n\n", want: "见上方输出"},
		{name: "stderr 为空 ⇒ 退回原文案（金标里的 stream 用例都是这种）", code: 0, stdout: "pulling", want: "见上方输出"},
	}
	for _, item := range cases {
		item := item
		t.Run(item.name, func(t *testing.T) {
			deps := Deps{Proc: func(argv []string, timeoutSeconds int, env map[string]string,
				stream bool) (*ProcResult, error) {
				if !stream {
					t.Fatalf("这条用例必须走 stream=true，实际 false（argv=%v）", argv)
				}
				return &ProcResult{Code: item.code, Stdout: []byte(item.stdout), Stderr: []byte(item.stderr)}, nil
			}}
			code, out := Run(deps, []string{"docker", "pull", "x"}, 200, nil, true)
			if code != item.code {
				t.Fatalf("退出码 = %d（期望 %d）", code, item.code)
			}
			if out != item.want {
				t.Fatalf("返回的理由 = %q（期望 %q）", out, item.want)
			}
		})
	}
}

// 一整段 daemon 报错可能很长（带 URL、签名、超时信息），全塞进自检表会糊成一片。
func TestRunStreamTruncatesAVeryLongReason(t *testing.T) {
	long := strings.Repeat("很长的一段报错", 60)
	deps := Deps{Proc: func(argv []string, timeoutSeconds int, env map[string]string,
		stream bool) (*ProcResult, error) {
		return &ProcResult{Code: 1, Stderr: []byte(long)}, nil
	}}
	_, out := Run(deps, []string{"docker", "pull", "x"}, 200, nil, true)
	if !strings.HasSuffix(out, "…") {
		t.Fatalf("超长理由应当截断并以省略号结尾，实际 %q", out)
	}
	if len([]rune(out)) != 241 {
		t.Fatalf("截断后应当是 240 字 + 省略号，实际 %d 字", len([]rune(out)))
	}
}

// stream=false 那条路一个字都不许动：仍然「stdout 优先、取首行」。
func TestRunNonStreamStillPrefersTheFirstStdoutLine(t *testing.T) {
	deps := Deps{Proc: func(argv []string, timeoutSeconds int, env map[string]string,
		stream bool) (*ProcResult, error) {
		if stream {
			t.Fatal("这条用例必须走 stream=false")
		}
		return &ProcResult{Code: 0, Stdout: []byte("26.1.0\nsecond line"), Stderr: []byte("noise")}, nil
	}}
	code, out := Run(deps, []string{"docker", "info"}, 20, nil, false)
	if code != 0 || out != "26.1.0" {
		t.Fatalf("(code, out) = (%d, %q)（期望 (0, 26.1.0)）", code, out)
	}
}
