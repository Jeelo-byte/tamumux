//go:build windows

package integrations

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func updateUserEnv(name string, update func(*string) (*string, error)) (bool, error) {
	const path = "Environment"
	const access = registry.QUERY_VALUE | registry.SET_VALUE
	key, err := registry.OpenKey(registry.CURRENT_USER, path, access)
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return false, err
	}
	var current *string
	if err == nil {
		defer key.Close()
		value, _, err := key.GetStringValue(name)
		switch {
		case err == nil:
			current = &value
		case !errors.Is(err, registry.ErrNotExist):
			return false, err
		}
	}
	next, err := update(current)
	if err != nil || sameValue(current, next) {
		return false, err
	}
	if key == 0 {
		key, _, err = registry.CreateKey(registry.CURRENT_USER, path, access)
		if err != nil {
			return false, err
		}
		defer key.Close()
	}
	if next == nil {
		err = key.DeleteValue(name)
		if errors.Is(err, registry.ErrNotExist) {
			err = nil
		}
	} else {
		err = key.SetStringValue(name, *next)
	}
	if err != nil {
		return false, err
	}
	broadcastEnvironmentChange()
	return true, nil
}

var sendMessageTimeoutW = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")

func broadcastEnvironmentChange() {
	const (
		hwndBroadcast   = 0xffff
		wmSettingChange = 0x001a
		smtoAbortIfHung = 0x0002
	)
	environment, _ := windows.UTF16PtrFromString("Environment")
	sendMessageTimeoutW.Call(hwndBroadcast, wmSettingChange, 0, uintptr(unsafe.Pointer(environment)), smtoAbortIfHung, 250, 0)
}

func protectLocalKeyFile(path string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}
