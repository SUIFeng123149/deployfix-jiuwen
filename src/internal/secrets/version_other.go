//go:build !windows

package secrets

func windowsFileVersion(path string) string { return "" }
