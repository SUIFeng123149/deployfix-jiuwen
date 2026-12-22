package remote_test

// gobundle_test.go —— 第十七条轨道（Go 单文件引擎包）在**远端首推**这条链上的判据。
//
// 这一轨要消掉的前提是**远端必须有 Python**（参考实现：`probe.Python == ""` 直接 blocked，
// 解压还要 `python -m zipfile`）。所以这里判三件事：
//
//	① **没有 Python 的远端** + Go 包 ⇒ `push`（而不是 blocked），且步骤里没有"解压/python"；
//	② 同一个探测、换成 Python 形态的包 ⇒ 仍然 blocked（**反证**：证明 ① 不是"判据没跑"）；
//	③ 真跑一次 `Bootstrap`：拿本机当"远端"（注入 `Push` 与 `Run`），
//	   断言两个文件真的落到了 `<root>/DeployFix` 与 `<root>/bundle.json`、自检真的跑过。

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/remote"
)

// writeBundle 造一个合成分发包 zip（只带 `bundle.json` + 一份 POSIX 引擎本体）。
//
// 条目的名字与真包一致（`DeployFix`）：那不是审美 —— 推过去之后它会以这个名字落在
// `<root>/DeployFix`，而 `engine stop` 的 pid 复用防护正是按这个名字认人的。
func writeBundle(t *testing.T, runtime string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "engine.zip")
	meta := `{"schema": 1, "version": "9.9.9-test"`
	if runtime != "" {
		meta += `, "runtime": "` + runtime + `"`
	}
	if runtime == "go" {
		meta += `, "entrypoints": {"posix": "DeployFix", "windows": "DeployFix.exe"},` +
			` "platforms": {"linux-x86_64": "DeployFix", "windows-x86_64": "DeployFix.exe"}`
	}
	meta += "}\n"
	script := "#!/bin/sh\n[ \"$1\" = version ] && echo \"妙手（DeployFix）v9.9.9-test\"\nexit 0\n"

	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("建 zip：%v", err)
	}
	defer func() { _ = file.Close() }()
	writer := zip.NewWriter(file)
	for name, text := range map[string]string{"bundle.json": meta, "DeployFix": script} {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0o755)
		entry, createErr := writer.CreateHeader(header)
		if createErr != nil {
			t.Fatalf("写条目 %s：%v", name, createErr)
		}
		if _, writeErr := entry.Write([]byte(text)); writeErr != nil {
			t.Fatalf("写条目 %s：%v", name, writeErr)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("收 zip：%v", err)
	}
	return path
}

// localTarget 造一个"远端 = 本机某个临时目录"的目标（构造一律走 `ParseTarget`）。
func localTarget(t *testing.T, root string) remote.Target {
	t.Helper()
	target, err := remote.ParseTarget("tester@localhost")
	if err != nil {
		t.Fatalf("ParseTarget：%v", err)
	}
	target.Root = root
	return target
}

func TestGoBundlePlanNeedsNoPython(t *testing.T) {
	goZip := writeBundle(t, "go")
	pythonZip := writeBundle(t, "")
	target := localTarget(t, "/tmp/deployfix-test")
	noPython := remote.ProbeResult{Reachable: true, OSName: "linux", Arch: "x86_64", Python: ""}

	plan := remote.PlanBootstrap(target, goZip, noPython, false)
	if plan.Action != "push" {
		t.Fatalf("没有 Python 的远端 + Go 单文件包 应当是 push，实际 %q（%s）", plan.Action, plan.Reason)
	}
	joined := strings.Join(plan.Steps, " | ")
	// 判据是"**不依赖** Python 与解压"，不是"一个字都不许提 Python" ——
	// 步骤里那句「（**不需要 Python**）」是**给人看的收益说明**，留着（它正是这一轨的目的）。
	if strings.Contains(joined, "解压") || strings.Contains(joined, "zipfile") ||
		strings.Contains(joined, "没有可用的 Python") {
		t.Errorf("Go 包的步骤里不该出现解压 / 依赖 Python：%s", joined)
	}
	if !strings.Contains(joined, "DeployFix") {
		t.Errorf("步骤里应当点明推的是哪个文件：%s", joined)
	}

	// **反证**：同一个探测（没有 Python）+ Python 形态的包 ⇒ 仍然 blocked。
	blocked := remote.PlanBootstrap(target, pythonZip, noPython, false)
	if blocked.Action != "blocked" || !strings.Contains(blocked.Reason, "Python") {
		t.Fatalf("Python 形态的包 + 没有 Python 的远端 应当 blocked 且点名 Python，实际 %q / %q",
			blocked.Action, blocked.Reason)
	}

	// 目标平台不在包里 ⇒ blocked，且**点名包里带了哪些平台**。
	other := remote.PlanBootstrap(target, goZip,
		remote.ProbeResult{Reachable: true, OSName: "darwin", Arch: "arm64"}, false)
	if other.Action != "blocked" {
		t.Fatalf("包里没有 darwin-arm64 时应当 blocked，实际 %q", other.Action)
	}
	if !strings.Contains(other.Reason, "linux-x86_64") {
		t.Errorf("拒绝理由里应当点明包里带了哪些平台，实际 %q", other.Reason)
	}
}

