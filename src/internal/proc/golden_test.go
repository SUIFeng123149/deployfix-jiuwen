package proc_test

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
)

// 子进程层金标对账（阶段二）：同一批字节/命令 → Python 参考实现的行为 vs Go 实现。
//
// 判定口径：
//   - 解码：字节样本（hex 来自 expected.json）→ 文本**完全相同**（这是 GBK 那条真实故障的回归）；
//   - 运行：returncode / stdout / stderr 相同；超时与"check 失败"只比**归类**（异常类型体系不同）；
//   - 隐藏窗口：只在原生 Windows 上给 `creationflags` —— 平台不符时跳过（Linux 上给了会报错）。
func TestGoldenProc(t *testing.T) {
	cases, expected, err := golden.Load("proc")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}

	t.Run("constants", func(t *testing.T) {
		if got := golden.Int(expected, "create_no_window"); got != int64(proc.CreateNoWindow) {
			t.Errorf("CREATE_NO_WINDOW = %#x，参考 %#x", proc.CreateNoWindow, got)
		}
		wantEnc := golden.StrList(expected, "fallback_encodings")
		if strings.Join(proc.FallbackEncodings, ",") != strings.Join(wantEnc, ",") {
			t.Errorf("候选编码顺序不一致：参考 %v，Go %v", wantEnc, proc.FallbackEncodings)
		}
	})

	t.Run("hidden_kwargs_platform", func(t *testing.T) {
		refPlatform := golden.Str(expected, "platform") // python 的 os.name："posix" / "nt"
		goWindows := proc.NativeWindows
		if (refPlatform == "nt") != goWindows {
			t.Skipf("平台不同（参考在 %s 上生成，Go 侧 NativeWindows=%v）—— 跳过隐藏窗口对账",
				refPlatform, goWindows)
		}
		// 同平台：Go 侧"是否给 creationflags"必须与参考一致（Linux 上都不给）。
		if refPlatform == "posix" && goWindows {
			t.Error("posix 上不该认为自己是原生 Windows")
		}
	})

	t.Run("decode", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "decode_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			want := mustRecord(t, expected, "decode", id)
			t.Run(id, func(t *testing.T) {
				raw, err := hex.DecodeString(golden.Str(want, "hex"))
				if err != nil {
					t.Fatalf("金标里的 hex 坏了：%v", err)
				}
				got := proc.DecodeOutput(raw)
				if got != golden.Str(want, "text") {
					t.Errorf("解码结果不一致\n  参考: %q\n  Go  : %q\n  字节: %s",
						golden.Str(want, "text"), got, golden.Str(want, "hex"))
				}
			})
		}
	})

	t.Run("run", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "run_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			want := mustRecord(t, expected, "run", id)
			t.Run(id, func(t *testing.T) {
				// 超时在用例里是小数秒（如 0.4）→ 用毫秒精度换算，别用整秒截断。
				opts := proc.Options{Timeout: timeoutOf(c)}
				if golden.Has(c, "input_text") {
					opts.Input = golden.Str(c, "input_text")
				}
				if golden.Bool(c, "check") {
					opts.Check = true
				}
				if golden.Has(c, "env_probe") {
					opts.Env = proc.EnvironWith(map[string]string{"DF_PROC_PROBE": golden.Str(c, "env_probe")})
				}
				if golden.Has(c, "cwd_marker") {
					marker := filepath.Join(t.TempDir(), golden.Str(c, "cwd_marker"))
					if err := os.Mkdir(marker, 0o755); err != nil {
						t.Fatal(err)
					}
					opts.Dir = marker
				}

				res, err := proc.RunText(golden.StrList(c, "args"), opts)
				switch golden.Str(want, "result") {
				case "timeout":
					if !errors.Is(err, proc.ErrTimeout) {
						t.Fatalf("期望超时，拿到 %v", err)
					}
					return
				case "check_error":
					var checkErr *proc.CheckError
					if !errors.As(err, &checkErr) {
						t.Fatalf("期望 *proc.CheckError，拿到 %T（%v）", err, err)
					}
					if checkErr.ReturnCode != int(golden.Int(want, "returncode")) {
						t.Errorf("returncode=%d，参考 %d", checkErr.ReturnCode, golden.Int(want, "returncode"))
					}
					return
				}
				if err != nil {
					t.Fatalf("Go 报错 %v，参考实现成功", err)
				}
				if res.ReturnCode != int(golden.Int(want, "returncode")) {
					t.Errorf("returncode=%d，参考 %d", res.ReturnCode, golden.Int(want, "returncode"))
				}
				if res.Stdout != golden.Str(want, "stdout") {
					t.Errorf("stdout 不一致\n  参考: %q\n  Go  : %q", golden.Str(want, "stdout"), res.Stdout)
				}
				if res.Stderr != golden.Str(want, "stderr") {
					t.Errorf("stderr 不一致\n  参考: %q\n  Go  : %q", golden.Str(want, "stderr"), res.Stderr)
				}
			})
		}
	})
}

func mustRecord(t *testing.T, expected *pyjson.Object, group, id string) *pyjson.Object {
	t.Helper()
	groupObj := golden.Obj(golden.Value(expected, group))
	if groupObj == nil {
		t.Fatalf("expected.json 里没有分组 %q", group)
	}
	record := golden.Obj(golden.Value(groupObj, id))
	if record == nil {
		t.Fatalf("expected.json 的 %s 里没有用例 %q", group, id)
	}
	return record
}

// timeoutOf 从用例里取超时（可能是小数秒，如 0.4）→ time.Duration。
// 金标把数字存成 json.Number，所以按 float 解析（支持 0.4 这种亚秒超时）。
func timeoutOf(c *pyjson.Object) time.Duration {
	raw, ok := c.Get("timeout")
	if !ok {
		return 0
	}
	switch v := raw.(type) {
	case json.Number:
		seconds, err := v.Float64()
		if err != nil {
			return 0
		}
		return time.Duration(seconds * float64(time.Second))
	case float64:
		return time.Duration(v * float64(time.Second))
	default:
		return 0
	}
}
