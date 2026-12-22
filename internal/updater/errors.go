package updater

import "errors"

var (
	// ErrTrustUnconfigured is returned when no pinned Ed25519 public key is available.
	ErrTrustUnconfigured = errors.New("update trust is not configured")
	// ErrRepoUnconfigured is returned when no update repository or manifest URL is available.
	ErrRepoUnconfigured = errors.New("update repository is not configured")
	// ErrSignatureInvalid is returned when the release manifest signature cannot be verified.
	ErrSignatureInvalid = errors.New("release manifest signature is invalid")
	// ErrDowngrade is returned when the candidate version is not strictly newer.
	ErrDowngrade = errors.New("refusing downgrade or same-version replay")
	// ErrWrongTarget is returned when no artifact matches os/arch/package_type.
	ErrWrongTarget = errors.New("no artifact matches this os/arch/package_type")
	// ErrChecksumMismatch is returned when artifact size or SHA-256 does not match the signed manifest.
	ErrChecksumMismatch = errors.New("artifact size or SHA-256 mismatch")
	// ErrManagedExternally is returned when a package manager owns the installation.
	ErrManagedExternally = errors.New("installation is managed by an external package manager")
	// ErrDataLossUnconfirmed is returned when rollback would discard newer database records.
	ErrDataLossUnconfirmed = errors.New("rollback would discard newer database records; confirm data loss to proceed")
	// ErrNoBackup is returned when no rollback snapshot is available.
	ErrNoBackup = errors.New("no rollback backup is available")
	// ErrRemoteScript is returned when an artifact looks like a remote script rather than a verified package.
	ErrRemoteScript = errors.New("refusing to execute remote scripts")
	// ErrChannelMismatch is returned when a signed release channel does not match the configured channel.
	ErrChannelMismatch = errors.New("release channel does not match configured channel")
	// ErrNativePackage is returned when Apply would raw-copy a native installer instead of swapping portable binaries.
	ErrNativePackage = errors.New("native package cannot be applied by binary swap")
	// ErrHashMismatch is returned when a staged or backup binary does not match its recorded SHA-256.
	ErrHashMismatch = errors.New("binary SHA-256 mismatch")
)
