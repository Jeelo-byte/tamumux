//go:build windows

package integrations

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/jeelo-byte/tamumux/internal/ipc"
	"golang.org/x/sys/windows"
)

func TestSyncedConfigHasProtectedUserOnlyDACL(t *testing.T) {
	m, root := integrationFixture(t)
	path := filepath.Join(root, "settings.json")
	writeFixture(t, path, "{}\n")
	req := ipc.IntegrationActionRequest{ConfigPath: path}
	if _, err := m.InstallWithLocalKey(context.Background(), "claude-code", req, firstLocalKey); err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("configuration DACL can inherit other grants: %v", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil || dacl.AceCount != 1 {
		t.Fatalf("expected a single user grant on the credential file: %v", err)
	}
}
