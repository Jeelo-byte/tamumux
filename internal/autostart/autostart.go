package autostart

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// Options configures optional login startup for the background tamumuxd service.
// Never mutates real OS login items during tests when DryRunDir is set.
type Options struct {
	Profile    string
	DaemonPath string
	DryRunDir  string // If non-empty, writes unit/plist/reg preview inside DryRunDir instead of OS login items.
}

func SetEnabled(opts Options, enabled bool) error {
	if opts.Profile == "" {
		opts.Profile = "default"
	}
	if opts.DaemonPath == "" && enabled {
		exe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("resolve executable: %w", err)
		}
		name := "tamumuxd"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		opts.DaemonPath = filepath.Join(filepath.Dir(exe), name)
	}
	return setEnabledPlatform(opts, enabled)
}

func IsEnabled(opts Options) (bool, error) {
	if opts.Profile == "" {
		opts.Profile = "default"
	}
	return isEnabledPlatform(opts)
}
