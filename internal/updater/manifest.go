package updater

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Artifact is one signed release payload for an exact os/arch/package_type target.
type Artifact struct {
	OS          string `json:"os"`
	Arch        string `json:"arch"`
	PackageType string `json:"package_type"`
	Filename    string `json:"filename"`
	URL         string `json:"url"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
}

// ReleaseManifest is the signed GitHub release descriptor.
// SignatureHex is excluded from the canonical bytes that are signed.
type ReleaseManifest struct {
	Version      string     `json:"version"`
	Channel      string     `json:"channel"`
	PublishedAt  string     `json:"published_at"`
	ReleaseNotes string     `json:"release_notes"`
	Artifacts    []Artifact `json:"artifacts"`
	SignatureHex string     `json:"signature_hex,omitempty"`
}

// CanonicalManifestBytes returns the deterministic JSON payload that is signed.
// encoding/json emits struct fields in declaration order and omits empty signature_hex.
func CanonicalManifestBytes(m ReleaseManifest) ([]byte, error) {
	m.SignatureHex = ""
	if err := validateManifestShape(m); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("canonical marshal: %w", err)
	}
	return raw, nil
}

func validateManifestShape(m ReleaseManifest) error {
	if _, err := ParseSemVer(m.Version); err != nil {
		return fmt.Errorf("manifest version: %w", err)
	}
	if strings.TrimSpace(m.Channel) == "" {
		return fmt.Errorf("manifest channel is required")
	}
	if strings.TrimSpace(m.PublishedAt) == "" {
		return fmt.Errorf("manifest published_at is required")
	}
	if _, err := time.Parse(time.RFC3339, m.PublishedAt); err != nil {
		return fmt.Errorf("manifest published_at must be RFC3339: %w", err)
	}
	if len(m.Artifacts) == 0 {
		return fmt.Errorf("manifest artifacts are required")
	}
	for i, a := range m.Artifacts {
		if a.OS == "" || a.Arch == "" || a.PackageType == "" {
			return fmt.Errorf("artifact %d missing os/arch/package_type", i)
		}
		if a.Filename == "" || a.URL == "" {
			return fmt.Errorf("artifact %d missing filename or url", i)
		}
		if strings.ContainsAny(a.Filename, "/\\:\x00") || a.Filename == "." || a.Filename == ".." {
			return fmt.Errorf("artifact %d requires a plain filename", i)
		}
		if a.Size <= 0 {
			return fmt.Errorf("artifact %d size must be positive", i)
		}
		sum := strings.ToLower(strings.TrimSpace(a.SHA256))
		if len(sum) != 64 {
			return fmt.Errorf("artifact %d sha256 must be 64 hex chars", i)
		}
		if _, err := hex.DecodeString(sum); err != nil {
			return fmt.Errorf("artifact %d sha256: %w", i, err)
		}
		if looksLikeRemoteScript(a.Filename) {
			return fmt.Errorf("%w: %s", ErrRemoteScript, a.Filename)
		}
	}
	return nil
}

func looksLikeRemoteScript(name string) bool {
	lower := strings.ToLower(name)
	for _, ext := range []string{".sh", ".bash", ".ps1", ".bat", ".cmd", ".zsh"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

// ParsePublicKeyHex decodes a 32-byte Ed25519 public key from 64 hex characters.
func ParsePublicKeyHex(h string) (ed25519.PublicKey, error) {
	h = strings.TrimSpace(h)
	if h == "" {
		return nil, ErrTrustUnconfigured
	}
	raw, err := hex.DecodeString(h)
	if err != nil {
		return nil, fmt.Errorf("public key hex: %w", err)
	}
	if len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("public key must be %d bytes, got %d", ed25519.PublicKeySize, len(raw))
	}
	return ed25519.PublicKey(raw), nil
}

// ParsePrivateKeyHex accepts a 32-byte seed (64 hex) or 64-byte private key (128 hex).
func ParsePrivateKeyHex(h string) (ed25519.PrivateKey, error) {
	h = strings.TrimSpace(h)
	raw, err := hex.DecodeString(h)
	if err != nil {
		return nil, fmt.Errorf("private key hex: %w", err)
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(raw), nil
	default:
		return nil, fmt.Errorf("private key must be 32-byte seed or 64-byte key, got %d bytes", len(raw))
	}
}

// SignManifest signs the canonical manifest JSON and stores the envelope signature.
func SignManifest(m *ReleaseManifest, priv ed25519.PrivateKey) error {
	if m == nil {
		return fmt.Errorf("manifest is nil")
	}
	if len(priv) != ed25519.PrivateKeySize {
		return fmt.Errorf("invalid ed25519 private key length %d", len(priv))
	}
	payload, err := CanonicalManifestBytes(*m)
	if err != nil {
		return err
	}
	sig := ed25519.Sign(priv, payload)
	m.SignatureHex = hex.EncodeToString(sig)
	return nil
}

// VerifyManifest checks the envelope Ed25519 signature over canonical JSON.
func VerifyManifest(m ReleaseManifest, pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("invalid ed25519 public key length %d", len(pub))
	}
	sigHex := strings.TrimSpace(m.SignatureHex)
	if sigHex == "" {
		return fmt.Errorf("%w: missing signature_hex", ErrSignatureInvalid)
	}
	sig, err := hex.DecodeString(sigHex)
	if err != nil {
		return fmt.Errorf("%w: signature hex: %v", ErrSignatureInvalid, err)
	}
	if len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("%w: signature length %d", ErrSignatureInvalid, len(sig))
	}
	payload, err := CanonicalManifestBytes(m)
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, payload, sig) {
		return ErrSignatureInvalid
	}
	return nil
}

// ApplyDetachedSignature fills SignatureHex from a detached hex signature.
func ApplyDetachedSignature(m *ReleaseManifest, detached string) {
	if m == nil {
		return
	}
	if strings.TrimSpace(m.SignatureHex) == "" {
		m.SignatureHex = strings.TrimSpace(detached)
	}
}

// SelectArtifact returns the exact os+arch+package_type match.
func SelectArtifact(m ReleaseManifest, goos, goarch, packageType string) (Artifact, error) {
	var matches []Artifact
	for _, a := range m.Artifacts {
		if a.OS == goos && a.Arch == goarch && a.PackageType == packageType {
			matches = append(matches, a)
		}
	}
	if len(matches) == 0 {
		return Artifact{}, fmt.Errorf("%w: want %s/%s/%s", ErrWrongTarget, goos, goarch, packageType)
	}
	if len(matches) > 1 {
		return Artifact{}, fmt.Errorf("%w: multiple artifacts for %s/%s/%s", ErrWrongTarget, goos, goarch, packageType)
	}
	return matches[0], nil
}

// EncodeManifest pretty-prints a signed manifest for release publishing.
func EncodeManifest(m ReleaseManifest) ([]byte, error) {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// DecodeManifest parses a release manifest JSON document.
func DecodeManifest(raw []byte) (ReleaseManifest, error) {
	var m ReleaseManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return ReleaseManifest{}, fmt.Errorf("parse manifest: %w", err)
	}
	return m, nil
}
