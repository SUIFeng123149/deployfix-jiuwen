//go:build !windows

package approval

import "os"

func HardenTokenFile(path string) error {
	return os.Chmod(path, syscall.S_IRUSR|syscall.S_IWUSR)
}
