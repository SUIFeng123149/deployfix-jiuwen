package toolchain_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/toolchain"
)

// 安装面的**闸门与生产装配**单测（P2 第十三块）。
//
// 铁律（用户明令，违反 = 这一轮白干）：**绝不许让这台机器断网**。历史事故是"真起子进程 /
// 真出网探测"这类动作把 DSH Desktop 宿主应用打断网、只能重启电脑（§10.4 第 55 条）。
//
// 所以这一层分两半测，**两半都不出网**：
//
//   - **闸门关着**（生产默认）那条路：`Install` 在进门第一步就点名闸门返回；
//     并且用**落痕判据**（目标目录有没有被建出来 / 文件有没有被写出来）证明
//     "没下载、没解包、没写盘"，而不只是看返回值。
//   - **闸门开着**那条路：用 `file://` 与**临时目录里现造的 tar/zip** 走真原语
//     （真 `net/http` 那条分支一次都不碰）—— 于是"闸门不是写死的关着"与
//     "生产装配接的是真实现"同时有证据。

// closedGatesInstall 安装闸门关着（生产默认）。
func closedGatesInstall(string) string { return "" }

// openGatesInstall 安装闸门开着（只用于证明"闸门不是写死的"；被测的原语全是本地文件）。
func openGatesInstall(string) string { return "1" }

// installDeps 生产装配（闸门按参数，工具链表是真表）。
func installDeps(gates func(string) string) toolchain.Deps {
	return toolchain.System(toolchain.SystemOptions{
		GateEnv: gates,
		Specs:   toolchain.NewSpecsState(toolchain.LoadSpecs),
	})
}

// realSpec 取真表里的一条 spec（maven；`urls` 有 3 个 https 地址，闸门关着时一个都不会碰）。
func realSpec(t *testing.T, key string) *toolchain.Spec {
	t.Helper()
	specs, err := toolchain.LoadSpecs()
	if err != nil {
		t.Fatalf("真读工具链表失败：%v", err)
	}
	spec, ok := specs.Get(key)
	if !ok {
		t.Fatalf("真表里没有 %q", key)
	}
	return spec
}

// ── 闸门关着：如实点名，且**一点副作用都没有** ────────────────────────────────

// 闸门关着时 `Install` 在进门第一步返回，**连目标目录都不建**（落痕判据：磁盘副作用）。
func TestInstallGateClosedRefusesBeforeAnyTouch(t *testing.T) {
	base := t.TempDir()
	config := map[string]any{"toolchain": map[string]any{"dir": base + "/tools"}}
	spec := realSpec(t, "maven")

	dest, err := toolchain.Install(installDeps(closedGatesInstall), spec, config,
		toolchain.InstallOptions{})
	if dest != "" || err == nil {
		t.Fatalf("闸门关着时不该给出安装结果：dest=%q err=%v", dest, err)
	}
	if !errors.Is(err, toolchain.ErrInstallGateClosed) {
		t.Fatalf("闸门关着时应当回 ErrInstallGateClosed，实际 %v", err)
	}
	if !strings.Contains(err.Error(), toolchain.EnvAllowInstall) {
		t.Fatalf("报错必须**点名闸门**：%v", err)
	}
	if _, statErr := os.Stat(base + "/tools"); statErr == nil {
		t.Fatal("闸门关着却建出了工具目录（磁盘副作用 = 假成功的前兆）")
	}
}

// 闸门关着时**诚实**：不许伪装成"源失败/装不上"那种业务结论（§10.4 第 72 条的同族）。
func TestInstallGateClosedIsHonest(t *testing.T) {
	spec := realSpec(t, "maven")
	_, err := toolchain.Install(installDeps(closedGatesInstall), spec, nil,
		toolchain.InstallOptions{})
	if err == nil {
		t.Fatal("闸门关着时应当报错")
	}
	for _, forbidden := range []string{"已尝试", "安装失败"} {
		if strings.Contains(err.Error(), forbidden) {
			t.Fatalf("闸门关着时不许伪装成安装失败（出现了 %q）：%v", forbidden, err)
		}
	}
	if !strings.Contains(err.Error(), "闸门未开") {
		t.Fatalf("报错要说清「闸门未开」：%v", err)
	}
}

