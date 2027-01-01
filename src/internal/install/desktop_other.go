//go:build !windows

package install

func desktopDirOS() (string, bool) { return "", false }
