package vault

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEncryptedFileVaultRoundTripAndEncryption(t *testing.T) {
	tmp := t.TempDir()
	vPath := filepath.Join(tmp, "vault.enc")
	v, err := NewEncryptedFileVault(vPath)
	if err != nil {
		t.Fatalf("NewEncryptedFileVault failed: %v", err)
	}
	canary := "sk-tamu-canary-secret-99887766"
	if err := v.Set("cred_1", canary); err != nil {
		t.Fatalf("Set failed: %v", err)
	}
	if !v.Has("cred_1") {
		t.Fatalf("expected Has(cred_1) == true")
	}
	got, err := v.Get("cred_1")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if got != canary {
		t.Fatalf("expected %q, got %q", canary, got)
	}
	// Verify ciphertext file does not contain plaintext canary.
	raw, err := os.ReadFile(vPath)
	if err != nil {
		t.Fatalf("read vault file: %v", err)
	}
	if strings.Contains(string(raw), canary) {
		t.Fatalf("plaintext secret leaked into encrypted vault file!")
	}
	if err := v.Delete("cred_1"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if v.Has("cred_1") {
		t.Fatalf("expected Has(cred_1) == false after delete")
	}
}

func TestGenerateLocalBearerKey(t *testing.T) {
	k1, err := GenerateLocalBearerKey()
	if err != nil {
		t.Fatalf("GenerateLocalBearerKey failed: %v", err)
	}
	k2, err := GenerateLocalBearerKey()
	if err != nil {
		t.Fatalf("GenerateLocalBearerKey failed: %v", err)
	}
	if !strings.HasPrefix(k1, "tmx_local_") || len(k1) < 50 {
		t.Fatalf("unexpected local key format: %s", k1)
	}
	if k1 == k2 {
		t.Fatalf("keys must be high-entropy and unique")
	}
}