// 三个装东西的原语在闸门关着时都**一次都不动**（目标文件/目录的落痕判据）。
func TestGatedInstallPrimitivesNeverTouchDisk(t *testing.T) {
	deps := installDeps(closedGatesInstall)
	base := t.TempDir()
	dest := filepath.Join(base, "downloaded.bin")

	if err := deps.Downloader("https://127.0.0.1:1/never.tar.gz", dest, 1); !errors.Is(
		err, toolchain.ErrInstallGateClosed) {
		t.Fatalf("下载器闸门关着时应当回 ErrInstallGateClosed，实际 %v", err)
	}
	if _, err := deps.FetchText("https://127.0.0.1:1/never.tar.gz.sha512", 1); !errors.Is(
		err, toolchain.ErrInstallGateClosed) {
		t.Fatalf("侧车取法闸门关着时应当回 ErrInstallGateClosed，实际 %v", err)
	}
	archive := filepath.Join(base, "never.tar.gz")
	if err := deps.Extractor.ExtractTar(archive, filepath.Join(base, "unpacked"), 1); !errors.Is(
		err, toolchain.ErrInstallGateClosed) {
		t.Fatalf("解包器闸门关着时应当回 ErrInstallGateClosed，实际 %v", err)
	}
	if err := deps.Extractor.ExtractZip(archive, filepath.Join(base, "unpacked-zip"),
		1); !errors.Is(err, toolchain.ErrInstallGateClosed) {
		t.Fatalf("zip 解包器闸门关着时应当回 ErrInstallGateClosed，实际 %v", err)
	}
	entries, readErr := os.ReadDir(base)
	if readErr != nil {
		t.Fatalf("读临时目录失败：%v", readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("闸门关着却留下了副作用：%v", entries)
	}
}

// `PrepareUserTool` 走的是同一个 `Install`，同样被闸门挡住。
func TestPrepareUserToolAlsoGated(t *testing.T) {
	spec := realSpec(t, "maven")
	_, err := toolchain.PrepareUserTool(installDeps(closedGatesInstall), spec,
		map[string]any{"toolchain": map[string]any{"dir": t.TempDir()}},
		toolchain.InstallOptions{})
	if !errors.Is(err, toolchain.ErrInstallGateClosed) {
		t.Fatalf("闸门关着时应当回 ErrInstallGateClosed，实际 %v", err)
	}
}

// 闸门状态可查询（诊断/真机验收能说明结论来源）。
func TestGateClosedInstallTruthTable(t *testing.T) {
	if !toolchain.GateClosedInstall(closedGatesInstall) {
		t.Fatal("空环境应当被认成「闸门关着」")
	}
	if toolchain.GateClosedInstall(openGatesInstall) {
		t.Fatal("=1 时应当被认成「闸门开着」")
	}
	for _, raw := range []string{"1", "true", "TRUE", "Yes", "on", " on "} {
		getenv := func(string) string { return raw }
		if toolchain.GateClosedInstall(getenv) {
			t.Fatalf("%q 应当算开", raw)
		}
	}
	for _, raw := range []string{"", "0", "false", "no", "off", "2", "y"} {
		getenv := func(string) string { return raw }
		if !toolchain.GateClosedInstall(getenv) {
			t.Fatalf("%q 应当算关", raw)
		}
	}
}

// ── 闸门开着：走真原语（**全是本地文件，一次网络都不碰**）────────────────────

// 真下载器：`file://` 分支真的把文件拷到目标（证明闸门不是写死的关着 + 装配接的是真实现）。
func TestGatedDownloaderUsesRealFilePrimitive(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "archive.bin")
	if err := os.WriteFile(source, []byte("payload"), 0o644); err != nil {
		t.Fatalf("造样本失败：%v", err)
	}
	dest := filepath.Join(base, "out", "downloaded.bin")
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}

	// 关着 → 什么都不做。
	closed := installDeps(closedGatesInstall)
	if err := closed.Downloader("file://"+source, dest, 5); !errors.Is(
		err, toolchain.ErrInstallGateClosed) {
		t.Fatalf("关着时应当被挡，实际 %v", err)
	}
	if _, err := os.Stat(dest); err == nil {
		t.Fatal("关着时不该落盘")
	}

	// 开着 → 真原语（file://，零网络）。
	open := installDeps(openGatesInstall)
	if err := open.Downloader("file://"+source, dest, 5); err != nil {
		t.Fatalf("开着时应当走真原语：%v", err)
	}
	data, err := os.ReadFile(dest)
	if err != nil || string(data) != "payload" {
		t.Fatalf("拷过来的内容不对：%q err=%v", data, err)
	}
	text, err := open.FetchText("file://"+source, 5)
	if err != nil || text != "payload" {
		t.Fatalf("侧车取法应当读到同样的内容：%q err=%v", text, err)
	}
}

