package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/jeelo-byte/tamumux/internal/config"
)

var ErrNotFound = errors.New("secret not found in vault")

// Store is the secret storage contract. Upstream keys and the local bearer secret
// live exclusively here — never in SQLite, config.json, logs, or diagnostics.
type Store interface {
	BackendName() string
	Set(ref string, secret string) error
	Get(ref string) (string, error)
	Delete(ref string) error
	Has(ref string) bool
}

// GenerateLocalBearerKey creates a high-entropy persistent local bearer secret.
func GenerateLocalBearerKey() (string, error) {
	buf := make([]byte, 24)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", fmt.Errorf("generate local key: %w", err)
	}
	return "tmx_local_" + hex.EncodeToString(buf), nil
}

// Open selects the best OS vault backend for the current platform and profile.
// Setting TAMUMUX_VAULT=file forces the encrypted local vault (useful for isolated tests/CI/headless).
// Setting TAMUMUX_VAULT=memory is only for tests via NewMemoryVault.
func Open(paths config.Paths) (Store, error) {
	if err := paths.EnsureDirs(); err != nil {
		return nil, err
	}
	namespace := profileNamespace(paths)
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("TAMUMUX_VAULT")))
	if mode == "file" {
		return NewEncryptedFileVault(paths.VaultFallback)
	}
	return openPlatformVault(paths, namespace)
}

func profileNamespace(paths config.Paths) string {
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(paths.RootDir))))
	return "TamuMux/" + hex.EncodeToString(sum[:8])
}

// MemoryVault is an in-memory vault for deterministic unit tests.
type MemoryVault struct {
	mu      sync.RWMutex
	secrets map[string]string
}

func NewMemoryVault() *MemoryVault {
	return &MemoryVault{secrets: make(map[string]string)}
}

func (m *MemoryVault) BackendName() string { return "memory" }

func (m *MemoryVault) Set(ref, secret string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.secrets[ref] = secret
	return nil
}

func (m *MemoryVault) Get(ref string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.secrets[ref]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (m *MemoryVault) Delete(ref string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.secrets, ref)
	return nil
}

func (m *MemoryVault) Has(ref string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.secrets[ref]
	return ok
}

// EncryptedFileVault provides an authenticated AES-256-GCM local vault with 0600 key material
// for headless Linux, WSL, containers, and isolated test profiles.
type EncryptedFileVault struct {
	mu       sync.Mutex
	filePath string
	keyPath  string
}

type encryptedVaultEnvelope struct {
	Version int    `json:"version"`
	Nonce   string `json:"nonce"`
	Data    string `json:"data"`
}

func NewEncryptedFileVault(filePath string) (*EncryptedFileVault, error) {
	dir := filepath.Dir(filePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create vault dir: %w", err)
	}
	v := &EncryptedFileVault{
		filePath: filePath,
		keyPath:  filePath + ".key",
	}
	if _, err := v.loadOrCreateMasterKey(); err != nil {
		return nil, err
	}
	return v, nil
}

func (v *EncryptedFileVault) BackendName() string {
	return "encrypted-file"
}

func (v *EncryptedFileVault) loadOrCreateMasterKey() ([]byte, error) {
	raw, err := os.ReadFile(v.keyPath)
	if err == nil {
		if len(raw) != 32 {
			return nil, fmt.Errorf("vault master key %s has invalid length %d (expected 32); refusing to overwrite damaged key", v.keyPath, len(raw))
		}
		return raw, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read vault key: %w", err)
	}
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, fmt.Errorf("generate vault key: %w", err)
	}
	if err := os.WriteFile(v.keyPath, key, 0o600); err != nil {
		return nil, fmt.Errorf("write vault key: %w", err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(v.keyPath, 0o600)
	}
	return key, nil
}

func (v *EncryptedFileVault) readAllLocked() (map[string]string, error) {
	data, err := os.ReadFile(v.filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]string{}, nil
		}
		return nil, fmt.Errorf("read encrypted vault: %w", err)
	}
	var env encryptedVaultEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("parse vault envelope: %w", err)
	}
	key, err := v.loadOrCreateMasterKey()
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil {
		return nil, fmt.Errorf("decode vault nonce: %w", err)
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, fmt.Errorf("invalid vault nonce length %d (expected %d)", len(nonce), gcm.NonceSize())
	}
	ct, err := base64.StdEncoding.DecodeString(env.Data)
	if err != nil {
		return nil, fmt.Errorf("decode vault ciphertext: %w", err)
	}
	plain, err := gcm.Open(nil, nonce, ct, []byte("tamumux-vault-v1"))
	if err != nil {
		return nil, fmt.Errorf("decrypt vault: %w", err)
	}
	out := map[string]string{}
	if err := json.Unmarshal(plain, &out); err != nil {
		return nil, fmt.Errorf("unmarshal vault entries: %w", err)
	}
	return out, nil
}

func (v *EncryptedFileVault) writeAllLocked(entries map[string]string) error {
	key, err := v.loadOrCreateMasterKey()
	if err != nil {
		return err
	}
	plain, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	ct := gcm.Seal(nil, nonce, plain, []byte("tamumux-vault-v1"))
	env := encryptedVaultEnvelope{
		Version: 1,
		Nonce:   base64.StdEncoding.EncodeToString(nonce),
		Data:    base64.StdEncoding.EncodeToString(ct),
	}
	encoded, err := json.Marshal(env)
	if err != nil {
		return err
	}
	tmp := v.filePath + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(tmp, 0o600)
	}
	return os.Rename(tmp, v.filePath)
}

func (v *EncryptedFileVault) Set(ref, secret string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	entries, err := v.readAllLocked()
	if err != nil {
		return err
	}
	entries[ref] = secret
	return v.writeAllLocked(entries)
}

func (v *EncryptedFileVault) Get(ref string) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	entries, err := v.readAllLocked()
	if err != nil {
		return "", err
	}
	val, ok := entries[ref]
	if !ok {
		return "", ErrNotFound
	}
	return val, nil
}

func (v *EncryptedFileVault) Delete(ref string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	entries, err := v.readAllLocked()
	if err != nil {
		return err
	}
	delete(entries, ref)
	return v.writeAllLocked(entries)
}

func (v *EncryptedFileVault) Has(ref string) bool {
	_, err := v.Get(ref)
	return err == nil
}
