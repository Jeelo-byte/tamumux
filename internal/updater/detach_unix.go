//go:build !windows

package updater

import (
	"os/exec"
	"syscall"
)

func hideWindow(_ *exec.Cmd) {}

func detachedCommand(path string, args ...string) *exec.Cmd {
	cmd := exec.Command(path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}
