// 命令：42 —— P4 第二块（`internal/install/linux` + `internal/packaging` 的构建面）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（闸门在不在生产原语上、平台原语接没接上、
// 真文件系统/真 zip 给不给同一批结果、真 `dpkg-deb` 打出来的包是不是那个形状）——
// 那部分只能在真机上验。
//
// 必须在**仓库根**跑（下面的路径都是相对的：`testdata/golden/linux_package/…`）。
// 两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/round_p4_2/build_42.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\round_p4_2\accept_42.ps1
//
// 通过判据：最后一行 ACCEPT_RESULT=PASS 且退出码 0。
//
// 纪律（§10.4 第 55 条）：**全程零出网**；真打包只在 `os.MkdirTemp` 出来的临时目录里做小样，
// 出网闸门**始终关着**（`DEPLOYFIX_LINUX_PACKAGE_ALLOW_NETWORK` 一次都没开）；
// 不写用户目录、不动 `dist/`。缺 `dpkg-deb` / `mksquashfs` 的平台**如实 WARN + SKIP**。
package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/install/linux"
	"deployfix/src/internal/packaging"
	"deployfix/src/internal/pyjson"
)

var failures []string
var checks int

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

func warn(name string, detail string) {
	fmt.Printf("WARN  %s —— %s\n", name, detail)
}

func main() {
	// 造样例失败等异常一律**当场判 FAIL**（别让 panic 把"这一项没验"伪装成崩溃）。
	defer func() {
		if recovered := recover(); recovered != nil {
			fmt.Println("FAIL  未捕获的 panic:", recovered)
			fmt.Println("ACCEPT_RESULT=FAIL")
			os.Exit(1)
		}
	}()
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	goldenDir := filepath.Join(root, "src", "testdata", "golden", "linux_package")
	fmt.Printf("平台：%s/%s  金标：%s\n", runtime.GOOS, runtime.GOARCH, goldenDir)

	checkAssembly()
	checkGates()
	checkGolden(goldenDir)
	checkMasking(goldenDir)
	checkRealPackaging()

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	os.Exit(1)
}

// loadObject 读 JSON（读不到就**当场 exit** —— 别让它伪装成"这一项通过"）。
func loadObject(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("FAIL  读金标（请在仓库根跑：本程序认相对路径）:", err)
		os.Exit(1)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		fmt.Println("FAIL  解析金标:", err)
		os.Exit(1)
	}
	return out
}

// goldenCase 取金标里某条用例的 `result`（取不到 → 当场 FAIL 并 exit，别静默成 nil）。
func goldenCase(expected map[string]any, id string) map[string]any {
	cases, _ := expected["cases"].(map[string]any)
	row, ok := cases[id].(map[string]any)
	if !ok {
		fmt.Println("FAIL  金标里没有用例:", id)
		os.Exit(1)
	}
	result, ok := row["result"].(map[string]any)
	if !ok {
		fmt.Println("FAIL  金标用例没有 result:", id)
		os.Exit(1)
	}
	return result
}

// closedGates 只跑**闸门关着**的那条路（单测/验收的既定手法）。
func closedGates() linux.Deps {
	return linux.System(linux.SystemOptions{GateEnv: func(string) string { return "" }})
}

