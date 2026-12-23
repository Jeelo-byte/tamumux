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
	restarted := false
	if len(plan.RestartCmd) > 0 {
		if err := startRestart(plan.RestartCmd); err != nil {
			_ = rollbackPlan(plan)
			_ = restartAfterRollback(ctx, plan)
			return fmt.Errorf("restart after update: %w", err)
		}
		restarted = true
	}
	if len(plan.HealthCheckCmd) > 0 {
		if err := checkHealth(ctx, plan, restarted); err != nil {
			_ = rollbackPlan(plan)
			_ = restartAfterRollback(ctx, plan)
			return fmt.Errorf("health-check failed, rolled back: %w", err)
		}
	}
	return nil
}

// RollbackPlan waits for the parent process when requested, restores the
// snapshot, restarts the daemon, and health-checks. Direct --rollback CLI
// invocations with ParentPID 0 skip the wait for offline recovery.
func RollbackPlan(plan UpdatePlan) error {
	return ExecuteRollback(context.Background(), plan)
}

// ExecuteRollback restores a snapshot after the live daemon has exited.
func ExecuteRollback(ctx context.Context, plan UpdatePlan) error {
	timeout := time.Duration(plan.WaitParentTimeoutSec) * time.Second
	if err := waitForPID(plan.ParentPID, timeout); err != nil {
		return err
	}
	if !plan.ConfirmDataLoss && plan.DatabaseFile != "" && plan.BackupDir != "" {
		newer, err := databaseHasNewerRecords(plan.DatabaseFile, filepath.Join(plan.BackupDir, "tamumux.db"))
		if err != nil {
			return fmt.Errorf("compare database to backup: %w", err)
		}
		if newer {
			return ErrDataLossUnconfirmed
		}
	}
	if err := rollbackPlan(plan); err != nil {
		return err
	}
	restarted := false
	if len(plan.RestartCmd) > 0 {
		if err := startRestart(plan.RestartCmd); err != nil {
			return fmt.Errorf("restart after rollback: %w", err)
		}
		restarted = true
	}
	if len(plan.HealthCheckCmd) > 0 {
		if err := checkHealth(ctx, plan, restarted); err != nil {
			return fmt.Errorf("health-check after rollback: %w", err)
		}
	}
	return nil
}

func rollbackPlan(plan UpdatePlan) error {
	if plan.BackupDir == "" {
		return ErrNoBackup
	}
	return restoreSnapshot(plan.BackupDir, plan.DatabaseFile, plan.ConfigFile, plan.InstallDir)
}

func restartAfterRollback(_ context.Context, plan UpdatePlan) error {
	if len(plan.RestartCmd) == 0 {
		return nil
	}
	return startRestart(plan.RestartCmd)
}

func startRestart(args []string) error {
	if len(args) == 0 {
		return nil
	}
	return spawnDetached(args[0], args[1:]...)
}

func checkHealth(ctx context.Context, plan UpdatePlan, poll bool) error {
	timeout := time.Duration(plan.HealthTimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = defaultHealthSec * time.Second
	}
	if !poll {
		return runCmd(ctx, plan.HealthCheckCmd, timeout)
	}
	deadline := time.Now().Add(timeout)
	var last error
	for {
		attempt := 5 * time.Second
		if remain := time.Until(deadline); remain < attempt {
			attempt = remain
		}
		if attempt <= 0 {
			if last == nil {
				last = fmt.Errorf("health-check timed out")
			}
			return last
		}
		last = runCmd(ctx, plan.HealthCheckCmd, attempt)
		if last == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return last
		}
		time.Sleep(200 * time.Millisecond)
	}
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
	hideWindow(cmd)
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
