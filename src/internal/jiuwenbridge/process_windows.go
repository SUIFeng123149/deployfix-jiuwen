//go:build windows

package jiuwenbridge

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"syscall"

	"deployfix/src/internal/proc"
)

func killProcessTree(process *os.Process) error {
	if process == nil || process.Pid <= 0 {
		return nil
	}
	kill, err := proc.CommandContext(context.Background(), []string{
		"taskkill", "/PID", strconv.Itoa(process.Pid), "/T", "/F",
	}, proc.Options{})
	if err != nil {
		return err
	}
	kill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := kill.Run(); err != nil {
		return fmt.Errorf("stop openJiuwen process tree: %w", err)
	}
	return nil
}
