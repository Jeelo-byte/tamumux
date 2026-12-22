//go:build windows

package vault

import (
	"fmt"
	"syscall"
	"unsafe"

	"github.com/jeelo-byte/tamumux/internal/config"
)

const (
	credTypeGeneric         = 1
	credPersistLocalMachine = 2
	errorNotFound           = 1168
)

var (
	advapi32       = syscall.NewLazyDLL("advapi32.dll")
	procCredReadW  = advapi32.NewProc("CredReadW")
	procCredWriteW = advapi32.NewProc("CredWriteW")
	procCredDelete = advapi32.NewProc("CredDeleteW")
	procCredFree   = advapi32.NewProc("CredFree")
)

type winCredential struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        syscall.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

type windowsCredVault struct {
	namespace string
}

func openPlatformVault(paths config.Paths, namespace string) (Store, error) {
	return &windowsCredVault{namespace: namespace}, nil
}

func (w *windowsCredVault) BackendName() string {
	return "windows-credential-manager"
}

func (w *windowsCredVault) target(ref string) string {
	return w.namespace + "/" + ref
}

func (w *windowsCredVault) Set(ref, secret string) error {
	targetPtr, err := syscall.UTF16PtrFromString(w.target(ref))
	if err != nil {
		return err
	}
	userPtr, err := syscall.UTF16PtrFromString("tamumux")
	if err != nil {
		return err
	}
	blob := []byte(secret)
	var blobPtr *byte
	if len(blob) > 0 {
		blobPtr = &blob[0]
	}
	cred := winCredential{
		Type:               credTypeGeneric,
		TargetName:         targetPtr,
		CredentialBlobSize: uint32(len(blob)),
		CredentialBlob:     blobPtr,
		Persist:            credPersistLocalMachine,
		UserName:           userPtr,
	}
	r1, _, callErr := procCredWriteW.Call(uintptr(unsafe.Pointer(&cred)), 0)
	if r1 == 0 {
		return fmt.Errorf("windows CredWriteW failed: %w", callErr)
	}
	return nil
}

func (w *windowsCredVault) Get(ref string) (string, error) {
	targetPtr, err := syscall.UTF16PtrFromString(w.target(ref))
	if err != nil {
		return "", err
	}
	var credPtr *winCredential
	r1, _, callErr := procCredReadW.Call(
		uintptr(unsafe.Pointer(targetPtr)),
		uintptr(credTypeGeneric),
		0,
		uintptr(unsafe.Pointer(&credPtr)),
	)
	if r1 == 0 {
		if errno, ok := callErr.(syscall.Errno); ok && errno == errorNotFound {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("windows CredReadW failed: %w", callErr)
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(credPtr)))
	if credPtr.CredentialBlobSize == 0 || credPtr.CredentialBlob == nil {
		return "", nil
	}
	blob := unsafe.Slice(credPtr.CredentialBlob, credPtr.CredentialBlobSize)
	return string(blob), nil
}

func (w *windowsCredVault) Delete(ref string) error {
	targetPtr, err := syscall.UTF16PtrFromString(w.target(ref))
	if err != nil {
		return err
	}
	r1, _, callErr := procCredDelete.Call(
		uintptr(unsafe.Pointer(targetPtr)),
		uintptr(credTypeGeneric),
		0,
	)
	if r1 == 0 {
		if errno, ok := callErr.(syscall.Errno); ok && errno == errorNotFound {
			return nil
		}
		return fmt.Errorf("windows CredDeleteW failed: %w", callErr)
	}
	return nil
}

func (w *windowsCredVault) Has(ref string) bool {
	_, err := w.Get(ref)
	return err == nil
}
