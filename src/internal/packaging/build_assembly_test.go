package packaging_test

import (
	"archive/zip"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/install/linux"
	"deployfix/src/internal/packaging"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/verify"
)

// 构建面的装配守卫（逐项点名）——
// 一个注入点没接上就是**假判据**（缺 `Zip` 会产出一个空 zip、缺 `Clock` 会让清单时间恒为 0、
// 缺 `Run` 会把"没自检"伪装成"自检通过"），所以这里既钉"全接上"，也钉"少一个必须点名 panic"。
//
// **与 `find_engine_bundle` 那张表分开**：查找面 6 个注入点、**只读、没有闸门**；
// 构建面 9 个注入点、会写盘会起自检子进程、两道闸门。

// TestSystemBuildHasEveryInjectionPoint 生产装配 9 项逐项非 nil。
func TestSystemBuildHasEveryInjectionPoint(t *testing.T) {
	system := packaging.SystemBuild(packaging.BuildOptions{GateEnv: func(string) string { return "" }})
	checks := []struct {
		name  string
		value any
	}{
		{"FS", system.FS}, {"Zip", system.Zip}, {"Run", system.Run},
		{"Environ", system.Environ}, {"Which", system.Which}, {"Clock", system.Clock},
		{"Executable", system.Executable}, {"Version", system.Version}, {"GateEnv", system.GateEnv},
	}
	if len(checks) != packaging.BuildInjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), packaging.BuildInjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
}

// TestSystemBuildRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
func TestSystemBuildRequireNamesEveryMissingPoint(t *testing.T) {
	base := packaging.SystemBuild(packaging.BuildOptions{GateEnv: func(string) string { return "" }})
	drops := []struct {
		name string
		drop func(d *packaging.BuildDeps)
	}{
		{"FS", func(d *packaging.BuildDeps) { d.FS = nil }},
		{"Zip", func(d *packaging.BuildDeps) { d.Zip = nil }},
		{"Run", func(d *packaging.BuildDeps) { d.Run = nil }},
		{"Environ", func(d *packaging.BuildDeps) { d.Environ = nil }},
		{"Which", func(d *packaging.BuildDeps) { d.Which = nil }},
		{"Clock", func(d *packaging.BuildDeps) { d.Clock = nil }},
		{"Executable", func(d *packaging.BuildDeps) { d.Executable = nil }},
		{"Version", func(d *packaging.BuildDeps) { d.Version = nil }},
		{"GateEnv", func(d *packaging.BuildDeps) { d.GateEnv = nil }},
	}
	if len(drops) != packaging.BuildInjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 BuildInjectionPointCount（%d）不一致",
			len(drops), packaging.BuildInjectionPointCount())
	}
	for _, drop := range drops {
		func() {
			broken := base
			drop.drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("drop %s 之后 Require() 没有 panic（= 假判据的入口）", drop.name)
					return
				}
				message := ""
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message, _ = recovered.(string)
				}
				if !strings.Contains(message, drop.name) {
					t.Errorf("drop %s 的 panic 没有点名它：%s", drop.name, message)
				}
			}()
			broken.Require()
		}()
	}
}

