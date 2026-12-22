//go:build !windows

package ipc

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func verifyOwnerOnlyDir(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fmt.Errorf("control socket directory %s must be a real directory, not a symlink", dir)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		if int(st.Uid) != os.Geteuid() {
			return fmt.Errorf("control socket directory %s owned by uid %d, expected %d", dir, st.Uid, os.Geteuid())
		}
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("control socket directory %s has overly broad permissions %o", dir, fi.Mode().Perm())
	}
	return nil
}

// ListenControl creates a permission-restricted Unix domain socket (0700 dir, 0600 socket).
func ListenControl(socketPath string) (net.Listener, error) {
	dir := filepath.Dir(socketPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create control socket dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("chmod control socket dir: %w", err)
	}
	if err := verifyOwnerOnlyDir(dir); err != nil {
		return nil, err
	}
	// Remove stale socket file if present (caller already holds InstanceLock).
	_ = os.Remove(socketPath)
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("listen control unix socket %s: %w", socketPath, err)
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("chmod control socket: %w", err)
	}
	return ln, nil
}

// DialControl verifies directory/socket ownership & permissions before connecting to prevent local spoofing.
func DialControl(ctx context.Context, socketPath string) (net.Conn, error) {
	if err := verifyOwnerOnlyDir(filepath.Dir(socketPath)); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(socketPath)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || fi.Mode()&os.ModeSocket == 0 {
		return nil, fmt.Errorf("control endpoint %s is not a real unix socket", socketPath)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		if int(st.Uid) != os.Geteuid() {
			return nil, fmt.Errorf("control socket %s owned by uid %d, expected %d", socketPath, st.Uid, os.Geteuid())
		}
	}
	d := net.Dialer{Timeout: 3 * time.Second}
	return d.DialContext(ctx, "unix", socketPath)
}
