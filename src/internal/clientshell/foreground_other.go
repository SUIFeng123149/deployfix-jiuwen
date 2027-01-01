//go:build !windows

package clientshell

type noopForeground struct{}

func systemForeground() ForegroundOps { return noopForeground{} }

func (noopForeground) AcquireDLL(name string)       {}
func (noopForeground) ShowWindow(hwnd int, cmd int) {}
func (noopForeground) SetForegroundWindow(hwnd int) {}