// 真解包器：临时目录里现造 tar/zip，走 `SafePlan` + 真写盘（零网络）。
func TestGatedExtractorUsesRealArchivePrimitives(t *testing.T) {
	base := t.TempDir()
	tarPath := filepath.Join(base, "pkg.tar.gz")
	writeTar(t, tarPath, "pkg/bin/tool", []byte("tool-bytes"))
	zipPath := filepath.Join(base, "pkg.zip")
	writeZip(t, zipPath, "pkg/bin/tool", []byte("tool-bytes"))

	closed := installDeps(closedGatesInstall)
	if err := closed.Extractor.ExtractTar(tarPath, filepath.Join(base, "t-closed"), 1); !errors.Is(
		err, toolchain.ErrInstallGateClosed) {
		t.Fatalf("关着时应当被挡，实际 %v", err)
	}
	if _, err := os.Stat(filepath.Join(base, "t-closed")); err == nil {
		t.Fatal("关着时不该建目录")
	}

	open := installDeps(openGatesInstall)
	tarDest := filepath.Join(base, "t-open")
	if err := open.Extractor.ExtractTar(tarPath, tarDest, 1); err != nil {
		t.Fatalf("真解包 tar 失败：%v", err)
	}
	assertFile(t, filepath.Join(tarDest, "bin", "tool"), "tool-bytes")
	zipDest := filepath.Join(base, "z-open")
	if err := open.Extractor.ExtractZip(zipPath, zipDest, 1); err != nil {
		t.Fatalf("真解包 zip 失败：%v", err)
	}
	assertFile(t, filepath.Join(zipDest, "bin", "tool"), "tool-bytes")

	// 非法路径仍然被真 `SafePlan` 挡住（strip 之后也一样）。
	evil := filepath.Join(base, "evil.tar.gz")
	writeTar(t, evil, "../escape", []byte("x"))
	if err := open.Extractor.ExtractTar(evil, filepath.Join(base, "t-evil"), 0); err == nil {
		t.Fatal("含 `..` 的归档必须被拒")
	}
}

// ── 生产装配的写盘面是真的（不是兜底桩）──────────────────────────────────────

// `WriteShim` / `ListInstalled` / `ToolchainEnv` / `Remove` 在**真文件系统**上跑一遍。
//
// 为什么必须真跑：金标里 WriteFS / Chmod / StatMode / HostOS 全是假件 ——
// "生产装配忘了接"在金标眼里完全看不见（§10.4 第 33/43 条）。
func TestProductionWriteFaceIsReal(t *testing.T) {
	base := t.TempDir()
	toolsDir := filepath.Join(base, "tools")
	config := map[string]any{"toolchain": map[string]any{"dir": toolsDir}}
	spec := realSpec(t, "maven")
	deps := installDeps(closedGatesInstall) // 写 shim 与闸门无关（不下载、不解包）

	// 造一个"已装好"的 maven（只为了让 installed/env/listing 有东西可看）。
	exe := filepath.Join(toolsDir, "maven-3.9.9", "bin", "mvn")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatalf("造可执行文件失败：%v", err)
	}

	target, err := toolchain.WriteShim(deps, spec, exe, config, "Linux")
	if err != nil {
		t.Fatalf("写 shim 失败：%v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("shim 没写出来（生产 WriteFS 是兜底桩？）：%v", err)
	}
	if !strings.Contains(string(data), "exec "+exe+` "$@"`) {
		t.Fatalf("shim 内容不对：%q", data)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat shim 失败：%v", err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("shim 的可执行位应当是 0755（生产 Chmod 是兜底桩？），实际 %v",
			info.Mode().Perm())
	}

	rows, err := toolchain.ListInstalled(deps, config)
	if err != nil || len(rows) == 0 {
		t.Fatalf("list_installed 失败：rows=%d err=%v", len(rows), err)
	}
	first, _ := rows[0].(interface{ Get(string) (any, bool) })
	if first == nil {
		t.Fatal("list_installed 的行不是保序对象")
	}
	installed, _ := first.Get("installed")
	shim, _ := first.Get("shim")
	if installed != filepath.Join(toolsDir, "maven-3.9.9") || shim != target {
		t.Fatalf("list_installed 的生产读面不对：installed=%v shim=%v", installed, shim)
	}

	env, err := toolchain.ToolchainEnv(deps, config)
	if err != nil {
		t.Fatalf("toolchain_env 失败：%v", err)
	}
	pathValue, _ := env.Get("PATH")
	text, _ := pathValue.(string)
	if !strings.Contains(text, filepath.Join(toolsDir, "bin")) {
		t.Fatalf("toolchain_env 的 PATH 里应当有 shim 目录与安装目录：%q", text)
	}
	if !strings.Contains(text, filepath.Join(toolsDir, "maven-3.9.9", "bin")) {
		t.Fatalf("toolchain_env 的 PATH 里应当有已装工具的 bin：%q", text)
	}

	changed, err := toolchain.Remove(deps, "maven", config)
	if err != nil || !changed {
		t.Fatalf("remove 应当真的删掉东西：changed=%v err=%v", changed, err)
	}
	if _, statErr := os.Stat(filepath.Join(toolsDir, "maven-3.9.9")); statErr == nil {
		t.Fatal("安装目录没被删掉（生产 RemoveAll 是兜底桩？）")
	}
	if _, statErr := os.Stat(target); statErr == nil {
		t.Fatal("shim 没被删掉（生产 Remove 是兜底桩？）")
	}

	// 认不出的 key → `(false, nil)`（参考实现的 None 分支）。
	unknown, err := toolchain.Remove(deps, "ghost-tool", config)
	if err != nil || unknown {
		t.Fatalf("认不出的 key 应当是 (false, nil)：%v %v", unknown, err)
	}
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

