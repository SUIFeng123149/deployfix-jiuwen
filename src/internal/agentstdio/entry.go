package agentstdio

import (
	"io"

	"deployfix/src/internal/config"
)

type EntryOptions struct {
	Version string
	// Environ 是启动那一刻的进程环境（读闸门用；与 `internal/cli` 的同一份快照）。
	Environ map[string]string
	// Home / ConfigFile 是数据目录与配置文件（`config.AppDirOf` / `config.ConfigPathOf` 的产物）。
	Home       string
	ConfigFile string
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
}

func RunStdioIfRequested(argv []string, opts EntryOptions) (bool, int) {
	if len(argv) == 0 || argv[0] != "agent" {
		return false, 0
	}
	stdio := false
	for _, arg := range argv[1:] {
		switch arg {
		case "--stdio":
			stdio = true
		case "-h", "--help":
			return false, 0
		}
	}
	if !stdio {
		return false, 0
	}

	loaded := map[string]any{}
	if table, err := config.LoadConfig(opts.ConfigFile); err == nil && table != nil {
		loaded = table
	}
	environ := opts.Environ
	deps := System(SystemOptions{
		Version:    opts.Version,
		Stdin:      opts.Stdin,
		Stdout:     opts.Stdout,
		Stderr:     opts.Stderr,
		GateEnv:    func(key string) string { return environ[key] },
		Home:       opts.Home,
		ConfigPath: opts.ConfigFile,
		Config:     loaded,
	})
	return true, New(deps).Run()
}