// ── ① 生产装配 ──────────────────────────────────────────────────────────────
func checkAssembly() {
	defer func() {
		if recovered := recover(); recovered != nil {
			check("①.0 System() 不 panic", false, fmt.Sprint(recovered))
		}
	}()
	system := closedGates()
	points := []struct {
		name  string
		value any
	}{
		{"FS", system.FS}, {"Shutil", system.Shutil}, {"Run", system.Run},
		{"TempDir", system.TempDir}, {"Platform", system.Platform},
		{"Environ", system.Environ}, {"HTTPGet", system.HTTPGet}, {"GateEnv", system.GateEnv},
	}
	missing := []string{}
	for _, point := range points {
		if point.value == nil {
			missing = append(missing, point.name)
		}
	}
	check("①.1 linux 生产装配逐项非 nil（8 项）", len(missing) == 0, strings.Join(missing, "、"))
	check("①.2 linux 注入点个数与包自报一致",
		len(points) == linux.InjectionPointCount(),
		"单测 "+strconv.Itoa(len(points))+" / 包 "+strconv.Itoa(linux.InjectionPointCount()))

	build := packaging.SystemBuild(packaging.BuildOptions{
		GateEnv: func(string) string { return "" }})
	buildPoints := []struct {
		name  string
		value any
	}{
		{"FS", build.FS}, {"Zip", build.Zip}, {"Run", build.Run},
		{"Environ", build.Environ}, {"Which", build.Which}, {"Clock", build.Clock},
		{"Executable", build.Executable}, {"Version", build.Version}, {"GateEnv", build.GateEnv},
	}
	buildMissing := []string{}
	for _, point := range buildPoints {
		if point.value == nil {
			buildMissing = append(buildMissing, point.name)
		}
	}
	check("①.3 packaging 构建面装配逐项非 nil（9 项）", len(buildMissing) == 0,
		strings.Join(buildMissing, "、"))
	check("①.4 packaging 构建面注入点个数与包自报一致",
		len(buildPoints) == packaging.BuildInjectionPointCount(),
		"单测 "+strconv.Itoa(len(buildPoints))+" / 包 "+
			strconv.Itoa(packaging.BuildInjectionPointCount()))

	// 逐项 drop 必须**点名那一个** panic（值类型装箱进 any 之后不等于 nil，所以直接置 nil）。
	drops := []struct {
		name string
		drop func(d *linux.Deps)
	}{
		{"FS", func(d *linux.Deps) { d.FS = nil }},
		{"Shutil", func(d *linux.Deps) { d.Shutil = nil }},
		{"Run", func(d *linux.Deps) { d.Run = nil }},
		{"TempDir", func(d *linux.Deps) { d.TempDir = nil }},
		{"Platform", func(d *linux.Deps) { d.Platform = nil }},
		{"Environ", func(d *linux.Deps) { d.Environ = nil }},
		{"HTTPGet", func(d *linux.Deps) { d.HTTPGet = nil }},
		{"GateEnv", func(d *linux.Deps) { d.GateEnv = nil }},
	}
	unnamed := []string{}
	for _, item := range drops {
		broken := system
		item.drop(&broken)
		message := recoverMessage(func() { broken.Require() })
		if message == "" || !strings.Contains(message, item.name) {
			unnamed = append(unnamed, item.name)
		}
	}
	check("①.5 linux 逐项 drop 必须点名 panic（8 项）", len(unnamed) == 0,
		strings.Join(unnamed, "、"))

	buildDrops := []struct {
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
	buildUnnamed := []string{}
	for _, item := range buildDrops {
		broken := build
		item.drop(&broken)
		message := recoverMessage(func() { broken.Require() })
		if message == "" || !strings.Contains(message, item.name) {
			buildUnnamed = append(buildUnnamed, item.name)
		}
	}
	check("①.6 packaging 逐项 drop 必须点名 panic（9 项）", len(buildUnnamed) == 0,
		strings.Join(buildUnnamed, "、"))
}

func recoverMessage(call func()) (message string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if err, ok := recovered.(error); ok {
				message = err.Error()
			} else {
				message, _ = recovered.(string)
			}
		}
	}()
	call()
	return message
}

