package artifacts_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"deployfix/src/internal/artifacts"
)

// 金标覆盖"参考实现观测到的行为"；这里补**边界与不变量**。

func TestArchKeyFallsBackToRuntime(t *testing.T) {
	got := artifacts.ArchKey("")
	want := map[string]string{"amd64": "x86_64", "arm64": "arm64", "386": "386", "arm": "arm"}[runtime.GOARCH]
	if want == "" {
		t.Skipf("未知 GOARCH=%s，跳过", runtime.GOARCH)
	}
	if got != want {
		t.Fatalf("ArchKey(\"\") = %q，期望 %q（GOARCH=%s）", got, want, runtime.GOARCH)
	}
}

func TestPlatformKeyUnknownStaysAsIs(t *testing.T) {
	if got := artifacts.PlatformKey("plan9", "mips"); got != "plan9-mips" {
		t.Fatalf("未知系统/架构应原样拼接，拿到 %q", got)
	}
}

func TestNormalizePlatformKeepsBareSystemUntouched(t *testing.T) {
	// 与 Python 一致的怪癖：没有 `-` 的键不做系统词表归一（`darwin` 不会被映成 `macos`）
	if got := artifacts.NormalizePlatform("darwin"); got != "darwin" {
		t.Fatalf("NormalizePlatform(\"darwin\") = %q，期望原样 \"darwin\"", got)
	}
}

func TestArtifactNameKeepsBackwardCompatibleShape(t *testing.T) {
	// 已知债 D5 的取舍：**不加 arch 段**（加了会破坏兼容）。名字形状钉在这里防回归。
	got, err := artifacts.ArtifactName("client", "0.56.53", "windows-x86_64", "")
	if err != nil {
		t.Fatal(err)
	}
	if got != "deployfix-client-windows-x86_64-0.56.53.zip" {
		t.Fatalf("产物名变了（会破坏兼容）：%q", got)
	}
	if strings.Count(got, "-") != 4 {
		t.Fatalf("段数不对（product-kind-platform-arch-version 之外的段是多余的）：%q", got)
	}
}

func TestArtifactPathIsIdempotentWhenAlreadyArtifactsDir(t *testing.T) {
	base := t.TempDir()
	artifactsDir := filepath.Join(base, "dist", "artifacts")
	if err := os.MkdirAll(artifactsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := artifacts.ArtifactPath("engine", "0.56.53", "", "", artifactsDir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(got, "dist") != 1 {
		t.Fatalf("在 dist/artifacts 下又叠了一层：%q", got)
	}
	if filepath.Base(got) != "deployfix-engine-0.56.53.zip" {
		t.Fatalf("产物名不对：%q", got)
	}
}

func TestArtifactsDirPathAndBuildPathUseCwdWhenRootEmpty(t *testing.T) {
	got := artifacts.ArtifactsDirPath("")
	if !strings.HasSuffix(filepath.ToSlash(got), "dist/artifacts") {
		t.Fatalf("缺省 root 应当用当前目录：%q", got)
	}
	buildPath := artifacts.BuildPath("client", "linux-x86_64", "")
	if !strings.HasSuffix(filepath.ToSlash(buildPath), "dist/build/client-linux-x86_64") {
		t.Fatalf("中间目录不对：%q", buildPath)
	}
}

func TestFindArtifactsVersionAcceptsVPrefix(t *testing.T) {
	repo := t.TempDir()
	dir := filepath.Join(repo, "dist", "artifacts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"deployfix-client-linux-x86_64-0.56.52.zip",
		"deployfix-client-linux-x86_64-0.56.53.zip",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	found, err := artifacts.FindArtifacts("client", repo, "v0.56.53")
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || filepath.Base(found[0]) != "deployfix-client-linux-x86_64-0.56.53.zip" {
		t.Fatalf("带 v 前缀的版本过滤不对：%v", found)
	}
}

func TestFindArtifactsSkipsDirectories(t *testing.T) {
	repo := t.TempDir()
	dir := filepath.Join(repo, "dist", "artifacts")
	if err := os.MkdirAll(filepath.Join(dir, "deployfix-client-linux-x86_64-0.56.53.zip"), 0o755); err != nil {
		t.Fatal(err)
	}
	found, err := artifacts.FindArtifacts("client", repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 0 {
		t.Fatalf("目录不该被当产物：%v", found)
	}
}

func TestSummaryKindsIsACopy(t *testing.T) {
	first := artifacts.Summary()
	kinds, _ := first["kinds"].([]string)
	if len(kinds) > 0 {
		kinds[0] = "tampered"
	}
	if artifacts.Kinds[0] == "tampered" {
		t.Fatal("Summary() 泄漏了内部切片（调用方改了会污染包状态）")
	}
}
