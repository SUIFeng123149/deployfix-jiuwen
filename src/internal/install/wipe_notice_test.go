package install_test

// wipe_notice_test.go —— v0.56.183：**覆盖安装会删掉什么，必须在预演里说清楚**。
//
// 现场（2026-12-04，用户报「开始菜单和工具文件夹中的妙手还指向 .178」查下去撞到的）：
// install-client 检测到既有安装会先清空整个安装根，用户放在根里的 DeployFix.exe.bak178
// 被一并删掉，而 --dry-run 的计划里一个字都没提。
//
// 两条判据：
//  ① 预演必须点名「整根清空 + 其中哪些不是本次安装铺的」（用户能在动手前停手）；
//  ② 干净的目标目录**不许**凭空多一句（否则每台新装的机器都被吓一次）。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/install"
)

// TestPlanWarnsAboutForeignFilesInExistingInstall 既有安装根里有用户自己的文件 ⇒ 计划里要指名。
func TestPlanWarnsAboutForeignFilesInExistingInstall(t *testing.T) {
	deps := openInstallDeps()
	root := filepath.Join(t.TempDir(), "inst")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("造安装根：%v", err)
	}
	// 伪装成「妙手装过一次」：清单 + 一个用户自己的备份。
	if err := os.WriteFile(filepath.Join(root, install.ManifestName), []byte("{}"), 0o644); err != nil {
		t.Fatalf("写清单：%v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "DeployFix.exe.bak178"), []byte("old"), 0o644); err != nil {
		t.Fatalf("写备份：%v", err)
	}
	notice, worth := install.WipeNoticeFor(deps, root)
	if !worth {
		t.Fatal("既有安装根里的东西应当被预演出来（worth=false ⇒ 计划里不会提）")
	}
	if notice.Entries != 2 {
		t.Fatalf("条目数 %d，期望 2", notice.Entries)
	}
	if len(notice.Foreign) != 1 || notice.Foreign[0] != "DeployFix.exe.bak178" {
		t.Fatalf("非本次安装铺的条目应当是用户那份备份，实际 %v", notice.Foreign)
	}
	line := notice.Describe(root)
	for _, want := range []string{"清空整个安装根", "DeployFix.exe.bak178", "--root"} {
		if !strings.Contains(line, want) {
			t.Errorf("这句话里缺 %q：%s", want, line)
		}
	}
}

// TestPlanIsSilentForFreshTarget 没有既有安装 ⇒ 一句都不多说。
func TestPlanIsSilentForFreshTarget(t *testing.T) {
	deps := openInstallDeps()
	root := filepath.Join(t.TempDir(), "fresh")
	if _, worth := install.WipeNoticeFor(deps, root); worth {
		t.Fatal("目标不存在时不该报「会清空」（那会把新装的用户吓一次）")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("造目录：%v", err)
	}
	if _, worth := install.WipeNoticeFor(deps, root); worth {
		t.Fatal("空目录时不该报「会清空」")
	}
}

// TestPlanListsOwnFilesAsNotForeign 我们自己铺的文件不算"用户的东西"。
func TestPlanListsOwnFilesAsNotForeign(t *testing.T) {
	deps := openInstallDeps()
	root := filepath.Join(t.TempDir(), "ours")
	if err := os.MkdirAll(filepath.Join(root, install.AppDir), 0o755); err != nil {
		t.Fatalf("造 app/：%v", err)
	}
	for _, name := range []string{install.ManifestName, install.LogName, "DeployFix.vbs", "README.txt",
		"DeployFix-Jiuwen.vbs", "DeployFix-Jiuwen.cmd"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o644); err != nil {
			t.Fatalf("写 %s：%v", name, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, install.ManifestName), []byte("{}"), 0o644); err != nil {
		t.Fatalf("写 %s：%v", install.ManifestName, err)
	}
	notice, worth := install.WipeNoticeFor(deps, root)
	if !worth {
		t.Fatal("既有安装根应当被预演出来")
	}
	if len(notice.Foreign) != 0 {
		t.Fatalf("本安装器自己铺的文件不算「非本次安装」：%v", notice.Foreign)
	}
	if line := notice.Describe(root); strings.Contains(line, "不是本次安装铺设的") {
		t.Fatalf("没有外来文件时不该说这句话：%s", line)
	}
	if !install.ClientLooksLikeOurInstall(deps, root) {
		t.Fatal("参赛版启动器应当能被识别为本安装器留下的文件")
	}
}