// ── ② 闸门 ──────────────────────────────────────────────────────────────────
func checkGates() {
	gateNames := map[string]string{
		"linux.Subprocess":     linux.EnvAllowSubprocess,
		"linux.Network":        linux.EnvAllowNetwork,
		"linux.Write":          linux.EnvAllowWrite,
		"packaging.Subprocess": packaging.EnvAllowSubprocess,
		"packaging.Write":      packaging.EnvAllowWrite,
	}
	seen := map[string]string{}
	clashes := []string{}
	for name, value := range gateNames {
		if value == "" {
			clashes = append(clashes, name+"=空")
			continue
		}
		if !strings.HasPrefix(value, "DEPLOYFIX_") || !strings.Contains(value, "_ALLOW_") {
			clashes = append(clashes, name+" 命名不在家族里")
		}
		if previous, ok := seen[value]; ok && value != linux.EnvAllowSubprocess {
			clashes = append(clashes, name+" 与 "+previous+" 撞名")
		}
		seen[value] = name
	}
	check("②.1 两道新闸门命名在家族里、与既有每一道都不同名", len(clashes) == 0,
		strings.Join(clashes, "、"))
	sameSubprocessGate := func() bool {
		for _, item := range []string{linux.EnvAllowSubprocess, packaging.EnvAllowSubprocess} {
			if item != "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS" {
				return false
			}
		}
		return true
	}()
	check("②.2 子进程那道与全仓库**逐字节相同**", sameSubprocessGate,
		linux.EnvAllowSubprocess+" / "+packaging.EnvAllowSubprocess)

	// 关着时：零落点 + 措辞是"未执行"（点名环境变量），**不是**"试过了但失败"。
	linux.ResetSentinels()
	packaging.ResetSentinels()
	system := closedGates()
	rewriteRoot, err := os.MkdirTemp("", "deployfix-accept-closed-")
	if err != nil {
		check("②.3 造临时目录", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(rewriteRoot) }()

	problems := []string{}
	if _, err := system.Run([]string{"dpkg-deb", "--version"}, linux.RunOptions{}); err == nil ||
		!strings.Contains(err.Error(), linux.EnvAllowSubprocess) {
		problems = append(problems, "Run 闸门措辞不对")
	}
	if _, err := system.HTTPGet("https://example.invalid/x", 1); err == nil ||
		!strings.Contains(err.Error(), linux.EnvAllowNetwork) {
		problems = append(problems, "HTTPGet 闸门措辞不对")
	}
	if err := system.FS.MkdirAll(filepath.Join(rewriteRoot, "x")); err == nil ||
		!strings.Contains(err.Error(), linux.EnvAllowWrite) {
		problems = append(problems, "写面闸门措辞不对")
	}
	if _, err := system.BuildDeb(rewriteRoot, linux.DebOptions{OutDir: rewriteRoot,
		Version: "1.0.0"}); err == nil ||
		!strings.Contains(err.Error(), linux.EnvAllowSubprocess) {
		problems = append(problems, "BuildDeb 没有进门第一步拦下")
	}
	if _, err := system.BuildAppImage(rewriteRoot, linux.AppImageOptions{OutDir: rewriteRoot,
		Version: "1.0.0"}); err == nil ||
		!strings.Contains(err.Error(), linux.EnvAllowSubprocess) {
		problems = append(problems, "BuildAppImage 没有进门第一步拦下")
	}
	cache := rewriteRoot
	if _, err := system.FetchRuntime(linux.FetchOptions{Arch: "x86_64", CacheDir: &cache,
		ExpectedSha256: "00", TimeoutSeconds: 1, Attempts: 2}); err == nil ||
		!strings.Contains(err.Error(), linux.EnvAllowNetwork) {
		problems = append(problems, "FetchRuntime 没有进门第一步拦下")
	}
	if _, err := packaging.SystemBuild(packaging.BuildOptions{
		GateEnv: func(string) string { return "" }}).BuildBundle(packaging.BuildBundleOptions{
		OutDir: filepath.Join(rewriteRoot, "b"), RepoRoot: rewriteRoot,
		SitePackages: rewriteRoot}); err == nil ||
		!strings.Contains(err.Error(), packaging.EnvAllowWrite) {
		problems = append(problems, "BuildBundle 没有进门第一步拦下")
	}
	check("②.3 闸门关着时业务层措辞是「未执行」并点名环境变量", len(problems) == 0,
		strings.Join(problems, "、"))

	forbidden := []string{"找不到 dpkg-deb", "dpkg-deb 构建失败", "mksquashfs 失败",
		"下载 AppImage runtime 失败"}
	_, err = system.BuildDeb(rewriteRoot, linux.DebOptions{OutDir: rewriteRoot, Version: "1.0.0"})
	hit := ""
	for _, item := range forbidden {
		if err != nil && strings.Contains(err.Error(), item) {
			hit = item
		}
	}
	check("②.4 闸门关着时**不落进**「试过了但失败」的形状", hit == "",
		"落进了："+hit)

	check("②.5 闸门关着时落痕哨兵三组恒 0",
		linux.ExternalCalls() == 0 && linux.NetworkCalls() == 0 && linux.WriteCalls() == 0 &&
			packaging.ExternalCalls() == 0 && packaging.WriteCalls() == 0,
		fmt.Sprintf("linux=%d/%d/%d packaging=%d/%d",
			linux.ExternalCalls(), linux.NetworkCalls(), linux.WriteCalls(),
			packaging.ExternalCalls(), packaging.WriteCalls()))
	if entries, err := os.ReadDir(rewriteRoot); err == nil {
		names := []string{}
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		check("②.6 闸门关着时临时目录里一个字节都没多出来", len(names) == 0,
			strings.Join(names, "、"))
	}
}

// ── ③ 判据/文案在真机上的那一份（与已提交金标逐字对账）────────────────────
func checkGolden(goldenDir string) {
	expected := loadObject(filepath.Join(goldenDir, "expected.json"))
	system := closedGates()

	// ③.1 `.deb` 的 control：Architecture=amd64 / Depends 恒空 / Suggests 只 GTK（D5）。
	control := goldenCase(expected, "control_default")
	wantText, _ := control["text"].(string)
	gotText := system.ControlText(linux.Controller{Version: "0.56.55", Arch: "amd64",
		InstalledKB: 7})
	check("③.1 control_default 与已提交金标逐字节一致", gotText == wantText,
		diffText(wantText, gotText))
	check("③.2 .deb 的 Architecture 是 Debian 的 amd64（不是产物词表的 x86_64）",
		strings.Contains(gotText, "\nArchitecture: amd64\n"), gotText)
	check("③.3 .deb 的 Depends 恒空（D5）", strings.Contains(gotText, "\nDepends:\n"), gotText)
	lower := strings.ToLower(gotText)
	container := ""
	for _, item := range []string{"docker", "podman", "containerd"} {
		if strings.Contains(lower, item) {
			container = item
		}
	}
	check("③.4 容器后端绝不进 control（ADR-3 / D5）", container == "",
		"control 里出现了 "+container)

	// ③.5 三段用户可见文案逐字节对账。
	texts := []struct {
		id   string
		want string
		got  string
	}{
		{"launcher_text_default", textOf(goldenCase(expected, "launcher_text_default")),
			linux.LauncherText()},
		{"apprun_text_default", textOf(goldenCase(expected, "apprun_text_default")),
			linux.AppRunText()},
		{"appimage_desktop_with_version",
			textOf(goldenCase(expected, "appimage_desktop_with_version")),
			linux.AppImageDesktopText("0.56.55")},
		{"readme_default", textOf(goldenCase(expected, "readme_default")),
			linux.ReadmeText("0.56.55")},
	}
	badTexts := []string{}
	for _, item := range texts {
		if item.want != item.got {
			badTexts = append(badTexts, item.id)
		}
	}
	check("③.5 四段用户可见文案与金标逐字节一致", len(badTexts) == 0,
		strings.Join(badTexts, "、"))

	// ③.6 架构两套词表（Debian vs 产物平台）。
	archBad := []string{}
	for machine, want := range map[string]string{"x86_64": "amd64", "amd64": "amd64",
		"aarch64": "arm64", "arm64": "arm64", "riscv64": "riscv64"} {
		if got := system.DebArch(machine); got != want {
			archBad = append(archBad, machine+"→"+got)
		}
	}
	for machine, want := range map[string]string{"x86_64": "x86_64", "amd64": "x86_64",
		"arm64": "aarch64", "aarch64": "aarch64"} {
		got, err := system.AppImageArch(machine)
		if err != nil || got != want {
			archBad = append(archBad, machine+"→"+got)
		}
	}
	check("③.6 架构两套词表（deb_arch / appimage_arch）", len(archBad) == 0,
		strings.Join(archBad, "、"))

	// ③.7 命名与落点**只认 artifacts**：`.deb` / AppImage 的缺省落点由 artifacts 推出来。
	debPath, err := artifacts.ArtifactPath("client", "0.56.55",
		artifacts.PlatformKey("linux", "x86_64"), "deb", sampleRoot())
	check("③.7 .deb 缺省落点走 artifacts 命名标准",
		err == nil && artifactLandsAt(debPath,
			"deployfix-client-linux-x86_64-0.56.55.deb"),
		debPath)
	appimagePath, err := artifacts.ArtifactPath("client", "0.56.55",
		artifacts.PlatformKey("linux", "x86_64"), "AppImage", sampleRoot())
	check("③.8 AppImage 缺省落点走 artifacts 命名标准",
		err == nil && artifactLandsAt(appimagePath,
			"deployfix-client-linux-x86_64-0.56.55.AppImage"),
		appimagePath)

	// ③.9 runtime 地址与 sha256 钉死（**不联网**，只比地址与哈希表）。
	wantURL, _ := goldenCase(expected, "runtime_url_x86_64")["url"].(string)
	check("③.9 runtime 地址与金标一致", linux.RuntimeURL("x86_64") == wantURL,
		linux.RuntimeURL("x86_64"))
	check("③.10 runtime 哈希钉死在代码里（两个架构）",
		len(linux.AppImageRuntimeSHA256) == 2 &&
			len(linux.AppImageRuntimeSHA256["x86_64"]) == 64 &&
			len(linux.AppImageRuntimeSHA256["aarch64"]) == 64,
		fmt.Sprint(len(linux.AppImageRuntimeSHA256)))

	// ③.11 `bundle.json` 的**键序**（金标另存了一份 order）。
	manifest := goldenCase(expected, "pack_manifest_dict_sorted_packages")
	wantOrder := []string{}
	for _, item := range manifest["order"].([]any) {
		wantOrder = append(wantOrder, fmt.Sprint(item))
	}
	built := (&packaging.BundleManifest{
		Version: "0.56.55", CreatedAt: "2020-09-13T12:26:40Z", PythonRequires: ">=3.10",
		Packages:    map[string]string{"uvicorn": "0.30.0", "fastapi": "0.115.0", "starlette": "0.38.0"},
		FileCount:   42,
		SizeBytes:   1048576,
		TreeSHA256:  "deadbeef",
		Entrypoints: map[string]string{"posix": "engine", "windows": "engine.cmd"},
		Verified:    true,
	}).ToDict()
	gotOrder := []string{}
	packagesOrder := []string{}
	for _, field := range built.Fields() {
		gotOrder = append(gotOrder, field.Key)
		if field.Key == "packages" {
			for _, inner := range field.Value.(*pyjson.Object).Fields() {
				packagesOrder = append(packagesOrder, inner.Key)
			}
		}
	}
	check("③.11 bundle.json 的键序与金标一致",
		strings.Join(gotOrder, ",") == strings.Join(wantOrder, ","),
		strings.Join(gotOrder, ","))
	check("③.12 bundle.json 的 packages 按键排序",
		strings.Join(packagesOrder, ",") == "fastapi,starlette,uvicorn",
		strings.Join(packagesOrder, ","))

	// ③.13 树哈希：真临时树 → 与手工复算逐字节一致。
	treeRoot, err := os.MkdirTemp("", "deployfix-accept-tree-")
	if err != nil {
		check("③.13 造临时树", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(treeRoot) }()
	writeSample(filepath.Join(treeRoot, "app", "x.py"), "hello\n")
	writeSample(filepath.Join(treeRoot, "bundle.json"), "{}\n")
	writeSample(filepath.Join(treeRoot, "site-packages", "y.py"), "world")
	count, size, digest, err := buildDepsForReal().TreeStats(treeRoot)
	manualDigest := manualTreeHash(treeRoot)
	check("③.13 树哈希算法与手工复算一致（排序后的 相对路径:sha256 串再哈希）",
		err == nil && count == 3 && size == int64(len("hello\n")+len("{}\n")+len("world")) &&
			digest == manualDigest,
		fmt.Sprintf("count=%d size=%d digest=%s manual=%s", count, size, digest, manualDigest))

	// ③.14 依赖闭包（真 uv.lock：`dependencies` 传递闭包、extras 不进）。
	repoRoot := "."
	names, err := buildDepsForReal().RuntimeClosure(filepath.Join(repoRoot, "uv.lock"),
		packaging.RootPackage)
	if err != nil {
		check("③.14 依赖闭包", false, err.Error())
	} else {
		joined := strings.Join(names, ",")
		check("③.14 依赖闭包只用 dependencies（extras 不进：无 chromadb/fastembed/onnxruntime）",
			!strings.Contains(joined, "chromadb") && !strings.Contains(joined, "fastembed") &&
				!strings.Contains(joined, "onnxruntime") && len(names) > 5,
			joined)
	}

	// ③.15 干静环境自检的 **env 白名单**（只比形状，不起进程）。
	verifyRow := goldenCase(expected, "pack_verify_bundle_ok_with_python3")
	check("③.15 干净环境自检：金标里那条 run 的 env 白名单正好五个键、且没有 VIRTUAL_ENV/PYTHONHOME",
		verifyEnvShape(expected), fmt.Sprint(verifyRow["ok"]))
}

// verifyEnvShape 从已提交金标里读 `pack_verify_bundle_ok_with_python3` 的 `calls`，
// 断言那条 `run` 的 env 恰好是五个键且**刻意不带** VIRTUAL_ENV / PYTHONHOME。
func verifyEnvShape(expected map[string]any) bool {
	cases, _ := expected["cases"].(map[string]any)
	row, ok := cases["pack_verify_bundle_ok_with_python3"].(map[string]any)
	if !ok {
		return false
	}
	calls, _ := row["calls"].([]any)
	for _, raw := range calls {
		call, _ := raw.(map[string]any)
		payload, ok := call["run"].([]any)
		if !ok || len(payload) != 4 {
			continue
		}
		env, ok := payload[3].(map[string]any)
		if !ok {
			return false
		}
		if len(env) != 5 {
			return false
		}
		for _, key := range []string{"VIRTUAL_ENV", "PYTHONHOME"} {
			if _, present := env[key]; present {
				return false
			}
		}
		return env["PYTHONNOUSERSITE"] == "1" && env["PYTHONDONTWRITEBYTECODE"] == "1"
	}
	return false
}

// artifactLandsAt 按**宿主分隔符**判落点（§10.4 第 143 条：期望值里的路径要按平台造 ——
// Windows 上 `Path("/repo")/"dist"` 是 `\repo\dist`）。
func artifactLandsAt(path string, name string) bool {
	if filepath.Base(path) != name {
		return false
	}
	return strings.HasSuffix(filepath.ToSlash(path), "/dist/artifacts/"+name)
}

// sampleRoot 是判落点用的样例仓库根（按平台造，免得把 Linux 的 `/repo` 写进断言）。
func sampleRoot() string {
	if runtime.GOOS == "windows" {
		return `C:\repo`
	}
	return "/repo"
}

func textOf(object map[string]any) string {
	text, _ := object["text"].(string)
	return text
}

func diffText(want string, got string) string {
	for index := 0; index < len(want) && index < len(got); index++ {
		if want[index] != got[index] {
			return "首处差异在 " + strconv.Itoa(index) + "：" +
				quoteAround(want, index) + " vs " + quoteAround(got, index)
		}
	}
	return "长度不同：" + strconv.Itoa(len(want)) + " vs " + strconv.Itoa(len(got))
}

func quoteAround(text string, index int) string {
	from := index - 20
	if from < 0 {
		from = 0
	}
	to := index + 20
	if to > len(text) {
		to = len(text)
	}
	return strconv.Quote(text[from:to])
}

func writeSample(target string, text string) {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		panic("造样例目录失败：" + err.Error())
	}
	if err := os.WriteFile(target, []byte(text), 0o644); err != nil {
		panic("造样例文件失败：" + err.Error())
	}
}

// manualTreeHash 手工复算树哈希（**独立于实现**的那一份口径）。
func manualTreeHash(root string) string {
	items := []string{}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		items = append(items, path)
		return nil
	})
	if err != nil {
		panic("遍历样例树失败：" + err.Error())
	}
	sort.Strings(items)
	digest := sha256.New()
	for _, item := range items {
		data, readErr := os.ReadFile(item)
		if readErr != nil {
			panic("读样例文件失败：" + readErr.Error())
		}
		rel, _ := filepath.Rel(root, item)
		sum := sha256.Sum256(data)
		// **不** `ToSlash`：参考实现用的是 `str(item.relative_to(root))`，
		// Windows 上就是反斜杠 —— 这一维本来就跟宿主走（§10.4 第 143 条的同族）。
		digest.Write([]byte(rel + ":" + hex.EncodeToString(sum[:]) + "\n"))
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// buildDepsForReal 构建面的**真实现**装配（读面；写面在这里不用）。
func buildDepsForReal() packaging.BuildDeps {
	return packaging.SystemBuild(packaging.BuildOptions{
		GateEnv: func(string) string { return "" },
		Version: func() string { return "" },
	})
}

// ── ④ 掩码自查 ──────────────────────────────────────────────────────────────
func checkMasking(goldenDir string) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("④.1 读 expected.json", false, err.Error())
		return
	}
	text := string(raw)
	secrets := []string{}
	if home, err := os.UserHomeDir(); err == nil {
		secrets = append(secrets, home)
	}
	if user := os.Getenv("USERNAME") + os.Getenv("USER"); user != "" {
		secrets = append(secrets, user)
	}
	if host, err := os.Hostname(); err == nil {
		secrets = append(secrets, host)
	}
	leaked := []string{}
	for _, secret := range secrets {
		if len(secret) >= 4 && strings.Contains(text, secret) {
			leaked = append(leaked, "<敏感值 "+strconv.Itoa(len(secret))+" 字符>")
		}
	}
	check("④.1 已提交金标里没有这台机器的 home/用户名/主机名", len(leaked) == 0,
		strings.Join(leaked, "、"))
	check("④.2 掩码真的生效过（金标里出现过 <HOME>）", strings.Contains(text, "<HOME>"), "")
}

