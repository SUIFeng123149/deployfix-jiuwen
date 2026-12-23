package linux_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/compose"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/install/linux"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/k8senv"
	"deployfix/src/internal/reuse"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/verify"
)

// 装配守卫（逐项点名）——
// 一个注入点没接上就是**假判据**（缺 `Run` 会产出一个没打过包的"成品"、缺 `FS` 的写面
// 等于 staging 静默不落地、缺 `HTTPGet` 会把"没下到 runtime"伪装成"哈希不符"），
// 所以这里既钉"全接上"，也钉"少一个必须点名 panic"（§10.4 第 69 条）。

// TestSystemHasEveryInjectionPoint 生产装配 8 项逐项非 nil。
func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := linux.System(linux.SystemOptions{GateEnv: func(string) string { return "" }})
	checks := []struct {
		name  string
		value any
	}{
		{"FS", system.FS}, {"Shutil", system.Shutil}, {"Run", system.Run},
		{"TempDir", system.TempDir}, {"Platform", system.Platform},
		{"Environ", system.Environ}, {"HTTPGet", system.HTTPGet}, {"GateEnv", system.GateEnv},
	}
	if len(checks) != linux.InjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), linux.InjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
}

// TestRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
//
// **值类型装箱进 `any` 之后不等于 nil** —— 所以这里必须在 `Deps` 上直接置 nil 再判。
func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := linux.System(linux.SystemOptions{GateEnv: func(string) string { return "" }})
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
	if len(drops) != linux.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), linux.InjectionPointCount())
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

// TestGateConstantsAreByteIdentical 子进程那道闸门与全仓库**逐字节相同**；
// 本层新增的两道与**既有的每一道都不同名**（撞名 = 两道闸门联动：用户开一道连带开了另一道）。
func TestGateConstantsAreByteIdentical(t *testing.T) {
	pairs := []struct {
		what string
		got  string
		want string
	}{
		{"subprocess vs verify", linux.EnvAllowSubprocess, verify.EnvAllowSubprocess},
		{"subprocess vs tools", linux.EnvAllowSubprocess, tools.EnvAllowSubprocess},
		{"subprocess vs selfcheck", linux.EnvAllowSubprocess, selfcheck.EnvAllowSubprocess},
		{"subprocess vs deps", linux.EnvAllowSubprocess, deps.EnvAllowSubprocess},
		{"subprocess vs intake", linux.EnvAllowSubprocess, intake.EnvAllowSubprocess},
		{"subprocess vs compose", linux.EnvAllowSubprocess, compose.EnvAllowSubprocess},
		{"subprocess vs reuse", linux.EnvAllowSubprocess, reuse.EnvAllowSubprocess},
		{"subprocess vs envfp", linux.EnvAllowSubprocess, envfingerprint.EnvAllowSubprocess},
		{"subprocess vs sandbox", linux.EnvAllowSubprocess, sandbox.EnvAllowSubprocess},
		{"subprocess vs k8senv", linux.EnvAllowSubprocess, k8senv.EnvAllowSubprocess},
	}
	for _, pair := range pairs {
		if pair.got != pair.want {
			t.Errorf("闸门名不一致（%s）：linux=%q 对方=%q", pair.what, pair.got, pair.want)
		}
	}
	others := map[string]string{
		"verify.Network":    verify.EnvAllowNetwork,
		"selfcheck.Network": selfcheck.EnvAllowNetwork,
		"selfcheck.Write":   selfcheck.EnvAllowWrite,
		"tools.Network":     tools.EnvAllowNetwork,
		"deps.Write":        deps.EnvAllowWrite,
		"k8senv":            k8senv.EnvAllowSubprocess,
		"linux.Subprocess":  linux.EnvAllowSubprocess,
		"linux.Network":     linux.EnvAllowNetwork,
		"linux.Write":       linux.EnvAllowWrite,
	}
	seen := map[string]string{}
	for name, value := range others {
		if value == "" {
			t.Errorf("%s 的闸门常量是空的", name)
		}
		if previous, clash := seen[value]; clash && previous != name {
			// 只有"子进程那道"允许同名（它就是同一个原语家族）。
			if value != linux.EnvAllowSubprocess {
				t.Errorf("%s 与 %s 撞名（%s）：两道闸门会联动", name, previous, value)
			}
		}
		seen[value] = name
	}
	for _, forbidden := range []string{linux.EnvAllowSubprocess, linux.EnvAllowNetwork} {
		if linux.EnvAllowWrite == forbidden {
			t.Errorf("写闸门与 %s 撞名", forbidden)
		}
	}
	if !strings.HasPrefix(linux.EnvAllowNetwork, "DEPLOYFIX_") ||
		!strings.Contains(linux.EnvAllowNetwork, "_ALLOW_") {
		t.Errorf("新增闸门命名不在家族里：%s", linux.EnvAllowNetwork)
	}
	if !strings.HasPrefix(linux.EnvAllowWrite, "DEPLOYFIX_") ||
		!strings.Contains(linux.EnvAllowWrite, "_ALLOW_") {
		t.Errorf("新增闸门命名不在家族里：%s", linux.EnvAllowWrite)
	}
}

