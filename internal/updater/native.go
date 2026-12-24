package updater

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func bundlePath(dir string) (string, error) {
	contents := filepath.Dir(dir)
	app := filepath.Dir(contents)
	if !filepath.IsAbs(dir) || filepath.Base(dir) != "Helpers" || filepath.Base(contents) != "Contents" ||
		!strings.HasSuffix(filepath.Base(app), ".app") || strings.HasPrefix(app, "/Volumes/") || strings.Contains(app, "/AppTranslocation/") {
		return "", fmt.Errorf("move TamuMux.app to Applications and launch it from there")
	}
	return app, nil
}

// The Homebrew cask uses the same DMG as a direct download. Only delegate
// an upgrade when the Caskroom link points at this specific installation.
func brewForApp(dir string) string {
	app, err := bundlePath(dir)
	if err != nil {
		return ""
	}
	for _, prefix := range []string{"/opt/homebrew", "/usr/local"} {
		links, _ := filepath.Glob(prefix + "/Caskroom/tamumux/*/TamuMux.app")
		for _, link := range links {
			target, err := filepath.EvalSymlinks(link)
			if err == nil && target == app {
				return prefix + "/bin/brew"
			}
		}
	}
	return ""
}

func systemInstaller(kind string) bool {
	switch kind {
	case "deb", "inno", "pkg", "homebrew", "brew", "winget":
		return true
	}
	return false
}

func (u *Updater) installKind() string {
	if managedExternally(u.opts.PackageManager) {
		return u.opts.PackageManager
	}
	return u.opts.PackageType
}

func (u *Updater) prepareNative(path string) error {
	kind := u.installKind()
	if !u.HandoffPending() || u.opts.PackageType != defaultPackageType(u.opts.PackageManager, u.opts.OS) {
		return ErrNativePackage
	}
	want := map[string]string{"dmg": ".dmg", "pkg": ".pkg", "homebrew": ".dmg", "brew": ".dmg", "inno": ".exe", "winget": ".exe", "deb": ".deb", "appimage": ".appimage"}
	if want[kind] == "" || !strings.EqualFold(filepath.Ext(path), want[kind]) {
		return ErrWrongTarget
	}
	switch kind {
	case "dmg", "pkg", "homebrew", "brew":
		if _, err := bundlePath(u.opts.InstallDir); err != nil {
			return err
		}
	case "appimage":
		if u.opts.ImagePath == "" {
			return fmt.Errorf("start TamuMux from the original AppImage")
		}
	case "deb":
		if _, err := exec.LookPath("pkexec"); err != nil || (os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "") {
			return fmt.Errorf("administrator approval is required")
		}
	}
	return nil
}

func installNative(ctx context.Context, p UpdatePlan) error {
	if err := verifyFileSHA256(p.Payload, p.PayloadSHA256); err != nil {
		return err
	}
	var args []string
	switch p.PackageType {
	case "dmg":
		return installDMG(ctx, p)
	case "inno":
		args = []string{p.Payload, "/CURRENTUSER", "/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/NOCLOSEAPPLICATIONS", "/NORESTARTAPPLICATIONS", "/DIR=" + p.InstallDir}
	case "winget":
		args = []string{"winget", "upgrade", "--id", "Jeelo-byte.TamuMux", "--exact", "--version", strings.TrimPrefix(p.Version, "v")}
	case "deb":
		args = []string{"pkexec", "/usr/bin/apt-get", "install", "-y", p.Payload}
	case "pkg":
		// Installer.app handles the system authorization prompt.
		args = []string{"/usr/bin/open", "-W", p.Payload}
	case "homebrew", "brew":
		brew := brewForApp(p.InstallDir)
		if brew == "" {
			return ErrManagedExternally
		}
		args = []string{brew, "upgrade", "--cask", "tamumux"}
	default:
		return ErrWrongTarget
	}
	return runCmd(ctx, args, 10*time.Minute)
}

func revealCommand(goos, path string) []string {
	switch goos {
	case "darwin":
		return []string{"/usr/bin/open", "-R", path}
	case "windows":
		return []string{"explorer.exe", "/select,", path}
	case "linux":
		return []string{"xdg-open", filepath.Dir(path)}
	}
	return nil
}

func manualSteps(kind, path string) string {
	switch kind {
	case "dmg":
		return "Choose File > Stop Service & Quit or run tamumux stop. Open the DMG, drag TamuMux to Applications, choose Replace, then reopen it. Click Start Service if needed."
	case "inno", "pkg":
		return "Quit TamuMux. Run that installer, follow the prompts, then reopen TamuMux."
	case "deb":
		return "Install with sudo apt install '" + strings.ReplaceAll(path, "'", "'\\''") + "' and restart TamuMux."
	case "homebrew", "brew", "winget":
		return "Run " + packageManagerUpgradeCommand(kind) + " and reopen TamuMux."
	case "appimage":
		return "Quit TamuMux, mark the downloaded AppImage executable, replace your current AppImage and reopen it."
	default:
		return "Stop TamuMux, extract the archive over your installation, then restart TamuMux."
	}
}

// A damaged download must never be presented as a manual install option.
func guidedFailure(kind, path, hash string, cause error, reveal bool) error {
	if path == "" || verifyFileSHA256(path, hash) != nil {
		return cause
	}
	if reveal {
		args := revealCommand(runtime.GOOS, path)
		if len(args) > 0 {
			// Explorer must be visible even when the updater runs hidden.
			cmd := exec.Command(args[0], args[1:]...)
			if cmd.Start() == nil {
				_ = cmd.Process.Release()
			}
		}
	}
	return fmt.Errorf("Automatic update could not finish. %s\nVerified download: %s\nDetails: %w", manualSteps(kind, path), path, cause)
}
