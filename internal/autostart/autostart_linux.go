//go:build !windows && !darwin

package autostart

import (
	"fmt"
	"os"
	"path/filepath"
)

func unitPath(opts Options) (string, error) {
	name := "tamumuxd.service"
	if opts.Profile != "" && opts.Profile != "default" {
		name = "tamumuxd-" + opts.Profile + ".service"
	}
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

func setEnabledPlatform(opts Options, enabled bool) error {
	p, err := unitPath(opts)
	if err != nil {
		return err
	}
	if !enabled {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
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
	return os.WriteFile(p, []byte(content), 0o600)
}

func isEnabledPlatform(opts Options) (bool, error) {
	p, err := unitPath(opts)
	if err != nil {
		return false, err
	}
	_, err = os.Stat(p)
	return err == nil, nil
}
