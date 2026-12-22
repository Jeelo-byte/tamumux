//go:build windows

package autostart

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/registry"
)

const runKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`

func valueName(profile string) string {
	if profile == "" || profile == "default" {
		return "TamuMuxDaemon"
	}
	return "TamuMuxDaemon_" + profile
}

func setEnabledPlatform(opts Options, enabled bool) error {
	name := valueName(opts.Profile)
	cmdLine := fmt.Sprintf(`"%s" --profile "%s"`, opts.DaemonPath, opts.Profile)
	if opts.DryRunDir != "" {
		p := filepath.Join(opts.DryRunDir, name+".reg.txt")
		if !enabled {
			_ = os.Remove(p)
			return nil
		}
		if err := os.MkdirAll(opts.DryRunDir, 0o700); err != nil {
			return err
		}
		return os.WriteFile(p, []byte(cmdLine+"\n"), 0o600)
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return fmt.Errorf("open HKCU Run key: %w", err)
	}
	defer k.Close()
	if !enabled {
		err := k.DeleteValue(name)
		if err == registry.ErrNotExist {
			return nil
		}
		return err
	}
	return k.SetStringValue(name, cmdLine)
}

func isEnabledPlatform(opts Options) (bool, error) {
	name := valueName(opts.Profile)
	if opts.DryRunDir != "" {
		_, err := os.Stat(filepath.Join(opts.DryRunDir, name+".reg.txt"))
		return err == nil, nil
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.QUERY_VALUE)
	if err != nil {
		if err == registry.ErrNotExist {
			return false, nil
		}
		return false, err
	}
	defer k.Close()
	_, _, err = k.GetStringValue(name)
	if err == registry.ErrNotExist {
		return false, nil
	}
	return err == nil, err
}
