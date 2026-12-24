package updater

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/version"
)

const checkInterval = 24 * time.Hour

// DrainFunc is invoked before snapshotting so in-flight streams can finish.
type DrainFunc func(ctx context.Context) error

// Options configures the updater. Test keys belong only in Options.PublicKeyHex.
type Options struct {
	Paths          config.Paths
	CurrentVersion string
	Channel        string
	OS             string
	Arch           string
	PackageType    string
	PackageManager string
	PublicKeyHex   string
	UpdateRepo     string
	ManifestURL    string
	HTTPClient     *http.Client
	Now            func() time.Time
	Drain          DrainFunc
	InstallDir     string
	ImagePath      string
	BinaryNames    []string
	HelperPath     string
	HealthCheckCmd []string
	RestartCmd     []string
	ParentPID      int
	ApplyInProcess bool
	HealthTimeout  time.Duration
	// Resume is invoked if Apply fails after a successful Drain so the caller can
	// reopen streams that were paused for the update.
	Resume func()
}

// Updater checks, stages, applies, and rolls back signed releases.
type Updater struct {
	opts       Options
	httpClient *http.Client
	pub        ed25519.PublicKey
}

type lastCheckFile struct {
	CheckedAt time.Time             `json:"checked_at"`
	Result    api.UpdateCheckResult `json:"result"`
}

// New constructs an Updater. An empty public key disables installation.
func New(opts Options) (*Updater, error) {
	if opts.CurrentVersion == "" {
		opts.CurrentVersion = version.Version
	}
	if opts.Channel == "" {
		opts.Channel = version.Channel
	}
	if opts.OS == "" {
		opts.OS = runtime.GOOS
	}
	if opts.Arch == "" {
		opts.Arch = runtime.GOARCH
	}
	if opts.PackageManager == "" {
		opts.PackageManager = version.PackageManager
	}
	if opts.PackageType == "" {
		opts.PackageType = defaultPackageType(opts.PackageManager, opts.OS)
	}
	if opts.PublicKeyHex == "" {
		opts.PublicKeyHex = version.UpdatePublicKeyHex
	}
	if opts.UpdateRepo == "" {
		opts.UpdateRepo = version.UpdateRepo
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 8 * time.Minute, CheckRedirect: checkRedirect}
	}
	if opts.InstallDir == "" {
		if exe, err := os.Executable(); err == nil {
			opts.InstallDir = filepath.Dir(exe)
		}
	}
	if opts.OS == "darwin" && opts.PackageManager == "dmg" && brewForApp(opts.InstallDir) != "" {
		opts.PackageManager = "homebrew"
	}
	if opts.PackageType == "appimage" {
		// AppImage mounts disappear on exit. Relaunch through the persistent file.
		image, mount := os.Getenv("APPIMAGE"), os.Getenv("APPDIR")
		if filepath.IsAbs(image) && filepath.IsAbs(mount) && opts.InstallDir == filepath.Join(mount, "usr", "bin") {
			if resolved, err := filepath.EvalSymlinks(image); err == nil {
				opts.ImagePath = resolved
				opts.InstallDir = filepath.Dir(resolved)
				opts.BinaryNames = []string{filepath.Base(resolved)}
			}
		}
	}
	if opts.HealthTimeout <= 0 {
		opts.HealthTimeout = defaultHealthSec * time.Second
	}
	u := &Updater{opts: opts, httpClient: opts.HTTPClient}
	if strings.TrimSpace(opts.PublicKeyHex) != "" {
		pub, err := ParsePublicKeyHex(opts.PublicKeyHex)
		if err != nil {
			return nil, err
		}
		u.pub = pub
	}
	return u, nil
}

func (u *Updater) now() time.Time { return u.opts.Now() }

func (u *Updater) trustConfigured() bool { return len(u.pub) == ed25519.PublicKeySize }

func (u *Updater) repoConfigured() bool {
	return strings.TrimSpace(u.opts.ManifestURL) != "" || strings.TrimSpace(u.opts.UpdateRepo) != ""
}

func (u *Updater) binaryNames() []string {
	if len(u.opts.BinaryNames) > 0 {
		return u.opts.BinaryNames
	}
	names := defaultBinaryNames()
	// Portable archives contain the OpenCode runtime alongside the executables.
	// Preserve headless/custom installs that did not include the plugin.
	if u.opts.PackageType == "zip" || u.opts.PackageType == "tar.gz" {
		for _, file := range []string{"package.json", "dist/index.js", "dist/index.d.ts", "commands/tamumux-status.md", "README.md"} {
			name := filepath.Join("plugins", "opencode-tamumux", file)
			if info, err := os.Stat(filepath.Join(u.opts.InstallDir, name)); err == nil && info.Mode().IsRegular() {
				names = append(names, name)
			}
		}
	}
	return names
}

