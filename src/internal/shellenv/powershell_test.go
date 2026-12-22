package shellenv_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/shellenv"
)

// 「PATH 里没有 PowerShell 时按固定落点再找」的判据（用户 2026-10-21 真机现场）。
//
// 这里钉三件事：① 系统自带那份排第一；② 环境变量缺省时的兜底是 `C:\Windows`；
// ③ 两个 Program Files 指同一个目录时**不许**出现重复项（去重是给调用方的契约：
// 它按顺序 `IsFile` 试探，重复项只是白跑）。

func TestPowerShellWellKnownPrefersSystemPowerShell(t *testing.T) {
	paths := shellenv.PowerShellWellKnown(mapEnv(map[string]string{
		"SystemRoot":        `D:\WINNT`,
		"ProgramFiles":      `C:\Program Files`,
		"ProgramFiles(x86)": `C:\Program Files (x86)`,
	}))
	if len(paths) == 0 {
		t.Fatal("一个候选都没有 —— PATH 被裁剪时就没有第二档了")
	}
	want := `D:\WINNT\System32\WindowsPowerShell\v1.0\powershell.exe`
	if paths[0] != want {
		t.Errorf("第一条应当是系统自带的 Windows PowerShell：%q != %q", paths[0], want)
	}
	joined := strings.Join(paths, "|")
	for _, must := range []string{
		`D:\WINNT\Sysnative\WindowsPowerShell\v1.0\powershell.exe`,
		`C:\Program Files\PowerShell\7\pwsh.exe`,
		`C:\Program Files (x86)\PowerShell\7\pwsh.exe`,
	} {
		if !strings.Contains(joined, must) {
			t.Errorf("候选里缺 %q：%v", must, paths)
		}
	}
}

func TestPowerShellWellKnownFallsBackToCWindows(t *testing.T) {
	paths := shellenv.PowerShellWellKnown(mapEnv(map[string]string{"windir": `E:\Other`}))
	if len(paths) < 2 || !strings.HasPrefix(paths[0], `E:\Other\`) {
		t.Errorf("`windir` 应当能当 `SystemRoot` 用：%v", paths)
	}
	// 两个环境变量都缺 ⇒ `C:\Windows` 兜底（与 `taskkill` 那一档同一份口径）。
	empty := shellenv.PowerShellWellKnown(mapEnv(nil))
	if len(empty) == 0 || empty[0] != `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe` {
		t.Errorf("空环境下的兜底不对：%v", empty)
	}
}

func TestPowerShellWellKnownDeduplicates(t *testing.T) {
	paths := shellenv.PowerShellWellKnown(mapEnv(map[string]string{
		"SystemRoot":        `C:\Windows`,
		"ProgramFiles":      `C:\Program Files`,
		"ProgramFiles(x86)": `C:\Program Files`,
	}))
	seen := map[string]bool{}
	for _, path := range paths {
		if seen[path] {
			t.Errorf("候选重复：%q（%v）", path, paths)
		}
		seen[path] = true
	}
}

func mapEnv(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}