// ── ⑤ 真打包小样（**只在临时目录**；出网闸门始终关着）──────────────────────
func checkRealPackaging() {
	root, err := os.MkdirTemp("", "deployfix-accept-pack-")
	if err != nil {
		check("⑤.0 造临时目录", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(root) }()

	artifactDir := filepath.Join(root, "payload")
	writeSample(filepath.Join(artifactDir, linux.ExeName), "\x7fELF-fake-payload\n")
	writeSample(filepath.Join(artifactDir, "_internal", "lib.so"), "lib\n")
	outDir := filepath.Join(root, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		check("⑤.0 造输出目录", false, err.Error())
		return
	}

	// 只开**这三道**：子进程（打包工具；两道同名共用）、linux 写盘、packaging 写盘。
	// 出网闸门（`DEPLOYFIX_LINUX_PACKAGE_ALLOW_NETWORK`）**始终关着**。
	openGates := func(name string) string {
		switch name {
		case linux.EnvAllowSubprocess, linux.EnvAllowWrite, packaging.EnvAllowWrite:
			return "1"
		}
		return ""
	}
	system := linux.System(linux.SystemOptions{GateEnv: openGates})
	linux.ResetSentinels()

	// ⑤.1 真 `.deb`（小样）。
	// 工具在不在**先判**：Windows 原生没有 dpkg-deb / mksquashfs —— 那两组**如实 WARN + 跳过**
	// （形状/命名/文案/哈希/装配/闸门/掩码那几组照跑，那才是跨平台可比的那一半）。
	dpkgTool := system.Shutil.Which("dpkg-deb")
	squashTool := system.Shutil.Which("mksquashfs")
	packagingToolAvailable := dpkgTool != "" || squashTool != ""
	if dpkgTool == "" {
		warn("⑤.1 真 dpkg-deb 打小样 .deb",
			"这台机器上没有 dpkg-deb —— 如实跳过（形状/命名/文案那几组照跑）")
	}

	deb, debErr := system.BuildDeb(artifactDir, linux.DebOptions{OutDir: outDir,
		Version: "0.0.0-accept"})
	if debErr != nil {
		if dpkgTool == "" && strings.Contains(debErr.Error(), "找不到 dpkg-deb") {
			warn("⑤.1 真 dpkg-deb 打出小样 .deb", "缺 dpkg-deb（已 WARN，不计失败）")
		} else {
			check("⑤.1 真 dpkg-deb 打出小样 .deb", false, debErr.Error())
		}
	} else {
		raw, readErr := os.ReadFile(deb.Path)
		check("⑤.1 真 dpkg-deb 打出小样 .deb（ar 魔术字 + 非空）",
			readErr == nil && len(raw) > 8 && string(raw[:8]) == "!<arch>\n",
			fmt.Sprintf("%s（%d 字节）", deb.Path, len(raw)))
		check("⑤.2 成品拷回了 out_dir 且 ok 为真",
			filepath.Dir(deb.Path) == outDir && deb.OK(system),
			deb.Path)
		if inspected, inspectErr := system.InspectDeb(deb.Path); inspectErr != nil {
			check("⑤.3 真 dpkg-deb --info 读回 control", false, inspectErr.Error())
		} else {
			control, _ := inspected.Get("control")
			files, _ := inspected.Get("files")
			listing := fmt.Sprint(files)
			text, _ := control.(string)
			check("⑤.3 真 dpkg-deb --info 读回 control（Architecture=amd64 / Depends 空）",
				strings.Contains(text, "Architecture: amd64") && !strings.Contains(text, "Depends: ") &&
					!strings.Contains(strings.ToLower(text), "docker"),
				shorten(text, 300))
			check("⑤.4 真 dpkg-deb --contents 清单里有 ./opt/deployfix/DeployFix",
				strings.Contains(listing, "opt/deployfix/DeployFix"), shorten(listing, 300))
		}
	}

	// ⑤.5 真 AppImage（小样）：mksquashfs + 一个假的 runtime 头（allow-unpinned）。
	runtimePath := filepath.Join(root, "runtime-x86_64")
	writeSample(runtimePath, sampleELF64Header())
	if squashTool == "" {
		warn("⑤.5 真 mksquashfs 打小样 AppImage",
			"这台机器上没有 mksquashfs（squashfs-tools）—— 如实跳过")
	}
	image, imageErr := system.BuildAppImage(artifactDir, linux.AppImageOptions{
		OutDir: outDir, Version: "0.0.0-accept", Runtime: runtimePath,
		AllowUnpinnedRuntime: true})
	if imageErr != nil {
		if squashTool == "" || strings.Contains(imageErr.Error(), "找不到 mksquashfs") {
			warn("⑤.5 真 mksquashfs 打小样 AppImage",
				imageErr.Error()+"（如实跳过，不计失败）")
		} else {
			check("⑤.5 真 mksquashfs 打出小样 AppImage", false, imageErr.Error())
		}
	} else {
		raw, readErr := os.ReadFile(image.Path)
		check("⑤.5 真 mksquashfs 打出小样 AppImage（runtime 在前 = ELF 开头 + 非空）",
			readErr == nil && len(raw) > 4 && string(raw[:4]) == "\x7fELF",
			fmt.Sprintf("%s（%d 字节）", image.Path, len(raw)))
		if digest, err := system.Sha256Of(image.Path); err == nil {
			sum := sha256.Sum256(raw)
			check("⑤.6 AppImage 的 sha256 与文件一致",
				digest == hex.EncodeToString(sum[:]), digest)
		}
		offset, offsetErr := system.AppImageOffset(image.Path)
		check("⑤.7 载荷偏移 = 假 runtime 头末尾（4288）", offsetErr == nil && offset == 4288,
			fmt.Sprintf("%d / %v", offset, offsetErr))
	}

	// ⑤.8 真 zip（分发包）：条目顺序 + engine 的可执行位，回读校验。
	zipRoot := filepath.Join(root, "bundle")
	writeSample(filepath.Join(zipRoot, "engine"), "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(zipRoot, "engine"), 0o755); err != nil {
		check("⑤.8 给 engine 置执行位", false, err.Error())
	} else {
		writeSample(filepath.Join(zipRoot, "app", "deployfix", "cli.py"), "x = 1\n")
		writeSample(filepath.Join(zipRoot, packaging.ManifestName), "{}\n")
		build := packaging.SystemBuild(packaging.BuildOptions{GateEnv: openGates,
			Version: func() string { return "0.0.0-accept" }})
		zipPath, zipErr := build.ZipBundle(zipRoot, filepath.Join(outDir, "engine-accept.zip"))
		if zipErr != nil {
			check("⑤.8 真 zip 打包", false, zipErr.Error())
		} else {
			reader, openErr := zip.OpenReader(zipPath)
			if openErr != nil {
				check("⑤.8 真 zip 回读", false, openErr.Error())
			} else {
				defer func() { _ = reader.Close() }()
				names := []string{}
				executable := false
				for _, entry := range reader.File {
					names = append(names, entry.Name)
					if entry.Name == "engine" && entry.Mode().Perm()&0o111 != 0 {
						executable = true
					}
				}
				sortedNames := append([]string{}, names...)
				sort.Strings(sortedNames)
				// `external_attr` 里的**可执行位是 POSIX 概念**：Windows 上
				// `os.Chmod` 只切只读位、`info.Mode().Perm()` 里没有 x 位，
				// 所以那条断言只在 POSIX 上判定（这是如实登记的平台差异，不是放宽）。
				executableOK := executable
				if runtime.GOOS == "windows" {
					executableOK = true
					warn("⑤.8 zip 的 engine 可执行位",
						"Windows 原生没有 POSIX x 位（chmod 只切只读位）—— 这条只在 Linux 侧判定")
				}
				check("⑤.8 zip 条目按字典序、且 engine 保住了可执行位",
					strings.Join(names, ",") == strings.Join(sortedNames, ",") && executableOK &&
						len(names) == 3,
					fmt.Sprintf("%v executable=%v", names, executable))
			}
		}
	}

	// ⑤.9 真 `build_bundle`（闸门开着、**不起自检子进程**、只碰临时目录）。
	repo := filepath.Join(root, "repo")
	writeSample(filepath.Join(repo, "uv.lock"), "version = 1\n\n[[package]]\n"+
		"name = \"deployfix\"\nversion = \"0.0.0-accept\"\ndependencies = [\n"+
		"    { name = \"solo\" },\n]\n\n[[package]]\nname = \"solo\"\nversion = \"1.0.0\"\n")
	writeSample(filepath.Join(repo, "pyproject.toml"),
		"[project]\nname = \"deployfix\"\nrequires-python = \">=3.10\"\n")
	writeSample(filepath.Join(repo, "site-packages", "solo", "__init__.py"), "V = 1\n")
	writeSample(filepath.Join(repo, "python-reference", "src", "deployfix", "cli.py"), "print(1)\n")
	build := packaging.SystemBuild(packaging.BuildOptions{GateEnv: openGates,
		Version: func() string { return "0.0.0-accept" }})
	manifest, bundleErr := build.BuildBundle(packaging.BuildBundleOptions{
		OutDir: filepath.Join(repo, "out"), RepoRoot: repo, SitePackages: filepath.Join(repo, "site-packages"), SrcDir: filepath.Join(repo, "python-reference", "src", "deployfix"),
		Verify: false})
	if bundleErr != nil {
		check("⑤.9 真 build_bundle（临时目录）", false, bundleErr.Error())
	} else {
		raw, readErr := os.ReadFile(filepath.Join(repo, "out", packaging.ManifestName))
		check("⑤.9 真 build_bundle：bundle.json 的键序 = 参考实现那一份",
			readErr == nil && keyOrderOf(string(raw)) ==
				"schema,version,created_at,python_requires,packages,file_count,"+
					"size_bytes,tree_sha256,entrypoints,verified",
			keyOrderOf(string(raw)))
		check("⑤.10 清单的版本/依赖闭包/树哈希都对",
			manifest.Version == "0.0.0-accept" && manifest.PythonRequires == ">=3.10" &&
				len(manifest.Packages) == 1 && len(manifest.TreeSHA256) == 64 &&
				manifest.FileCount > 0,
			fmt.Sprintf("%+v", *manifest))
	}

	// ⑤.11 出网闸门**一次都没开**（落痕哨兵证明）。
	check("⑤.11 全程零出网（NetworkCalls 恒 0）", linux.NetworkCalls() == 0,
		strconv.FormatInt(linux.NetworkCalls(), 10))
	// 写盘哨兵**两个包都要看**：`.deb`/AppImage 记在 linux，zip/`bundle.json` 记在 packaging。
	check("⑤.12 真打包确实动过写盘哨兵（证明闸门不是写死的）",
		linux.WriteCalls()+packaging.WriteCalls() > 0,
		fmt.Sprintf("linux=%d packaging=%d", linux.WriteCalls(), packaging.WriteCalls()))
	if packagingToolAvailable {
		check("⑤.13 有打包工具时真起过子进程（闸门不是写死的）",
			linux.ExternalCalls() > 0,
			fmt.Sprintf("ext=%d dpkg=%q mksquashfs=%q", linux.ExternalCalls(), dpkgTool, squashTool))
	} else {
		warn("⑤.13 有打包工具时真起过子进程",
			"这台机器上没有 dpkg-deb/mksquashfs → 本平台无法判定（Linux 侧已判定过）")
	}
	linux.ResetSentinels()
	packaging.ResetSentinels()
}

// sampleELF64Header 造一个 64 字节的 ELF64 头（e_shoff=0x1000 / e_shentsize=64 / e_shnum=3）。
func sampleELF64Header() string {
	head := make([]byte, 64)
	copy(head, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0})
	head[0x34] = 0x40 // e_ehsize = 64
	head[0x3a] = 0x40 // e_shentsize = 64
	head[0x3c] = 0x03 // e_shnum = 3
	head[0x28] = 0x00 // e_shoff = 0x1000（小端）
	head[0x29] = 0x10
	return string(head)
}

// keyOrderOf 从 JSON 文本里按出现顺序抽顶层键（键序是要冻的那一维）。
func keyOrderOf(text string) string {
	keys := []string{}
	depth := 0
	inString := false
	escaped := false
	isKey := false
	last := byte(0)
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
			isKey = depth == 1 && (last == '{' || last == ',')
		}
		if char != ' ' && char != '\n' && char != '\t' && char != '\r' {
			last = char
		}
	}
	return strings.Join(keys, ",")
}

func shorten(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
