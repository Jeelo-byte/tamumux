package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jeelo-byte/tamumux/internal/updater"
)

func TestKeygenAndSignManifest(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "keys.json")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--keygen", "--out-key", keyPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("keygen exit %d: %s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "private_key_hex") {
		t.Fatal("keygen must not print the private key unless --stdout is set")
	}
	raw, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]string
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatal(err)
	}
	if len(keys["public_key_hex"]) != 64 {
		t.Fatalf("public key: %s", keys["public_key_hex"])
	}

	manifestPath := filepath.Join(dir, "manifest.json")
	m := updater.ReleaseManifest{
		Version:      "2.1.0",
		Channel:      "stable",
		PublishedAt:  time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
		ReleaseNotes: "notes",
		Artifacts: []updater.Artifact{{
			OS: runtime.GOOS, Arch: runtime.GOARCH, PackageType: "zip",
			Filename: "tamumux.zip", URL: "https://example.invalid/tamumux.zip",
			Size: 4, SHA256: strings.Repeat("ab", 32),
		}},
	}
	encoded, err := updater.EncodeManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"--sign-manifest", manifestPath, "--key-file", keyPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("sign exit %d: %s", code, stderr.String())
	}
	signedRaw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := updater.DecodeManifest(signedRaw)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := updater.ParsePublicKeyHex(keys["public_key_hex"])
	if err != nil {
		t.Fatal(err)
	}
	if err := updater.VerifyManifest(signed, pub); err != nil {
		t.Fatal(err)
	}
}

func TestKeygenRequiresOutKeyOrStdout(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--keygen"}, &stdout, &stderr); code == 0 {
		t.Fatal("expected keygen to refuse printing a private key")
	}
	if strings.Contains(stdout.String(), "private_key_hex") {
		t.Fatal("private key leaked to stdout")
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"--keygen", "--stdout"}, &stdout, &stderr); code != 0 {
		t.Fatalf("keygen --stdout exit %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "private_key_hex") {
		t.Fatal("expected --stdout to print the keypair")
	}
}

func TestSignRejectsPrivateKeyArgv(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--sign-manifest", "missing.json", "--private-key-hex", "00"}, &stdout, &stderr); code == 0 {
		t.Fatal("expected --private-key-hex to be rejected")
	}
}

func TestSignUsesEnvPrivateKey(t *testing.T) {
	dir := t.TempDir()
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		pub2, priv2, err2 := ed25519.GenerateKey(bytes.NewReader(bytes.Repeat([]byte{1}, 64)))
		if err2 != nil {
			t.Fatal(err2)
		}
		_ = pub2
		priv = priv2
	}
	t.Setenv("TAMUMUX_RELEASE_ED25519_PRIVATE_KEY", hex.EncodeToString(priv))
	manifestPath := filepath.Join(dir, "manifest.json")
	m := updater.ReleaseManifest{
		Version:      "2.1.0",
		Channel:      "stable",
		PublishedAt:  time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
		ReleaseNotes: "notes",
		Artifacts: []updater.Artifact{{
			OS: runtime.GOOS, Arch: runtime.GOARCH, PackageType: "zip",
			Filename: "tamumux.zip", URL: "https://example.invalid/tamumux.zip",
			Size: 4, SHA256: strings.Repeat("ab", 32),
		}},
	}
	encoded, err := updater.EncodeManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--sign-manifest", manifestPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("sign exit %d: %s", code, stderr.String())
	}
}

