// Package proc 的**源码守卫**：其它包不许直接 `os/exec`。
//
// 对应 Python 侧的两条源码扫描守卫（`tests/test_proc.py`）：
//   - `test_no_bare_text_true_remains`：任何 `text=True` 必须带 `errors=`（否则中文 Windows 崩）；
//   - `test_console_spawning_sites_use_the_hidden_flag`：起控制台工具的地方必须带 hidden_kwargs()。
//
// Go 侧把这两条合并成一条更硬的规则：**子进程只能从 internal/proc 起**。
// 这样"容错解码 + 隐藏控制台 + 超时"三件事就只有一个入口，不会再出现"D1 债：20+ 处绕过封装"。
//
// 要例外就在调用行（或上一行）写：`//proc-allow-exec: <理由>`。
package proc_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNoBareExecOutsideProcPackage(t *testing.T) {
	root := repoRoot(t)
	offenders := []string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "dist" || name == "vendor" || name == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		// internal/proc 自己可以用；Go 标准库/外部依赖不在此树内。
		if strings.HasPrefix(rel, "internal/proc/") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		lines := strings.Split(string(data), "\n")
		for i, line := range lines {
			if !strings.Contains(line, "exec.Command(") && !strings.Contains(line, "exec.CommandContext(") {
				continue
			}
			if strings.Contains(line, "//") && strings.Contains(line, "proc-allow-exec") {
				continue
			}
			if i > 0 && strings.Contains(lines[i-1], "proc-allow-exec") {
				continue
			}
			offenders = append(offenders, rel+":"+itoa(i+1)+"  "+strings.TrimSpace(line))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫描源码失败：%v", err)
	}
	if len(offenders) > 0 {
		t.Errorf("这些地方直接用了 os/exec，请改走 internal/proc（容错解码 + 隐藏控制台 + 超时）：\n  %s",
			strings.Join(offenders, "\n  "))
	}
}

func TestProcPackageItselfStillUsesExec(t *testing.T) {
	// 反向守卫：internal/proc 必须真的还在起子进程（防止有人把 RunText 改成打桩）。
	root := repoRoot(t)
	data, err := os.ReadFile(filepath.Join(root, "internal", "proc", "proc.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "exec.CommandContext(") {
		t.Fatal("internal/proc/proc.go 里找不到 exec.CommandContext —— RunText 是不是被改成打桩了？")
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd() // 测试在 internal/proc 里跑
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(dir, "..", ".."))
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	out := ""
	for n > 0 {
		out = string(rune('0'+n%10)) + out
		n /= 10
	}
	return out
}
