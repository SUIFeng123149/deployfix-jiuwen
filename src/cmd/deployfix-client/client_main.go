package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"deployfix/src/internal/agentstdio"
	"deployfix/src/internal/cli"
	"deployfix/src/internal/config"
	"deployfix/src/internal/gates"
	"deployfix/src/internal/install"
	"deployfix/src/internal/install/win"
	"deployfix/src/internal/secrets"
)

// version 由构建期注入（`-ldflags "-X main.version=0.56.55"`）。
var version = "0.0.0-dev"

func runClientMain() {
	if keychain := secrets.RuntimeKeychain(); keychain.AskpassMode() {
		os.Exit(keychain.AskpassMain(os.Args[1:]))
	}

	attachParentConsole()

	argv := clientArgv(os.Args[1:])
	if opened := productGateDefaults(); len(opened) > 0 && clientRunIsInteractive(argv) {
		os.Stderr.WriteString("deployfix-client: 本次给缺省开着的闸门补上：" +
			strings.Join(opened, "、") + "\n")
	}

	environ := map[string]string{}
	for _, entry := range os.Environ() {
		if index := strings.Index(entry, "="); index > 0 {
			environ[entry[:index]] = entry[index+1:]
		}
	}
	width := 0
	if raw := environ["COLUMNS"]; raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			width = parsed
		}
	}
	cwd, _ := os.Getwd()
	home := config.AppDirOf(environ)
	configFile := config.ConfigPathOf(environ)

	if handled, code := agentstdio.RunStdioIfRequested(os.Args[1:], agentstdio.EntryOptions{
		Version:    version,
		Environ:    environ,
		Home:       home,
		ConfigFile: configFile,
		Stdin:      os.Stdin,
		Stdout:     os.Stdout,
		Stderr:     os.Stderr,
	}); handled {
		os.Exit(code)
	}

	deps := cli.System(cli.SystemOptions{
		Version:    version,
		ProgName:   filepath.Base(os.Args[0]),
		Home:       home,
		ConfigFile: configFile,
		BaseDir:    cwd,
		Environ:    func(key string) string { return environ[key] },
		Stdout:     os.Stdout,
		Stderr:     os.Stderr,
		Width:      width,
	})
	os.Exit(cli.Run(deps, argv))
}

func clientRunIsInteractive(argv []string) bool {
	return len(argv) == 0 || argv[0] == "client"
}

func attachParentConsole() {
	winDeps := win.System(win.SystemOptions{GateEnv: os.Getenv})
	_ = win.AttachParentConsole(winDeps)
}

func clientArgv(args []string) []string {
	if len(args) == 0 {
		return []string{"client"}
	}
	if strings.HasPrefix(args[0], "-") {
		return append([]string{"client"}, args...)
	}
	return args
}

func productGateDefaults() []string {
	return install.FillGateDefaults(productGateNames(), os.LookupEnv, os.Setenv)
}

func productGateNames() []string {
	return gates.Names()
}

func productGateExclusions() map[string]string {
	return gates.Exclusions()
}