func TestApplyPlanCLI(t *testing.T) {
	dir := t.TempDir()
	install := filepath.Join(dir, "install")
	stage := filepath.Join(dir, "stage")
	backup := filepath.Join(dir, "backup")
	for _, d := range []string{install, stage, filepath.Join(backup, "binaries")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	name := "tamumuxd"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(install, name), []byte("old"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, name), []byte("new"), 0o700); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "tamumux.db")
	cfg := filepath.Join(dir, "config.json")
	_ = os.WriteFile(db, []byte("db"), 0o600)
	_ = os.WriteFile(cfg, []byte("cfg"), 0o600)
	_ = os.WriteFile(filepath.Join(backup, "tamumux.db"), []byte("db"), 0o600)
	_ = os.WriteFile(filepath.Join(backup, "config.json"), []byte("cfg"), 0o600)
	_ = os.WriteFile(filepath.Join(backup, "binaries", name), []byte("old"), 0o700)

	health := []string{"cmd", "/C", "exit 0"}
	if runtime.GOOS != "windows" {
		health = []string{"sh", "-c", "exit 0"}
	}
	plan := updater.UpdatePlan{
		InstallDir:     install,
		BackupDir:      backup,
		DatabaseFile:   db,
		ConfigFile:     cfg,
		HealthCheckCmd: health,
		Binaries: []updater.BinarySwap{{
			Name: name, Staged: filepath.Join(stage, name), Dest: filepath.Join(install, name),
			Backup:       filepath.Join(backup, "binaries", name),
			StagedSHA256: sha256Hex([]byte("new")),
			BackupSHA256: sha256Hex([]byte("old")),
		}},
	}
	planPath := filepath.Join(dir, "update-plan.json")
	raw, _ := json.MarshalIndent(plan, "", "  ")
	if err := os.WriteFile(planPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--apply-plan", planPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("apply exit %d: %s", code, stderr.String())
	}
	got, _ := os.ReadFile(filepath.Join(install, name))
	if string(got) != "new" {
		t.Fatalf("swapped binary = %q", got)
	}
}

func TestRollbackCLIRequiresConfirm(t *testing.T) {
	dir := t.TempDir()
	install := filepath.Join(dir, "install")
	backup := filepath.Join(dir, "backup")
	_ = os.MkdirAll(filepath.Join(backup, "binaries"), 0o700)
	_ = os.MkdirAll(install, 0o700)
	name := "tamumuxd"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	_ = os.WriteFile(filepath.Join(install, name), []byte("new"), 0o700)
	_ = os.WriteFile(filepath.Join(backup, "binaries", name), []byte("old"), 0o700)
	db := filepath.Join(dir, "tamumux.db")
	cfg := filepath.Join(dir, "config.json")
	_ = os.WriteFile(db, []byte("newer"), 0o600)
	_ = os.WriteFile(filepath.Join(backup, "tamumux.db"), []byte("old"), 0o600)
	_ = os.WriteFile(cfg, []byte("cfg"), 0o600)
	_ = os.WriteFile(filepath.Join(backup, "config.json"), []byte("cfg"), 0o600)
	meta := updater.BackupMeta{
		OldVersion:   "2.0.0",
		InstallDir:   install,
		DatabaseFile: db,
		ConfigFile:   cfg,
		BinarySHA256: map[string]string{name: sha256Hex([]byte("old"))},
	}
	raw, _ := json.Marshal(meta)
	_ = os.WriteFile(filepath.Join(backup, "backup-meta.json"), raw, 0o600)

	var stdout, stderr bytes.Buffer
	if code := run([]string{"--rollback", backup}, &stdout, &stderr); code == 0 {
		t.Fatal("expected data-loss refusal")
	}
	if !strings.Contains(stderr.String(), "data loss") && !strings.Contains(stderr.String(), updater.ErrDataLossUnconfirmed.Error()) {
		t.Fatalf("stderr: %s", stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"--rollback", backup, "--confirm-data-loss"}, &stdout, &stderr); code != 0 {
		t.Fatalf("rollback exit %d: %s", code, stderr.String())
	}
	got, _ := os.ReadFile(filepath.Join(install, name))
	if string(got) != "old" {
		t.Fatalf("restored binary = %q", got)
	}
}

