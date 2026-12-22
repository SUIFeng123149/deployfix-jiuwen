package install_test

// gobundle_test.go —— 第十七条轨道（Go 单文件引擎包）的判据：**真装、真跑、真卸**。
//
// 为什么单独一份而不是塞进金标：金标重放的是**参考实现**那份行为（Python 引擎包），
// 而"Go 形态"在参考实现里**不存在** —— 它只能靠**真文件系统 + 真子进程**来判
//（打桩会把这一轨最要紧的那件事判丢：这个包在**没有 Python** 的机器上照样装得上、跑得起来）。
//
// 三条判据：
//
//	① `EnginePlanInstall` 在**没有任何 Python** 的装配上照样成功（这是整轨的目的）；
//	② `EngineInstall` 装完 —— 清单是 Go 形态（`runtime_kind=go`）、启动器跑得动、装后自检通过；
//	③ `EngineUninstall` 卸得掉（且**不动**数据目录）。

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/install"
	"deployfix/src/internal/proc"
)

// goBundleFixture 造一个"合成 Go 引擎包"目录：清单 + 一个**真的会跑**的可执行文件。
//
// 那个 `DeployFix` 用 shell 脚本而不是真二进制：判据要的是"安装器把它当引擎直接跑"，
// 脚本足够（真二进制的端到端在 `acceptance/67` 上，那里用的是构建脚本产出的真交付物）。
// **名字必须是 `DeployFix`**（不是 `engine`）：`internal/engine/lifecycle.go` 的 pid 复用防护
// 要求 cmdline 里含 `deployfix`，否则 `engine stop` 拒绝终止 —— 这里跟着真包的口径走。
func goBundleFixture(t *testing.T) (string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("这份用 POSIX shell 当引擎；Windows 侧的真二进制端到端在 acceptance/67")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"  version) echo \"妙手（DeployFix）v9.9.9-test\"; exit 0 ;;\n" +
		"  *) echo \"engine-stub $*\"; exit 0 ;;\n" +
		"esac\n"
	enginePath := filepath.Join(dir, "DeployFix")
	if err := os.WriteFile(enginePath, []byte(script), 0o755); err != nil {
		t.Fatalf("写合成引擎：%v", err)
	}
	meta := `{
  "schema": 1,
  "version": "9.9.9-test",
  "runtime": "go",
  "entrypoints": {"posix": "DeployFix", "windows": "DeployFix.exe"},
  "platforms": {"linux-x86_64": "DeployFix", "windows-x86_64": "DeployFix.exe"},
  "file_count": 2
}
`
	if err := os.WriteFile(filepath.Join(dir, "bundle.json"), []byte(meta), 0o644); err != nil {
		t.Fatalf("写 bundle.json：%v", err)
	}
	return dir, enginePath
}

// goBundleDeps 造一份**闸门全开、且机器上没有 Python** 的生产装配。
//
// 为什么 `Which` 要改成"永远找不到 Python"：这一轨的全部意义就是"不需要 Python 也能装/跑"，
// 而 `FindRuntime` 会去打 5 次 `which` + 1 次 `run` —— 让它们全部落空，判据才真的在判那件事。
// 命中"Python 包本该回错"那一格由 ① 的反证负责（见 `TestGoBundlePlanDoesNotNeedPython` 的后半段）。
func goBundleDeps(t *testing.T) install.Deps {
	t.Helper()
	home := t.TempDir()
	deps := install.System(install.SystemOptions{
		GateEnv: func(string) string { return "1" },
	})
	deps.Which = func(string) string { return "" }
	deps.Environ = func(name string) string {
		switch name {
		case "DEPLOYFIX_HOME":
			return filepath.Join(home, ".deployfix")
		case "HOME":
			return home
		}
		return os.Getenv(name)
	}
	return deps
}

