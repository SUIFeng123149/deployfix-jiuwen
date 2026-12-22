//go:build windows

package approval

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

func ledgerLink(existing, target string) error {
	from, err := windows.UTF16PtrFromString(existing)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	err = windows.CreateHardLink(to, from, 0)
	if errors.Is(err, syscall.ERROR_ALREADY_EXISTS) ||
		errors.Is(err, syscall.ERROR_FILE_EXISTS) {
		return os.ErrExist
	}
	return err
}
