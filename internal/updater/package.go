package updater

import "strings"

func nativePackageType(packageType string) bool {
	switch strings.ToLower(strings.TrimSpace(packageType)) {
	case "inno", "dmg", "pkg", "deb", "appimage":
		return true
	default:
		return false
	}
}

func portableArchive(filename string) bool {
	lower := strings.ToLower(filename)
	return strings.HasSuffix(lower, ".zip") || strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz")
}

func managedExternally(pm string) bool {
	switch strings.ToLower(strings.TrimSpace(pm)) {
	case "deb", "homebrew", "brew", "winget":
		return true
	default:
		return false
	}
}

func packageManagerUpgradeCommand(pm string) string {
	switch strings.ToLower(strings.TrimSpace(pm)) {
	case "deb":
		return "sudo apt-get update && sudo apt-get install --only-upgrade tamumux"
	case "homebrew", "brew":
		return "brew upgrade --cask tamumux"
	case "winget":
		return "winget upgrade Jeelo-byte.TamuMux"
	default:
		return ""
	}
}

func defaultPackageType(pm, goos string) string {
	switch strings.ToLower(strings.TrimSpace(pm)) {
	case "inno", "winget":
		return "inno"
	case "deb":
		return "deb"
	case "appimage":
		return "appimage"
	case "dmg", "homebrew", "brew":
		return "dmg"
	case "pkg":
		return "pkg"
	}
	switch goos {
	case "windows":
		return "zip"
	case "darwin":
		return "tar.gz"
	default:
		return "tar.gz"
	}
}
