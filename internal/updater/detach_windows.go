//go:build windows

package updater

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW,
		HideWindow:    true,
	}
}

func spawnDetached(path string, args ...string) error {
	cmd := exec.Command(path, args...)
	// Use CREATE_NO_WINDOW without DETACHED_PROCESS so Windows allocates an
	// invisible console instead of ignoring CREATE_NO_WINDOW.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW,
		HideWindow:    true,
	}
	return cmd.Start()
}
