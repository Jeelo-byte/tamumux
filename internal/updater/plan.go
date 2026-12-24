package updater

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

const (
	updatePlanName   = "update-plan.json"
	rollbackPlanName = "rollback-plan.json"
	backupMetaName   = "backup-meta.json"
	lastCheckName    = "last_check.json"
	stagingDirName   = "staging"
	binariesDirName  = "binaries"
	defaultHealthSec = 30
	defaultWaitSec   = 60
)

// BinarySwap describes one staged file replacement.
type BinarySwap struct {
	Name         string `json:"name"`
	Staged       string `json:"staged"`
	Dest         string `json:"dest"`
	Backup       string `json:"backup"`
	StagedSHA256 string `json:"staged_sha256"`
	BackupSHA256 string `json:"backup_sha256,omitempty"`
}

// UpdatePlan is written before invoking tamumux-updater.
type UpdatePlan struct {
	SystemdUnit          string       `json:"systemd_unit,omitempty"`
	PackageType          string       `json:"package_type,omitempty"`
	Payload              string       `json:"payload,omitempty"`
	PayloadSHA256        string       `json:"payload_sha256,omitempty"`
	DesktopPID           int          `json:"desktop_pid,omitempty"`
	DesktopCmd           []string     `json:"desktop_cmd,omitempty"`
	FailureFile          string       `json:"failure_file,omitempty"`
	Version              string       `json:"version"`
	OldVersion           string       `json:"old_version"`
	InstallDir           string       `json:"install_dir"`
	StagingDir           string       `json:"staging_dir"`
	BackupDir            string       `json:"backup_dir"`
	ParentPID            int          `json:"parent_pid"`
	Binaries             []BinarySwap `json:"binaries"`
	RestartCmd           []string     `json:"restart_cmd,omitempty"`
	HealthCheckCmd       []string     `json:"health_check_cmd"`
	DatabaseFile         string       `json:"database_file"`
	ConfigFile           string       `json:"config_file"`
	HealthTimeoutSec     int          `json:"health_timeout_sec"`
	WaitParentTimeoutSec int          `json:"wait_parent_timeout_sec"`
	RollbackOnFailure    bool         `json:"rollback_on_failure"`
	ConfirmDataLoss      bool         `json:"confirm_data_loss,omitempty"`
}

// BackupMeta records snapshot provenance for rollback safeguards.
type BackupMeta struct {
	PackageType    string            `json:"package_type,omitempty"`
	BundleSHA256   string            `json:"bundle_sha256,omitempty"`
	OldVersion     string            `json:"old_version"`
	NewVersion     string            `json:"new_version,omitempty"`
	CreatedAt      string            `json:"created_at"`
	DatabaseSHA256 string            `json:"database_sha256,omitempty"`
	ConfigSHA256   string            `json:"config_sha256,omitempty"`
	DatabaseFile   string            `json:"database_file,omitempty"`
	ConfigFile     string            `json:"config_file,omitempty"`
	InstallDir     string            `json:"install_dir,omitempty"`
	BinarySHA256   map[string]string `json:"binary_sha256,omitempty"`
}

func writeJSONFile(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func readJSONFile(path string, v any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

// LoadPlan reads an update-plan.json file.
func LoadPlan(path string) (UpdatePlan, error) {
	var p UpdatePlan
	if err := readJSONFile(path, &p); err != nil {
		return UpdatePlan{}, fmt.Errorf("read update plan: %w", err)
	}
	if p.HealthTimeoutSec <= 0 {
		p.HealthTimeoutSec = defaultHealthSec
	}
	if p.WaitParentTimeoutSec <= 0 {
		p.WaitParentTimeoutSec = defaultWaitSec
	}
	return p, nil
}
