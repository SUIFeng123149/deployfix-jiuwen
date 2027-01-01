package install

import (
	"errors"
	"strings"

	"deployfix/src/internal/pytext"
)

func ShortcutScript(request ShortcutRequest) string {
	return "$ws = New-Object -ComObject WScript.Shell; " +
		"$sc = $ws.CreateShortcut('" + request.Link + "'); " +
		"$sc.TargetPath = '" + request.Exe + "'; " +
		"$sc.WorkingDirectory = '" + request.Target + "'; " +
		"$sc.Description = '妙手（DeployFix）'; " +
		"$sc.IconLocation = '" + request.Exe + ",0'; $sc.Save(); " +
		// 回读校验：把最终写进 .lnk 的目标打出来（"存在"不等于"对"）
		"(New-Object -ComObject WScript.Shell).CreateShortcut('" + request.Link + "').TargetPath"
}

func ShortcutArgv(request ShortcutRequest) []string {
	return []string{request.PowerShell, "-NoProfile", "-NonInteractive",
		"-Command", ShortcutScript(request)}
}

func systemShortcutWrite(getenv func(string) string) ShortcutWriteFunc {
	run := systemRun(getenv)
	return func(request ShortcutRequest) (ShortcutResult, error) {
		if GateClosedShortcut(getenv) {
			return ShortcutResult{}, ErrShortcutGateClosed
		}
		if GateClosedSubprocess(getenv) {
			return ShortcutResult{}, ErrSubprocessGateClosed
		}
		if strings.TrimSpace(request.PowerShell) == "" {
			return ShortcutResult{}, errors.New("install: 空的 powershell（快捷方式那一步没得跑）")
		}
		shortcutCalls.Add(1)
		result, err := run(ShortcutArgv(request),
			RunOptions{TimeoutSeconds: 60, HiddenConsole: true})
		if err != nil {
			return ShortcutResult{}, err
		}
		code, stdout := 0, ""
		if result != nil {
			code, stdout = result.Code, result.Stdout
		}
		return ShortcutResult{Code: code, Resolved: lastStrippedLine(stdout)}, nil
	}
}

func lastStrippedLine(text string) string {
	lines := pytext.SplitLines(strings.TrimSpace(text))
	if len(lines) == 0 {
		return ""
	}
	return strings.TrimSpace(lines[len(lines)-1])
}

func systemDesktopDir(environ func(string) string, home func() string) func() string {
	return func() string {
		if path, ok := desktopDirOS(); ok && strings.TrimSpace(path) != "" {
			return posix(path)
		}
		base := strings.TrimSpace(environ("USERPROFILE"))
		if base == "" {
			base = strings.TrimSpace(home())
		}
		if base == "" {
			return ""
		}
		return joinPath(base, "Desktop")
	}
}
