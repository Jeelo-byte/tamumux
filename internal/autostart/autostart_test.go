package autostart

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDryRunEnableDisable(t *testing.T) {
	dir := t.TempDir()
	opts := Options{
		Profile:    "test-profile",
		DaemonPath: "/opt/tamumux/tamumuxd",
		DryRunDir:  dir,
	}
	enabled, err := IsEnabled(opts)
	if err != nil || enabled {
		t.Fatalf("expected initially disabled, got enabled=%v err=%v", enabled, err)
	}
	if err := SetEnabled(opts, true); err != nil {
		t.Fatalf("SetEnabled(true): %v", err)
	}
	enabled, err = IsEnabled(opts)
	if err != nil || !enabled {
		t.Fatalf("expected enabled, got enabled=%v err=%v", enabled, err)
	}
	if err := SetEnabled(opts, false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	enabled, err = IsEnabled(opts)
	if err != nil || enabled {
		t.Fatalf("expected disabled after toggle off, got enabled=%v err=%v", enabled, err)
	}
}

func TestWindowsDefaultProfileLegacyRunValue(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows HKCU Run value names")
	}
	dir := t.TempDir()
	opts := Options{
		Profile:    "default",
		DaemonPath: `C:\tamumux\tamumuxd.exe`,
		DryRunDir:  dir,
	}
	legacy := filepath.Join(dir, "TamuMux.reg.txt")
	current := filepath.Join(dir, "TamuMuxDaemon.reg.txt")

	if err := os.WriteFile(legacy, []byte("legacy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	enabled, err := IsEnabled(opts)
	if err != nil || !enabled {
		t.Fatalf("legacy TamuMux should count as enabled, got enabled=%v err=%v", enabled, err)
	}

	if err := SetEnabled(opts, true); err != nil {
		t.Fatalf("SetEnabled(true): %v", err)
	}
	data, err := os.ReadFile(current)
	if err != nil {
		t.Fatalf("expected TamuMuxDaemon dry-run value: %v", err)
	}
	if !strings.Contains(string(data), `--profile "default"`) {
		t.Fatalf("dry-run command %q missing default profile", data)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("enable should remove legacy TamuMux, stat err=%v", err)
	}
	enabled, err = IsEnabled(opts)
	if err != nil || !enabled {
		t.Fatalf("expected enabled after SetEnabled(true), got enabled=%v err=%v", enabled, err)
	}

	if err := os.WriteFile(legacy, []byte("legacy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetEnabled(opts, false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	if _, err := os.Stat(current); !os.IsNotExist(err) {
		t.Fatalf("disable should remove TamuMuxDaemon, stat err=%v", err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("disable should remove legacy TamuMux, stat err=%v", err)
	}
	enabled, err = IsEnabled(opts)
	if err != nil || enabled {
		t.Fatalf("expected disabled after cleanup, got enabled=%v err=%v", enabled, err)
	}
}

func TestWindowsNonDefaultProfileIgnoresLegacyRunValue(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows HKCU Run value names")
	}
	dir := t.TempDir()
	opts := Options{
		Profile:    "work",
		DaemonPath: `C:\tamumux\tamumuxd.exe`,
		DryRunDir:  dir,
	}
	if err := os.WriteFile(filepath.Join(dir, "TamuMux.reg.txt"), []byte("legacy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	enabled, err := IsEnabled(opts)
	if err != nil || enabled {
		t.Fatalf("non-default profile should ignore legacy TamuMux, got enabled=%v err=%v", enabled, err)
	}
	if err := SetEnabled(opts, true); err != nil {
		t.Fatalf("SetEnabled(true): %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "TamuMuxDaemon_work.reg.txt")); err != nil {
		t.Fatalf("expected profile-specific dry-run value: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "TamuMux.reg.txt")); err != nil {
		t.Fatalf("non-default enable should leave legacy TamuMux alone: %v", err)
	}
}
