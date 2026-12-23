package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/updater"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tamumux-updater", flag.ContinueOnError)
	fs.SetOutput(stderr)

	applyPlan := fs.String("apply-plan", "", "path to update-plan.json")
	rollbackPlan := fs.String("rollback-plan", "", "path to rollback-plan.json")
	rollbackDir := fs.String("rollback", "", "backup directory to restore")
	healthCheck := fs.Bool("health-check", false, "GET a daemon health URL and exit 0 on success")
	healthURL := fs.String("health-url", "", "URL for --health-check")
	signManifest := fs.String("sign-manifest", "", "path to unsigned release manifest JSON")
	keyFile := fs.String("key-file", "", "path to a 0600 file containing the Ed25519 private key hex")
	outPath := fs.String("out", "", "output path for signed manifest")
	outKey := fs.String("out-key", "", "path to write a generated private key (mode 0600)")
	stdoutKey := fs.Bool("stdout", false, "print generated keypair JSON to stdout (insecure; explicit opt-in)")
	keygen := fs.Bool("keygen", false, "generate a new Ed25519 keypair (release CI / local tests only)")
	installDir := fs.String("install-dir", "", "installation directory for --rollback")
	database := fs.String("database", "", "live database path for --rollback")
	configPath := fs.String("config", "", "live config path for --rollback")
	confirmDataLoss := fs.Bool("confirm-data-loss", false, "required when rollback would discard newer database records")
	parentPID := fs.Int("parent-pid", 0, "optional parent PID override")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	switch {
	case *keygen:
		if err := runKeygen(*outKey, *stdoutKey, stdout); err != nil {
			fmt.Fprintf(stderr, "keygen: %v\n", err)
			return 1
		}
		return 0
	case *signManifest != "":
		if err := runSign(*signManifest, *keyFile, *outPath, stdout); err != nil {
			fmt.Fprintf(stderr, "sign-manifest: %v\n", err)
			return 1
		}
		return 0
	case *applyPlan != "":
		plan, err := updater.LoadPlan(*applyPlan)
		if err != nil {
			fmt.Fprintf(stderr, "apply-plan: %v\n", err)
			return 1
		}
		if *parentPID > 0 {
			plan.ParentPID = *parentPID
		}
		if err := updater.ApplyPlan(context.Background(), plan); err != nil {
			fmt.Fprintf(stderr, "apply-plan: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "update applied")
		return 0
	case *rollbackPlan != "":
		plan, err := updater.LoadPlan(*rollbackPlan)
		if err != nil {
			fmt.Fprintf(stderr, "rollback-plan: %v\n", err)
			return 1
		}
		if *parentPID > 0 {
			plan.ParentPID = *parentPID
		}
		if *confirmDataLoss {
			plan.ConfirmDataLoss = true
		}
		if err := updater.ExecuteRollback(context.Background(), plan); err != nil {
			fmt.Fprintf(stderr, "rollback-plan: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "rollback complete")
		return 0
	case *rollbackDir != "":
		if err := runRollback(*rollbackDir, *installDir, *database, *configPath, *confirmDataLoss, *parentPID); err != nil {
			fmt.Fprintf(stderr, "rollback: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "rollback complete")
		return 0
	case *healthCheck:
		if err := runHealthCheck(*healthURL); err != nil {
			fmt.Fprintf(stderr, "health-check: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "health ok")
		return 0
	default:
		fmt.Fprintln(stderr, "usage: tamumux-updater --apply-plan <path> | --rollback-plan <path> | --rollback <backupDir> | --health-check --health-url <url> | --sign-manifest <path> | --keygen")
		return 2
	}
}

func runKeygen(outKey string, toStdout bool, stdout io.Writer) error {
	if !toStdout && strings.TrimSpace(outKey) == "" {
		return fmt.Errorf("refusing to print a private key; pass --out-key <path> or --stdout")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	doc := map[string]string{
		"public_key_hex":  hex.EncodeToString(pub),
		"private_key_hex": hex.EncodeToString(priv),
		"warning":         "Keep the private key offline. Never commit it. Never ship test keys in release builds.",
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if toStdout {
		_, err = stdout.Write(raw)
		return err
	}
	if err := os.WriteFile(outKey, raw, 0o600); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "wrote keypair to %s\npublic_key_hex %s\n", outKey, hex.EncodeToString(pub))
	return nil
}

func runSign(manifestPath, keyFile, outPath string, stdout io.Writer) error {
	privHex, err := loadPrivateKeyHex(keyFile)
	if err != nil {
		return err
	}
	priv, err := updater.ParsePrivateKeyHex(privHex)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	m, err := updater.DecodeManifest(raw)
	if err != nil {
		return err
	}
	if err := updater.SignManifest(&m, priv); err != nil {
		return err
	}
	encoded, err := updater.EncodeManifest(m)
	if err != nil {
		return err
	}
	if outPath == "" {
		outPath = manifestPath
	}
	if err := os.WriteFile(outPath, encoded, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "signed %s\n", outPath)
	return nil
}

func loadPrivateKeyHex(keyFile string) (string, error) {
	if strings.TrimSpace(keyFile) != "" {
		return readKeyFile(keyFile)
	}
	privHex := strings.TrimSpace(os.Getenv("TAMUMUX_RELEASE_ED25519_PRIVATE_KEY"))
	if privHex == "" {
		return "", fmt.Errorf("missing private key: set TAMUMUX_RELEASE_ED25519_PRIVATE_KEY or pass --key-file")
	}
	return privHex, nil
}

func readKeyFile(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if runtime.GOOS != "windows" {
		if info.Mode().Perm()&0o077 != 0 {
			return "", fmt.Errorf("key file %s must be mode 0600 (got %04o)", path, info.Mode().Perm())
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return "", fmt.Errorf("key file %s is empty", path)
	}
	if strings.HasPrefix(trimmed, "{") {
		var doc map[string]string
		if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
			return "", fmt.Errorf("parse key file: %w", err)
		}
		priv := strings.TrimSpace(doc["private_key_hex"])
		if priv == "" {
			return "", fmt.Errorf("key file %s missing private_key_hex", path)
		}
		return priv, nil
	}
	return trimmed, nil
}

func runHealthCheck(rawURL string) error {
	if strings.TrimSpace(rawURL) == "" {
		return fmt.Errorf("health-url is required")
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(rawURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health-check returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func runRollback(backupDir, installDir, database, configPath string, confirmDataLoss bool, parentPID int) error {
	metaPath := filepath.Join(backupDir, "backup-meta.json")
	var meta updater.BackupMeta
	if raw, err := os.ReadFile(metaPath); err == nil {
		_ = json.Unmarshal(raw, &meta)
	}
	if installDir == "" {
		installDir = meta.InstallDir
	}
	if database == "" {
		database = meta.DatabaseFile
	}
	if configPath == "" {
		configPath = meta.ConfigFile
	}
	if installDir == "" {
		return fmt.Errorf("install directory is required")
	}
	if database != "" {
		newer, err := updater.DatabaseHasNewerRecords(database, filepath.Join(backupDir, "tamumux.db"))
		if err != nil {
			return err
		}
		if newer && !confirmDataLoss {
			return updater.ErrDataLossUnconfirmed
		}
	}
	plan := updater.UpdatePlan{
		BackupDir:            backupDir,
		InstallDir:           installDir,
		DatabaseFile:         database,
		ConfigFile:           configPath,
		ParentPID:            parentPID,
		WaitParentTimeoutSec: 60,
		// Direct --rollback already enforced the data-loss check above.
		ConfirmDataLoss: true,
	}
	return updater.RollbackPlan(plan)
}
