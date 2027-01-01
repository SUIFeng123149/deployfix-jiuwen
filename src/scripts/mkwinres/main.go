package main

import (
	"fmt"
	"os"
	"path/filepath"

	"deployfix/src/internal/winres"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "✗ mkwinres:", err)
		os.Exit(1)
	}
}

func run() error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	ico, err := os.ReadFile(filepath.Join(root, "assets", "deployfix.ico"))
	if err != nil {
		return err
	}
	syso, err := winres.Generate(ico)
	if err != nil {
		return err
	}
	for _, pkg := range []string{"cmd/deployfix-client", "cmd/deployfix-setup"} {
		target := filepath.Join(root, pkg, "rsrc_windows_amd64.syso")
		if err := os.WriteFile(target, syso, 0o644); err != nil {
			return err
		}
		fmt.Printf("  -> %s（%d bytes，sha256 头 16 位见 drift 守卫）\n", target, len(syso))
	}
	fmt.Println("MKWINRES_DONE")
	return nil
}

func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("往上找不到 go.mod（当前 %s）", dir)
		}
		dir = parent
	}
}
