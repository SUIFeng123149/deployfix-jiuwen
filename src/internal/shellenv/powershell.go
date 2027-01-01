package shellenv

import (
	"os"
	"strings"
)

func PowerShellWellKnown(getenv func(string) string) []string {
	if getenv == nil {
		getenv = os.Getenv
	}
	systemRoot := firstNonEmpty(getenv("SystemRoot"), getenv("windir"), `C:\Windows`)
	paths := []string{
		winPathJoin(systemRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"),
		winPathJoin(systemRoot, "Sysnative", "WindowsPowerShell", "v1.0", "powershell.exe"),
	}
	for _, key := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
		base := strings.TrimSpace(getenv(key))
		if base == "" {
			continue
		}
		paths = append(paths,
			winPathJoin(base, "PowerShell", "7", "pwsh.exe"),
			winPathJoin(base, "PowerShell", "7-preview", "pwsh.exe"))
	}
	// 去重：两个 Program Files 变量可能指同一个目录（32 位进程看 64 位系统时就是）。
	out := make([]string, 0, len(paths))
	seen := map[string]bool{}
	for _, path := range paths {
		if seen[path] {
			continue
		}
		seen[path] = true
		out = append(out, path)
	}
	return out
}

func winPathJoin(base string, names ...string) string {
	out := strings.TrimRight(strings.TrimSpace(base), `\/`)
	for _, name := range names {
		out += `\` + name
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
