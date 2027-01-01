//go:build !windows

package winservice

func systemTokenElevation() (bool, bool) { return false, false }
