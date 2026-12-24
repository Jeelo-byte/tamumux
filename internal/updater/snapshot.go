package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func (u *Updater) snapshot(oldVersion, newVersion string) (string, error) {
	stamp := u.now().UTC().Format("20060102T150405.000000000Z")
	dir := filepath.Join(u.opts.Paths.BackupsDir, stamp+"-"+sanitizeVersion(oldVersion))
	if err := os.MkdirAll(filepath.Join(dir, binariesDirName), 0o700); err != nil {
		return "", err
	}
	meta := BackupMeta{
		PackageType:  u.installKind(),
		OldVersion:   oldVersion,
		NewVersion:   newVersion,
		CreatedAt:    u.now().UTC().Format(time.RFC3339),
		DatabaseFile: u.opts.Paths.DatabaseFile,
		ConfigFile:   u.opts.Paths.ConfigFile,
		InstallDir:   u.opts.InstallDir,
		BinarySHA256: map[string]string{},
	}
	if err := copyIfExists(u.opts.Paths.DatabaseFile, filepath.Join(dir, "tamumux.db")); err != nil {
		return "", fmt.Errorf("snapshot database: %w", err)
	}
	_ = copyIfExists(u.opts.Paths.DatabaseFile+"-wal", filepath.Join(dir, "tamumux.db-wal"))
	_ = copyIfExists(u.opts.Paths.DatabaseFile+"-shm", filepath.Join(dir, "tamumux.db-shm"))
	if err := copyIfExists(u.opts.Paths.ConfigFile, filepath.Join(dir, "config.json")); err != nil {
		return "", fmt.Errorf("snapshot config: %w", err)
	}
	if sum, _, err := fileSHA256(filepath.Join(dir, "tamumux.db")); err == nil {
		meta.DatabaseSHA256 = sum
	}
	if sum, _, err := fileSHA256(filepath.Join(dir, "config.json")); err == nil {
		meta.ConfigSHA256 = sum
	}
	names := u.binaryNames()
	if meta.PackageType == "dmg" {
		sum, err := backupBundle(u.opts.InstallDir, dir)
		if err != nil {
			return "", err
		}
		meta.BundleSHA256 = sum
		names = nil
	} else if systemInstaller(meta.PackageType) {
		// Never restore loose binaries into a package-manager-owned install.
		names = nil
	}
	for _, name := range names {
		src := filepath.Join(u.opts.InstallDir, name)
		dest := filepath.Join(dir, binariesDirName, name)
		if err := copyIfExists(src, dest); err != nil {
			return "", fmt.Errorf("snapshot binary %s: %w", name, err)
		}
		if sum, _, err := fileSHA256(dest); err == nil {
			meta.BinarySHA256[name] = sum
		}
	}
	if err := writeJSONFile(filepath.Join(dir, backupMetaName), meta); err != nil {
		return "", err
	}
	return dir, nil
}

