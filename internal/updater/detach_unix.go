//go:build !windows

package updater

import (
	"os/exec"
	"syscall"
)

func hideWindow(_ *exec.Cmd) {}

func spawnDetached(path string, args ...string) error {
	cmd := exec.Command(path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}
