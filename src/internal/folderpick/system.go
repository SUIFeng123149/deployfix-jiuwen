package folderpick

import (
	"os"
	"os/exec"
)

func osExecutable() string {
	if path, err := os.Executable(); err == nil && path != "" {
		return path
	}
	if len(os.Args) > 0 && os.Args[0] != "" {
		return os.Args[0]
	}
	return "deployfix"
}

// lookPath = `shutil.which` 的对位。
func lookPath(name string) (string, bool) {
	found, err := exec.LookPath(name)
	if err != nil || found == "" {
		return "", false
	}
	return found, true
}
