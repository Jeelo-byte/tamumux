//go:build windows

package autostart

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/registry"
)

const (
	runKeyPath     = `Software\Microsoft\Windows\CurrentVersion\Run`
	legacyRunValue = "TamuMux" // Written by older Inno Setup installers.
)

func valueName(profile string) string {
	if profile == "" || profile == "default" {
		return "TamuMuxDaemon"
	}
	return "TamuMuxDaemon_" + profile
}

func isDefaultProfile(profile string) bool {
	return profile == "" || profile == "default"
}

func dryRunValuePath(dir, name string) string {
	return filepath.Join(dir, name+".reg.txt")
}

func deleteRegistryValue(k registry.Key, name string) error {
	err := k.DeleteValue(name)
	if err == registry.ErrNotExist {
		return nil
	}
	return err
}

func setEnabledPlatform(opts Options, enabled bool) error {
	name := valueName(opts.Profile)
	cmdLine := fmt.Sprintf(`"%s" --profile "%s"`, opts.DaemonPath, opts.Profile)
	cleanupLegacy := isDefaultProfile(opts.Profile)
	if opts.DryRunDir != "" {
		p := dryRunValuePath(opts.DryRunDir, name)
		if !enabled {
			_ = os.Remove(p)
			if cleanupLegacy {
				_ = os.Remove(dryRunValuePath(opts.DryRunDir, legacyRunValue))
			}
			return nil
		}
		if err := os.MkdirAll(opts.DryRunDir, 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(cmdLine+"\n"), 0o600); err != nil {
			return err
		}
		if cleanupLegacy {
			_ = os.Remove(dryRunValuePath(opts.DryRunDir, legacyRunValue))
		}
		return nil
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return fmt.Errorf("open HKCU Run key: %w", err)
	}
	defer k.Close()
	if !enabled {
		if err := deleteRegistryValue(k, name); err != nil {
			return err
		}
		if cleanupLegacy {
			return deleteRegistryValue(k, legacyRunValue)
		}
		return nil
	}
	if err := k.SetStringValue(name, cmdLine); err != nil {
		return err
	}
	if cleanupLegacy {
		return deleteRegistryValue(k, legacyRunValue)
	}
	return nil
}

func isEnabledPlatform(opts Options) (bool, error) {
	name := valueName(opts.Profile)
	if opts.DryRunDir != "" {
		if _, err := os.Stat(dryRunValuePath(opts.DryRunDir, name)); err == nil {
			return true, nil
		}
		if isDefaultProfile(opts.Profile) {
			_, err := os.Stat(dryRunValuePath(opts.DryRunDir, legacyRunValue))
			return err == nil, nil
		}
		return false, nil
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
	if err == nil {
		return true, nil
	}
	if err != registry.ErrNotExist {
		return false, err
	}
	if !isDefaultProfile(opts.Profile) {
		return false, nil
	}
	_, _, err = k.GetStringValue(legacyRunValue)
	if err == registry.ErrNotExist {
		return false, nil
	}
	return err == nil, err
}