func TestRollbackCLIDetectsWALOnlyChange(t *testing.T) {
	dir := t.TempDir()
	install := filepath.Join(dir, "install")
	backup := filepath.Join(dir, "backup")
	_ = os.MkdirAll(filepath.Join(backup, "binaries"), 0o700)
	_ = os.MkdirAll(install, 0o700)
	name := "tamumuxd"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	_ = os.WriteFile(filepath.Join(install, name), []byte("new"), 0o700)
	_ = os.WriteFile(filepath.Join(backup, "binaries", name), []byte("old"), 0o700)
	db := filepath.Join(dir, "tamumux.db")
	cfg := filepath.Join(dir, "config.json")
	_ = os.WriteFile(db, []byte("ledger"), 0o600)
	_ = os.WriteFile(db+"-wal", []byte("wal-only-commit"), 0o600)
	_ = os.WriteFile(filepath.Join(backup, "tamumux.db"), []byte("ledger"), 0o600)
	_ = os.WriteFile(cfg, []byte("cfg"), 0o600)
	_ = os.WriteFile(filepath.Join(backup, "config.json"), []byte("cfg"), 0o600)
	meta := updater.BackupMeta{
		OldVersion:   "2.0.0",
		InstallDir:   install,
		DatabaseFile: db,
		ConfigFile:   cfg,
		BinarySHA256: map[string]string{name: sha256Hex([]byte("old"))},
	}
	raw, _ := json.Marshal(meta)
	_ = os.WriteFile(filepath.Join(backup, "backup-meta.json"), raw, 0o600)

	var stdout, stderr bytes.Buffer
	if code := run([]string{"--rollback", backup}, &stdout, &stderr); code == 0 {
		t.Fatal("expected WAL-only data-loss refusal")
	}
}

func TestRollbackPlanCLIWaitsAndRestores(t *testing.T) {
	dir := t.TempDir()
	install := filepath.Join(dir, "install")
	backup := filepath.Join(dir, "backup")
	_ = os.MkdirAll(filepath.Join(backup, "binaries"), 0o700)
	_ = os.MkdirAll(install, 0o700)
	name := "tamumuxd"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	_ = os.WriteFile(filepath.Join(install, name), []byte("new"), 0o700)
	_ = os.WriteFile(filepath.Join(backup, "binaries", name), []byte("old"), 0o700)
	db := filepath.Join(dir, "tamumux.db")
	cfg := filepath.Join(dir, "config.json")
	_ = os.WriteFile(db, []byte("ledger"), 0o600)
	_ = os.WriteFile(filepath.Join(backup, "tamumux.db"), []byte("ledger"), 0o600)
	_ = os.WriteFile(cfg, []byte("cfg"), 0o600)
	_ = os.WriteFile(filepath.Join(backup, "config.json"), []byte("cfg"), 0o600)

	plan := updater.UpdatePlan{
		BackupDir:            backup,
		InstallDir:           install,
		DatabaseFile:         db,
		ConfigFile:           cfg,
		ConfirmDataLoss:      true,
		WaitParentTimeoutSec: 5,
	}
	planPath := filepath.Join(dir, "rollback-plan.json")
	raw, _ := json.MarshalIndent(plan, "", "  ")
	if err := os.WriteFile(planPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--rollback-plan", planPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("rollback-plan exit %d: %s", code, stderr.String())
	}
	got, _ := os.ReadFile(filepath.Join(install, name))
	if string(got) != "old" {
		t.Fatalf("restored binary = %q", got)
	}
}

func TestHealthCheckCLI(t *testing.T) {
	ok := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok = true
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	t.Cleanup(srv.Close)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--health-check", "--health-url", srv.URL + "/healthz"}, &stdout, &stderr); code != 0 {
		t.Fatalf("health-check exit %d: %s", code, stderr.String())
	}
	if !ok {
		t.Fatal("health endpoint was not called")
	}
}

func TestSignRejectsMissingKey(t *testing.T) {
	t.Setenv("TAMUMUX_RELEASE_ED25519_PRIVATE_KEY", "")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--sign-manifest", "missing.json"}, &stdout, &stderr); code == 0 {
		t.Fatal("expected failure")
	}
}

func TestParsePrivateKeySeed(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		// GenerateKey(nil) uses rand.Reader in recent Go; keep a fallback.
		pub2, priv2, err2 := ed25519.GenerateKey(bytes.NewReader(bytes.Repeat([]byte{1}, 64)))
		if err2 != nil {
			t.Fatal(err2)
		}
		_ = pub2
		priv = priv2
	}
	seed := priv.Seed()
	parsed, err := updater.ParsePrivateKeyHex(hex.EncodeToString(seed))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(parsed, priv) {
		t.Fatal("seed parse mismatch")
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
