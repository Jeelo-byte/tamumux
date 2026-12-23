//go:build !windows && !darwin

package autostart

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// lookPath and runCommand are replaceable in tests so systemctl invocations can
// be asserted without touching a real user systemd instance.
var (
	lookPath   = exec.LookPath
	runCommand = defaultRunCommand
)

func defaultRunCommand(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func unitName(profile string) string {
	name := "tamumuxd.service"
	if profile != "" && profile != "default" {
		name = "tamumuxd-" + profile + ".service"
	}
	return name
}

func unitPath(opts Options) (string, error) {
	name := unitName(opts.Profile)
	if opts.DryRunDir != "" {
		return filepath.Join(opts.DryRunDir, name), nil
	}
	cfg := os.Getenv("XDG_CONFIG_HOME")
	if cfg == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		cfg = filepath.Join(home, ".config")
	}
	return filepath.Join(cfg, "systemd", "user", name), nil
}

func systemdUserAvailable(opts Options) bool {
	if opts.DryRunDir != "" {
		return false
	}
	_, err := lookPath("systemctl")
	return err == nil
}

func systemctlUser(args ...string) error {
	full := append([]string{"--user"}, args...)
	out, err := runCommand("systemctl", full...)
	if err != nil {
		return fmt.Errorf("systemctl --user %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(out))
	}
	return nil
}

func ignoreSystemctlDisable(out string, err error) bool {
	if err == nil {
		return true
	}
	s := strings.ToLower(out + " " + err.Error())
	for _, needle := range []string{
		"not loaded",
		"not-found",
		"not found",
		"no such file",
		"does not exist",
	} {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

func setEnabledPlatform(opts Options, enabled bool) error {
	p, err := unitPath(opts)
	if err != nil {
		return err
	}
	name := unitName(opts.Profile)
	useSystemctl := systemdUserAvailable(opts)
	if !enabled {
		if useSystemctl {
			out, cmdErr := runCommand("systemctl", "--user", "disable", "--now", name)
			if cmdErr != nil && !ignoreSystemctlDisable(out, cmdErr) {
				return fmt.Errorf("systemctl --user disable --now %s: %w: %s", name, cmdErr, strings.TrimSpace(out))
			}
		}
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
		if useSystemctl {
			return systemctlUser("daemon-reload")
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	content := fmt.Sprintf(`[Unit]
Description=TamuMux Local AI Gateway (%s)
After=network.target

[Service]
Type=simple
ExecStart=%q --profile %q
Restart=on-failure
RestartSec=3

[Install]
WantedBy=default.target
`, opts.Profile, opts.DaemonPath, opts.Profile)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		return err
	}
	if !useSystemctl {
		return nil
	}
	if err := systemctlUser("daemon-reload"); err != nil {
		return err
	}
	return systemctlUser("enable", "--now", name)
}

func isEnabledPlatform(opts Options) (bool, error) {
	p, err := unitPath(opts)
	if err != nil {
		return false, err
	}
	_, err = os.Stat(p)
	return err == nil, nil
}