func TestGoBundlePlanDoesNotNeedPython(t *testing.T) {
	bundle, _ := goBundleFixture(t)
	deps := goBundleDeps(t)

	plan, err := install.EnginePlanInstall(deps, bundle, install.EnginePlanOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("Go 引擎包在**没有 Python** 的机器上规划失败（这一轨就是为了消掉这个前提）：%v", err)
	}
	if !strings.HasSuffix(plan.Runtime, "DeployFix") {
		t.Errorf("计划里的运行时应当是**包内的引擎本体**（<root>/engine/DeployFix），实际 %q", plan.Runtime)
	}
	// **反证那一半**：同一个装配、同一个 `Which`（机器上没有 Python），换成一个 Python 形态的包
	// ⇒ 必须响亮回"找不到可用的 Python ≥3.10"（证明上一条不是"判据根本没跑"）。
	pythonBundle := t.TempDir()
	if err := os.WriteFile(filepath.Join(pythonBundle, "bundle.json"),
		[]byte(`{"schema": 1, "version": "9.9.9-test", "python_requires": ">=3.10"}`), 0o644); err != nil {
		t.Fatalf("写 Python 形态清单：%v", err)
	}
	if _, err := install.EnginePlanInstall(deps, pythonBundle,
		install.EnginePlanOptions{Root: t.TempDir()}); err == nil {
		t.Fatal("Python 形态的包在无 Python 的机器上竟然规划成功了 —— 那说明这条判据是空转的")
	} else if !strings.Contains(err.Error(), "Python") {
		t.Errorf("错误文案应当点名 Python，实际：%v", err)
	}
}

func TestGoBundleInstallRunUninstall(t *testing.T) {
	bundle, _ := goBundleFixture(t)
	deps := goBundleDeps(t)
	root := t.TempDir()

	result, err := install.EngineInstall(deps, bundle, install.EngineInstallOptions{
		Root: root, Force: true, Verify: true,
	})
	if err != nil {
		t.Fatalf("装 Go 引擎包失败：%v", err)
	}
	if got := pyStrOf(result, "runtime_kind"); got != "go" {
		t.Errorf("清单里 `runtime_kind` 应当是 go（自检靠它决定怎么跑），实际 %q", got)
	}
	if got := pyStrOf(result, "version"); got != "9.9.9-test" {
		t.Errorf("清单里的版本应当来自 bundle.json，实际 %q", got)
	}
	if got := pyStrOf(result, "runtime_managed_by_uv"); got != "False" {
		t.Errorf("Go 形态不该说运行时由 uv 管，实际 %q", got)
	}
	if got := pyStrOf(result, "runtime"); got != filepath.Join(root, "engine", "DeployFix") {
		t.Errorf("清单里的 runtime 应当是包内那个引擎，实际 %q", got)
	}
	// 启动器（用户真正敲的那个）跑得动 —— 真起一次子进程（**走 internal/proc**，源码守卫要求）。
	launcher := filepath.Join(root, "deployfix")
	run, runErr := proc.RunText([]string{launcher, "version"}, proc.Options{Timeout: 60 * time.Second})
	output := ""
	if run != nil {
		output = run.Stdout + run.Stderr
	}
	if runErr != nil || run == nil || run.ReturnCode != 0 {
		t.Fatalf("启动器跑不起来（%s）：err=%v\n%s", launcher, runErr, output)
	}
	if !strings.Contains(output, "DeployFix") {
		t.Errorf("启动器的输出不像版本行：%q", output)
	}
	// 装后自检（判据层那条）自己也是绿的。
	if ok, detail := install.EngineVerifyInstall(deps, root, 60); !ok {
		t.Errorf("装后自检没过：%s", detail)
	}
	status := install.EngineStatus(deps, root)
	if value, present := status.Get("installed"); !present || value != true {
		t.Errorf("EngineStatus 应当报 installed=true，实际 %v", status)
	}
	// 卸载：删安装根、**不动**数据目录。
	dataDir := pyStrOf(result, "data_dir")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("造数据目录：%v", err)
	}
	if _, unErr := install.EngineUninstall(deps, install.EngineUninstallOptions{Root: root}); unErr != nil {
		t.Fatalf("卸载失败：%v", unErr)
	}
	if _, statErr := os.Stat(root); !os.IsNotExist(statErr) {
		t.Errorf("卸载后安装根还在：%v", statErr)
	}
	if _, statErr := os.Stat(dataDir); statErr != nil {
		t.Errorf("卸载**不该**动数据目录：%v", statErr)
	}
}

// pyStrOf 把清单里那一格读成"人看得懂的文本"（bool 走 Python 的 True/False 口径）。
func pyStrOf(obj interface{ Get(string) (any, bool) }, key string) string {
	value, present := obj.Get(key)
	if !present {
		return ""
	}
	switch item := value.(type) {
	case string:
		return item
	case bool:
		if item {
			return "True"
		}
		return "False"
	default:
		return ""
	}
}
