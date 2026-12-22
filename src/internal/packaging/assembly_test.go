package packaging_test

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/packaging"
)

// 生产装配守卫（金标冻不住装配：金标里的注入点永远是注入的，见 docs §10.4 第 33/43 条）。
func TestProductionDepsHasEveryInjectionPoint(t *testing.T) {
	deps := packaging.System()
	points := []struct {
		name    string
		present bool
	}{
		{"FS", deps.FS != nil},
		{"ReadZip", deps.ReadZip != nil},
		{"Environ", deps.Environ != nil},
		{"Executable", deps.Executable != nil},
		{"ModuleFile", deps.ModuleFile != nil},
		{"Cwd", deps.Cwd != nil},
	}
	if len(points) != 6 {
		t.Fatalf("注入点清单是 6 项，实际 %d 项", len(points))
	}
	for _, point := range points {
		if !point.present {
			t.Errorf("生产装配漏了注入点 %s（缺一个都会给出「看着像成功」的假结论）", point.name)
		}
	}
}

// TestRequirePanicsNamingEveryMissingPoint 逐项 drop → panic 并**点名那一项**。
func TestRequirePanicsNamingEveryMissingPoint(t *testing.T) {
	base := packaging.Deps{
		FS:         emptyFS{},
		ReadZip:    func(string, string) ([]byte, error) { return nil, nil },
		Environ:    func(string) (string, bool) { return "", false },
		Executable: func() string { return "" },
		ModuleFile: func() string { return "" },
		Cwd:        func() string { return "" },
	}
	base.Require()

	drops := []struct {
		name string
		drop func(*packaging.Deps)
	}{
		{"FS", func(d *packaging.Deps) { d.FS = nil }},
		{"ReadZip", func(d *packaging.Deps) { d.ReadZip = nil }},
		{"Environ", func(d *packaging.Deps) { d.Environ = nil }},
		{"Executable", func(d *packaging.Deps) { d.Executable = nil }},
		{"ModuleFile", func(d *packaging.Deps) { d.ModuleFile = nil }},
		{"Cwd", func(d *packaging.Deps) { d.Cwd = nil }},
	}
	for _, item := range drops {
		deps := base
		item.drop(&deps)
		func() {
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("缺 %s 时 Require() 没有 panic", item.name)
					return
				}
				text, _ := recovered.(string)
				if !strings.Contains(text, item.name) {
					t.Errorf("缺 %s 时 panic 的信息没有点名它：%v", item.name, recovered)
				}
			}()
			deps.Require()
		}()
	}
}

// TestSystemFindsRealBundleInTempTree 真文件系统那一半（**只用临时目录**，不碰仓库）。
//
// 这一条同时是"只读"的判据：跑完临时目录里**一个字节都没变**（除了测试自己建的那三样）。
func TestSystemFindsRealBundleInTempTree(t *testing.T) {
	root := t.TempDir()
	zipPath := filepath.Join(root, "deployfix-engine-9.9.9.zip")
	writeZip(t, zipPath, "bundle.json", `{"version": "9.9.9"}`)
	dirPath := filepath.Join(root, "engine-dir")
	if err := os.MkdirAll(dirPath, 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(dirPath, "bundle.json"),
		[]byte(`{"version": "1.0.0"}`), 0o644); err != nil {
		t.Fatalf("写清单失败：%v", err)
	}

	deps := packaging.System()
	deps.Cwd = func() string { return root }
	deps.Executable = func() string { return "" }
	deps.ModuleFile = func() string { return "" }
	deps.Environ = func(string) (string, bool) { return "", false }

	found := deps.FindEngineBundle(packaging.FindOptions{UseRoots: true, Roots: []string{zipPath}})
	path, _ := found.Get("path")
	version, _ := found.Get("version")
	if path != zipPath || version != "9.9.9" {
		t.Errorf("该找到临时目录里的 zip：path=%v version=%v", path, version)
	}

	only := deps.FindEngineBundle(packaging.FindOptions{
		UseRoots: true, Roots: []string{filepath.Join(root, "nope")},
		Extra: []string{dirPath}})
	extra, _ := only.Get("path")
	if extra != dirPath {
		t.Errorf("extra 里的目录候选该被找到：%v", extra)
	}

	// 只读判据：临时目录里只有测试自己建的那三样（zip + 目录 + 目录里的清单）。
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("读临时目录失败：%v", err)
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if strings.Join(names, ",") != "deployfix-engine-9.9.9.zip,engine-dir" {
		t.Errorf("临时目录多了东西（这一层该是只读的）：%v", names)
	}
}

// TestVersionOfZipAndDir 两条 version 读法（真 zip 用标准库造在临时目录里）。
func TestVersionOfZipAndDir(t *testing.T) {
	root := t.TempDir()
	zipPath := filepath.Join(root, "engine.zip")
	writeZip(t, zipPath, "bundle.json", `{"version": "2.0.0"}`)
	deps := packaging.System()
	if got := deps.VersionOf(zipPath); got != "2.0.0" {
		t.Errorf("zip 版本读错：%q", got)
	}
	if got := deps.VersionOf(filepath.Join(root, "nope.zip")); got != "" {
		t.Errorf("读不了该给空串：%q", got)
	}
}

func writeZip(t *testing.T, path string, name string, content string) {
	t.Helper()
	handle, err := os.Create(path)
	if err != nil {
		t.Fatalf("建 zip 失败：%v", err)
	}
	writer := zip.NewWriter(handle)
	entry, err := writer.Create(name)
	if err != nil {
		t.Fatalf("写条目失败：%v", err)
	}
	if _, err := entry.Write([]byte(content)); err != nil {
		t.Fatalf("写内容失败：%v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("关 zip 失败：%v", err)
	}
	if err := handle.Close(); err != nil {
		t.Fatalf("关文件失败：%v", err)
	}
}
