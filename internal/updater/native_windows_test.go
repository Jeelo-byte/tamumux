package updater

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Use a private, unregistered installation. Never run the production installer
// in tests as it would update the user's shortcuts, registry and login items.
func TestInnoSetupWholeInstallation(t *testing.T) {
	iscc, err := exec.LookPath("ISCC.exe")
	if err != nil {
		iscc = filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Inno Setup 6", "ISCC.exe")
		if _, err := os.Stat(iscc); err != nil {
			t.Skip("Inno Setup not installed")
		}
	}
	root := t.TempDir()
	dest := filepath.Join(root, "test installation")
	if err := os.MkdirAll(dest, 0700); err != nil {
		t.Fatal(err)
	}
	script := `[Setup]
AppName=TamuMux Test Fixture
AppVersion=2.1.0
DefaultDirName={tmp}\TamuMux Test Fixture
PrivilegesRequired=lowest
PrivilegesRequiredOverridesAllowed=dialog
Uninstallable=no
CreateUninstallRegKey=no
UsePreviousAppDir=no
OutputDir=.
OutputBaseFilename=Test Setup
[Files]
`
	for _, name := range defaultBinaryNames() {
		if err := os.WriteFile(filepath.Join(root, name), []byte("updated "+name), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dest, name), []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
		script += fmt.Sprintf("Source: \"%s\"; DestDir: \"{app}\"; Flags: ignoreversion\n", name)
	}
	iss := filepath.Join(root, "fixture.iss")
	if err := os.WriteFile(iss, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(iscc, iss).CombinedOutput(); err != nil {
		t.Fatalf("compile fixture: %v: %s", err, out)
	}
	path := filepath.Join(root, "Test Setup.exe")
	sum, _, err := fileSHA256(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := ApplyPlan(ctx, UpdatePlan{InstallDir: dest, PackageType: "inno", Payload: path, PayloadSHA256: sum}); err != nil {
		t.Fatal(err)
	}
	for _, name := range defaultBinaryNames() {
		assertFileContains(t, filepath.Join(dest, name), "updated "+name)
	}
}
