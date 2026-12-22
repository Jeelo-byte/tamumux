package autostart

import "testing"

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
