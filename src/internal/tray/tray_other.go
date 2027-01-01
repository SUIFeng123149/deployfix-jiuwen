//go:build !windows

package tray

func Start(Options) (*Icon, error) { return nil, ErrUnsupported }

// Stop 在非 Windows 上是空操作（没有图标可摘）。
func (i *Icon) Stop() {}
