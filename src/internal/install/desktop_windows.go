//go:build windows

package install

import "golang.org/x/sys/windows"

func knownFolderDesktop() (string, bool) {
	path, err := windows.KnownFolderPath(windows.FOLDERID_Desktop, windows.KF_FLAG_DEFAULT)
	if err != nil || path == "" {
		return "", false
	}
	return path, true
}

func desktopDirOS() (string, bool) { return knownFolderDesktop() }
