package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/vault"
)

func TestSemVerRejectsDowngradeAndReplay(t *testing.T) {
	if err := MustUpgrade("2.0.0", "2.0.0"); !errors.Is(err, ErrDowngrade) {
		t.Fatalf("same version: %v", err)
	}
	if err := MustUpgrade("2.1.0", "2.0.9"); !errors.Is(err, ErrDowngrade) {
		t.Fatalf("downgrade: %v", err)
	}
	if err := MustUpgrade("2.0.0-dev", "2.0.0"); err != nil {
		t.Fatalf("dev to release should upgrade: %v", err)
	}
	if err := MustUpgrade("2.0.0", "2.0.1"); err != nil {
		t.Fatalf("patch upgrade: %v", err)
	}
}

func TestSignAndVerifyManifest(t *testing.T) {
	pub, priv := mustKeypair(t)
	m := sampleManifest("2.1.0", "windows", "amd64", "zip", "tamumux.zip", "http://127.0.0.1/a.zip", 4, sha256Hex([]byte("data")))
	if err := SignManifest(&m, priv); err != nil {
		t.Fatal(err)
	}
	if err := VerifyManifest(m, pub); err != nil {
		t.Fatal(err)
	}
	m.ReleaseNotes = "tampered"
	if err := VerifyManifest(m, pub); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("tampered manifest: %v", err)
	}
}

func TestUnconfiguredTrustDisablesApply(t *testing.T) {
	env := newTestEnv(t, "2.0.0")
	u, err := New(Options{
		Paths:          env.paths,
		CurrentVersion: "2.0.0",
		PublicKeyHex:   "",
		ManifestURL:    env.server.URL + "/release-manifest.json",
		InstallDir:     env.installDir,
		PackageType:    env.packageType,
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
		ApplyInProcess: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.TrustConfigured {
		t.Fatal("expected trust unconfigured")
	}
	if res.UpdateAvailable {
		t.Fatal("must not offer updates without trust")
	}
	if !strings.Contains(res.Diagnostic, "Update installation is disabled") {
		t.Fatalf("diagnostic: %s", res.Diagnostic)
	}
	if err := u.Apply(context.Background()); !errors.Is(err, ErrTrustUnconfigured) {
		t.Fatalf("apply: %v", err)
	}
}

func TestTamperedManifestRejected(t *testing.T) {
	env := newTestEnv(t, "2.0.0")
	env.publish(t, "2.1.0", env.zipBytes(t, "tamumuxd-v2"), false)
	env.manifest.ReleaseNotes = "evil notes"
	env.serveManifest(t)

	u := env.updater(t)
	_, err := u.Check(context.Background())
	if !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("check: %v", err)
	}
	if err := u.Apply(context.Background()); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("apply: %v", err)
	}
}

func TestTamperedArtifactAndTruncatedDownloadRejected(t *testing.T) {
	env := newTestEnv(t, "2.0.0")
	good := env.zipBytes(t, "tamumuxd-v2")
	env.publish(t, "2.1.0", good, true)

	t.Run("tampered sha", func(t *testing.T) {
		env.artifactBody = append([]byte{}, good...)
		env.artifactBody[len(env.artifactBody)-1] ^= 0xff
		u := env.updater(t)
		err := u.Apply(context.Background())
		if !errors.Is(err, ErrChecksumMismatch) {
			t.Fatalf("got %v", err)
		}
		assertFileContains(t, filepath.Join(env.installDir, exeName("tamumuxd")), "tamumuxd-v1")
	})

	t.Run("truncated", func(t *testing.T) {
		env.artifactBody = good[:len(good)/2]
		u := env.updater(t)
		err := u.Apply(context.Background())
		if !errors.Is(err, ErrChecksumMismatch) {
			t.Fatalf("got %v", err)
		}
		assertFileContains(t, filepath.Join(env.installDir, exeName("tamumuxd")), "tamumuxd-v1")
	})
}

