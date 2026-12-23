//go:build windows

package ipc

import (
	"os/exec"
	"testing"
)

func TestDetachProcessUsesCreateNoWindowWithoutDetachedProcess(t *testing.T) {
	const (
		detachedProcess       = 0x00000008
		createNewProcessGroup = 0x00000200
		createNoWindow        = 0x08000000
	)
	cmd := exec.Command("tamumuxd.exe")
	detachProcess(cmd)
	if cmd.SysProcAttr == nil {
		t.Fatal("expected SysProcAttr to be set")
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Fatal("expected HideWindow=true")
	}
	if cmd.SysProcAttr.CreationFlags&createNoWindow == 0 {
		t.Fatalf("expected CREATE_NO_WINDOW in CreationFlags=0x%x", cmd.SysProcAttr.CreationFlags)
	}
	if cmd.SysProcAttr.CreationFlags&createNewProcessGroup == 0 {
		t.Fatalf("expected CREATE_NEW_PROCESS_GROUP in CreationFlags=0x%x", cmd.SysProcAttr.CreationFlags)
	}
	if cmd.SysProcAttr.CreationFlags&detachedProcess != 0 {
		t.Fatalf("DETACHED_PROCESS causes Windows to ignore CREATE_NO_WINDOW (CreationFlags=0x%x)", cmd.SysProcAttr.CreationFlags)
	}
}
