//go:build windows

package integrations

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func openCodeCommand(ctx context.Context, bin string, args ...string) *exec.Cmd {
	ext := strings.ToLower(filepath.Ext(bin))
	if ext == ".cmd" || ext == ".bat" {
		cmd := exec.CommandContext(ctx, "cmd.exe")
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow: true,
			CmdLine:    formatWindowsCmdLine(bin, args...),
		}
		return cmd
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd
}