func sanitizeVersion(v string) string {
	v = strings.TrimSpace(v)
	var b strings.Builder
	for _, r := range v {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

func listBackups(backupsDir string) ([]string, error) {
	entries, err := os.ReadDir(backupsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var dirs []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		metaPath := filepath.Join(backupsDir, e.Name(), backupMetaName)
		if _, err := os.Stat(metaPath); err == nil {
			dirs = append(dirs, filepath.Join(backupsDir, e.Name()))
		}
	}
	sort.Strings(dirs)
	return dirs, nil
}

func latestBackup(backupsDir string) (string, BackupMeta, error) {
	dirs, err := listBackups(backupsDir)
	if err != nil {
		return "", BackupMeta{}, err
	}
	if len(dirs) == 0 {
		return "", BackupMeta{}, ErrNoBackup
	}
	dir := dirs[len(dirs)-1]
	var meta BackupMeta
	if err := readJSONFile(filepath.Join(dir, backupMetaName), &meta); err != nil {
		return "", BackupMeta{}, err
	}
	return dir, meta, nil
}

func (u *Updater) canRestore(meta BackupMeta) bool {
	kind := u.installKind()
	if systemInstaller(kind) || meta.PackageType != "" && meta.PackageType != kind || meta.InstallDir != "" && meta.InstallDir != u.opts.InstallDir {
		return false
	}
	if kind == "dmg" {
		return meta.BundleSHA256 != ""
	}
	if kind == "appimage" {
		return u.opts.ImagePath != "" && meta.BinarySHA256[filepath.Base(u.opts.ImagePath)] != ""
	}
	return true
}

func restoreSnapshot(backupDir, databaseFile, configFile, installDir string) error {
	var meta BackupMeta
	metaErr := readJSONFile(filepath.Join(backupDir, backupMetaName), &meta)
	if systemInstaller(meta.PackageType) {
		return ErrManagedExternally
	}
	if meta.PackageType == "dmg" {
		if meta.BundleSHA256 == "" {
			return ErrHashMismatch
		}
		if err := exchangeBundle(context.Background(), installDir, filepath.Join(backupDir, "TamuMux.app"), meta.BundleSHA256); err != nil {
			return fmt.Errorf("restore TamuMux.app: %w", err)
		}
	}
	if err := copyIfExists(filepath.Join(backupDir, "tamumux.db"), databaseFile); err != nil {
		return fmt.Errorf("restore database: %w", err)
	}
	_ = copyIfExists(filepath.Join(backupDir, "tamumux.db-wal"), databaseFile+"-wal")
	_ = copyIfExists(filepath.Join(backupDir, "tamumux.db-shm"), databaseFile+"-shm")
	if err := copyIfExists(filepath.Join(backupDir, "config.json"), configFile); err != nil {
		return fmt.Errorf("restore config: %w", err)
	}
	binDir := filepath.Join(backupDir, binariesDirName)
	if meta.PackageType == "dmg" {
		return nil
	}
	return filepath.WalkDir(binDir, func(src string, entry os.DirEntry, err error) error {
		if os.IsNotExist(err) && src == binDir {
			return nil
		}
		if err != nil || entry.IsDir() {
			return err
		}
		name, err := filepath.Rel(binDir, src)
		if err != nil || !entry.Type().IsRegular() || !filepath.IsLocal(name) {
			return fmt.Errorf("invalid backup file %s", src)
		}
		if metaErr == nil && len(meta.BinarySHA256) > 0 {
			if err := verifyFileSHA256(src, meta.BinarySHA256[name]); err != nil {
				return fmt.Errorf("backup binary %s: %w", name, err)
			}
		}
		if err := replaceFile(src, filepath.Join(installDir, name)); err != nil {
			return fmt.Errorf("restore binary %s: %w", name, err)
		}
		return nil
	})
}

// DatabaseHasNewerRecords reports whether the live SQLite database (including WAL)
// differs from a backup snapshot.
func DatabaseHasNewerRecords(currentDB, backupDB string) (bool, error) {
	return databaseHasNewerRecords(currentDB, backupDB)
}

func databaseHasNewerRecords(currentDB, backupDB string) (bool, error) {
	cur, curErr := sqliteBundleState(currentDB)
	bak, bakErr := sqliteBundleState(backupDB)
	if curErr != nil && os.IsNotExist(curErr) {
		return false, nil
	}
	if bakErr != nil && os.IsNotExist(bakErr) {
		// No backup DB means restoring would not rewind records we can compare.
		return false, nil
	}
	if curErr != nil {
		return false, curErr
	}
	if bakErr != nil {
		return false, bakErr
	}
	if cur.sum != bak.sum || cur.size != bak.size || cur.walPresent != bak.walPresent {
		return true, nil
	}
	return cur.mtime.After(bak.mtime.Add(2 * time.Second)), nil
}

type sqliteBundle struct {
	sum        string
	size       int64
	mtime      time.Time
	walPresent bool
}

func sqliteBundleState(dbPath string) (sqliteBundle, error) {
	dbSum, dbSize, err := fileSHA256(dbPath)
	if err != nil {
		return sqliteBundle{}, err
	}
	info, err := os.Stat(dbPath)
	if err != nil {
		return sqliteBundle{}, err
	}
	h := sha256.New()
	_, _ = h.Write([]byte(dbSum))
	state := sqliteBundle{
		size:  dbSize,
		mtime: info.ModTime(),
	}
	walPath := dbPath + "-wal"
	walSum, walSize, walErr := fileSHA256(walPath)
	if walErr == nil {
		state.walPresent = true
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(walSum))
		state.size += walSize
		if walInfo, statErr := os.Stat(walPath); statErr == nil && walInfo.ModTime().After(state.mtime) {
			state.mtime = walInfo.ModTime()
		}
	} else if !os.IsNotExist(walErr) {
		return sqliteBundle{}, walErr
	}
	state.sum = hex.EncodeToString(h.Sum(nil))
	return state, nil
}