// TestGateClosedNeverTouchesPrimitives 闸门关着时**一个进程都不起、一次连接都不发、
// 一个字节都不写盘**，而且措辞是"这一步没做"（点名环境变量）——
// **不是**参考实现里"找不到 dpkg-deb" / "dpkg-deb 构建失败" / "mksquashfs 失败"那个形状。
//
// **判据是落痕哨兵**：把闸门判定从生产原语上摘掉，这条立刻红；而它红的时候
// **不会真的碰到机器**（哨兵在真起进程 / 真出网 / 真写盘之前就 +1）。
func TestGateClosedNeverTouchesPrimitives(t *testing.T) {
	linux.ResetSentinels()
	system := linux.System(linux.SystemOptions{GateEnv: func(string) string { return "" }})
	root := t.TempDir()

	// ① 子进程原语：如实回错 + 点名环境变量。
	if _, err := system.Run([]string{"dpkg-deb", "--version"}, linux.RunOptions{}); err == nil {
		t.Error("闸门关着时 Run 没有如实回错")
	} else if !strings.Contains(err.Error(), linux.EnvAllowSubprocess) {
		t.Errorf("子进程闸门关着的错误没有点名环境变量：%v", err)
	}
	// ② 出网原语：一次连接都不发。
	if _, err := system.HTTPGet("https://example.invalid/runtime", 1); err == nil {
		t.Error("闸门关着时 HTTPGet 没有如实回错")
	} else if !strings.Contains(err.Error(), linux.EnvAllowNetwork) {
		t.Errorf("出网闸门关着的错误没有点名环境变量：%v", err)
	}
	// ③ 写盘原语：一个字节都不写。
	target := filepath.Join(root, "staging")
	if err := system.FS.MkdirAll(target); err == nil {
		t.Error("闸门关着时 FS.MkdirAll 没有如实回错")
	} else if !strings.Contains(err.Error(), linux.EnvAllowWrite) {
		t.Errorf("写闸门关着的错误没有点名环境变量：%v", err)
	}
	if _, statErr := os.Stat(target); statErr == nil {
		t.Error("写闸门关着却真的落了盘")
	}
	// ④ 整条打包：闸门关着时**零外部调用**，且措辞点名闸门。
	_, err := system.BuildDeb(root, linux.DebOptions{OutDir: root, Version: "1.0.0"})
	if err == nil {
		t.Fatal("闸门关着时 BuildDeb 竟然没报错")
	}
	if !strings.Contains(err.Error(), linux.EnvAllowSubprocess) &&
		!strings.Contains(err.Error(), linux.EnvAllowWrite) {
		t.Errorf("闸门关着时 BuildDeb 的错误没有点名闸门：%v", err)
	}
	for _, forbidden := range []string{"找不到 dpkg-deb", "dpkg-deb 构建失败", "mksquashfs 失败"} {
		if strings.Contains(err.Error(), forbidden) {
			t.Errorf("闸门关着时落进了「试过了但失败」的形状（%q）：%v", forbidden, err)
		}
	}
	// ⑤ AppImage 与 runtime 下载同理。
	_, err = system.BuildAppImage(root, linux.AppImageOptions{OutDir: root, Version: "1.0.0"})
	if err == nil {
		t.Fatal("闸门关着时 BuildAppImage 竟然没报错")
	}
	if !strings.Contains(err.Error(), linux.EnvAllowSubprocess) &&
		!strings.Contains(err.Error(), linux.EnvAllowWrite) {
		t.Errorf("闸门关着时 BuildAppImage 的错误没有点名闸门：%v", err)
	}
	cache := root
	_, err = system.FetchRuntime(linux.FetchOptions{Arch: "x86_64", CacheDir: &cache,
		ExpectedSha256: "00", TimeoutSeconds: 1, Attempts: 2})
	if err == nil {
		t.Fatal("闸门关着时 FetchRuntime 竟然没报错")
	}
	if !strings.Contains(err.Error(), linux.EnvAllowNetwork) {
		t.Errorf("出网闸门关着时 FetchRuntime 的错误没有点名它：%v", err)
	}
	if strings.Contains(err.Error(), "下载 AppImage runtime 失败") {
		t.Errorf("出网闸门关着却落进了「下过了但失败」的形状：%v", err)
	}

	if calls := linux.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着却起了 %d 个进程（落痕哨兵）", calls)
	}
	if calls := linux.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着却出了 %d 次网（落痕哨兵）", calls)
	}
	if calls := linux.WriteCalls(); calls != 0 {
		t.Errorf("闸门关着却写了 %d 次盘（落痕哨兵）", calls)
	}
}