func TestWrongTargetRejected(t *testing.T) {
	env := newTestEnv(t, "2.0.0")
	env.publish(t, "2.1.0", env.zipBytes(t, "tamumuxd-v2"), true)
	env.manifest.Artifacts[0].OS = "plan9"
	if err := SignManifest(&env.manifest, env.priv); err != nil {
		t.Fatal(err)
	}
	env.serveManifest(t)

	u := env.updater(t)
	res, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.UpdateAvailable {
		t.Fatal("wrong target must not be available")
	}
	if err := u.Apply(context.Background()); !errors.Is(err, ErrWrongTarget) {
		t.Fatalf("apply: %v", err)
	}
}

func TestDowngradeRejected(t *testing.T) {
	env := newTestEnv(t, "2.1.0")
	env.publish(t, "2.0.0", env.zipBytes(t, "tamumuxd-old"), true)
	u := env.updater(t)
	u.opts.CurrentVersion = "2.1.0"
	res, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.UpdateAvailable {
		t.Fatal("downgrade must not be available")
	}
	if err := u.Apply(context.Background()); !errors.Is(err, ErrDowngrade) {
		t.Fatalf("apply: %v", err)
	}
}

func TestManagedExternallyReportsPackageManager(t *testing.T) {
	env := newTestEnv(t, "2.0.0")
	env.publish(t, "2.1.0", env.zipBytes(t, "tamumuxd-v2"), true)
	u := env.updater(t)
	u.opts.PackageManager = "deb"
	res, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !res.ManagedExternally {
		t.Fatal("expected managed externally")
	}
	if !strings.Contains(res.Diagnostic, "apt-get") {
		t.Fatalf("diagnostic: %s", res.Diagnostic)
	}
	if err := u.Apply(context.Background()); !errors.Is(err, ErrManagedExternally) {
		t.Fatalf("apply: %v", err)
	}
}

