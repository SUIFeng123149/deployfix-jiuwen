//go:build !windows

package nativewindow

func AcquireInstance(name string, dataPath string) *Instance {
	return &Instance{first: true, name: name, dataPath: dataPath}
}

// ActivateExisting：这一档没有"我们的窗口"可叫（恒 false）。
func (i *Instance) ActivateExisting(string) bool { return false }

// Release：非 Windows 上根本没有互斥体要放。
func (i *Instance) Release() {}
