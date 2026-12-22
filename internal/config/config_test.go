package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestResolvePathsSpacesAndNonASCII(t *testing.T) {
	tmp := t.TempDir()
	customHome := filepath.Join(tmp, "TamuMux 测试 Dir With Spaces")
	t.Setenv("TAMUMUX_HOME", customHome)
	t.Setenv("TAMUMUX_PROFILE", "alice_profile")

	paths, err := ResolvePaths("")
	if err != nil {
		t.Fatalf("ResolvePaths failed: %v", err)
	}
	if err := paths.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs failed: %v", err)
	}
	if !strings.Contains(paths.RootDir, "alice_profile") {
		t.Fatalf("expected profile in RootDir, got %s", paths.RootDir)
	}

	s := DefaultSettings()
	s.InferencePort = 4123
	s.TelemetryEnabled = false
	if err := SaveSettings(paths, s); err != nil {
		t.Fatalf("SaveSettings failed: %v", err)
	}
	loaded, err := LoadSettings(paths)
	if err != nil {
		t.Fatalf("LoadSettings failed: %v", err)
	}
	if loaded.InferencePort != 4123 {
		t.Fatalf("expected port 4123, got %d", loaded.InferencePort)
	}
	if loaded.TelemetryEnabled {
		t.Fatalf("expected telemetry disabled by default")
	}
}
