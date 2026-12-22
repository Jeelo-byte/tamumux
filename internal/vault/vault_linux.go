//go:build !windows && !darwin

package vault

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/jeelo-byte/tamumux/internal/config"
)

type linuxSecretServiceVault struct {
	namespace string
}

func openPlatformVault(paths config.Paths, namespace string) (Store, error) {
	// Use Linux Secret Service (secret-tool over stdin) when D-Bus session is active;
	// otherwise seamlessly fall back to encrypted-file vault for headless Linux / WSL.
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
		if _, err := exec.LookPath("secret-tool"); err == nil {
			probe := exec.Command("secret-tool", "lookup", "service", namespace, "account", "__probe__")
			// Exit 0 or 1 means secret-tool talked to Secret Service; other errors mean headless/no daemon.
			if err := probe.Run(); err == nil {
				return &linuxSecretServiceVault{namespace: namespace}, nil
			} else if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
				return &linuxSecretServiceVault{namespace: namespace}, nil
			}
		}
	}
	return NewEncryptedFileVault(paths.VaultFallback)
}

func (l *linuxSecretServiceVault) BackendName() string {
	return "linux-secret-service"
}

func (l *linuxSecretServiceVault) Set(ref, secret string) error {
	cmd := exec.Command("secret-tool", "store", "--label", "TamuMux "+ref, "service", l.namespace, "account", ref)
	cmd.Stdin = strings.NewReader(secret)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("linux secret-tool store failed: %w", err)
	}
	return nil
}

func (l *linuxSecretServiceVault) Get(ref string) (string, error) {
	cmd := exec.Command("secret-tool", "lookup", "service", l.namespace, "account", ref)
	out, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("linux secret-tool lookup failed: %w", err)
	}
	return strings.TrimRight(string(out), "\r\n"), nil
}

func (l *linuxSecretServiceVault) Delete(ref string) error {
	cmd := exec.Command("secret-tool", "clear", "service", l.namespace, "account", ref)
	_ = cmd.Run()
	return nil
}

func (l *linuxSecretServiceVault) Has(ref string) bool {
	_, err := l.Get(ref)
	return err == nil
}