// TestGoBundleBootstrapPushesTwoFiles 拿本机当"远端"**真跑一次** Bootstrap。
//
// 注入两条缝：`Push`（本地文件 → "远端"路径 = 复制）与 `Run`（把 ssh 命令在本机 `sh -c` 跑）。
// 探测输出**故意假造**成"没有 Python 的 linux/x86_64"——那一格是本轨的前提，必须假造得出来。
func TestGoBundleBootstrapPushesTwoFiles(t *testing.T) {
	root := t.TempDir()
	target := localTarget(t, root)
	pushed := []string{}
	env := remote.Env{
		Say: func(string) {},
		Push: func(_ remote.Target, local string, remotePath string, _ remote.Env) error {
			data, err := os.ReadFile(local)
			if err != nil {
				return err
			}
			pushed = append(pushed, filepath.Base(remotePath))
			return os.WriteFile(remotePath, data, 0o755)
		},
		Run: func(argv []string, _ time.Duration, _ map[string]string) (int, string, error) {
			if len(argv) == 0 {
				return 1, "", nil
			}
			command := argv[len(argv)-1]
			if strings.Contains(command, "uname -s") {
				// 远端"事实"：可用的 linux/x86_64，**没有 Python**（参考实现到这一步就 blocked 了）。
				return 0, "OS=linux\nARCH=x86_64\n", nil
			}
			// 拿本机当"远端"跑那条命令 —— **走 internal/proc**（源码守卫：子进程只能从那儿起）。
			result, runErr := proc.RunText([]string{"sh", "-c", command},
				proc.Options{Timeout: 60 * time.Second})
			if runErr != nil {
				return 1, "", nil
			}
			return result.ReturnCode, result.Stdout + result.Stderr, nil
		},
	}

	plan, err := remote.Bootstrap(target, writeBundle(t, "go"), false, env)
	if err != nil {
		t.Fatalf("Bootstrap 失败：%v", err)
	}
	if len(pushed) != 2 {
		t.Fatalf("应当只推两个文件（DeployFix + bundle.json），实际推了 %v", pushed)
	}
	for _, name := range []string{"DeployFix", "bundle.json"} {
		if _, statErr := os.Stat(filepath.Join(root, name)); statErr != nil {
			t.Errorf("远端少了一个文件 %s：%v", name, statErr)
		}
	}
	// 推过去的那一份真的可执行（自检那一句就是跑它）。
	run, runErr := proc.RunText([]string{filepath.Join(root, "DeployFix"), "version"},
		proc.Options{Timeout: 60 * time.Second})
	output := ""
	if run != nil {
		output = run.Stdout + run.Stderr
	}
	if runErr != nil || run == nil || run.ReturnCode != 0 || !strings.Contains(output, "DeployFix") {
		t.Errorf("推过去的 DeployFix 跑不起来：err=%v out=%q", runErr, output)
	}
	if last := plan.Steps[len(plan.Steps)-1]; last != "完成" {
		t.Errorf("计划应当以「完成」收尾，实际 %q", last)
	}
}