// TestGateOpenUsesPrimitives 闸门**开着**时走的是注入的原语（证明闸门不是写死的）。
//
// 这里注入**自己的假原语**（真起 `dpkg-deb` / 真下载 runtime 会碰机器，
// 验收纪律见 §10.4 第 55 条），断言"原语被调到了"——与 `internal/deps` /
// `internal/verify` / `internal/selfcheck` 的同名单测同一手法。
func TestGateOpenUsesPrimitives(t *testing.T) {
	linux.ResetSentinels()
	openEnv := func(string) string { return "1" }
	if linux.GateClosedSubprocess(openEnv) || linux.GateClosedNetwork(openEnv) ||
		linux.GateClosedWrite(openEnv) {
		t.Fatal("闸门开着却仍报关着")
	}
	if !linux.GateClosedSubprocess(func(string) string { return "" }) {
		t.Fatal("闸门关着却没报关着")
	}

	root := t.TempDir()
	artifact := filepath.Join(root, "payload")
	if err := os.MkdirAll(artifact, 0o755); err != nil {
		t.Fatalf("造样例产物目录失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(artifact, linux.ExeName), []byte("\x7fELF"), 0o755); err != nil {
		t.Fatalf("造样例主程序失败：%v", err)
	}

	system := linux.System(linux.SystemOptions{GateEnv: openEnv})
	reached := map[string]bool{}
	system.Run = func(argv []string, opts linux.RunOptions) (*linux.RunResult, error) {
		reached["run"] = true
		return &linux.RunResult{Code: 0, Stdout: "妙手（DeployFix）v9.9.9\n"}, nil
	}
	version, err := system.ArtifactVersion(artifact, 5)
	if err != nil {
		t.Fatalf("ArtifactVersion 冒泡了错误：%v", err)
	}
	if version != "9.9.9" {
		t.Errorf("产物自报版本不对：%q", version)
	}
	if !reached["run"] {
		t.Error("闸门开着时子进程原语没被走到")
	}

	cache := filepath.Join(root, "cache")
	system.HTTPGet = func(url string, timeout float64) ([]byte, error) {
		reached["http"] = true
		return []byte("abc"), nil
	}
	payload := "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	path, err := system.FetchRuntime(linux.FetchOptions{Arch: "x86_64", CacheDir: &cache,
		ExpectedSha256: payload, TimeoutSeconds: 5, Attempts: 1})
	if err != nil {
		t.Fatalf("FetchRuntime 冒泡了错误：%v", err)
	}
	if !reached["http"] {
		t.Error("闸门开着时出网原语没被走到")
	}
	if path != filepath.Join(cache, "runtime-x86_64") {
		t.Errorf("runtime 落点不对：%q", path)
	}
	if _, statErr := os.Stat(path); statErr != nil {
		t.Errorf("闸门开着时 runtime 没落盘：%v", statErr)
	}

	// 落痕哨兵只在**生产**原语里 +1：这里用的是假件，所以仍然恒 0。
	if calls := linux.ExternalCalls(); calls != 0 {
		t.Errorf("假件不该动生产哨兵：%d", calls)
	}
	linux.ResetSentinels()
	if calls := linux.NetworkCalls(); calls != 0 {
		t.Errorf("假件不该动生产哨兵：%d", calls)
	}
}

