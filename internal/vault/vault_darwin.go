//go:build darwin

package vault

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"os/exec"
	"strings"

	"github.com/jeelo-byte/tamumux/internal/config"
)

type darwinKeychainVault struct {
	service string
}

func openPlatformVault(paths config.Paths, namespace string) (Store, error) {
	// Verify Keychain CLI is available and login keychain is accessible; otherwise fall back safely.
	if _, err := exec.LookPath("security"); err == nil {
		cmd := exec.Command("security", "default-keychain")
		if err := cmd.Run(); err == nil {
			return &darwinKeychainVault{service: namespace}, nil
		}
	}
	return NewEncryptedFileVault(paths.VaultFallback)
}

func (d *darwinKeychainVault) BackendName() string {
	return "macos-keychain"
}

// Set writes the secret using `security -i` over stdin so the secret NEVER appears in process argv.
func (d *darwinKeychainVault) Set(ref, secret string) error {
	hexSecret := hex.EncodeToString([]byte(secret))
	script := fmt.Sprintf("add-generic-password -U -s %q -a %q -X %s\n", d.service, ref, hexSecret)
	cmd := exec.Command("security", "-i")
	cmd.Stdin = strings.NewReader(script)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("macos keychain write failed: %w", err)
	}
	return nil
}

func (d *darwinKeychainVault) Get(ref string) (string, error) {
	cmd := exec.Command("security", "find-generic-password", "-s", d.service, "-a", ref, "-w")
	out, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 44 {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("macos keychain read failed: %w", err)
	}
	return strings.TrimRight(string(out), "\r\n"), nil
}

func (d *darwinKeychainVault) Delete(ref string) error {
	cmd := exec.Command("security", "delete-generic-password", "-s", d.service, "-a", ref)
	_ = cmd.Run()
	return nil
}

func (d *darwinKeychainVault) Has(ref string) bool {
	_, err := d.Get(ref)
	return err == nil
}
