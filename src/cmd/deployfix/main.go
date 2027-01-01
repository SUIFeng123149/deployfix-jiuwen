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
)

// version 由构建期注入（`-ldflags "-X main.version=0.56.55"`）。
var version = "0.0.0-dev"

func main() {
	if opened := engineGateDefaults(os.Args[1:], os.Stdin); len(opened) > 0 {
		_, _ = os.Stderr.WriteString("本次给缺省开着的闸门补上：" + strings.Join(opened, "、") + "\n")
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
	home := config.AppDirOf(environ)
	configFile := config.ConfigPathOf(environ)

	cwd, _ := os.Getwd()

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
	os.Exit(cli.Run(deps, os.Args[1:]))
}

func engineGateDefaults(argv []string, stdin *os.File) []string {
	if len(argv) == 0 || !gates.DeployVerbs(argv[0]) {
		return nil
	}
	if !isTerminal(stdin) {
		return nil
	}
	return install.FillGateDefaults(gates.Names(), os.LookupEnv, os.Setenv)
}

func isTerminal(stdin *os.File) bool {
	if stdin == nil {
		return false
	}
	info, err := stdin.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}
