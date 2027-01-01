//go:build windows

package proc

import "testing"

func TestStartBreakawayFlagExists(t *testing.T) {
	if CreateBreakawayFromJob != 0x01000000 {
		t.Fatalf("CREATE_BREAKAWAY_FROM_JOB = %#x", CreateBreakawayFromJob)
	}
}
