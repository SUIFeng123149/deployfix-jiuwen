package main

import (
	"os"

	"deployfix/src/internal/install"
	"deployfix/src/internal/ui"
)

// version 由构建期注入（`-ldflags "-X main.version=0.56.85"`）。
var version = "0.0.0-dev"

func main() {
	_ = version
	deps := install.System(install.SystemOptions{GateEnv: os.Getenv})
	out := ui.SafeWriter(ui.System(ui.SystemOptions{Stdout: os.Stdout}), os.Stdout)
	os.Exit(install.RunEngineMain(deps, os.Args[1:], out))
}
