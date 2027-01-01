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
