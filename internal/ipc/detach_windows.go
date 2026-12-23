//go:build windows

package ipc

import (
	"os/exec"
	"syscall"
)

func detachProcess(cmd *exec.Cmd) {
	// Use CREATE_NO_WINDOW without DETACHED_PROCESS: Win32 ignores CREATE_NO_WINDOW
	// when combined with DETACHED_PROCESS, which leaves child processes with no
	// hidden console and causes visible console windows to flash on Windows.
	const createNewProcessGroup = 0x00000200
	const createNoWindow = 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createNewProcessGroup | createNoWindow,
		HideWindow:    true,
	}
}
