//go:build !windows

package win

func listRunningNative(string, string) ([]RunningProcess, bool) { return nil, false }
