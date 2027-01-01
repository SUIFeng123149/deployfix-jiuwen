//go:build !windows

package win

func systemStdoutPresent() bool { return true }

func systemAttachConsole() bool { return false }
