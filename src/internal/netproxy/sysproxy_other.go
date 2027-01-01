//go:build !windows

package netproxy

func systemProxyValues() (bool, string, bool) { return false, "", false }