// TestBuildGateConstantsAreByteIdentical 子进程那道与全仓库**逐字节相同**；
// 本层新增的写闸门与**既有的每一道都不同名**。
func TestBuildGateConstantsAreByteIdentical(t *testing.T) {
	pairs := []struct {
		what string
		got  string
		want string
	}{
		{"subprocess vs verify", packaging.EnvAllowSubprocess, verify.EnvAllowSubprocess},
		{"subprocess vs tools", packaging.EnvAllowSubprocess, tools.EnvAllowSubprocess},
		{"subprocess vs selfcheck", packaging.EnvAllowSubprocess, selfcheck.EnvAllowSubprocess},
		{"subprocess vs linux", packaging.EnvAllowSubprocess, linux.EnvAllowSubprocess},
	}
	for _, pair := range pairs {
		if pair.got != pair.want {
			t.Errorf("闸门名不一致（%s）：packaging=%q 对方=%q", pair.what, pair.got, pair.want)
		}
	}
	if packaging.EnvAllowWrite == "" {
		t.Fatal("本层新增的写闸门常量不能为空")
	}
	if packaging.EnvAllowWrite == packaging.EnvAllowSubprocess ||
		packaging.EnvAllowWrite == verify.EnvAllowNetwork ||
		packaging.EnvAllowWrite == selfcheck.EnvAllowWrite ||
		packaging.EnvAllowWrite == linux.EnvAllowWrite {
		t.Errorf("写闸门与别的闸门撞名：%s（撞名 = 两道闸门联动）", packaging.EnvAllowWrite)
	}
	if !strings.HasPrefix(packaging.EnvAllowWrite, "DEPLOYFIX_") ||
		!strings.Contains(packaging.EnvAllowWrite, "_ALLOW_") {
		t.Errorf("新增闸门命名不在家族里：%s", packaging.EnvAllowWrite)
	}
}

// TestBuildGateClosedNeverTouchesPrimitives 闸门关着时**一个字节都不写盘、一个进程都不起**，
// 而且措辞是"这一步没做"（点名环境变量）。
func TestBuildGateClosedNeverTouchesPrimitives(t *testing.T) {
	packaging.ResetSentinels()
	system := packaging.SystemBuild(packaging.BuildOptions{GateEnv: func(string) string { return "" }})
	root := t.TempDir()

	target := filepath.Join(root, "bundle")
	if err := system.FS.MkdirAll(target); err == nil {
		t.Error("闸门关着时 FS.MkdirAll 没有如实回错")
	} else if !strings.Contains(err.Error(), packaging.EnvAllowWrite) {
		t.Errorf("写闸门关着的错误没有点名环境变量：%v", err)
	}
	if _, err := system.Zip.Create(filepath.Join(root, "x.zip"), packaging.ZipDeflated); err == nil {
		t.Error("闸门关着时 Zip.Create 没有如实回错")
	} else if !strings.Contains(err.Error(), packaging.EnvAllowWrite) {
		t.Errorf("zip 也走写闸门，错误里没点名它：%v", err)
	}
	if _, err := system.Run([]string{"python3", "-m", "deployfix", "version"},
		packaging.RunOptions{}); err == nil {
		t.Error("闸门关着时 Run 没有如实回错")
	} else if !strings.Contains(err.Error(), packaging.EnvAllowSubprocess) {
		t.Errorf("子进程闸门关着的错误没有点名环境变量：%v", err)
	}
	_, err := system.BuildBundle(packaging.BuildBundleOptions{OutDir: target,
		RepoRoot: root, SitePackages: root})
	if err == nil {
		t.Fatal("闸门关着时 BuildBundle 竟然没报错")
	}
	if !strings.Contains(err.Error(), packaging.EnvAllowWrite) {
		t.Errorf("闸门关着时 BuildBundle 的错误没有点名闸门：%v", err)
	}
	if _, statErr := os.Stat(target); statErr == nil {
		t.Error("写闸门关着却真的落了盘")
	}
	if calls := packaging.WriteCalls(); calls != 0 {
		t.Errorf("闸门关着却写了 %d 次盘（落痕哨兵）", calls)
	}
	if calls := packaging.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着却起了 %d 个进程（落痕哨兵）", calls)
	}
}

