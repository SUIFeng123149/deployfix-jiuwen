package install

import (
	"strings"
	"testing"
)

// fakeIsFile 造一份"这些路径存在"的假文件系统。
func fakeIsFile(existing ...string) func(string) bool {
	set := make(map[string]bool, len(existing))
	for _, path := range existing {
		set[strings.ToLower(path)] = true
	}
	return func(path string) bool { return set[strings.ToLower(path)] }
}

// fakeGetenv 造一份只认给定键的环境。
func fakeGetenv(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

const (
	ps5 = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	ps7 = `C:\Program Files\PowerShell\7\pwsh.exe`
)

func TestWellKnownPowerShellFindsSystemPowerShell(t *testing.T) {
	got := wellKnownPowerShell("powershell", fakeGetenv(map[string]string{}), fakeIsFile(ps5))
	if got != ps5 {
		t.Fatalf("PATH 里没有时该按固定落点找到系统自带那份：got=%q want=%q", got, ps5)
	}
}

func TestWellKnownPowerShellHonorsSystemRoot(t *testing.T) {
	custom := `D:\Win\System32\WindowsPowerShell\v1.0\powershell.exe`
	got := wellKnownPowerShell("powershell.exe",
		fakeGetenv(map[string]string{"SystemRoot": `D:\Win`}), fakeIsFile(custom))
	if got != custom {
		t.Fatalf("SystemRoot 变了要跟着变（不能写死 C:\\Windows）：got=%q", got)
	}
}

func TestWellKnownPowerShellPrefersPowerShell7ForPwsh(t *testing.T) {
	got := wellKnownPowerShell("pwsh", fakeGetenv(map[string]string{"ProgramFiles": `C:\Program Files`}),
		fakeIsFile(ps5, ps7))
	if got != ps7 {
		t.Fatalf("问 pwsh 只能回 PowerShell 7（5.1 不能顶替）：got=%q", got)
	}
	// 反证：机器上只有 5.1 时，问 pwsh 必须回空（绝不能拿 5.1 冒充 7）
	if got := wellKnownPowerShell("pwsh", fakeGetenv(map[string]string{}), fakeIsFile(ps5)); got != "" {
		t.Fatalf("只有 Windows PowerShell 5.1 时不该把 pwsh 顶上去：got=%q", got)
	}
}

func TestWellKnownPowerShellNeverFallsBackForOtherTools(t *testing.T) {
	for _, name := range []string{"winget", "git", "taskkill.exe", ""} {
		if got := wellKnownPowerShell(name, fakeGetenv(map[string]string{}), fakeIsFile(ps5)); got != "" {
			t.Fatalf("%q 不该走这一档（只有 PowerShell 有固定落点）：got=%q", name, got)
		}
	}
}

func TestWellKnownPowerShellMissingFileStaysEmpty(t *testing.T) {
	if got := wellKnownPowerShell("powershell", fakeGetenv(map[string]string{}), fakeIsFile()); got != "" {
		t.Fatalf("固定落点一个都不存在时该回空（不能报一个不存在的路径）：got=%q", got)
	}
}

func TestWellKnownPowerShellNilProbeIsSafe(t *testing.T) {
	if got := wellKnownPowerShell("powershell", nil, nil); got != "" {
		t.Fatalf("探测函数为 nil 时该回空而不是 panic：got=%q", got)
	}
}
