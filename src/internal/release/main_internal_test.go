package release_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/release"
)

// release/main.go（`release.main` / `release_repo.main` 的**包内命令体**）的守卫单测。
//
// 只钉"接线时最容易接错"的那几档：子命令分派、位置参数与旗标、退出码、
// **文案逐字**、以及"闸门真的还在生效"（命令体不是绕过闸门的后门）。

func closedReleaseDeps() release.Deps {
	return release.System(release.SystemOptions{GateEnv: func(string) string { return "" }})
}

func TestRunMainDispatchAndExitCodes(t *testing.T) {
	engine := closedReleaseDeps()
	cases := []struct {
		name string
		args []string
		want int
	}{
		{"没有子命令", nil, 2},
		{"未知子命令", []string{"pubish"}, 2},
		{"publish 缺位置参数", []string{"publish"}, 2},
		{"publish 未知旗标", []string{"publish", "a.zip", "--nope"}, 2},
		{"publish file-count 不是整数", []string{"publish", "a.zip", "--file-count", "x"}, 2},
		{"verify 缺 --sha256", []string{"verify", "a.zip"}, 2},
		{"check 未知旗标", []string{"check", "--wat"}, 2},
	}
	for _, item := range cases {
		buffer := &bytes.Buffer{}
		if got := release.RunMain(engine, item.args, buffer, release.MainOptions{}); got != item.want {
			t.Errorf("%s：退出码 %d，期望 %d（输出：%q）", item.name, got, item.want, buffer.String())
		}
		if !strings.Contains(buffer.String(), "用法错误") {
			t.Errorf("%s：没有「用法错误」文案：%q", item.name, buffer.String())
		}
	}
}

// `verify` 这条**不带闸门**（它只读文件 + 算哈希）：文案与退出码照着参考实现。
func TestRunMainVerifyWording(t *testing.T) {
	engine := closedReleaseDeps()
	home := t.TempDir()
	sample := filepath.Join(home, "sample.bin")
	if err := os.WriteFile(sample, []byte("deployfix"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 期望值为空 = **拒绝**（宁失败不放行），文案逐字。
	buffer := &bytes.Buffer{}
	code := release.RunMain(engine, []string{"verify", sample, "--sha256", ""}, buffer,
		release.MainOptions{})
	if code != 1 {
		t.Errorf("空期望值应当回 1，实得 %d（%q）", code, buffer.String())
	}
	if !strings.Contains(buffer.String(), "✗ 清单里没有 sha256：拒绝安装未校验的包") {
		t.Errorf("文案不对：%q", buffer.String())
	}
	// 正确哈希 → ✓ + 0。
	want, err := release.SHA256File(sample)
	if err != nil {
		t.Fatal(err)
	}
	buffer.Reset()
	if code := release.RunMain(engine, []string{"verify", sample, "--sha256", want}, buffer,
		release.MainOptions{}); code != 0 {
		t.Errorf("正确哈希应当回 0，实得 %d（%q）", code, buffer.String())
	}
	if !strings.Contains(buffer.String(), "✓ sha256 校验通过（"+want[:16]+"…）") {
		t.Errorf("文案不对：%q", buffer.String())
	}
}

// `check` 走的是**真闸门**（不是后门）：网络闸门关着时必须响亮回"未执行"。
func TestRunMainCheckRespectsNetworkGate(t *testing.T) {
	engine := closedReleaseDeps()
	buffer := &bytes.Buffer{}
	code := release.RunMain(engine, []string{"check", "--url", "https://example.invalid/v.json"},
		buffer, release.MainOptions{})
	if code != 1 {
		t.Fatalf("网络闸门关着应当回 1，实得 %d（%q）", code, buffer.String())
	}
	if !strings.Contains(buffer.String(), release.EnvAllowNetwork) {
		t.Errorf("没有点名网络闸门：%q", buffer.String())
	}
	if release.NetworkCalls() != 0 || release.WriteCalls() != 0 {
		t.Errorf("关着闸门还碰了原语：network=%d write=%d",
			release.NetworkCalls(), release.WriteCalls())
	}
}

func TestRunMainRepoDispatchAndInspect(t *testing.T) {
	engine := closedReleaseDeps()
	buffer := &bytes.Buffer{}
	if code := release.RunMainRepo(engine, nil, buffer); code != 2 {
		t.Errorf("没有子命令应当回 2，实得 %d", code)
	}
	if code := release.RunMainRepo(engine, []string{"buidl"}, buffer); code != 2 {
		t.Errorf("未知子命令应当回 2，实得 %d", code)
	}
	buffer.Reset()
	if code := release.RunMainRepo(engine, []string{"build"}, buffer); code != 2 {
		t.Errorf("build 没给 .deb 应当回 2，实得 %d", code)
	}
	// `inspect` 一个不存在的仓库：`x 找不到 …` + 退出码 1（参考实现的口径）。
	buffer.Reset()
	code := release.RunMainRepo(engine, []string{"inspect", filepath.Join(t.TempDir(), "nope")},
		buffer)
	if code != 1 || !strings.Contains(buffer.String(), "x 找不到 ") {
		t.Errorf("inspect 不存在的仓库：rc=%d 输出=%q", code, buffer.String())
	}
}
