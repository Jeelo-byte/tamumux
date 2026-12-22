//go:build !windows

package ipc

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

var ErrAlreadyRunning = errors.New("tamumuxd is already running for this profile")

type InstanceLock struct {
	file *os.File
	path string
}

type lockMeta struct {
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"started_at"`
}

// AcquireInstanceLock acquires an exclusive non-blocking flock for single-instance enforcement.
func AcquireInstanceLock(lockPath string) (*InstanceLock, error) {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, ErrAlreadyRunning
	}
	_ = f.Truncate(0)
	_, _ = f.Seek(0, 0)
	_ = json.NewEncoder(f).Encode(lockMeta{PID: os.Getpid(), StartedAt: time.Now().UTC()})
	_ = f.Sync()
	return &InstanceLock{file: f, path: lockPath}, nil
}

func (l *InstanceLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	err := l.file.Close()
	l.file = nil
	return err
}