// 顺序类契约（金标比对走 `CanonicalString`，**按键排序**，看不见字段顺序 → 只能单测钉住，
// §10.4 第 49 条）。这三处的顺序都会**进用户可见的界面 / JSON**：
//
//   - `deployfix tools list` 的每一行（key/title/version/installed/host/shim）；
//   - `toolchain_env` 返回的表（PATH → JAVA_HOME）；
//   - 四个 `*_plan` 的结论（needed/host/installed/action/version[/path]/message）。
func TestOrderContracts(t *testing.T) {
	deps := installDeps(closedGatesInstall)

	base := t.TempDir()
	toolsDir := filepath.Join(base, "tools")
	config := map[string]any{"toolchain": map[string]any{"dir": toolsDir}}
	if err := os.MkdirAll(filepath.Join(toolsDir, "bin"), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	exe := filepath.Join(toolsDir, "maven-3.9.9", "bin", "mvn")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(exe, []byte("x"), 0o644); err != nil {
		t.Fatalf("造文件失败：%v", err)
	}

	rows, err := toolchain.ListInstalled(deps, config)
	if err != nil {
		t.Fatalf("list_installed 失败：%v", err)
	}
	if got := fieldNames(rows[0]); strings.Join(got, ",") !=
		"key,title,version,installed,host,shim" {
		t.Fatalf("list_installed 的字段顺序不对：%v（界面按它排）", got)
	}

	env, err := toolchain.ToolchainEnv(deps, config)
	if err != nil {
		t.Fatalf("toolchain_env 失败：%v", err)
	}
	if got := fieldNames(env); strings.Join(got, ",") != "PATH" {
		t.Fatalf("toolchain_env 的键序不对（应当只有 PATH）：%v", got)
	}

	empty := ""
	missing, err := toolchain.JavaPlan(deps, nil, config,
		toolchain.PlanOptions{HostVersion: &empty, Installed: map[string]string{}})
	if err != nil {
		t.Fatalf("java_plan 失败：%v", err)
	}
	if got := fieldNames(missing); strings.Join(got, ",") !=
		"needed,host,installed,action,version,message" {
		t.Fatalf("java_plan（missing）的键序不对：%v", got)
	}
	host := "17.0.9"
	project := filepath.Join(base, "proj")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("建项目目录失败：%v", err)
	}
	pom := "<maven.compiler.release>17</maven.compiler.release>"
	if err := os.WriteFile(filepath.Join(project, "pom.xml"), []byte(pom), 0o644); err != nil {
		t.Fatalf("造 pom.xml 失败：%v", err)
	}
	installed, err := toolchain.JavaPlan(deps, &project, config, toolchain.PlanOptions{
		HostVersion: &host,
		Installed:   map[string]string{"17": toolsDir + "/java-17"},
	})
	if err != nil {
		t.Fatalf("java_plan 失败：%v", err)
	}
	if got := fieldNames(installed); strings.Join(got, ",") !=
		"needed,host,installed,action,version,path,message" {
		t.Fatalf("java_plan（use_installed）的键序不对：%v", got)
	}
}

