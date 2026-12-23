package install_test

import (
	"bytes"
	"strings"
	"testing"

	"deployfix/src/internal/install"
)

// install/main.go（`installer.main` / `client_installer.main` 的**包内命令体**）的守卫单测。
//
// 与 release 那一份同一口径：子命令分派 / 旗标 / 退出码 / **文案逐字** /
// **闸门不是后门**（命令体走的是生产原语）。

func closedInstallDeps() install.Deps {
	return install.System(install.SystemOptions{GateEnv: func(string) string { return "" }})
}

func TestRunEngineMainDispatch(t *testing.T) {
	engine := closedInstallDeps()
	cases := []struct {
		name string
		args []string
		want int
	}{
		{"没有子命令", nil, 2},
		{"未知子命令", []string{"instal"}, 2},
		{"install 缺 --bundle", []string{"install"}, 2},
		{"install 未知旗标", []string{"install", "--bundle", "/tmp/x", "--nope"}, 2},
		{"uninstall 未知旗标", []string{"uninstall", "--purge", "--wat"}, 2},
	}
	for _, item := range cases {
		buffer := &bytes.Buffer{}
		if got := install.RunEngineMain(engine, item.args, buffer); got != item.want {
			t.Errorf("%s：退出码 %d，期望 %d（输出 %q）", item.name, got, item.want, buffer.String())
		}
		if !strings.Contains(buffer.String(), "用法错误") {
			t.Errorf("%s：没有「用法错误」文案：%q", item.name, buffer.String())
		}
	}
}

func TestRunClientMainDispatchAndStatus(t *testing.T) {
	engine := closedInstallDeps()
	buffer := &bytes.Buffer{}
	if code := install.RunClientMain(engine, nil, buffer); code != 2 {
		t.Errorf("没有子命令应当回 2，实得 %d", code)
	}
	buffer.Reset()
	if code := install.RunClientMain(engine, []string{"unstall"}, buffer); code != 2 {
		t.Errorf("未知子命令应当回 2，实得 %d", code)
	}
	// `status` 只读：一个空目录 ⇒ 「未安装（检查位置：…）」+ 退出码 1（参考实现的口径）。
	buffer.Reset()
	code := install.RunClientMain(engine, []string{"status", "--root", t.TempDir()}, buffer)
	if code != 1 || !strings.Contains(buffer.String(), "未安装（检查位置：") {
		t.Errorf("status 未安装：rc=%d 输出=%q", code, buffer.String())
	}
	// `engine status` **恒** JSON（没有 `--json` 开关），且**恒**回 0。
	buffer.Reset()
	if code := install.RunEngineMain(engine, []string{"status", "--root", t.TempDir()}, buffer); code != 0 {
		t.Errorf("engine status 应当恒回 0，实得 %d（%q）", code, buffer.String())
	}
	if !strings.Contains(buffer.String(), "{") {
		t.Errorf("engine status 没打 JSON：%q", buffer.String())
	}
}

// `--from-uv` 那条路在**闸门关着**时响亮回"未执行"（第十二批 V 轨之前它回的是
// "未迁移"；现在 `provision_runtime_with_uv` 已落地，闸门成了唯一那道"这一步没做"）。
func TestRunEngineMainFromUVStaysLoud(t *testing.T) {
	engine := closedInstallDeps()
	buffer := &bytes.Buffer{}
	bundle := t.TempDir() // 目录存在 ⇒ 先过 `plan_install` 的"分发包在不在"
	code := install.RunEngineMain(engine,
		[]string{"install", "--bundle", bundle, "--from-uv", "--root", t.TempDir()}, buffer)
	if code == 0 {
		t.Fatalf("--from-uv 竟然成功了（= 静默假成功）：%q", buffer.String())
	}
	// 关着写闸门时更早的一道闸门会先响（那也是"未执行"的形状）——
	// 这里只断言"没有静默成功、且说了为什么"。
	text := buffer.String()
	if !strings.Contains(text, "✗ ") || !strings.Contains(text, "闸门未开") {
		t.Errorf("没有响亮回错：%q", text)
	}
}
