package install_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/install"
)

// openInstallDeps 闸门全开的生产装配（判据要真写盘，所以只落在 `t.TempDir()` 里）。
func openInstallDeps() install.Deps {
	return install.System(install.SystemOptions{GateEnv: func(string) string { return "1" }})
}

// clientPayloadFixture 造一个最小的客户端产物目录（一个可执行的 `DeployFix`）。
func clientPayloadFixture(t *testing.T, marker string) string {
	t.Helper()
	source := filepath.Join(t.TempDir(), "payload")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatalf("造产物目录：%v", err)
	}
	script := "#!/bin/sh\necho " + marker + "\n"
	if err := os.WriteFile(filepath.Join(source, "DeployFix"), []byte(script), 0o755); err != nil {
		t.Fatalf("造产物：%v", err)
	}
	return source
}

func TestClientStatusStaysCleanAfterKeepRootUpdate(t *testing.T) {
	deps := openInstallDeps()
	root := filepath.Join(t.TempDir(), "inst")

	first := clientPayloadFixture(t, "old")
	if _, err := install.ClientInstall(deps, first, install.ClientInstallOptions{
		Root: root, Force: true, Verify: false, Timeout: 300}); err != nil {
		t.Fatalf("第一次安装：%v", err)
	}

	engineZip := filepath.Join(root, install.EngineBundleName)
	if err := os.WriteFile(engineZip, []byte("PK\x03\x04-old-engine"), 0o644); err != nil {
		t.Fatalf("铺 engine.zip：%v", err)
	}

	// 更新器的"改名换位"：旧 `app/` 让位，然后 `keep_root=True` 再装一次。
	if err := os.Rename(filepath.Join(root, install.AppDir),
		filepath.Join(root, install.AppDir+".old-0.0.1")); err != nil {
		t.Fatalf("旧 app/ 让位：%v", err)
	}
	second := clientPayloadFixture(t, "new")
	if _, err := install.ClientInstall(deps, second, install.ClientInstallOptions{
		Root: root, Force: true, Verify: false, Timeout: 300, KeepRoot: true}); err != nil {
		t.Fatalf("keep_root 更新：%v", err)
	}

	// 更新完再把引擎分发包换成新版（用户/脚本都会这么做）。
	if err := os.WriteFile(engineZip, []byte("PK\x03\x04-new-engine"), 0o644); err != nil {
		t.Fatalf("覆盖 engine.zip：%v", err)
	}

	status := install.ClientStatus(deps, root)
	changedCount := statusIntForTest(t, status, "changed_count")
	if changedCount != 0 {
		changed, _ := status.Get("changed")
		t.Fatalf("keep_root 更新后用户什么都没改，changed_count 必须是 0，实得 %d（changed=%v）",
			changedCount, changed)
	}

	raw, err := os.ReadFile(filepath.Join(root, install.ManifestName))
	if err != nil {
		t.Fatalf("读清单：%v", err)
	}
	var manifest struct {
		Files     map[string]string `json:"files"`
		FileCount int               `json:"file_count"`
		SizeBytes int64             `json:"size_bytes"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("解清单：%v", err)
	}
	for _, forbidden := range []string{install.ManifestName, install.EngineBundleName} {
		if _, ok := manifest.Files[forbidden]; ok {
			t.Errorf("清单的 files 表里不该有 %s：%v", forbidden, manifest.Files)
		}
	}
	if manifest.FileCount != len(manifest.Files) {
		t.Errorf("file_count(%d) 应当等于 files 表条数(%d)", manifest.FileCount, len(manifest.Files))
	}

	buffer := &bytes.Buffer{}
	if code := install.RunClientMain(deps, []string{"status", "--root", root}, buffer); code != 0 {
		t.Fatalf("status 应当回 0，实得 %d（%q）", code, buffer.String())
	}
	text := buffer.String()
	want := fmt.Sprintf("｜%d 个文件｜%.1f MB", manifest.FileCount, float64(manifest.SizeBytes)/1048576.0)
	if !strings.Contains(text, want) {
		t.Errorf("status 那一行应当印 %q，实得 %q", want, text)
	}
	if strings.Contains(text, "｜0 个文件｜0.0 MB") {
		t.Errorf("status 把 file_count/size_bytes 印成了 0（installPyInt 又漏了 json.Number？）：%q", text)
	}
}

func TestClientOverwriteExistingVariantInstall(t *testing.T) {
	deps := openInstallDeps()
	root := filepath.Join(t.TempDir(), "inst")
	first := clientPayloadFixture(t, "old")
	if _, err := install.ClientInstall(deps, first, install.ClientInstallOptions{
		Root: root, Verify: false, Timeout: 300}); err != nil {
		t.Fatalf("第一次安装：%v", err)
	}
	for _, name := range []string{"DeployFix-Jiuwen.cmd", "DeployFix-Jiuwen.vbs"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("variant"), 0o644); err != nil {
			t.Fatalf("铺参赛版启动器 %s：%v", name, err)
		}
	}
	second := clientPayloadFixture(t, "new")
	if _, err := install.ClientInstall(deps, second, install.ClientInstallOptions{
		Root: root, Verify: false, Timeout: 300}); err != nil {
		t.Fatalf("覆盖既有参赛版安装：%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, install.ManifestName)); err != nil {
		t.Fatalf("覆盖安装后缺少安装清单：%v", err)
	}
}

// statusIntForTest 从 `ClientStatus` 的载荷里取一个整数（判据自己数，不借被测函数）。
func statusIntForTest(t *testing.T, obj interface{ Get(string) (any, bool) }, key string) int64 {
	t.Helper()
	value, _ := obj.Get(key)
	switch typed := value.(type) {
	case int:
		return int64(typed)
	case int64:
		return typed
	case float64:
		return int64(typed)
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			t.Fatalf("%s 不是整数：%v", key, value)
		}
		return parsed
	default:
		t.Fatalf("%s 的类型没料到：%T（%v）", key, value, value)
		return 0
	}
}