// TestBuildBundleRealTempDir 闸门**开着**时在临时目录里**真跑一遍**：
// 分发包目录 → 清单（键序 + 树哈希）→ zip（条目顺序 + 权限位）。
//
// 这是 `build_bundle` 整体编排的唯一真机证据（它的**分维**已经在
// `testdata/golden/linux_package` 里冻住了：闭包 / 取文件 / 树哈希 / 清单键序 /
// 干净环境自检 / zip 条目）。这里**不起子进程**（`Verify=false`）、**不出网**、
// **只碰 `t.TempDir()`**（§10.4 第 55 条）。
func TestBuildBundleRealTempDir(t *testing.T) {
	packaging.ResetSentinels()
	root := t.TempDir()
	site := filepath.Join(root, "site-packages")
	src := filepath.Join(root, "src", "deployfix")
	out := filepath.Join(root, "out")

	writeFile(t, filepath.Join(root, "uv.lock"), "version = 1\n\n"+
		"[[package]]\nname = \"deployfix\"\nversion = \"0.1.0\"\ndependencies = [\n"+
		"    { name = \"fastapi\" },\n]\n\n"+
		"[[package]]\nname = \"fastapi\"\nversion = \"0.115.0\"\n")
	writeFile(t, filepath.Join(root, "pyproject.toml"),
		"[project]\nname = \"deployfix\"\nrequires-python = \">=3.10\"\n")
	writeFile(t, filepath.Join(site, "fastapi-0.115.0.dist-info", "RECORD"),
		"fastapi/__init__.py,sha256=aaa,7\nfastapi-0.115.0.dist-info/METADATA,sha256=bbb,3\n")
	writeFile(t, filepath.Join(site, "fastapi", "__init__.py"), "V = 1\n\n")
	writeFile(t, filepath.Join(site, "fastapi-0.115.0.dist-info", "METADATA"), "abc")
	writeFile(t, filepath.Join(src, "cli.py"), "print('hi')\n")
	writeFile(t, filepath.Join(src, "__pycache__", "cli.cpython-310.pyc"), "junk")

	system := packaging.SystemBuild(packaging.BuildOptions{
		GateEnv: func(string) string { return "1" },
		Version: func() string { return "0.1.0" },
	})
	manifest, err := system.BuildBundle(packaging.BuildBundleOptions{
		OutDir: out, RepoRoot: root, SitePackages: site, SrcDir: src, Verify: false})
	if err != nil {
		t.Fatalf("BuildBundle 报错：%v", err)
	}
	if manifest.Version != "0.1.0" || manifest.PythonRequires != ">=3.10" {
		t.Errorf("清单基本字段不对：%+v", manifest)
	}
	if manifest.Packages["fastapi"] != "0.115.0" || len(manifest.Packages) != 1 {
		t.Errorf("依赖闭包不对：%v", manifest.Packages)
	}
	if manifest.FileCount <= 0 || manifest.SizeBytes <= 0 || len(manifest.TreeSHA256) != 64 {
		t.Errorf("树统计不对：count=%d size=%d sha=%q",
			manifest.FileCount, manifest.SizeBytes, manifest.TreeSHA256)
	}
	if manifest.Verified {
		t.Error("Verify=false 时清单不该报 verified")
	}
	if calls := packaging.ExternalCalls(); calls != 0 {
		t.Errorf("Verify=false 时不该起子进程：%d", calls)
	}

	// 落盘的 `bundle.json`：键序 + 内容（安装器与远程 agent 都读它）。
	raw, err := os.ReadFile(filepath.Join(out, packaging.ManifestName))
	if err != nil {
		t.Fatalf("读 bundle.json 失败：%v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("bundle.json 不是合法 JSON：%v", err)
	}
	for _, key := range []string{"schema", "version", "created_at", "python_requires",
		"packages", "file_count", "size_bytes", "tree_sha256", "entrypoints", "verified"} {
		if _, ok := parsed[key]; !ok {
			t.Errorf("bundle.json 少了键 %q", key)
		}
	}
	keys := manifestKeys(t, string(raw))
	if strings.Join(keys, ",") != "schema,version,created_at,python_requires,packages,"+
		"file_count,size_bytes,tree_sha256,entrypoints,verified" {
		t.Errorf("bundle.json 的键序不是参考实现那一份：%v", keys)
	}

	// 启动器：POSIX 那份必须可执行且正文逐字节，Windows 那份必须以 CRLF 落盘。
	engine, err := os.Stat(filepath.Join(out, "engine"))
	if err != nil {
		t.Fatalf("缺 engine：%v", err)
	}
	if engine.Mode().Perm()&0o111 == 0 {
		t.Errorf("engine 没有执行位：%v", engine.Mode())
	}
	engineText, _ := os.ReadFile(filepath.Join(out, "engine"))
	if string(engineText) != packaging.LauncherSH() {
		t.Error("engine 正文与 LauncherSH() 不一致")
	}
	cmdText, _ := os.ReadFile(filepath.Join(out, "engine.cmd"))
	if !strings.Contains(string(cmdText), "\r\n") || string(cmdText) != strings.ReplaceAll(
		packaging.LauncherCMD(), "\n", "\r\n") {
		t.Error("engine.cmd 没有按 CRLF 落盘")
	}
	if _, err := os.Stat(filepath.Join(out, "app", "deployfix", "__pycache__")); err == nil {
		t.Error("__pycache__ 不该进分发包")
	}

	// zip：条目顺序（字典序）、`engine` 的可执行位。
	zipPath, err := system.ZipBundle(out, "")
	if err != nil {
		t.Fatalf("ZipBundle 报错：%v", err)
	}
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("回读 zip 失败：%v", err)
	}
	defer func() { _ = reader.Close() }()
	names := []string{}
	engineEntry := (*zip.File)(nil)
	for _, entry := range reader.File {
		names = append(names, entry.Name)
		if entry.Name == "engine" {
			engineEntry = entry
		}
	}
	if len(names) < 4 {
		t.Fatalf("zip 条目太少：%v", names)
	}
	for index := 1; index < len(names); index++ {
		if names[index-1] > names[index] {
			t.Errorf("zip 条目没按字典序：%v", names)
			break
		}
	}
	if engineEntry == nil {
		t.Fatal("zip 里没有 engine")
	}
	if engineEntry.Mode().Perm()&0o111 == 0 {
		t.Errorf("zip 里的 engine 丢了执行位：%v（external_attr 必须带 Unix 权限位）",
			engineEntry.Mode())
	}
	if calls := packaging.WriteCalls(); calls == 0 {
		t.Error("写盘哨兵没动（这条用例本来就该真写盘）")
	}
	if calls := packaging.ExternalCalls(); calls != 0 {
		t.Errorf("不该起子进程：%d", calls)
	}
	packaging.ResetSentinels()
}

