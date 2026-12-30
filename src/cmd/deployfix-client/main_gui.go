//go:build clientgui

package main

import (
	"os"
	"strings"
)

// The release build is a Windows GUI executable, but the same binary also
// backs install verification, updates, and the stdio agent transport. Relaunch
// command-style invocations under the console subsystem so their output is
// observable and their exit status remains intact. A plain launch stays GUI.
func main() {
	if os.Getenv("DEPLOYFIX_CLIENT_GUI_RELAUNCH") == "" &&
		len(os.Args) > 1 && needsConsole(os.Args[1:]) {
		os.Exit(runAttached(os.Args))
	}
	runClientMain()
}

func needsConsole(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	arg := argv[0]
	if strings.HasPrefix(arg, "-") {
		if arg == "--port" || arg == "-port" {
			return len(argv) < 2 || argv[1] == "0"
		}
		return arg != "--url-only" && arg != "-url-only" &&
			!strings.HasPrefix(arg, "--port=") && !strings.HasPrefix(arg, "-port=")
	}
	return true
}

func runAttached(osArgs []string) int {
	return runConsole(osArgs)
}
