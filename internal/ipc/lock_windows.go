//go:build windows

package ipc

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"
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

// AcquireInstanceLock acquires an exclusive non-blocking Windows file lock for single-instance enforcement.
func AcquireInstanceLock(lockPath string) (*InstanceLock, error) {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	var ol windows.Overlapped
	err = windows.LockFileEx(
		windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0,
		1,
		0,
		&ol,
	)
	if err != nil {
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
	var ol windows.Overlapped
	_ = windows.UnlockFileEx(windows.Handle(l.file.Fd()), 0, 1, 0, &ol)
	err := l.file.Close()
	l.file = nil
	return err
}
