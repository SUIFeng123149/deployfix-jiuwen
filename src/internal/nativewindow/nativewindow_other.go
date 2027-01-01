//go:build !windows

package nativewindow

func Start(Options) (Window, error) { return nil, ErrUnsupported }
