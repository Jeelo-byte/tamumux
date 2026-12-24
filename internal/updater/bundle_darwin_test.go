package updater

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Exercise the actual Apple tools on the macOS CI runner without requiring
// Developer ID credentials or changing anything under /Applications.
func TestDMGUpgradeAndRollback(t *testing.T) {
	env := newTestEnv(t, "2.0.0")
	bin := buildExitHelper(t)
	run := func(name string, args ...string) {
		t.Helper()
		if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", name, err, out)
		}
	}
	makeApp := func(root, version string) string {
		t.Helper()
		app := filepath.Join(root, "TamuMux.app")
		contents := filepath.Join(app, "Contents")
		for _, name := range []string{"MacOS/TamuMux", "Helpers/tamumuxd", "Helpers/tamumux", "Helpers/tamumux-updater"} {
			if err := copyFile(bin, filepath.Join(contents, name), 0755); err != nil {
				t.Fatal(err)
			}
		}
		plist := "<plist version=\"1.0\"><dict><key>CFBundleExecutable</key><string>TamuMux</string><key>CFBundleIdentifier</key><string>com.tamumux.desktop</string><key>CFBundlePackageType</key><string>APPL</string><key>CFBundleVersion</key><string>" + version + "</string></dict></plist>"
		if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(plist), 0644); err != nil {
			t.Fatal(err)
		}
		run("/usr/bin/codesign", "--force", "--deep", "--sign", "-", app)
		return app
	}
	app := makeApp(env.installDir, "2.0.0")
	source := filepath.Join(env.root, "volume")
	makeApp(source, "2.1.0")
	dmg := filepath.Join(env.root, "Update package.dmg")
	run("/usr/bin/hdiutil", "create", "-volname", "TamuMux Test", "-srcfolder", source, "-format", "UDZO", dmg)
	body, err := os.ReadFile(dmg)
	if err != nil {
		t.Fatal(err)
	}
	env.packageType = "dmg"
	env.publish(t, "2.1.0", body, false)
	env.manifest.Artifacts[0].Filename = filepath.Base(dmg)
	if err := SignManifest(&env.manifest, env.priv); err != nil {
		t.Fatal(err)
	}
	u := env.updater(t)
	u.opts.InstallDir = filepath.Join(app, "Contents", "Helpers")
	u.opts.PackageManager = "dmg"
	u.opts.HelperPath = filepath.Join(u.opts.InstallDir, "tamumux-updater")
	u.opts.ParentPID = os.Getpid()
	u.opts.ApplyInProcess = false
	if err := u.ApplyVersion(context.Background(), "v2.1.0", os.Getpid()); err != nil {
		t.Fatal(err)
	}
	plan, err := LoadPlan(filepath.Join(env.paths.UpdatesDir, stagingDirName, "2.1.0", updatePlanName))
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Binaries) != 0 || len(plan.DesktopCmd) < 2 || plan.DesktopCmd[1] != app {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	// The stub helper has exited. Simulate the daemon and GUI having quit.
	plan.ParentPID, plan.DesktopPID, plan.DesktopCmd = 0, 0, nil
	if err := ApplyPlan(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	info := filepath.Join(app, "Contents", "Info.plist")
	assertFileContains(t, info, "2.1.0")
	if err := RollbackPlan(plan); err != nil {
		t.Fatal(err)
	}
	assertFileContains(t, info, "2.0.0")
	run("/usr/bin/codesign", "--verify", "--deep", "--strict", app)
}
