package cli_test

// `pick-folder` 命令体的判据（P3 第十三块）。
//
// 为什么它单开一个文件：这条命令**不在金标域里**（弹系统对话框 = 交互面，没法在进程内重放
// —— 与 `engine serve` 同一档，见 `golden_test.go` 那段注释），但它在 `implementedCommands` 里。
// 于是它的判据只能在这里：用**注入的** `PickFolder` 钉住"参数转发 / 退出码原样 / 输出流"三件事。

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"deployfix/src/internal/cli"
)

// TestPickFolderCommandForwardsArgvAndExitCode：三件事一起钉。
func TestPickFolderCommandForwardsArgvAndExitCode(t *testing.T) {
	cases := []struct {
		name     string
		argv     []string
		wantArgs string
		wantCode int
	}{
		{"带初始目录", []string{"pick-folder", "D:/初始目录"}, "D:/初始目录|", 0},
		{"不带初始目录（位置参数缺省空串）", []string{"pick-folder"}, "|", 2},
		{"退出码原样透传（3 不许被折成 1）", []string{"pick-folder", "/x"}, "/x|", 3},
	}
	for _, row := range cases {
		t.Run(row.name, func(t *testing.T) {
			deps := systemForTest(t)
			stdout := &bytes.Buffer{}
			stderr := &bytes.Buffer{}
			deps.Stdout, deps.Stderr = stdout, stderr
			seen := []string{}
			deps.PickFolder = func(args []string, out io.Writer) int {
				seen = append(seen, strings.Join(args, "|")+"|")
				_, _ = out.Write([]byte(`{"cancelled": true}` + "\n"))
				return row.wantCode
			}
			code := cli.Run(deps, row.argv)
			if code != row.wantCode {
				t.Errorf("退出码应当原样透传 %d，实际 %d", row.wantCode, code)
			}
			if len(seen) != 1 || seen[0] != row.wantArgs {
				t.Errorf("参数应当原样转发（位置参数一个一个进 args）：%v", seen)
			}
			// 输出落在 **stdout**（JSON 协议通道）；stderr 一个字都不许有。
			if stdout.String() != `{"cancelled": true}`+"\n" {
				t.Errorf("输出应当落在 stdout：%q", stdout.String())
			}
			if stderr.Len() != 0 {
				t.Errorf("stderr 不该有内容（那是给人看的通道）：%q", stderr.String())
			}
		})
	}
}

// TestPickFolderWithoutHookPanicsByName：没有 `PickFolder` 时必须**点名 panic**，
// 不许静默回一个"看起来成功"的退出码（本层的装配纪律）。
func TestPickFolderWithoutHookPanicsByName(t *testing.T) {
	deps := systemForTest(t)
	deps.PickFolder = nil
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("缺 PickFolder 时应当 panic（不许静默兜底）")
		}
		message := ""
		if err, ok := recovered.(error); ok {
			message = err.Error()
		} else {
			message, _ = recovered.(string)
		}
		if !strings.Contains(message, "PickFolder") {
			t.Errorf("panic 文案没有点名 PickFolder：%s", message)
		}
	}()
	_ = cli.Run(deps, []string{"pick-folder", "/x"})
}
