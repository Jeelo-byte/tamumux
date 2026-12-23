//go:build !windows

package integrations

import (
	"context"
	"os/exec"
)

func openCodeCommand(ctx context.Context, bin string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, bin, args...)
}