func writeFile(t *testing.T, target string, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(target, []byte(text), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
}

// manifestKeys 从 `bundle.json` 的**原始文本**里按出现顺序抽出顶层键
// （`encoding/json` 解到 map 会把键序抹掉 —— 而键序正是要冻的那一维）。
//
// 判据：深度 1 上的字符串，且它的**上一个有效字符**是 `{` 或 `,`（那就是键，不是值）。
func manifestKeys(t *testing.T, text string) []string {
	t.Helper()
	keys := []string{}
	depth := 0
	inString := false
	escaped := false
	isKey := false
	lastSignificant := byte(0)
	current := strings.Builder{}
	for index := 0; index < len(text); index++ {
		char := text[index]
		if inString {
			if escaped {
				escaped = false
				current.WriteByte(char)
				continue
			}
			switch char {
			case '\\':
				escaped = true
			case '"':
				inString = false
				if isKey {
					keys = append(keys, current.String())
					isKey = false
				}
			default:
				current.WriteByte(char)
			}
			continue
		}
		switch char {
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		case '"':
			inString = true
			current.Reset()
			isKey = depth == 1 && (lastSignificant == '{' || lastSignificant == ',')
		}
		if char != ' ' && char != '\n' && char != '\t' && char != '\r' {
			lastSignificant = char
		}
	}
	return keys
}