const failureFileName = "last_failure.json"

func (u *Updater) failurePath() string {
	return filepath.Join(u.opts.Paths.UpdatesDir, failureFileName)
}

// LastFailure is available offline, even if the updated daemon failed to start.
func LastFailure(paths config.Paths) string {
	var failure string
	_ = readJSONFile(filepath.Join(paths.UpdatesDir, failureFileName), &failure)
	return failure
}

func (u *Updater) lastCheckPath() string {
	return filepath.Join(u.opts.Paths.UpdatesDir, lastCheckName)
}

// Check performs an on-demand update check and persists last_check.json.
func (u *Updater) Check(ctx context.Context) (api.UpdateCheckResult, error) {
	return u.check(ctx, true)
}

// CheckScheduled checks at most once per 24 hours.
func (u *Updater) CheckScheduled(ctx context.Context) (api.UpdateCheckResult, error) {
	return u.check(ctx, false)
}

func (u *Updater) check(ctx context.Context, force bool) (api.UpdateCheckResult, error) {
	now := u.now().UTC()
	result := api.UpdateCheckResult{
		CurrentVersion:    u.opts.CurrentVersion,
		TrustConfigured:   u.trustConfigured(),
		RepoConfigured:    u.repoConfigured(),
		PackageManager:    u.opts.PackageManager,
		ManagedExternally: managedExternally(u.opts.PackageManager),
		CheckedAt:         now,
	}
	result.LastFailure = LastFailure(u.opts.Paths)
	if backupDir, meta, err := latestBackup(u.opts.Paths.BackupsDir); err == nil && u.canRestore(meta) && meta.OldVersion != u.opts.CurrentVersion {
		result.CanRollback = backupDir != ""
		result.RollbackVersion = meta.OldVersion
	}

	if !force {
		var cached lastCheckFile
		if err := readJSONFile(u.lastCheckPath(), &cached); err == nil {
			if now.Sub(cached.CheckedAt) < checkInterval && cached.Result.CurrentVersion == result.CurrentVersion {
				cached.Result.LastFailure = result.LastFailure
				cached.Result.CanRollback = result.CanRollback
				cached.Result.RollbackVersion = result.RollbackVersion
				return cached.Result, nil
			}
		}
	}

	if !u.trustConfigured() {
		result.Diagnostic = "Update installation is disabled because no Ed25519 public key is pinned. Official builds inject version.UpdatePublicKeyHex via -ldflags. Development builds must not ship test keys. Configure a release public key and rebuild to enable signed updates."
		_ = u.persistCheck(result)
		return result, nil
	}
	if !u.repoConfigured() {
		result.Diagnostic = "Update repository is not configured. Set version.UpdateRepo to owner/repo from the verified git remote, or configure settings.update_repo. TamuMux never guesses a GitHub repository."
		_ = u.persistCheck(result)
		return result, nil
	}

	manifest, err := u.fetchVerifiedManifest(ctx)
	if err != nil {
		result.Diagnostic = err.Error()
		_ = u.persistCheck(result)
		return result, err
	}
	result.LatestVersion = manifest.Version
	result.ReleaseNotes = manifest.ReleaseNotes

	if err := validateChannel(manifest.Channel, u.opts.Channel); err != nil {
		result.Diagnostic = err.Error()
		_ = u.persistCheck(result)
		return result, nil
	}

	if cmp, err := CompareSemVer(u.opts.CurrentVersion, manifest.Version); err == nil && cmp == 0 {
		_ = u.persistCheck(result)
		return result, nil
	}
	if err := MustUpgrade(u.opts.CurrentVersion, manifest.Version); err != nil {
		result.UpdateAvailable = false
		result.Diagnostic = err.Error()
		_ = u.persistCheck(result)
		return result, nil
	}

	art, err := SelectArtifact(manifest, u.opts.OS, u.opts.Arch, u.opts.PackageType)
	if err != nil {
		result.Diagnostic = err.Error()
		_ = u.persistCheck(result)
		return result, nil
	}
	result.UpdateAvailable = true
	result.ArtifactName = art.Filename
	result.ArtifactSize = art.Size
	result.ArtifactSHA256 = art.SHA256
	if result.ManagedExternally {
		result.Diagnostic = fmt.Sprintf("TamuMux will ask %s to update the whole installation. You may need to approve a system prompt.", u.opts.PackageManager)
		if u.opts.PackageManager == "deb" {
			result.Diagnostic = "TamuMux will use apt-get to install the verified package. Approve the system prompt to continue."
		}
	}
	_ = u.persistCheck(result)
	return result, nil
}

