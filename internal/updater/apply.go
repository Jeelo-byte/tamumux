package updater

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// ApplyPlan waits for the parent process, swaps binaries, health-checks, and
// automatically restores the previous snapshot if swap, restart, or health-check fails.
func ApplyPlan(ctx context.Context, plan UpdatePlan) error {
	if err := waitForPID(plan.ParentPID, time.Duration(plan.WaitParentTimeoutSec)*time.Second); err != nil {
		return err
	}
	if err := swapBinaries(plan); err != nil {
		_ = rollbackPlan(plan)
		return fmt.Errorf("swap binaries: %w", err)
	}
	if len(plan.RestartCmd) > 0 {
		if err := runCmd(ctx, plan.RestartCmd, 15*time.Second); err != nil {
			_ = rollbackPlan(plan)
			_ = restartAfterRollback(ctx, plan)
			return fmt.Errorf("restart after update: %w", err)
		}
	}
	if len(plan.HealthCheckCmd) > 0 {
		timeout := time.Duration(plan.HealthTimeoutSec) * time.Second
		if timeout <= 0 {
			timeout = defaultHealthSec * time.Second
		}
		if err := runCmd(ctx, plan.HealthCheckCmd, timeout); err != nil {
			_ = rollbackPlan(plan)
			_ = restartAfterRollback(ctx, plan)
			return fmt.Errorf("health-check failed, rolled back: %w", err)
		}
	}
	return nil
}

// RollbackPlan restores binaries, database, and config from a backup directory.
func RollbackPlan(plan UpdatePlan) error {
	return rollbackPlan(plan)
}

func rollbackPlan(plan UpdatePlan) error {
	if plan.BackupDir == "" {
		return ErrNoBackup
	}
	return restoreSnapshot(plan.BackupDir, plan.DatabaseFile, plan.ConfigFile, plan.InstallDir)
}

func restartAfterRollback(ctx context.Context, plan UpdatePlan) error {
	if len(plan.RestartCmd) == 0 {
		return nil
	}
	return runCmd(ctx, plan.RestartCmd, 15*time.Second)
}

func swapBinaries(plan UpdatePlan) error {
	if len(plan.Binaries) == 0 {
		return fmt.Errorf("update plan has no binaries to swap")
	}
	for _, b := range plan.Binaries {
		if b.Staged == "" || b.Dest == "" {
			return fmt.Errorf("invalid binary swap entry")
		}
		if _, err := os.Stat(b.Staged); err != nil {
			return fmt.Errorf("staged binary %s: %w", b.Name, err)
		}
		if err := verifyFileSHA256(b.Staged, b.StagedSHA256); err != nil {
			return fmt.Errorf("staged binary %s: %w", b.Name, err)
		}
		if b.Backup != "" && b.BackupSHA256 != "" {
			if _, err := os.Stat(b.Backup); err == nil {
				if err := verifyFileSHA256(b.Backup, b.BackupSHA256); err != nil {
					return fmt.Errorf("backup binary %s: %w", b.Name, err)
				}
			}
		}
		if b.Backup != "" {
			if err := copyIfExists(b.Dest, b.Backup); err != nil {
				return fmt.Errorf("backup %s: %w", b.Name, err)
			}
		}
		if err := replaceFile(b.Staged, b.Dest); err != nil {
			return fmt.Errorf("replace %s: %w", b.Name, err)
		}
	}
	return nil
}

func replaceFile(src, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	tmp := dest + ".tamumux-new"
	if err := copyFile(src, tmp, 0o700); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		aside := dest + ".tamumux-old"
		_ = os.Remove(aside)
		if _, err := os.Stat(dest); err == nil {
			if err := os.Rename(dest, aside); err != nil {
				// Destination may still be locked; retry a few times.
				var last error
				for i := 0; i < 20; i++ {
					time.Sleep(150 * time.Millisecond)
					if err = os.Rename(dest, aside); err == nil {
						last = nil
						break
					}
					last = err
				}
				if last != nil {
					_ = os.Remove(tmp)
					return fmt.Errorf("unlock %s: %w", dest, last)
				}
			}
		}
		if err := os.Rename(tmp, dest); err != nil {
			_ = os.Rename(aside, dest)
			_ = os.Remove(tmp)
			return err
		}
		_ = os.Remove(aside)
		return nil
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func runCmd(ctx context.Context, args []string, timeout time.Duration) error {
	if len(args) == 0 {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, args[0], args[1:]...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w (%s)", args[0], err, trimOut(out))
	}
	return nil
}

func trimOut(b []byte) string {
	const max = 512
	if len(b) > max {
		b = b[:max]
	}
	return string(b)
}
