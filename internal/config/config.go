package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	DefaultInferencePort = 4000
	DefaultProfile       = "default"
	DefaultResetTimezone = "America/Chicago"
)

type Settings struct {
	InferencePort         int      `json:"inference_port"`
	AllowedOrigins        []string `json:"allowed_origins,omitempty"`
	Theme                 string   `json:"theme"` // system, dark, light
	LogRetentionDays      int      `json:"log_retention_days"`
	LogMaxRows            int      `json:"log_max_rows"`
	StartAtLogin          bool     `json:"start_at_login"`
	TelemetryEnabled      bool     `json:"telemetry_enabled"` // always false by default
	AutoCheckUpdates      bool     `json:"auto_check_updates"`
	UpdateRepo            string   `json:"update_repo,omitempty"`
	UpdateChannel         string   `json:"update_channel"`
	PricingCatalogURL     string   `json:"pricing_catalog_url,omitempty"`
	DefaultResetTimezone  string   `json:"default_reset_timezone"`
	ModelsCacheTTLSeconds int      `json:"models_cache_ttl_seconds"`
	ConnectTimeoutSeconds int      `json:"connect_timeout_seconds"`
	TTFBTimeoutSeconds    int      `json:"ttfb_timeout_seconds"`
	IdleTimeoutSeconds    int      `json:"idle_timeout_seconds"`
	MenuBarEnabled        bool     `json:"menu_bar_enabled"`
	AtollWidgetEnabled    bool     `json:"atoll_widget_enabled"`
}

func DefaultSettings() Settings {
	return Settings{
		InferencePort:         DefaultInferencePort,
		AllowedOrigins:        []string{},
		Theme:                 "system",
		LogRetentionDays:      30,
		LogMaxRows:            50000,
		StartAtLogin:          false,
		TelemetryEnabled:      false,
		AutoCheckUpdates:      true,
		UpdateChannel:         "stable",
		DefaultResetTimezone:  DefaultResetTimezone,
		ModelsCacheTTLSeconds: 300,
		ConnectTimeoutSeconds: 15,
		TTFBTimeoutSeconds:    60,
		IdleTimeoutSeconds:    120,
		MenuBarEnabled:        true,
		AtollWidgetEnabled:    false,
	}
}

// Paths holds all per-user, per-profile filesystem locations outside the installation directory.
type Paths struct {
	Profile          string
	RootDir          string
	ConfigFile       string
	DatabaseFile     string
	LockFile         string
	ControlTokenFile string
	ControlSocket    string // Unix socket path or Windows named pipe path
	VaultFallback    string // Encrypted fallback vault file when OS keyring unavailable
	UpdatesDir       string
	BackupsDir       string
	LogsDir          string
}

// ResolvePaths computes isolated per-user, per-profile paths.
// Supports TAMUMUX_HOME and TAMUMUX_PROFILE env overrides as well as spaces and non-ASCII characters.
func ResolvePaths(profile string) (Paths, error) {
	if profile == "" {
		profile = os.Getenv("TAMUMUX_PROFILE")
	}
	if profile == "" {
		profile = DefaultProfile
	}
	profile = sanitizeProfileName(profile)

	base := os.Getenv("TAMUMUX_HOME")
	if base == "" {
		var err error
		base, err = defaultUserDataDir()
		if err != nil {
			return Paths{}, err
		}
	}

	root := base
	if profile != DefaultProfile {
		root = filepath.Join(base, "profiles", profile)
	}

	p := Paths{
		Profile:          profile,
		RootDir:          root,
		ConfigFile:       filepath.Join(root, "config.json"),
		DatabaseFile:     filepath.Join(root, "tamumux.db"),
		LockFile:         filepath.Join(root, "daemon.lock"),
		ControlTokenFile: filepath.Join(root, "control.token"),
		VaultFallback:    filepath.Join(root, "vault.enc"),
		UpdatesDir:       filepath.Join(root, "updates"),
		BackupsDir:       filepath.Join(root, "backups"),
		LogsDir:          filepath.Join(root, "logs"),
	}

	if runtime.GOOS == "windows" {
		sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(root))))
		p.ControlSocket = `\\.\pipe\tamumux-control-` + hex.EncodeToString(sum[:8])
	} else {
		// Keep Unix socket path short (<104 bytes on macOS) even when TAMUMUX_HOME is deep.
		candidate := filepath.Join(root, "control.sock")
		if len(candidate) > 95 {
			sum := sha256.Sum256([]byte(filepath.Clean(root)))
			sockDir := filepath.Join(os.TempDir(), "tamumux-"+hex.EncodeToString(sum[:8]))
			p.ControlSocket = filepath.Join(sockDir, "control.sock")
		} else {
			p.ControlSocket = candidate
		}
	}
	return p, nil
}

func (p Paths) EnsureDirs() error {
	dirs := []string{p.RootDir, p.UpdatesDir, p.BackupsDir, p.LogsDir}
	if runtime.GOOS != "windows" {
		dirs = append(dirs, filepath.Dir(p.ControlSocket))
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("create dir %s: %w", d, err)
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(d, 0o700)
		}
	}
	return nil
}

func LoadSettings(p Paths) (Settings, error) {
	s := DefaultSettings()
	data, err := os.ReadFile(p.ConfigFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return s, fmt.Errorf("read config: %w", err)
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("parse config: %w", err)
	}
	if s.InferencePort <= 0 || s.InferencePort > 65535 {
		s.InferencePort = DefaultInferencePort
	}
	if s.LogRetentionDays <= 0 {
		s.LogRetentionDays = 30
	}
	if s.LogMaxRows <= 0 {
		s.LogMaxRows = 50000
	}
	if s.DefaultResetTimezone == "" {
		s.DefaultResetTimezone = DefaultResetTimezone
	}
	if s.ModelsCacheTTLSeconds <= 0 {
		s.ModelsCacheTTLSeconds = 300
	}
	if s.ConnectTimeoutSeconds <= 0 {
		s.ConnectTimeoutSeconds = 15
	}
	if s.TTFBTimeoutSeconds <= 0 {
		s.TTFBTimeoutSeconds = 60
	}
	if s.IdleTimeoutSeconds <= 0 {
		s.IdleTimeoutSeconds = 120
	}
	return s, nil
}

func SaveSettings(p Paths, s Settings) error {
	if err := p.EnsureDirs(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	tmp := p.ConfigFile + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("write config tmp: %w", err)
	}
	if err := os.Rename(tmp, p.ConfigFile); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename config: %w", err)
	}
	return nil
}

func defaultUserDataDir() (string, error) {
	switch runtime.GOOS {
	case "windows":
		if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
			return filepath.Join(localAppData, "TamuMux"), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "AppData", "Local", "TamuMux"), nil
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "Library", "Application Support", "TamuMux"), nil
	default:
		if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
			return filepath.Join(xdg, "tamumux"), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, ".local", "share", "tamumux"), nil
	}
}

func sanitizeProfileName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return DefaultProfile
	}
	var b strings.Builder
	for _, r := range name {
		if r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|' {
			b.WriteByte('_')
		} else {
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" {
		return DefaultProfile
	}
	return out
}