func (u *Updater) persistCheck(result api.UpdateCheckResult) error {
	if err := u.opts.Paths.EnsureDirs(); err != nil {
		return err
	}
	return writeJSONFile(u.lastCheckPath(), lastCheckFile{CheckedAt: result.CheckedAt, Result: result})
}

func (u *Updater) manifestURL() (string, error) {
	if u.opts.ManifestURL != "" {
		return u.opts.ManifestURL, nil
	}
	repo := strings.TrimSpace(u.opts.UpdateRepo)
	if repo == "" || !strings.Contains(repo, "/") {
		return "", ErrRepoUnconfigured
	}
	return "https://github.com/" + repo + "/releases/latest/download/release-manifest.json", nil
}

func (u *Updater) fetchVerifiedManifest(ctx context.Context) (ReleaseManifest, error) {
	url, err := u.manifestURL()
	if err != nil {
		return ReleaseManifest{}, err
	}
	raw, err := u.fetchBytes(ctx, url, 1<<20)
	if err != nil {
		return ReleaseManifest{}, fmt.Errorf("fetch manifest: %w", err)
	}
	if int64(len(raw)) > 1<<20 {
		return ReleaseManifest{}, fmt.Errorf("manifest exceeds size limit")
	}
	m, err := DecodeManifest(raw)
	if err != nil {
		return ReleaseManifest{}, err
	}
	if strings.TrimSpace(m.SignatureHex) == "" {
		sigRaw, sigErr := u.fetchBytes(ctx, strings.TrimRight(url, "/")+".sig", 4096)
		if sigErr == nil {
			ApplyDetachedSignature(&m, string(sigRaw))
		}
	}
	if err := VerifyManifest(m, u.pub); err != nil {
		return ReleaseManifest{}, err
	}
	return m, nil
}

// Apply downloads, verifies, stages, snapshots, and applies a signed upgrade.
func (u *Updater) Apply(ctx context.Context) error {
	return u.ApplyVersion(ctx, "", 0)
}

