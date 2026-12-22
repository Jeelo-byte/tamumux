package version

import "runtime"

// Build-time variables injected via -ldflags.
var (
	// Version is semantic version (e.g. "2.0.0" or "2.0.0-dev").
	Version = "2.0.0-dev"
	// Commit is the short git SHA built from.
	Commit = "local"
	// BuildDate is RFC3339 build timestamp.
	BuildDate = "unknown"
	// Channel is "dev" for unsigned/local builds or "stable" for official signed releases.
	Channel = "dev"
	// UpdatePublicKeyHex is the pinned Ed25519 public key (64 hex chars = 32 bytes) for release manifest verification.
	// Left empty in source; unconfigured trust disables update apply with a clear diagnostic.
	UpdatePublicKeyHex = ""
	// UpdateRepo is "owner/repo" derived from verified git remote or build configuration (e.g. "Jeelo-byte/tamumux").
	UpdateRepo = ""
	// PackageManager records installation ownership ("standalone", "inno", "deb", "appimage", "dmg", "pkg", "homebrew").
	PackageManager = "standalone"
)

type Info struct {
	Version            string `json:"version"`
	Commit             string `json:"commit"`
	BuildDate          string `json:"build_date"`
	Channel            string `json:"channel"`
	OS                 string `json:"os"`
	Arch               string `json:"arch"`
	GoVersion          string `json:"go_version"`
	PackageManager     string `json:"package_manager"`
	UpdateRepo         string `json:"update_repo,omitempty"`
	UpdateTrustEnabled bool   `json:"update_trust_enabled"`
}

func Get() Info {
	return Info{
		Version:            Version,
		Commit:             Commit,
		BuildDate:          BuildDate,
		Channel:            Channel,
		OS:                 runtime.GOOS,
		Arch:               runtime.GOARCH,
		GoVersion:          runtime.Version(),
		PackageManager:     PackageManager,
		UpdateRepo:         UpdateRepo,
		UpdateTrustEnabled: len(UpdatePublicKeyHex) == 64,
	}
}
