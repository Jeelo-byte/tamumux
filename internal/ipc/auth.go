package ipc

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"

	"github.com/jeelo-byte/tamumux/internal/config"
)

const ControlTokenHeader = "X-TamuMux-Control-Token"

// GenerateAndWriteControlToken creates a fresh 256-bit token restricted to the current user (0600).
func GenerateAndWriteControlToken(paths config.Paths) (string, error) {
	if err := paths.EnsureDirs(); err != nil {
		return "", err
	}
	buf := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", fmt.Errorf("generate control token: %w", err)
	}
	token := hex.EncodeToString(buf)
	tmp := paths.ControlTokenFile + ".tmp"
	if err := os.WriteFile(tmp, []byte(token+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("write control token: %w", err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(tmp, 0o600)
	}
	if err := os.Rename(tmp, paths.ControlTokenFile); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("rename control token: %w", err)
	}
	return token, nil
}

// ReadControlToken loads the per-user control token for IPC requests.
func ReadControlToken(paths config.Paths) (string, error) {
	raw, err := os.ReadFile(paths.ControlTokenFile)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(raw)), nil
}

// RequireControlAuth verifies the per-daemon control token on every IPC control request.
func RequireControlAuth(expectedToken string, next http.Handler) http.Handler {
	expectedBytes := []byte(expectedToken)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimSpace(r.Header.Get(ControlTokenHeader))
		if len(got) == 0 || subtle.ConstantTimeCompare([]byte(got), expectedBytes) != 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized control client"}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}