// ApplyVersion only installs the release the user confirmed.
func (u *Updater) ApplyVersion(ctx context.Context, requested string, desktopPID int) error {
	if !u.trustConfigured() {
		return fmt.Errorf("%w: pin version.UpdatePublicKeyHex in release builds or inject Options.PublicKeyHex in tests", ErrTrustUnconfigured)
	}
	if managedExternally(u.opts.PackageManager) && u.opts.PackageType != defaultPackageType(u.opts.PackageManager, u.opts.OS) {
		return fmt.Errorf("%w: upgrade with `%s`", ErrManagedExternally, packageManagerUpgradeCommand(u.opts.PackageManager))
	}
	if err := u.opts.Paths.EnsureDirs(); err != nil {
		return err
	}
	manifest, err := u.fetchVerifiedManifest(ctx)
	if err != nil {
		return err
	}
	if err := validateChannel(manifest.Channel, u.opts.Channel); err != nil {
		return err
	}
	if err := MustUpgrade(u.opts.CurrentVersion, manifest.Version); err != nil {
		return err
	}
	art, err := SelectArtifact(manifest, u.opts.OS, u.opts.Arch, u.opts.PackageType)
	if err != nil {
		return err
	}
	if requested != "" && strings.TrimLeft(requested, "vV") != strings.TrimLeft(manifest.Version, "vV") {
		return fmt.Errorf("the latest release changed to %s. Check for updates again before installing", manifest.Version)
	}
	if looksLikeRemoteScript(art.Filename) {
		return fmt.Errorf("%w: %s", ErrRemoteScript, art.Filename)
	}

	stageRoot := filepath.Join(u.opts.Paths.UpdatesDir, stagingDirName, sanitizeVersion(manifest.Version))
	if err := os.MkdirAll(stageRoot, 0o700); err != nil {
		return err
	}
	archivePath := filepath.Join(stageRoot, art.Filename)
	if err := u.downloadAndVerify(ctx, art, archivePath); err != nil {
		return err
	}
	kind := u.installKind()
	fallback := func(err error) error {
		return guidedFailure(kind, archivePath, art.SHA256, err, !u.opts.ApplyInProcess)
	}
	if !u.opts.ApplyInProcess && u.opts.HelperPath == "" {
		return fallback(fmt.Errorf("the TamuMux updater helper is missing"))
	}
	var extracted []string
	switch {
	case nativePackageType(u.opts.PackageType):
		if err := u.prepareNative(archivePath); err != nil {
			return fallback(err)
		}
		if kind == "appimage" {
			extracted = []string{archivePath}
		}
	case portableArchive(art.Filename):
		names := u.binaryNames()
		extracted, err = extractBinaries(archivePath, filepath.Join(stageRoot, binariesDirName), names)
		if err != nil {
			return fmt.Errorf("stage artifact: %w", err)
		}
		for _, name := range names {
			target := filepath.Join(stageRoot, binariesDirName, name)
			if _, err := os.Stat(filepath.Join(u.opts.InstallDir, name)); err == nil && !slices.Contains(extracted, target) {
				return fmt.Errorf("release is missing installed component %s. No changes were made", name)
			}
		}
	default:
		return fallback(ErrNativePackage)
	}

	drained := false
	if u.opts.Drain != nil {
		// Drain marks the router as draining even when it later times out, so
		// Resume must run on any failure before a successful helper handoff.
		drained = true
		if err := u.opts.Drain(ctx); err != nil {
			if u.opts.Resume != nil {
				u.opts.Resume()
			}
			return fmt.Errorf("drain active streams: %w", err)
		}
	}
	failAfterDrain := func(err error) error {
		if drained && u.opts.Resume != nil {
			u.opts.Resume()
		}
		return err
	}

	backupDir, err := u.snapshot(u.opts.CurrentVersion, manifest.Version)
	if err != nil {
		return failAfterDrain(fallback(fmt.Errorf("snapshot before update: %w", err)))
	}

	plan := UpdatePlan{
		PackageType:          kind,
		Payload:              archivePath,
		PayloadSHA256:        art.SHA256,
		FailureFile:          u.failurePath(),
		Version:              manifest.Version,
		OldVersion:           u.opts.CurrentVersion,
		InstallDir:           u.opts.InstallDir,
		StagingDir:           stageRoot,
		BackupDir:            backupDir,
		ParentPID:            u.opts.ParentPID,
		RestartCmd:           u.opts.RestartCmd,
		HealthCheckCmd:       u.opts.HealthCheckCmd,
		DatabaseFile:         u.opts.Paths.DatabaseFile,
		ConfigFile:           u.opts.Paths.ConfigFile,
		HealthTimeoutSec:     int(u.opts.HealthTimeout / time.Second),
		WaitParentTimeoutSec: defaultWaitSec,
		RollbackOnFailure:    true,
	}
	u.configureLaunch(&plan, desktopPID)
	for _, staged := range extracted {
		name, err := filepath.Rel(filepath.Join(stageRoot, binariesDirName), staged)
		if kind == "appimage" {
			name = filepath.Base(u.opts.ImagePath)
		}
		if err != nil || !filepath.IsLocal(name) {
			return failAfterDrain(fmt.Errorf("unexpected staged path %s", staged))
		}
		stagedSum, _, err := fileSHA256(staged)
		if err != nil {
			return failAfterDrain(fmt.Errorf("hash staged binary %s: %w", name, err))
		}
		if kind == "appimage" && stagedSum != strings.ToLower(art.SHA256) {
			return failAfterDrain(ErrHashMismatch)
		}
		backupPath := filepath.Join(backupDir, binariesDirName, name)
		swap := BinarySwap{
			Name:         name,
			Staged:       staged,
			Dest:         filepath.Join(u.opts.InstallDir, name),
			Backup:       backupPath,
			StagedSHA256: stagedSum,
		}
		if backupSum, _, err := fileSHA256(backupPath); err == nil {
			swap.BackupSHA256 = backupSum
		}
		plan.Binaries = append(plan.Binaries, swap)
	}
	planPath := filepath.Join(stageRoot, updatePlanName)
	if err := writeJSONFile(planPath, plan); err != nil {
		return failAfterDrain(fallback(err))
	}

	_ = os.Remove(u.failurePath())
	if u.opts.ApplyInProcess {
		if err := ApplyPlan(ctx, plan); err != nil {
			return failAfterDrain(err)
		}
		return nil
	}
	if u.HandoffPending() {
		if err := u.handoff("--apply-plan", planPath, plan); err != nil {
			return failAfterDrain(fallback(fmt.Errorf("tamumux-updater: %w", err)))
		}
		return nil
	}
	cmd := exec.CommandContext(ctx, u.opts.HelperPath, "--apply-plan", planPath)
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return failAfterDrain(fmt.Errorf("tamumux-updater: %w (%s)", err, trimOut(out)))
	}
	return nil
}

