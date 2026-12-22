//go:build !windows

package approval

import "os"

func ledgerLink(existing, target string) error {
	return os.Link(existing, target)
}
