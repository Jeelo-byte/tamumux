package integrations

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jeelo-byte/tamumux/internal/ipc"
)

type userEnvOwnership struct {
	Settings map[string]managedValue
	Clients  map[string]bool
}

func (m *Manager) syncClientEnv(id, clientState, localKey, origin string, remove bool) (synced, changed bool, err error) {
	if m.isolatedProfile() || m.userEnv == nil || (localKey == "" && !remove) {
		return false, false, nil
	}
	name := LocalKeyEnv
	switch id {
	case "zed":
		name = zedKeyEnv
	case "opencode", "codex":
	default:
		return false, false, nil
	}
	changed, err = m.syncUserEnv(name, clientState, localKey, remove)
	if err != nil {
		return false, changed, err
	}
	if id == "opencode" {
		originChanged, err := m.syncUserEnv(openCodeOriginEnv, clientState, origin, remove)
		if err != nil {
			return false, changed || originChanged, err
		}
		changed = changed || originChanged
	}
	return !remove, changed, nil
}

func (m *Manager) syncUserEnv(name, clientState, value string, remove bool) (changed bool, err error) {
	// OpenCode and Codex can share the Windows variable. Serialize updates and
	// keep it until the last configured client disconnects.
	path := filepath.Join(filepath.Dir(clientState), "windows-"+name+".json")
	lock, err := ipc.AcquireInstanceLock(path + ".lock")
	if err != nil {
		return false, err
	}
	defer lock.Release()
	src, err := readConfigFile(path)
	if err != nil {
		return false, err
	}
	state := userEnvOwnership{
		Settings: make(map[string]managedValue),
		Clients:  make(map[string]bool),
	}
	if src.exists {
		if err := json.Unmarshal([]byte(src.data), &state); err != nil || state.Settings == nil || state.Clients == nil {
			return false, errors.New("invalid user environment ownership")
		}
	}
	client := filepath.Base(clientState)
	if remove && !state.Clients[client] {
		return false, nil
	}
	if remove {
		delete(state.Clients, client)
	} else {
		state.Clients[client] = true
	}
	forget := remove && len(state.Clients) == 0
	changed, err = m.userEnv(name, func(current *string) (*string, error) {
		if forget {
			next, _, _ := planValue(state.Settings, name, current, nil, true)
			return next, nil
		}
		next := current
		if !remove {
			next, _, _ = planValue(state.Settings, name, current, &value, false)
		}
		data := canonical(state) + "\n"
		if data != src.data {
			if err := atomicWrite(path, data, 0o600, true); err != nil {
				return current, err
			}
		}
		return next, nil
	})
	if err == nil && forget {
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = removeErr
		}
	}
	if err != nil {
		return changed, fmt.Errorf("sync Windows user environment variable %s: %w", name, err)
	}
	return changed, nil
}
