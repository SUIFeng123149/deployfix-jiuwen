//go:build windows

package winservice

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

func systemTokenElevation() (bool, bool) {
	process, err := windows.GetCurrentProcess()
	if err != nil {
		return false, false
	}
	token := windows.Token(0)
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return false, false
	}
	defer func() { _ = token.Close() }()

	var elevated uint32
	var returned uint32
	err = windows.GetTokenInformation(token, windows.TokenElevation,
		(*byte)(unsafe.Pointer(&elevated)), uint32(unsafe.Sizeof(elevated)), &returned)
	if err != nil {
		return false, false
	}
	return elevated != 0, true
}
