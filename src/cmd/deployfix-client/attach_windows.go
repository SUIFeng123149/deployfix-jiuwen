//go:build clientgui && windows

package main

import (
	"context"
	"os"
	"os/exec"
	"strings"

	"deployfix/src/internal/proc"
)

func executableArg(osArgs []string) string {
	if len(osArgs) > 0 && strings.HasSuffix(strings.ToLower(osArgs[0]), ".exe") {
		return osArgs[0]
	}
	exe, err := os.Executable()
	if err == nil {
		return exe
	}
	if len(osArgs) > 0 {
		return osArgs[0]
	}
	return os.Args[0]
}

// Relaunch the current executable (not args[0], which is normally the command
// word such as "version"). An already console-attached invocation must run
// in-process; creating another child without a console would lose its output.
func consoleCommandArgs(osArgs []string) []string {
	if len(osArgs) < 2 {
		return nil
	}
	args := osArgs[1:]
	if strings.HasSuffix(strings.ToLower(args[0]), ".exe") {
		return args[1:]
	}
	return args
}

func runConsole(osArgs []string) int {
	if strings.EqualFold(os.Getenv("DEPLOYFIX_CLIENT_GUI_RELAUNCH"), "1") {
		runClientMain()
		return 0
	}
	if consoleAttached() {
		runClientMain()
		return 0
	}
	exe := executableArg(osArgs)
	cmd, err := proc.CommandContext(context.Background(),
		append([]string{exe}, consoleCommandArgs(osArgs)...),
		proc.Options{
			Env:        append(os.Environ(), "DEPLOYFIX_CLIENT_GUI_RELAUNCH=1"),
			ShowWindow: true, // 复用已附加的控制台，不能另建隐藏窗口
		})
	if err != nil {
		return 1
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return exitErr.ExitCode()
		}
		return 1
	}
	return 0
}
