package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestVerifiedDownloadGuidance(t *testing.T) {
	path := filepath.Join(t.TempDir(), "folder with spaces", "TamuMux.dmg")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("verified"), 0600); err != nil {
		t.Fatal(err)
	}
	for platform, want := range map[string][]string{
		"windows": {"explorer.exe", "/select,", path},
		"darwin":  {"/usr/bin/open", "-R", path},
		"linux":   {"xdg-open", filepath.Dir(path)},
	} {
		if got := revealCommand(platform, path); !reflect.DeepEqual(got, want) {
			t.Errorf("%s command %q", platform, got)
		}
	}
	err := guidedFailure("dmg", path, sha256Hex([]byte("verified")), os.ErrPermission, false)
	if !strings.Contains(err.Error(), "Applications") || !strings.Contains(err.Error(), path) || !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	if err := guidedFailure("dmg", path, sha256Hex([]byte("other")), ErrHashMismatch, false); err != ErrHashMismatch {
		t.Fatalf("must not promote a corrupt package: %v", err)
	}
}

func TestNativeHelperRejectsChangedPayload(t *testing.T) {
	env := newTestEnv(t, "2.0.0")
	u := env.updater(t)
	plan := UpdatePlan{PackageType: "inno", Payload: filepath.Join(env.root, "update.exe"), PayloadSHA256: sha256Hex([]byte("expected")), FailureFile: u.failurePath()}
	if err := os.WriteFile(plan.Payload, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ApplyPlan(context.Background(), plan); !errors.Is(err, ErrHashMismatch) {
		t.Fatal(err)
	}
	env.publish(t, "2.1.0", env.zipBytes(t, "new"), true)
	result, err := u.Check(context.Background())
	if err != nil || !strings.Contains(result.LastFailure, "SHA-256") || strings.Contains(result.LastFailure, "Verified download") {
		t.Fatalf("failure report %+v, %v", result, err)
	}
}

func TestConfirmedVersionAndArchiveCompleteness(t *testing.T) {
	env := newTestEnv(t, "2.0.0")
	u := env.updater(t)
	u.opts.BinaryNames = nil
	env.publish(t, "2.1.0", env.zipBytes(t, "new"), true)
	if err := u.ApplyVersion(context.Background(), "v2.0.1", 0); err == nil || !strings.Contains(err.Error(), "latest release changed") {
		t.Fatal(err)
	}
	plugin := filepath.Join("plugins", "opencode-tamumux", "dist", "index.js")
	names := append(defaultBinaryNames(), plugin)
	var data bytes.Buffer
	w := zip.NewWriter(&data)
	for _, name := range names {
		dest := filepath.Join(env.installDir, name)
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest, []byte("old"), 0700); err != nil {
			t.Fatal(err)
		}
		f, err := w.Create(filepath.ToSlash(name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte("new-" + name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := u.Apply(context.Background()); err == nil || !strings.Contains(err.Error(), "missing installed component") {
		t.Fatal(err)
	}
	assertFileContains(t, filepath.Join(env.installDir, exeName("tamumuxd")), "old")
	env.publish(t, "2.1.0", data.Bytes(), true)
	if err := u.ApplyVersion(context.Background(), "v2.1.0", 0); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		assertFileContains(t, filepath.Join(env.installDir, name), "new-"+name)
	}
	if err := u.Rollback(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		assertFileContains(t, filepath.Join(env.installDir, name), "old")
	}
}

func TestAppImageUsesPersistentPath(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	image := filepath.Join(dir, "Renamed TamuMux.AppImage")
	mount := filepath.Join(dir, "mount")
	t.Setenv("APPIMAGE", image)
	t.Setenv("APPDIR", mount)
	if err := os.WriteFile(image, []byte("image"), 0700); err != nil {
		t.Fatal(err)
	}
	u, err := New(Options{PackageManager: "appimage", InstallDir: filepath.Join(mount, "usr", "bin"), HelperPath: "helper", ParentPID: os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	u.opts.Paths.Profile = "work"
	var plan UpdatePlan
	u.configureLaunch(&plan, 123)
	if len(plan.RestartCmd) < 2 || len(plan.DesktopCmd) < 1 || len(plan.HealthCheckCmd) < 1 || plan.RestartCmd[0] != image || plan.RestartCmd[1] != "--tamumux-daemon" || plan.HealthCheckCmd[0] != image || plan.DesktopCmd[0] != image || plan.DesktopPID != 123 || u.opts.InstallDir != dir {
		t.Fatalf("unexpected plan %+v", plan)
	}
	env := newTestEnv(t, "2.0.0")
	env.packageType = "appimage"
	env.publish(t, "2.1.0", []byte("new image"), false)
	env.manifest.Artifacts[0].Filename = "TamuMux-2.1.0.AppImage"
	if err := SignManifest(&env.manifest, env.priv); err != nil {
		t.Fatal(err)
	}
	u.opts.Paths = env.paths
	u.opts.HelperPath = buildExitHelper(t)
	u.opts.CurrentVersion = "2.0.0"
	u.opts.Channel = "stable"
	u.pub = env.pub
	u.opts.ManifestURL = env.server.URL + "/release-manifest.json"
	if err := u.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	plan, err = LoadPlan(filepath.Join(env.paths.UpdatesDir, stagingDirName, "2.1.0", updatePlanName))
	if err != nil {
		t.Fatal(err)
	}
	plan.ParentPID, plan.RestartCmd, plan.HealthCheckCmd = 0, nil, nil
	if err := ApplyPlan(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	assertFileContains(t, image, "new image")
	if err := RollbackPlan(plan); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, image); got != "image" {
		t.Fatalf("restored image: %q", got)
	}
}

func TestNativePlansDoNotSwapInstallerAsExecutable(t *testing.T) {
	for _, kind := range []string{"inno", "deb", "pkg", "homebrew", "winget"} {
		if !systemInstaller(kind) {
			t.Errorf("missing installer for %s", kind)
		}
	}
	env := newTestEnv(t, "2.0.0")
	env.packageType = "inno"
	env.publish(t, "2.1.0", []byte("installer"), false)
	env.manifest.Artifacts[0].Filename = "TamuMux setup.exe"
	if err := SignManifest(&env.manifest, env.priv); err != nil {
		t.Fatal(err)
	}
	u := env.updater(t)
	u.opts.PackageManager = "inno"
	u.opts.HelperPath = buildExitHelper(t)
	u.opts.ApplyInProcess = false
	u.opts.ParentPID = os.Getpid()
	if err := u.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	plan, err := LoadPlan(filepath.Join(env.paths.UpdatesDir, stagingDirName, "2.1.0", updatePlanName))
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Binaries) != 0 || plan.PackageType != "inno" || plan.PayloadSHA256 != sha256Hex([]byte("installer")) || len(plan.DesktopCmd) > 0 {
		t.Fatalf("wrong native plan: %+v", plan)
	}
	if err := u.Rollback(context.Background(), true); err == nil {
		t.Fatal("must not offer loose-file rollback for a native installer")
	}
}
