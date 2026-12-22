package updater

import "strings"

func nativePackageType(packageType string) bool {
	switch strings.ToLower(strings.TrimSpace(packageType)) {
	case "inno", "dmg", "pkg":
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
	case "deb", "homebrew", "brew":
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
		return "brew upgrade tamumux"
	default:
		return ""
	}
}

func defaultPackageType(pm, goos string) string {
	switch strings.ToLower(strings.TrimSpace(pm)) {
	case "inno":
		return "inno"
	case "deb":
		return "deb"
	case "appimage":
		return "appimage"
	case "dmg":
		return "dmg"
	case "pkg":
		return "pkg"
	case "homebrew", "brew":
		return "homebrew"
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
