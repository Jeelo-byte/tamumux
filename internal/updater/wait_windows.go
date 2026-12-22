//go:build windows

package updater

import (
	"fmt"
	"time"

	"golang.org/x/sys/windows"
)

func waitForPID(pid int, timeout time.Duration) error {
	if pid <= 0 {
		return nil
	}
	if timeout <= 0 {
		timeout = defaultWaitSec * time.Second
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		// Process already exited or is inaccessible; treat as unlocked.
		return nil
	}
	defer windows.CloseHandle(handle)
	ms := uint32(timeout / time.Millisecond)
	if ms == 0 {
		ms = uint32(defaultWaitSec * 1000)
	}
	event, err := windows.WaitForSingleObject(handle, ms)
	if err != nil {
		return fmt.Errorf("wait for pid %d: %w", pid, err)
	}
	if event == uint32(windows.WAIT_TIMEOUT) {
		return fmt.Errorf("timed out waiting for pid %d to exit", pid)
	}
	return nil
}