func TestScheduledCheckRateLimit(t *testing.T) {
	env := newTestEnv(t, "2.0.0")
	env.publish(t, "2.1.0", env.zipBytes(t, "tamumuxd-v2"), true)
	u := env.updater(t)
	first, err := u.CheckScheduled(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	env.hits = 0
	second, err := u.CheckScheduled(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if env.hits != 0 {
		t.Fatalf("scheduled check hit network %d times", env.hits)
	}
	if first.LatestVersion != second.LatestVersion {
		t.Fatalf("cached mismatch")
	}
}

func TestSignedUpgradeEndToEnd(t *testing.T) {
	env := newTestEnv(t, "2.0.0")
	helper := buildUpdater(t)
	env.publish(t, "2.1.0", env.zipBytes(t, "tamumuxd-v2"), true)

	secret := "tmx_local_canary_secret_do_not_touch"
	v, err := vault.NewEncryptedFileVault(env.paths.VaultFallback)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Set("local", secret); err != nil {
		t.Fatal(err)
	}
	vaultBefore, err := os.ReadFile(env.paths.VaultFallback)
	if err != nil {
		t.Fatal(err)
	}

	drained := false
	u, err := New(Options{
		Paths:          env.paths,
		CurrentVersion: "2.0.0",
		Channel:        "stable",
		PublicKeyHex:   env.pubHex,
		ManifestURL:    env.server.URL + "/release-manifest.json",
		InstallDir:     env.installDir,
		PackageType:    env.packageType,
		PackageManager: "standalone",
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
		BinaryNames:    []string{exeName("tamumuxd")},
		HelperPath:     helper,
		HealthCheckCmd: healthOKCmd(),
		Drain: func(ctx context.Context) error {
			drained = true
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !res.UpdateAvailable || res.LatestVersion != "2.1.0" {
		t.Fatalf("check: %+v", res)
	}
	if err := u.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !drained {
		t.Fatal("expected drain callback")
	}
	assertFileContains(t, filepath.Join(env.installDir, exeName("tamumuxd")), "tamumuxd-v2")
	backupDir, meta, err := u.LatestBackup()
	if err != nil {
		t.Fatal(err)
	}
	if meta.OldVersion != "2.0.0" {
		t.Fatalf("backup version %s", meta.OldVersion)
	}
	assertFileContains(t, filepath.Join(backupDir, "tamumux.db"), "ledger-v1")
	assertFileContains(t, filepath.Join(backupDir, "config.json"), `"theme"`)
	assertFileContains(t, filepath.Join(backupDir, "binaries", exeName("tamumuxd")), "tamumuxd-v1")
	got, err := v.Get("local")
	if err != nil {
		t.Fatal(err)
	}
	if got != secret {
		t.Fatalf("vault secret changed")
	}
	vaultAfter, err := os.ReadFile(env.paths.VaultFallback)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(vaultBefore, vaultAfter) {
		t.Fatal("vault file bytes changed during update")
	}
}

func TestFailedHealthCheckRollsBack(t *testing.T) {
	env := newTestEnv(t, "2.0.0")
	env.publish(t, "2.1.0", env.zipBytes(t, "tamumuxd-v2"), true)
	u := env.updater(t)
	u.opts.HealthCheckCmd = healthFailCmd()
	u.opts.Drain = func(ctx context.Context) error { return nil }

	// Simulate a migration writing newer records after snapshot by mutating DB in health-check.
	migrator := writeMigrator(t, env.paths.DatabaseFile)
	u.opts.HealthCheckCmd = []string{migrator}

	err := u.Apply(context.Background())
	if err == nil {
		t.Fatal("expected health-check failure")
	}
	if !strings.Contains(err.Error(), "health-check failed") && !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("error: %v", err)
	}
	assertFileContains(t, filepath.Join(env.installDir, exeName("tamumuxd")), "tamumuxd-v1")
	assertFileContains(t, env.paths.DatabaseFile, "ledger-v1")
	if strings.Contains(readFile(t, env.paths.DatabaseFile), "migrated-v2") {
		t.Fatal("migrated database was not restored")
	}
}

func TestExplicitRollbackDataLossSafeguard(t *testing.T) {
	env := newTestEnv(t, "2.0.0")
	env.publish(t, "2.1.0", env.zipBytes(t, "tamumuxd-v2"), true)
	u := env.updater(t)
	if err := u.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env.paths.DatabaseFile, []byte("ledger-v1\nnewer-record\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := u.Rollback(context.Background(), false)
	if !errors.Is(err, ErrDataLossUnconfirmed) {
		t.Fatalf("expected data-loss safeguard, got %v", err)
	}
	assertFileContains(t, filepath.Join(env.installDir, exeName("tamumuxd")), "tamumuxd-v2")
	if err := u.Rollback(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	assertFileContains(t, filepath.Join(env.installDir, exeName("tamumuxd")), "tamumuxd-v1")
	assertFileContains(t, env.paths.DatabaseFile, "ledger-v1")
	if strings.Contains(readFile(t, env.paths.DatabaseFile), "newer-record") {
		t.Fatal("confirmed rollback should restore snapshot")
	}
}

func TestApplyPlanHelperSwapAndRollback(t *testing.T) {
	dir := t.TempDir()
	install := filepath.Join(dir, "install")
	stage := filepath.Join(dir, "stage")
	backup := filepath.Join(dir, "backup")
	for _, d := range []string{install, stage, backup, filepath.Join(backup, "binaries")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	name := exeName("tamumuxd")
	if err := os.WriteFile(filepath.Join(install, name), []byte("old-bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, name), []byte("new-bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "tamumux.db")
	cfg := filepath.Join(dir, "config.json")
	if err := os.WriteFile(db, []byte("db-old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("cfg-old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backup, "tamumux.db"), []byte("db-old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backup, "config.json"), []byte("cfg-old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backup, "binaries", name), []byte("old-bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	stagedPath := filepath.Join(stage, name)
	backupPath := filepath.Join(backup, "binaries", name)
	plan := UpdatePlan{
		InstallDir:     install,
		BackupDir:      backup,
		DatabaseFile:   db,
		ConfigFile:     cfg,
		HealthCheckCmd: healthFailCmd(),
		Binaries: []BinarySwap{{
			Name:         name,
			Staged:       stagedPath,
			Dest:         filepath.Join(install, name),
			Backup:       backupPath,
			StagedSHA256: sha256Hex([]byte("new-bin")),
			BackupSHA256: sha256Hex([]byte("old-bin")),
		}},
	}
	if err := ApplyPlan(context.Background(), plan); err == nil {
		t.Fatal("expected failure")
	}
	assertFileContains(t, filepath.Join(install, name), "old-bin")
}

type testEnv struct {
	t            *testing.T
	root         string
	paths        config.Paths
	installDir   string
	packageType  string
	pub          ed25519.PublicKey
	priv         ed25519.PrivateKey
	pubHex       string
	server       *httptest.Server
	manifest     ReleaseManifest
	artifactBody []byte
	hits         int
	mu           sync.Mutex
}

func newTestEnv(t *testing.T, current string) *testEnv {
	t.Helper()
	root := t.TempDir()
	t.Setenv("TAMUMUX_HOME", root)
	paths, err := config.ResolvePaths("default")
	if err != nil {
		t.Fatal(err)
	}
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.DatabaseFile, []byte("ledger-v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveSettings(paths, config.DefaultSettings()); err != nil {
		t.Fatal(err)
	}
	install := filepath.Join(root, "install dir with spaces")
	if err := os.MkdirAll(install, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(install, exeName("tamumuxd")), []byte("tamumuxd-v1"), 0o700); err != nil {
		t.Fatal(err)
	}
	pub, priv := mustKeypair(t)
	env := &testEnv{
		t:           t,
		root:        root,
		paths:       paths,
		installDir:  install,
		packageType: "zip",
		pub:         pub,
		priv:        priv,
		pubHex:      hex.EncodeToString(pub),
	}
	env.server = httptest.NewServer(http.HandlerFunc(env.serve))
	t.Cleanup(env.server.Close)
	_ = current
	return env
}

func (e *testEnv) updater(t *testing.T) *Updater {
	t.Helper()
	u, err := New(Options{
		Paths:          e.paths,
		CurrentVersion: "2.0.0",
		Channel:        "stable",
		PublicKeyHex:   e.pubHex,
		ManifestURL:    e.server.URL + "/release-manifest.json",
		InstallDir:     e.installDir,
		PackageType:    e.packageType,
		PackageManager: "standalone",
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
		BinaryNames:    []string{exeName("tamumuxd")},
		HealthCheckCmd: healthOKCmd(),
		ApplyInProcess: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func (e *testEnv) publish(t *testing.T, version string, artifact []byte, sign bool) {
	t.Helper()
	sum := sha256Hex(artifact)
	e.artifactBody = append([]byte{}, artifact...)
	e.manifest = sampleManifest(version, runtime.GOOS, runtime.GOARCH, e.packageType, "tamumux-update.zip", e.server.URL+"/artifact.zip", int64(len(artifact)), sum)
	if sign {
		if err := SignManifest(&e.manifest, e.priv); err != nil {
			t.Fatal(err)
		}
	}
}

func (e *testEnv) serveManifest(t *testing.T) {
	t.Helper()
}

func (e *testEnv) serve(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	e.hits++
	e.mu.Unlock()
	switch r.URL.Path {
	case "/release-manifest.json":
		raw, _ := json.Marshal(e.manifest)
		_, _ = w.Write(raw)
	case "/artifact.zip":
		_, _ = w.Write(e.artifactBody)
	default:
		http.NotFound(w, r)
	}
}

func (e *testEnv) zipBytes(t *testing.T, daemonPayload string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(exeName("tamumuxd"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, daemonPayload); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sampleManifest(version, goos, goarch, pkg, filename, url string, size int64, sum string) ReleaseManifest {
	return ReleaseManifest{
		Version:      version,
		Channel:      "stable",
		PublishedAt:  time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC).Format(time.RFC3339),
		ReleaseNotes: "test release",
		Artifacts: []Artifact{{
			OS: goos, Arch: goarch, PackageType: pkg, Filename: filename, URL: url, Size: size, SHA256: sum,
		}},
	}
}

func mustKeypair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func healthOKCmd() []string {
	if runtime.GOOS == "windows" {
		return []string{"cmd", "/C", "exit 0"}
	}
	return []string{"sh", "-c", "exit 0"}
}

func healthFailCmd() []string {
	if runtime.GOOS == "windows" {
		return []string{"cmd", "/C", "exit 1"}
	}
	return []string{"sh", "-c", "exit 1"}
}

func writeMigrator(t *testing.T, dbPath string) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "migrate.go")
	code := `package main
import ("os")
func main() {
  _ = os.WriteFile(` + quote(dbPath) + `, []byte("migrated-v2\n"), 0600)
  os.Exit(1)
}
`
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, exeName("migrate"))
	cmd := exec.Command("go", "build", "-o", out, src)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if outb, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build migrator: %v (%s)", err, outb)
	}
	return out
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func buildUpdater(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, exeName("tamumux-updater"))
	cmd := exec.Command("go", "build", "-o", out, "github.com/jeelo-byte/tamumux/cmd/tamumux-updater")
	cmd.Env = os.Environ()
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build updater: %v (%s)", err, b)
	}
	return out
}

func assertFileContains(t *testing.T, path, want string) {
	t.Helper()
	got := readFile(t, path)
	if !strings.Contains(got, want) {
		t.Fatalf("%s: got %q want substring %q", path, got, want)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestApplyRejectsChannelMismatch(t *testing.T) {
	env := newTestEnv(t, "2.0.0")
	env.publish(t, "2.1.0", env.zipBytes(t, "tamumuxd-v2"), true)
	env.manifest.Channel = "beta"
	if err := SignManifest(&env.manifest, env.priv); err != nil {
		t.Fatal(err)
	}
	u := env.updater(t)
	res, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.UpdateAvailable {
		t.Fatal("channel mismatch must not offer an update")
	}
	if err := u.Apply(context.Background()); !errors.Is(err, ErrChannelMismatch) {
		t.Fatalf("apply: %v", err)
	}
}

func TestApplyRejectsNativePackageRawCopy(t *testing.T) {
	env := newTestEnv(t, "2.0.0")
	payload := []byte("MZ-fake-inno-setup")
	env.packageType = "inno"
	env.publish(t, "2.1.0", payload, true)
	env.manifest.Artifacts[0].Filename = "TamuMux-Setup.exe"
	env.manifest.Artifacts[0].PackageType = "inno"
	if err := SignManifest(&env.manifest, env.priv); err != nil {
		t.Fatal(err)
	}
	u := env.updater(t)
	u.opts.PackageType = "inno"
	err := u.Apply(context.Background())
	if !errors.Is(err, ErrNativePackage) {
		t.Fatalf("apply: %v", err)
	}
	if !strings.Contains(err.Error(), "Run that installer") {
		t.Fatalf("expected actionable installer message, got %v", err)
	}
	assertFileContains(t, filepath.Join(env.installDir, exeName("tamumuxd")), "tamumuxd-v1")
}

func TestApplyPlanRejectsTamperedStagedHash(t *testing.T) {
	dir := t.TempDir()
	install := filepath.Join(dir, "install")
	stage := filepath.Join(dir, "stage")
	backup := filepath.Join(dir, "backup")
	for _, d := range []string{install, stage, backup, filepath.Join(backup, "binaries")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	name := exeName("tamumuxd")
	if err := os.WriteFile(filepath.Join(install, name), []byte("old-bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(stage, name)
	if err := os.WriteFile(staged, []byte("new-bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backup, "binaries", name), []byte("old-bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	plan := UpdatePlan{
		InstallDir: install,
		BackupDir:  backup,
		Binaries: []BinarySwap{{
			Name:         name,
			Staged:       staged,
			Dest:         filepath.Join(install, name),
			Backup:       filepath.Join(backup, "binaries", name),
			StagedSHA256: sha256Hex([]byte("new-bin")),
			BackupSHA256: sha256Hex([]byte("old-bin")),
		}},
	}
	if err := os.WriteFile(staged, []byte("tampered"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := ApplyPlan(context.Background(), plan)
	if !errors.Is(err, ErrHashMismatch) && (err == nil || !strings.Contains(err.Error(), ErrHashMismatch.Error())) {
		t.Fatalf("expected hash mismatch, got %v", err)
	}
	assertFileContains(t, filepath.Join(install, name), "old-bin")
}

func TestDatabaseHasNewerRecordsDetectsWALOnlyCommit(t *testing.T) {
	dir := t.TempDir()
	current := filepath.Join(dir, "live.db")
	backup := filepath.Join(dir, "backup.db")
	if err := os.WriteFile(current, []byte("ledger-v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backup, []byte("ledger-v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	newer, err := databaseHasNewerRecords(current, backup)
	if err != nil {
		t.Fatal(err)
	}
	if newer {
		t.Fatal("identical databases should not look newer")
	}
	if err := os.WriteFile(current+"-wal", []byte("wal-commit-v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	newer, err = databaseHasNewerRecords(current, backup)
	if err != nil {
		t.Fatal(err)
	}
	if !newer {
		t.Fatal("WAL-only commit must be treated as newer records")
	}
}

func TestRedirectHostAllowlist(t *testing.T) {
	if err := validateRedirectURL("https://objects.githubusercontent.com/github-production-release-asset/1"); err != nil {
		t.Fatalf("github asset redirect: %v", err)
	}
	if err := validateRedirectURL("https://release-assets.githubusercontent.com/foo"); err != nil {
		t.Fatalf("release-assets redirect: %v", err)
	}
	if err := validateRedirectURL("https://github.com/org/repo/releases/download/v1/a.zip"); err != nil {
		t.Fatalf("github.com redirect: %v", err)
	}
	if err := validateRedirectURL("http://127.0.0.1/artifact.zip"); err != nil {
		t.Fatalf("localhost redirect: %v", err)
	}
	if err := validateRedirectURL("https://evil.example/artifact.zip"); err == nil {
		t.Fatal("expected disallowed redirect host to be rejected")
	}

	env := newTestEnv(t, "2.0.0")
	good := env.zipBytes(t, "tamumuxd-v2")
	env.publish(t, "2.1.0", good, true)
	env.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/release-manifest.json":
			raw, _ := json.Marshal(env.manifest)
			_, _ = w.Write(raw)
		case "/artifact.zip":
			http.Redirect(w, r, "https://evil.example/stolen.zip", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	})
	u := env.updater(t)
	err := u.Apply(context.Background())
	if err == nil {
		t.Fatal("expected redirect rejection")
	}
	if !strings.Contains(err.Error(), "redirect") && !strings.Contains(err.Error(), "evil.example") {
		t.Fatalf("redirect error: %v", err)
	}
	assertFileContains(t, filepath.Join(env.installDir, exeName("tamumuxd")), "tamumuxd-v1")
}

func TestResumeCalledAfterDrainFailure(t *testing.T) {
	env := newTestEnv(t, "2.0.0")
	env.publish(t, "2.1.0", env.zipBytes(t, "tamumuxd-v2"), true)
	u := env.updater(t)
	drained := false
	resumed := false
	u.opts.Drain = func(ctx context.Context) error {
		drained = true
		return nil
	}
	u.opts.Resume = func() { resumed = true }
	u.opts.HealthCheckCmd = healthFailCmd()
	if err := u.Apply(context.Background()); err == nil {
		t.Fatal("expected apply failure")
	}
	if !drained {
		t.Fatal("expected drain")
	}
	if !resumed {
		t.Fatal("expected Resume after failure following Drain")
	}
}

func TestApplyHandoffWritesRestartPlanWithoutSwapping(t *testing.T) {
	env := newTestEnv(t, "2.0.0")
	env.publish(t, "2.1.0", env.zipBytes(t, "tamumuxd-v2"), true)
	helper := buildExitHelper(t)
	resumed := false
	u, err := New(Options{
		Paths:          env.paths,
		CurrentVersion: "2.0.0",
		Channel:        "stable",
		PublicKeyHex:   env.pubHex,
		ManifestURL:    env.server.URL + "/release-manifest.json",
		InstallDir:     env.installDir,
		PackageType:    env.packageType,
		PackageManager: "standalone",
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
		BinaryNames:    []string{exeName("tamumuxd")},
		HelperPath:     helper,
		ParentPID:      os.Getpid(),
		RestartCmd:     []string{filepath.Join(env.installDir, exeName("tamumuxd")), "--profile", "default"},
		HealthCheckCmd: healthOKCmd(),
		Drain:          func(ctx context.Context) error { return nil },
		Resume:         func() { resumed = true },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !u.HandoffPending() {
		t.Fatal("expected helper handoff")
	}
	if err := u.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	if resumed {
		t.Fatal("successful handoff must not resume the drained router")
	}
	assertFileContains(t, filepath.Join(env.installDir, exeName("tamumuxd")), "tamumuxd-v1")
	planPath := filepath.Join(env.paths.UpdatesDir, stagingDirName, "2.1.0", updatePlanName)
	var plan UpdatePlan
	if err := readJSONFile(planPath, &plan); err != nil {
		t.Fatal(err)
	}
	if len(plan.RestartCmd) < 2 || plan.RestartCmd[1] != "--profile" {
		t.Fatalf("restart cmd: %v", plan.RestartCmd)
	}
	if len(plan.HealthCheckCmd) == 0 {
		t.Fatal("missing health check cmd")
	}
	if plan.ParentPID != os.Getpid() {
		t.Fatalf("parent pid %d", plan.ParentPID)
	}
}

func TestRollbackHandoffWaitsForParent(t *testing.T) {
	env := newTestEnv(t, "2.0.0")
	env.publish(t, "2.1.0", env.zipBytes(t, "tamumuxd-v2"), true)
	u := env.updater(t)
	if err := u.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertFileContains(t, filepath.Join(env.installDir, exeName("tamumuxd")), "tamumuxd-v2")

	helper := buildExitHelper(t)
	u.opts.ApplyInProcess = false
	u.opts.HelperPath = helper
	u.opts.ParentPID = os.Getpid()
	u.opts.RestartCmd = []string{filepath.Join(env.installDir, exeName("tamumuxd")), "--profile", "default"}
	if err := u.Rollback(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	assertFileContains(t, filepath.Join(env.installDir, exeName("tamumuxd")), "tamumuxd-v2")
	planPath := filepath.Join(env.paths.UpdatesDir, rollbackPlanName)
	var plan UpdatePlan
	if err := readJSONFile(planPath, &plan); err != nil {
		t.Fatal(err)
	}
	if plan.ParentPID != os.Getpid() || !plan.ConfirmDataLoss {
		t.Fatalf("rollback plan: %+v", plan)
	}

	child := startIdleProcess(t)
	plan.ParentPID = child.Process.Pid
	plan.WaitParentTimeoutSec = 8
	plan.RestartCmd = nil
	plan.HealthCheckCmd = nil
	done := make(chan error, 1)
	go func() { done <- ExecuteRollback(context.Background(), plan) }()
	time.Sleep(250 * time.Millisecond)
	assertFileContains(t, filepath.Join(env.installDir, exeName("tamumuxd")), "tamumuxd-v2")
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_, _ = child.Process.Wait()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("rollback did not finish after parent exit")
	}
	assertFileContains(t, filepath.Join(env.installDir, exeName("tamumuxd")), "tamumuxd-v1")
}

func buildHelper(t *testing.T, name, code string) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, name+".go")
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, exeName(name))
	cmd := exec.Command("go", "build", "-o", out, src)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v (%s)", name, err, b)
	}
	return out
}

func buildExitHelper(t *testing.T) string {
	t.Helper()
	return buildHelper(t, "exit-helper", "package main\nfunc main() {}\n")
}

func startIdleProcess(t *testing.T) *exec.Cmd {
	t.Helper()
	helper := buildHelper(t, "idle-helper", "package main\nimport \"time\"\nfunc main() { time.Sleep(20 * time.Second) }\n")
	cmd := exec.Command(helper)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	})
	return cmd
}