// `AsURI` 的两种路径形态（**真机上补的**：Windows 上 `config.ExpandUser` 给的是盘符路径，
// 第一版只认前导 `/` → 离线目录那个功能在 Windows 上直接报错）。
//
// 对账口径来自 Python：`PureWindowsPath("C:\\a b\\c.tar.gz").as_uri()` =
// `file:///C:/a%20b/c.tar.gz`（`_scratch/p213_uri.py` 实测）。
func TestAsURIBothFlavours(t *testing.T) {
	cases := map[string]string{
		"/home/x/off line/a.tgz":                        "file:///home/x/off%20line/a.tgz",
		"/var/tmp/apache-m.tgz":                         "file:///var/tmp/apache-m.tgz",
		`C:\x\off line\a.tgz`:                           "file:///C:/x/off%20line/a.tgz",
		"C:/x/off line/a.tgz":                           "file:///C:/x/off%20line/a.tgz",
		`C:\Users\22768\.deployfix\tools\jdk-17.tar.gz`: "file:///C:/Users/22768/.deployfix/tools/jdk-17.tar.gz",
	}
	for raw, want := range cases {
		got, err := toolchain.AsURI(raw)
		if err != nil || got != want {
			t.Errorf("AsURI(%q) = (%q, %v)，期望 %q", raw, got, err, want)
		}
	}
	if _, err := toolchain.AsURI("off line/a.tgz"); err == nil {
		t.Error("相对路径应当报错（参考实现抛 ValueError）")
	}
}

// `ArchName` 的词法（离线目录按官方归档名找同名文件那条路的前半）。
func TestArchNameLexical(t *testing.T) {
	cases := map[string]string{
		"https://x/y/apache-maven-3.9.9-bin.tar.gz": "apache-maven-3.9.9-bin.tar.gz",
		"https://x/y/":       "y",
		"https://x/y":        "y",
		"maven-3.9.9.tar.gz": "maven-3.9.9.tar.gz",
		"/var/tmp/local.tgz": "local.tgz",
		"/":                  "archive",
		"":                   "archive",
	}
	for raw, want := range cases {
		if got := toolchain.ArchName(raw); got != want {
			t.Errorf("ArchName(%q) = %q，期望 %q", raw, got, want)
		}
	}
}

func fieldNames(value any) []string {
	object, ok := value.(*pyjson.Object)
	if !ok {
		return []string{"<not-an-object>"}
	}
	out := []string{}
	for _, field := range object.Fields() {
		out = append(out, field.Key)
	}
	return out
}

func writeTar(t *testing.T, path, name string, data []byte) {
	t.Helper()
	buffer := &bytes.Buffer{}
	writer := tar.NewWriter(buffer)
	if err := writer.WriteHeader(&tar.Header{
		Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatalf("写 tar 头失败：%v", err)
	}
	if _, err := writer.Write(data); err != nil {
		t.Fatalf("写 tar 体失败：%v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("收尾 tar 失败：%v", err)
	}
	if err := os.WriteFile(path, buffer.Bytes(), 0o644); err != nil {
		t.Fatalf("落盘 tar 失败：%v", err)
	}
}

func writeZip(t *testing.T, path, name string, data []byte) {
	t.Helper()
	buffer := &bytes.Buffer{}
	writer := zip.NewWriter(buffer)
	entry, err := writer.Create(name)
	if err != nil {
		t.Fatalf("建 zip 条目失败：%v", err)
	}
	if _, err := entry.Write(data); err != nil {
		t.Fatalf("写 zip 体失败：%v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("收尾 zip 失败：%v", err)
	}
	if err := os.WriteFile(path, buffer.Bytes(), 0o644); err != nil {
		t.Fatalf("落盘 zip 失败：%v", err)
	}
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", path, err)
	}
	if string(data) != want {
		t.Fatalf("%s 的内容应当是 %q，实际 %q", path, want, data)
	}
}
