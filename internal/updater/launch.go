package updater

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func spawnDetached(path string, args ...string) error {
	cmd := detachedCommand(path, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

// Run outside the installation. In particular Windows Setup must be able to
// replace tamumux-updater.exe and AppImage may unmount the original helper.
func (u *Updater) handoff(flag, planPath string, plan UpdatePlan) error {
	dir := filepath.Dir(planPath)
	helper := filepath.Join(dir, exeName("tamumux-update-runner"))
	if err := copyFile(u.opts.HelperPath, helper, 0700); err != nil {
		return err
	}
	if plan.SystemdUnit != "" {
		// A detached process is still part of the service cgroup. Start a
		// distinct transient unit and wait for exec before allowing shutdown.
		args := []string{"systemd-run", "--user", "--collect", "--service-type=exec", "--property=ExitType=cgroup"}
		for _, name := range []string{"TAMUMUX_HOME", "DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY"} {
			if value := os.Getenv(name); value != "" {
				args = append(args, "--setenv="+name+"="+value)
			}
		}
		return runCmd(context.Background(), append(args, helper, flag, planPath), 15*time.Second)
	}
	return spawnDetached(helper, flag, planPath)
}

func (u *Updater) systemdUnit() string {
	if runtime.GOOS != "linux" || !u.HandoffPending() || os.Getenv("INVOCATION_ID") == "" {
		return ""
	}
	name := "tamumuxd.service"
	if p := u.opts.Paths.Profile; p != "" && p != "default" {
		name = "tamumuxd-" + p + ".service"
	}
	group, err := os.ReadFile("/proc/self/cgroup")
	if err != nil || !strings.HasSuffix(strings.TrimSpace(string(group)), "/"+name) {
		return ""
	}
	return name
}

func stopForRestore(ctx context.Context, plan UpdatePlan, child *exec.Cmd) error {
	if plan.SystemdUnit != "" {
		return runCmd(ctx, []string{"systemctl", "--user", "stop", plan.SystemdUnit}, 30*time.Second)
	}
	if child != nil {
		if err := child.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return err
		}
		_ = child.Wait()
	}
	return nil
}

// Desktop relaunch commands are derived from the installation, never supplied
// by the webview. A headless update should not launch a GUI.
func (u *Updater) desktopCommand() []string {
	var args []string
	switch u.opts.PackageType {
	case "dmg", "pkg":
		app, err := bundlePath(u.opts.InstallDir)
		if err != nil {
			return nil
		}
		args = []string{"/usr/bin/open", app, "--args"}
	case "appimage":
		if u.opts.ImagePath == "" {
			return nil
		}
		args = []string{u.opts.ImagePath}
	default:
		bin := filepath.Join(u.opts.InstallDir, exeName("tamumux-desktop"))
		if _, err := os.Stat(bin); err != nil {
			return nil
		}
		args = []string{bin}
	}
	return append(args, "--profile", u.opts.Paths.Profile)
}

func (u *Updater) ReopensDesktop(pid int) bool {
	return pid > 0 && u.HandoffPending() && len(u.desktopCommand()) > 0
}

func (u *Updater) configureLaunch(plan *UpdatePlan, pid int) {
	if u.ReopensDesktop(pid) {
		plan.DesktopPID = pid
		plan.DesktopCmd = u.desktopCommand()
	}
	if unit := u.systemdUnit(); unit != "" {
		plan.SystemdUnit = unit
		plan.RestartCmd = []string{"systemctl", "--user", "start", unit}
	} else if image := u.opts.ImagePath; image != "" {
		plan.RestartCmd = []string{image, "--tamumux-daemon", "--profile", u.opts.Paths.Profile}
		plan.HealthCheckCmd = []string{image, "--tamumux-cli", "--profile", u.opts.Paths.Profile, "status", "--json"}
	}
}

func reopenDesktop(args []string) error {
	// Launch the window visibly. macOS open exits after Launch Services
	// accepts the request, so its exit status is meaningful.
	if args[0] == "/usr/bin/open" {
		return runCmd(context.Background(), args, 30*time.Second)
	}
	cmd := exec.Command(args[0], args[1:]...)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func waitForDesktop(plan UpdatePlan) error {
	if plan.DesktopPID <= 0 {
		return nil
	}
	if err := waitForPID(plan.DesktopPID, 15*time.Second); err != nil {
		return fmt.Errorf("close the TamuMux window and retry: %w", err)
	}
	return nil
}
