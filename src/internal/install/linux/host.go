package linux

import (
	"os"
	"os/exec"
	"runtime"
)

// hostMachine 对应 `platform.machine()` 的 Go 对位（`runtime.GOARCH`）。
func hostMachine() string { return runtime.GOARCH }

// hostSystem 对应 `platform.system()` 的 Go 对位（`runtime.GOOS`）。
func hostSystem() string { return runtime.GOOS }

func lookPath(name string) (string, error) { return exec.LookPath(name) }

func posixMode(info os.FileInfo) int {
	mode := int(info.Mode().Perm())
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		mode |= 0o120000
	case info.IsDir():
		mode |= 0o040000
	default:
		mode |= 0o100000
	}
	return mode
}
