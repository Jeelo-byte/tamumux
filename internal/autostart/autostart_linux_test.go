//go:build !windows && !darwin

package autostart

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func withSystemctlHooks(t *testing.T, lookErr error, run func(name string, args ...string) (string, error)) *[]string {
	t.Helper()
	origLook, origRun := lookPath, runCommand
	calls := []string{}
	lookPath = func(file string) (string, error) {
		if file != "systemctl" {
			return origLook(file)
		}
		if lookErr != nil {
			return "", lookErr
		}
		return "/usr/bin/systemctl", nil
	}
	runCommand = func(name string, args ...string) (string, error) {
		calls = append(calls, strings.TrimSpace(name+" "+strings.Join(args, " ")))
		if run != nil {
			return run(name, args...)
		}
		return "", nil
	}
	t.Cleanup(func() {
		lookPath = origLook
		runCommand = origRun
	})
	return &calls
}

func TestDryRunDoesNotInvokeSystemctl(t *testing.T) {
	dir := t.TempDir()
	calls := withSystemctlHooks(t, nil, func(name string, args ...string) (string, error) {
		t.Errorf("DryRunDir must not shell out, got %s %s", name, strings.Join(args, " "))
		return "", errors.New("unexpected systemctl")
	})
	opts := Options{
		Profile:    "default",
		DaemonPath: "/opt/tamumux/tamumuxd",
		DryRunDir:  dir,
	}
	if err := SetEnabled(opts, true); err != nil {
		t.Fatalf("SetEnabled(true): %v", err)
	}
	if err := SetEnabled(opts, false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	if len(*calls) != 0 {
		t.Fatalf("expected no systemctl calls, got %v", *calls)
	}
}

func TestLinuxEnableRunsSystemctl(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("HOME", cfg)
	calls := withSystemctlHooks(t, nil, nil)
	opts := Options{
		Profile:    "default",
		DaemonPath: "/opt/tamumux/tamumuxd",
	}
	if err := SetEnabled(opts, true); err != nil {
		t.Fatalf("SetEnabled(true): %v", err)
	}
	unit := filepath.Join(cfg, "systemd", "user", "tamumuxd.service")
	if _, err := os.Stat(unit); err != nil {
		t.Fatalf("unit file missing: %v", err)
	}
	want := []string{
		"systemctl --user daemon-reload",
		"systemctl --user enable --now tamumuxd.service",
	}
	if strings.Join(*calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("systemctl calls = %v, want %v", *calls, want)
	}
}

func TestLinuxEnableReturnsClearErrorWhenEnableFails(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("HOME", cfg)
	withSystemctlHooks(t, nil, func(name string, args ...string) (string, error) {
		if len(args) >= 3 && args[1] == "enable" {
			return "Failed to enable unit", errors.New("exit status 1")
		}
		return "", nil
	})
	opts := Options{
		Profile:    "work",
		DaemonPath: "/opt/tamumux/tamumuxd",
	}
	err := SetEnabled(opts, true)
	if err == nil {
		t.Fatal("expected enable failure")
	}
	if !strings.Contains(err.Error(), "systemctl --user enable --now tamumuxd-work.service") {
		t.Fatalf("error %q should name the failed enable command", err)
	}
}

func TestLinuxDisableRunsSystemctlAndIgnoresMissingUnit(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("HOME", cfg)
	unitDir := filepath.Join(cfg, "systemd", "user")
	if err := os.MkdirAll(unitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	unit := filepath.Join(unitDir, "tamumuxd.service")
	if err := os.WriteFile(unit, []byte("stub\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := withSystemctlHooks(t, nil, func(name string, args ...string) (string, error) {
		if len(args) >= 2 && args[1] == "disable" {
			return "Failed to disable unit: Unit tamumuxd.service not loaded.", errors.New("exit status 1")
		}
		return "", nil
	})
	opts := Options{Profile: "default"}
	if err := SetEnabled(opts, false); err != nil {
		t.Fatalf("SetEnabled(false) should ignore not-loaded disable errors: %v", err)
	}
	if _, err := os.Stat(unit); !os.IsNotExist(err) {
		t.Fatalf("unit file should be removed, stat err=%v", err)
	}
	want := []string{
		"systemctl --user disable --now tamumuxd.service",
		"systemctl --user daemon-reload",
	}
	if strings.Join(*calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("systemctl calls = %v, want %v", *calls, want)
	}
}

func TestLinuxSkipsSystemctlWhenMissing(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("HOME", cfg)
	calls := withSystemctlHooks(t, errors.New("executable file not found"), func(name string, args ...string) (string, error) {
		t.Errorf("missing systemctl must not run commands, got %s %s", name, strings.Join(args, " "))
		return "", errors.New("unexpected systemctl")
	})
	opts := Options{
		Profile:    "default",
		DaemonPath: "/opt/tamumux/tamumuxd",
	}
	if err := SetEnabled(opts, true); err != nil {
		t.Fatalf("SetEnabled(true): %v", err)
	}
	if err := SetEnabled(opts, false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	if len(*calls) != 0 {
		t.Fatalf("expected no systemctl calls, got %v", *calls)
	}
}
