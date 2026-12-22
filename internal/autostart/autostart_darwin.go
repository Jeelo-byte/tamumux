//go:build darwin

package autostart

import (
	"fmt"
	"os"
	"path/filepath"
)

func plistPath(opts Options) (string, error) {
	label := "com.tamumux.daemon"
	if opts.Profile != "" && opts.Profile != "default" {
		label += "." + opts.Profile
	}
	if opts.DryRunDir != "" {
		return filepath.Join(opts.DryRunDir, label+".plist"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", label+".plist"), nil
}

func setEnabledPlatform(opts Options, enabled bool) error {
	p, err := plistPath(opts)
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
	label := "com.tamumux.daemon"
	if opts.Profile != "" && opts.Profile != "default" {
		label += "." + opts.Profile
	}
	content := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>--profile</string>
    <string>%s</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <false/>
</dict>
</plist>
`, label, opts.DaemonPath, opts.Profile)
	return os.WriteFile(p, []byte(content), 0o600)
}

func isEnabledPlatform(opts Options) (bool, error) {
	p, err := plistPath(opts)
	if err != nil {
		return false, err
	}
	_, err = os.Stat(p)
	return err == nil, nil
}