func validateChannel(manifestChannel, configured string) error {
	if manifestChannel != "" && configured != "" && manifestChannel != configured && configured != "dev" {
		return fmt.Errorf("%w: release channel %q does not match configured channel %q", ErrChannelMismatch, manifestChannel, configured)
	}
	return nil
}

// HandoffPending reports whether Apply/Rollback will spawn a detached helper
// that waits for this process to exit before swapping or restoring files.
func (u *Updater) HandoffPending() bool {
	return !u.opts.ApplyInProcess && strings.TrimSpace(u.opts.HelperPath) != "" && u.opts.ParentPID > 0 && u.opts.ParentPID == os.Getpid()
}

// SetLifecycleCommands updates restart and health-check commands used by the
// next apply or rollback plan.
func (u *Updater) SetLifecycleCommands(restartCmd, healthCheckCmd []string) {
	u.opts.RestartCmd = append([]string{}, restartCmd...)
	u.opts.HealthCheckCmd = append([]string{}, healthCheckCmd...)
}

// Rollback restores the latest snapshot. If the live database differs from the
// backup, confirmDataLoss must be true.
func (u *Updater) Rollback(ctx context.Context, confirmDataLoss bool) error {
	return u.RollbackDesktop(ctx, confirmDataLoss, 0)
}

func (u *Updater) RollbackDesktop(ctx context.Context, confirmDataLoss bool, desktopPID int) error {
	if !u.opts.ApplyInProcess && u.opts.HelperPath == "" {
		return fmt.Errorf("restore requires the tamumux-updater helper. Reinstall TamuMux first")
	}
	backupDir, meta, err := latestBackup(u.opts.Paths.BackupsDir)
	if err != nil {
		return err
	}
	if !u.canRestore(meta) {
		return fmt.Errorf("this backup does not match the current installation. Use its original installer to restore the previous version")
	}
	newer, err := databaseHasNewerRecords(u.opts.Paths.DatabaseFile, filepath.Join(backupDir, "tamumux.db"))
	if err != nil {
		return fmt.Errorf("compare database to backup: %w", err)
	}
	if newer && !confirmDataLoss {
		return fmt.Errorf("%w: live database has changed since backup of %s", ErrDataLossUnconfirmed, meta.OldVersion)
	}
	drained := false
	if u.opts.Drain != nil {
		drained = true
		if err := u.opts.Drain(ctx); err != nil {
			if u.opts.Resume != nil {
				u.opts.Resume()
			}
			return fmt.Errorf("drain active streams: %w", err)
		}
	}
	failAfterDrain := func(err error) error {
		if drained && u.opts.Resume != nil {
			u.opts.Resume()
		}
		return err
	}
	plan := UpdatePlan{
		OldVersion:           meta.OldVersion,
		InstallDir:           u.opts.InstallDir,
		BackupDir:            backupDir,
		DatabaseFile:         u.opts.Paths.DatabaseFile,
		ConfigFile:           u.opts.Paths.ConfigFile,
		RestartCmd:           u.opts.RestartCmd,
		HealthCheckCmd:       u.opts.HealthCheckCmd,
		ParentPID:            u.opts.ParentPID,
		HealthTimeoutSec:     int(u.opts.HealthTimeout / time.Second),
		WaitParentTimeoutSec: defaultWaitSec,
		// The live daemon already enforced the data-loss check. After shutdown
		// the database may contain extra audit rows, so the helper must not
		// re-evaluate data loss against the post-exit snapshot.
		ConfirmDataLoss: true,
	}
	u.configureLaunch(&plan, desktopPID)
	if u.opts.ApplyInProcess {
		if err := RollbackPlan(plan); err != nil {
			return failAfterDrain(err)
		}
		return nil
	}
	if err := u.opts.Paths.EnsureDirs(); err != nil {
		return failAfterDrain(err)
	}
	planPath := filepath.Join(u.opts.Paths.UpdatesDir, rollbackPlanName)
	if err := writeJSONFile(planPath, plan); err != nil {
		return failAfterDrain(err)
	}
	if u.HandoffPending() {
		if err := u.handoff("--rollback-plan", planPath, plan); err != nil {
			return failAfterDrain(fmt.Errorf("tamumux-updater rollback: %w", err))
		}
		return nil
	}
	cmd := exec.CommandContext(ctx, u.opts.HelperPath, "--rollback-plan", planPath)
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return failAfterDrain(fmt.Errorf("tamumux-updater rollback: %w (%s)", err, trimOut(out)))
	}
	return nil
}

// LatestBackup returns the newest snapshot directory and metadata.
func (u *Updater) LatestBackup() (string, BackupMeta, error) {
	return latestBackup(u.opts.Paths.BackupsDir)
}
