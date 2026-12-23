//go:build windows

package integrations

import (
	"context"
	"testing"
)

func TestOpenCodeCommandUsesCreateNoWindow(t *testing.T) {
	const detachedProcess = 0x00000008
	ctx := context.Background()

	cases := []struct {
		name string
		bin  string
	}{
		{name: "cmd wrapper", bin: `C:\Users\Alice\AppData\Roaming\npm\opencode.cmd`},
		{name: "bat wrapper", bin: `C:\Users\Alice\bin\opencode.bat`},
		{name: "exe binary", bin: `C:\Users\Alice\.opencode\bin\opencode.exe`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := openCodeCommand(ctx, tc.bin, "--version")
			if cmd.SysProcAttr == nil {
				t.Fatalf("expected SysProcAttr to be set for %s", tc.bin)
			}
			if !cmd.SysProcAttr.HideWindow {
				t.Fatalf("expected HideWindow=true for %s", tc.bin)
			}
			if cmd.SysProcAttr.CreationFlags&createNoWindow == 0 {
				t.Fatalf("expected CREATE_NO_WINDOW (0x%x) in CreationFlags=0x%x", createNoWindow, cmd.SysProcAttr.CreationFlags)
			}
			if cmd.SysProcAttr.CreationFlags&detachedProcess != 0 {
				t.Fatalf("DETACHED_PROCESS must not be combined with CREATE_NO_WINDOW (CreationFlags=0x%x)", cmd.SysProcAttr.CreationFlags)
			}
		})
	}
}
