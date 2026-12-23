package linux_test

import (
	"bytes"
	"strings"
	"testing"

	"deployfix/src/internal/install/linux"
)

// linux/main.go（`linux_package.main` 的**包内命令体**）的守卫单测。
//
// 与 `install/main_internal_test.go` / `release/main_internal_test.go` 同一口径：
// 子命令分派 / 旗标 / 退出码 / **闸门不是后门**（命令体走的是生产原语）。
// 三条成功分支的**文案逐字**对齐 `python-reference/src/deployfix/linux_package.py:798-877`，
// 那部分由金标域 `linux_package`（91 条判据用例）与真机验收兜底。

func closedLinuxDeps() linux.Deps {
	return linux.System(linux.SystemOptions{GateEnv: func(string) string { return "" }})
}

func TestRunMainDispatch(t *testing.T) {
	deps := closedLinuxDeps()
	cases := []struct {
		name string
		args []string
	}{
		{"没有子命令", nil},
		{"未知子命令", []string{"buildt"}},
		{"build 缺位置参数", []string{"build"}},
		{"build 未知旗标", []string{"build", "/tmp/payload", "--nope"}},
		{"build 旗标缺值", []string{"build", "/tmp/payload", "--out"}},
		{"appimage 缺位置参数", []string{"appimage", "--json"}},
		{"appimage 未知旗标", []string{"appimage", "/tmp/payload", "--wat"}},
		{"inspect 缺位置参数", []string{"inspect"}},
		{"inspect 未知旗标", []string{"inspect", "/tmp/x.deb", "--json"}},
	}
	for _, item := range cases {
		buffer := &bytes.Buffer{}
		if got := linux.RunMain(deps, item.args, buffer); got != 2 {
			t.Errorf("%s：退出码 %d，期望 2（输出 %q）", item.name, got, buffer.String())
		}
		if !strings.Contains(buffer.String(), "用法错误") {
			t.Errorf("%s：没有「用法错误」文案：%q", item.name, buffer.String())
		}
	}
}

// 闸门关着时 `build` / `appimage` 必须**响亮**回"未执行"，不许静默假成功。
func TestRunMainBuildAndAppImageStayLoud(t *testing.T) {
	deps := closedLinuxDeps()
	payload := t.TempDir()
	for _, args := range [][]string{
		{"build", payload},
		{"appimage", payload},
		{"build", payload, "--json"},
		{"appimage", payload, "--json", "--allow-unpinned-runtime"},
	} {
		buffer := &bytes.Buffer{}
		code := linux.RunMain(deps, args, buffer)
		if code == 0 {
			t.Fatalf("%v 竟然成功了（= 静默假成功）：%q", args, buffer.String())
		}
		text := buffer.String()
		if !strings.Contains(text, "✗ ") || !strings.Contains(text, "闸门未开") {
			t.Errorf("%v：没有响亮回错：%q", args, text)
		}
	}
}

// `inspect` 只读；找不到文件（或缺 dpkg-deb）时必须回 1，不许回 0。
func TestRunMainInspectMissingFileFails(t *testing.T) {
	buffer := &bytes.Buffer{}
	code := linux.RunMain(closedLinuxDeps(),
		[]string{"inspect", t.TempDir() + "/nope.deb"}, buffer)
	if code != 1 {
		t.Errorf("inspect 找不到文件应当回 1，实得 %d（%q）", code, buffer.String())
	}
}
