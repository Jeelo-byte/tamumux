package updater

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// The ad-hoc code signature checks bundle integrity. Release authenticity
// comes from the pinned manifest key and the verified DMG hash.
func verifyBundle(ctx context.Context, app string) error {
	for _, name := range []string{"MacOS/TamuMux", "Helpers/tamumux", "Helpers/tamumuxd", "Helpers/tamumux-updater"} {
		info, err := os.Lstat(filepath.Join(app, "Contents", name))
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			return fmt.Errorf("incomplete TamuMux app (missing executable %s)", name)
		}
	}
	return runCmd(ctx, []string{"/usr/bin/codesign", "--verify", "--deep", "--strict", app}, time.Minute)
}

// Record the whole backup, including resources and plugins. A replacement
// app can have a valid ad-hoc signature of its own.
func bundleHash(app string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(app, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("unexpected special file in TamuMux.app: %s", path)
		}
		sum, _, err := fileSHA256(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%s\n", path[len(app):], sum)
		return nil
	})
	return fmt.Sprintf("%x", h.Sum(nil)), err
}

func backupBundle(installDir, backupDir string) (string, error) {
	app, err := bundlePath(installDir)
	if err != nil {
		return "", err
	}
	dest := filepath.Join(backupDir, "TamuMux.app")
	if err := runCmd(context.Background(), []string{"/usr/bin/ditto", app, dest}, 2*time.Minute); err != nil {
		return "", err
	}
	if err := verifyBundle(context.Background(), dest); err != nil {
		return "", err
	}
	return bundleHash(dest)
}

func installDMG(ctx context.Context, plan UpdatePlan) error {
	mount, err := os.MkdirTemp("", "tamumux-volume-")
	if err != nil {
		return err
	}
	defer os.Remove(mount) // Never recursively delete a mount point.
	if err := runCmd(ctx, []string{"/usr/bin/hdiutil", "attach", "-readonly", "-nobrowse", "-noautoopen", "-mountpoint", mount, plan.Payload}, 2*time.Minute); err != nil {
		return err
	}
	defer runCmd(context.Background(), []string{"/usr/bin/hdiutil", "detach", mount}, time.Minute)
	return exchangeBundle(ctx, plan.InstallDir, filepath.Join(mount, "TamuMux.app"), "")
}

func exchangeBundle(ctx context.Context, installDir, source, expectedHash string) error {
	app, err := bundlePath(installDir)
	if err != nil {
		return err
	}
	// Stage on the destination volume. RENAME_SWAP keeps the original
	// bundle intact even on permission failure or an interrupted copy.
	tmp, err := os.MkdirTemp(filepath.Dir(app), ".tamumux-update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	next := filepath.Join(tmp, "TamuMux.app")
	if err := runCmd(ctx, []string{"/usr/bin/ditto", source, next}, 2*time.Minute); err != nil {
		return err
	}
	if err := verifyBundle(ctx, next); err != nil {
		return err
	}
	if expectedHash != "" {
		sum, err := bundleHash(next)
		if err != nil {
			return err
		}
		if sum != expectedHash {
			return fmt.Errorf("%w: macOS app backup", ErrHashMismatch)
		}
	}
	return unix.RenamexNp(next, app, unix.RENAME_SWAP)
}