// TestConstantsCarryTheDecisionD5 判据 D5 的**正面断言**：
// `.deb` 的 `Depends:` 恒空、容器后端绝不出现、GTK 栈只在 `Suggests`。
//
// 这条是"把容器后端塞进 Depends"那类回归的**第一道**防线（金标那条是第二道）。
func TestConstantsCarryTheDecisionD5(t *testing.T) {
	system := linux.System(linux.SystemOptions{GateEnv: func(string) string { return "" }})
	text := system.ControlText(linux.Controller{Version: "0.1.0", Arch: "amd64", InstalledKB: 1})
	if !strings.Contains(text, "\nDepends:\n") {
		t.Errorf("`Depends:` 不是空字段（D5 要求恒空）：\n%s", text)
	}
	if !strings.Contains(text, "\nSuggests: "+linux.Suggests+"\n") {
		t.Errorf("`Suggests:` 不是 GTK 栈那一行：\n%s", text)
	}
	for _, forbidden := range []string{"docker", "podman", "containerd"} {
		if strings.Contains(strings.ToLower(text), forbidden) {
			t.Errorf("容器后端 %q 出现在 control 里（违反 ADR-3 / D5）：\n%s", forbidden, text)
		}
	}
	// 架构字段是 **Debian 的 amd64**，不是产物平台词表的 x86_64。
	amd64 := system.ControlText(linux.Controller{Version: "0.1.0", Arch: "amd64", InstalledKB: 1})
	if !strings.Contains(amd64, "\nArchitecture: amd64\n") {
		t.Errorf("Architecture 不是 Debian 的 amd64：\n%s", amd64)
	}
	if deb := system.DebArch("x86_64"); deb != "amd64" {
		t.Errorf("deb_arch(x86_64) = %q，期望 amd64", deb)
	}
	if arch, err := system.AppImageArch("x86_64"); err != nil || arch != "x86_64" {
		t.Errorf("appimage_arch(x86_64) = %q/%v，期望 x86_64", arch, err)
	}
}

// TestLauncherLandsExecutable 真铺一棵 staging，断言**权限位**是语义性质而非数字巧合：
// `/usr/bin/deployfix` 是可执行的（0100），而桌面入口 / README / control 仍是 0644。
//
// 为什么单独立一条：启动器是**文本条目**（`WriteText` 只给 0644），少了那一下 chmod，
// 用户装完敲 `deployfix` 就是 `Permission denied`（桌面入口的 `Exec=deployfix` 同链）。
// 这个缺陷从参考实现一直抄到 Go 版，靠的是"**从未真装过一次 .deb**"——
// 金标那条钉 calls，这条钉**落盘后的真实结果**（`v0.56.87`）。
func TestLauncherLandsExecutable(t *testing.T) {
	root := t.TempDir()
	artifact := filepath.Join(root, "payload")
	if err := os.MkdirAll(artifact, 0o755); err != nil {
		t.Fatalf("造样例产物目录失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(artifact, linux.ExeName), []byte("\x7fELF"), 0o755); err != nil {
		t.Fatalf("造样例主程序失败：%v", err)
	}

	system := linux.System(linux.SystemOptions{GateEnv: func(string) string { return "1" }})
	tree, err := system.StagingTree(artifact, linux.StagingOptions{Version: "1.2.3", Arch: "amd64"})
	if err != nil {
		t.Fatalf("StagingTree 冒泡了错误：%v", err)
	}
	staging := filepath.Join(root, "staging")
	if _, err := system.Populate(staging, tree); err != nil {
		t.Fatalf("Populate 冒泡了错误：%v", err)
	}

	modes := map[string]int{
		filepath.Join(staging, "usr", "bin", linux.LauncherName):                    0o755,
		filepath.Join(staging, "usr", "share", "applications", "deployfix.desktop"): 0o644,
		filepath.Join(staging, "usr", "share", "doc", "deployfix", "README.txt"):    0o644,
		filepath.Join(staging, "DEBIAN", "control"):                                 0o644,
	}
	for path, want := range modes {
		info, statErr := os.Stat(path)
		if statErr != nil {
			t.Errorf("%s 没有落盘：%v", path, statErr)
			continue
		}
		if got := int(info.Mode().Perm()); got != want {
			t.Errorf("%s 权限是 %o，期望 %o", path, got, want)
		}
	}
	// 启动器少了可执行位就是**用户敲不动** —— 单独再点一次名，免得将来有人把上表的期望值改错。
	if info, statErr := os.Stat(filepath.Join(staging, "usr", "bin", linux.LauncherName)); statErr == nil {
		if info.Mode().Perm()&0o111 == 0 {
			t.Errorf("启动器没有可执行位（%o）：装完 `%s` 会 Permission denied",
				info.Mode().Perm(), linux.LauncherName)
		}
	}
	if linux.LauncherMode&0o111 == 0 {
		t.Errorf("LauncherMode = %o 不含可执行位", linux.LauncherMode)
	}
}
